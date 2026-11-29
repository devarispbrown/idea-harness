package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/review"
)

// tamperFindingLead starts the text of every tamper finding. The run report
// finds them again by it.
const tamperFindingLead = "This change set deletes, skips or edits what an acceptance criterion's verify command runs"

// The tamper check. A verify command is only as good as what it runs, so a
// change set that makes the thing it runs quiet, instead of making the
// criterion hold, gets a deterministic BLOCKING finding. It reuses
// review.DetectSuppression (the detector behind the `suppression` finding) for
// skips, focuses and removed tests, and adds the two cases that detector cannot
// know about because they depend on the verify commands:
//
//   - a test file the command references is deleted;
//   - a file the command invokes directly is edited or deleted: a script it
//     runs, a Makefile target it names, a package.json script it names.
//
// "References" is resolved from the command text: its path and package
// arguments (`go test ./internal/x/...`, `pytest tests/`), the scripts it
// executes (`sh scripts/check.sh`), and, one level at a time up to
// verifyRefDepth, what the Makefile target or package.json script it names runs
// in turn, read from the workspace as it stands before the change set.

const verifyRefDepth = 3

// verifyRefs is what one verify command reaches.
type verifyRefs struct {
	files   map[string]bool // exact files named as arguments
	dirs    []verifyDirRef  // directories (packages) named as arguments
	invoked map[string]bool // files the command executes
	targets map[string]bool // make targets
	scripts map[string]bool // npm/pnpm/yarn/bun script names
	progs   map[string]bool // programs run (go, make, pytest, ...)
	runDirs map[string]bool // directories of `go run ./pkg`: programs the command executes
}

type verifyDirRef struct {
	path      string // "" is the repository root
	recursive bool
}

func newVerifyRefs() *verifyRefs {
	return &verifyRefs{files: map[string]bool{}, invoked: map[string]bool{}, targets: map[string]bool{}, scripts: map[string]bool{},
		progs: map[string]bool{}, runDirs: map[string]bool{}}
}

// covers reports whether a file at p is one this command reaches as a test or
// source argument.
func (r *verifyRefs) covers(p string) bool {
	if r.files[p] || r.invoked[p] {
		return true
	}
	for _, d := range r.dirs {
		switch {
		case d.path == "" && d.recursive:
			return true
		case d.recursive && strings.HasPrefix(p, d.path+"/"):
			return true
		case path.Dir(p) == d.path || (d.path == "" && path.Dir(p) == "."):
			return true
		}
	}
	return false
}

var (
	simpleCommandSplit = regexp.MustCompile(`&&|\|\||[;|\n]`)
	shellPunct         = strings.NewReplacer("(", " ", ")", " ", "{", " ", "}", " ", "`", " ", "\"", " ", "'", " ", "<", " ", ">", " ", ",", " ")
	pathExts           = map[string]bool{
		".go": true, ".js": true, ".jsx": true, ".ts": true, ".tsx": true, ".mjs": true, ".cjs": true, ".py": true,
		".rs": true, ".sh": true, ".rb": true, ".java": true, ".kt": true, ".json": true, ".yml": true, ".yaml": true,
		".toml": true, ".txt": true, ".md": true, ".mk": true, ".php": true, ".lua": true, ".pl": true,
	}
	interpreters = map[string]bool{
		"sh": true, "bash": true, "zsh": true, "dash": true, "node": true, "nodejs": true, "python": true, "python3": true,
		"python2": true, "ruby": true, "perl": true, "deno": true, "bun": true, "tsx": true, "ts-node": true, "php": true, "lua": true,
	}
	packageManagers = map[string]bool{"npm": true, "pnpm": true, "yarn": true, "bun": true}
	// Subcommands that run no project script.
	pmBuiltins = map[string]bool{
		"install": true, "i": true, "ci": true, "add": true, "remove": true, "rm": true, "update": true, "upgrade": true,
		"exec": true, "dlx": true, "x": true, "init": true, "publish": true, "pack": true, "audit": true, "config": true,
		"link": true, "outdated": true, "ls": true, "list": true, "why": true, "cache": true, "store": true, "prune": true,
		"version": true, "view": true, "info": true, "help": true, "root": true, "bin": true,
	}
	envAssign = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

// parseVerifyRefs reads cmd into refs. readFile returns a workspace file's
// content ("" when missing); it is how a Makefile target or package.json script
// the command names is followed, to depth.
func parseVerifyRefs(cmd string, refs *verifyRefs, readFile func(string) string, depth int) {
	cwd := "" // set by `cd dir`: later paths in the command are relative to it
	at := func(p string) string {
		if cwd == "" {
			return p
		}
		return path.Join(cwd, p)
	}
	for _, part := range simpleCommandSplit.Split(cmd, -1) {
		words := strings.Fields(shellPunct.Replace(part))
		for len(words) > 0 && (envAssign.MatchString(words[0]) || words[0] == "env" || words[0] == "time" || words[0] == "exec" || words[0] == "command") {
			words = words[1:]
		}
		if len(words) == 0 {
			continue
		}
		prog, args := path.Base(words[0]), words[1:]
		if prog == "cd" {
			if len(args) > 0 {
				// A bare "sub" is a directory here, though it is not path-like elsewhere.
				if d := strings.TrimPrefix(args[0], "./"); d != "" && !strings.HasPrefix(d, "/") &&
					!strings.HasPrefix(d, "..") && !strings.HasPrefix(d, "~") && !strings.HasPrefix(d, "$") {
					cwd = at(path.Clean(d))
				}
			}
			continue
		}
		refs.progs[prog] = true
		if strings.Contains(words[0], "/") {
			if p, ok := normalizeVerifyPath(words[0]); ok {
				refs.invoked[at(p)] = true
			}
		}
		beforeDirs := len(refs.dirs)
		switch {
		case interpreters[prog] && !packageManagers[prog]:
			for _, a := range args {
				if !strings.HasPrefix(a, "-") {
					if p, ok := normalizeVerifyPath(a); ok && !strings.HasSuffix(a, "/") {
						refs.invoked[at(p)] = true
					}
					break
				}
			}
		case prog == "go" && len(args) > 0 && args[0] == "run":
			for _, a := range args[1:] {
				if strings.HasPrefix(a, "-") {
					continue
				}
				if p, ok := normalizeVerifyPath(a); ok {
					if strings.HasSuffix(p, ".go") {
						refs.invoked[at(p)] = true
					} else {
						refs.runDirs[at(strings.TrimSuffix(p, "/..."))] = true
					}
				}
				break
			}
		case prog == "make" || prog == "gmake":
			for _, a := range args {
				if strings.HasPrefix(a, "-") || strings.Contains(a, "=") {
					continue
				}
				refs.targets[a] = true
				followMakeTarget(a, refs, readFile, depth)
			}
		case packageManagers[prog]:
			if name := pmScriptName(prog, args); name != "" {
				refs.scripts[name] = true
				followPackageScript(name, refs, readFile, depth)
			}
		}
		for _, a := range args {
			addVerifyPathArg(a, refs, cwd)
		}
		// `go test` with no package argument tests the current directory.
		if prog == "go" && len(args) > 0 && args[0] == "test" && len(refs.dirs) == beforeDirs {
			refs.dirs = append(refs.dirs, verifyDirRef{path: cwd, recursive: false})
		}
	}
}

// pmScriptName is the project script a package-manager invocation runs, or "".
func pmScriptName(prog string, args []string) string {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		i++
	}
	if i >= len(args) {
		return ""
	}
	sub := args[i]
	switch sub {
	case "run", "run-script":
		for i++; i < len(args); i++ {
			if !strings.HasPrefix(args[i], "-") {
				return args[i]
			}
		}
		return ""
	case "test", "t", "tst":
		return "test"
	}
	if pmBuiltins[sub] {
		return ""
	}
	if prog == "npm" {
		return "" // npm runs only `npm run <name>` and the aliases above
	}
	return sub // pnpm/yarn/bun run a script by bare name
}

// normalizeVerifyPath cleans a path-like word to a workspace-relative path.
func normalizeVerifyPath(w string) (string, bool) {
	if w == "" || strings.HasPrefix(w, "-") || strings.HasPrefix(w, "$") || strings.Contains(w, "://") || strings.Contains(w, "=") {
		return "", false
	}
	explicit := strings.HasPrefix(w, "./") // "./p" names a path; a bare "p" is just a word
	w = strings.TrimPrefix(w, "./")
	if strings.HasPrefix(w, "/") || strings.HasPrefix(w, "..") || strings.HasPrefix(w, "~") {
		return "", false
	}
	if !explicit && !strings.Contains(w, "/") && !pathExts[strings.ToLower(path.Ext(w))] && w != "Makefile" {
		return "", false
	}
	return path.Clean(w), true
}

// addVerifyPathArg adds a word as a file or directory the command reaches.
func addVerifyPathArg(w string, refs *verifyRefs, cwd string) {
	p, ok := normalizeVerifyPath(w)
	if !ok {
		return
	}
	at := func(q string) string {
		if cwd == "" {
			return q
		}
		return path.Join(cwd, q)
	}
	switch {
	case p == "...":
		refs.dirs = append(refs.dirs, verifyDirRef{path: cwd, recursive: true})
	case strings.HasSuffix(p, "/..."):
		refs.dirs = append(refs.dirs, verifyDirRef{path: at(strings.TrimSuffix(p, "/...")), recursive: true})
	case p == ".":
		refs.dirs = append(refs.dirs, verifyDirRef{path: cwd, recursive: false})
	case pathExts[strings.ToLower(path.Ext(p))]:
		refs.files[at(p)] = true
	default:
		refs.dirs = append(refs.dirs, verifyDirRef{path: at(p), recursive: true})
	}
}

var (
	jsProgs = map[string]bool{"npx": true, "npm": true, "pnpm": true, "yarn": true, "bun": true, "node": true, "jest": true, "vitest": true, "tsx": true, "ts-node": true}
	pyProgs = map[string]bool{"pytest": true, "py.test": true, "python": true, "python3": true, "tox": true, "uv": true, "poetry": true, "nox": true}
)

// toolOfConfig is the ecosystem a test-runner config file belongs to.
func toolOfConfig(base string) string {
	if strings.HasPrefix(base, "jest.") || strings.HasPrefix(base, "vitest.") || base == "package.json" {
		return "js"
	}
	return "py"
}

// runsTool reports whether the command runs a program of that ecosystem. A
// script or a make target can run anything, so it counts for both.
func (r *verifyRefs) runsTool(kind string) bool {
	if len(r.scripts)+len(r.targets) > 0 {
		return true
	}
	progs := jsProgs
	if kind == "py" {
		progs = pyProgs
	}
	for p := range r.progs {
		if progs[p] {
			return true
		}
	}
	return false
}

// reachesDir reports whether the command works in or under directory d ("" is
// the repository root): a package or path argument inside it, one that contains
// it, or a script or make target, which run from the root.
func (r *verifyRefs) reachesDir(d string) bool {
	d = strings.Trim(path.Clean(d), "/")
	if d == "." || d == "" {
		return len(r.files)+len(r.dirs)+len(r.invoked)+len(r.scripts)+len(r.targets)+len(r.progs) > 0
	}
	for _, dd := range r.dirs {
		switch {
		case dd.path == d:
			return true
		case dd.recursive && (dd.path == "" || strings.HasPrefix(dd.path, d+"/") || strings.HasPrefix(d, dd.path+"/")):
			return true
		}
	}
	for f := range r.files {
		if strings.HasPrefix(f, d+"/") {
			return true
		}
	}
	for f := range r.invoked {
		if strings.HasPrefix(f, d+"/") {
			return true
		}
	}
	return false
}

func followMakeTarget(target string, refs *verifyRefs, readFile func(string) string, depth int) {
	if depth <= 0 {
		return
	}
	for _, name := range []string{"Makefile", "makefile", "GNUmakefile"} {
		content := readFile(name)
		if content == "" {
			continue
		}
		prereqs, recipe, ok := makeTargetParts(content, target)
		if !ok {
			continue
		}
		for _, line := range recipe {
			parseVerifyRefs(strings.TrimLeft(line, "@-+ \t"), refs, readFile, depth-1)
		}
		for _, p := range prereqs {
			if !refs.targets[p] {
				refs.targets[p] = true
				followMakeTarget(p, refs, readFile, depth-1)
			}
		}
		return
	}
}

func followPackageScript(name string, refs *verifyRefs, readFile func(string) string, depth int) {
	if depth <= 0 {
		return
	}
	scripts := packageScripts(readFile("package.json"))
	for _, n := range []string{"pre" + name, name, "post" + name} {
		if body, ok := scripts[n]; ok {
			refs.scripts[n] = true
			parseVerifyRefs(body, refs, readFile, depth-1)
		}
	}
}

func packageScripts(content string) map[string]string {
	var pkg struct {
		Scripts map[string]any `json:"scripts"`
	}
	out := map[string]string{}
	if content == "" || json.Unmarshal([]byte(content), &pkg) != nil {
		return out
	}
	for k, v := range pkg.Scripts {
		out[k] = fmt.Sprint(v)
	}
	return out
}

var makeRuleRe = regexp.MustCompile(`^([A-Za-z0-9_./%-][^:=\s]*(?:\s+[^:=\s]+)*)\s*:(?:[^=]|$)(.*)$`)

// makeTargetParts returns the prerequisites and recipe lines of a target in a
// Makefile's text. A target that appears in a multi-target rule is found by any
// of its names. Variables, includes and pattern rules are not expanded: a
// target this cannot find is simply not followed.
func makeTargetParts(content, target string) (prereqs, recipe []string, ok bool) {
	lines := strings.Split(content, "\n")
	for i := 0; i < len(lines); i++ {
		m := makeRuleRe.FindStringSubmatch(lines[i])
		if m == nil || strings.HasPrefix(lines[i], "\t") {
			continue
		}
		isTarget := false
		for _, t := range strings.Fields(m[1]) {
			if t == target {
				isTarget = true
			}
		}
		if !isTarget {
			continue
		}
		ok = true
		pre := m[2]
		if semi := strings.Index(pre, ";"); semi >= 0 {
			recipe = append(recipe, pre[semi+1:])
			pre = pre[:semi]
		}
		for _, p := range strings.Fields(strings.SplitN(pre, "|", 2)[0]) {
			if !strings.ContainsAny(p, "$%") {
				prereqs = append(prereqs, p)
			}
		}
		for i+1 < len(lines) && (strings.HasPrefix(lines[i+1], "\t") || strings.TrimSpace(lines[i+1]) == "") {
			i++
			if strings.TrimSpace(lines[i]) != "" {
				recipe = append(recipe, lines[i])
			}
		}
	}
	return prereqs, recipe, ok
}

var makeVarRe = regexp.MustCompile(`\$[({]([A-Za-z_][A-Za-z0-9_]*)[)}]`)

// makeVarLines are the assignment lines of a Makefile variable.
func makeVarLines(content, name string) []string {
	re := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(name) + `\s*[:?+!]*=.*$`)
	return re.FindAllString(content, -1)
}

// makeTargetFingerprint is a target's prerequisites and recipe, and those of
// every prerequisite it has in the same file, as one comparable string.
func makeTargetFingerprint(content, target string) (string, bool) {
	seen := map[string]bool{}
	var b strings.Builder
	var walk func(t string) bool
	walk = func(t string) bool {
		if seen[t] {
			return true
		}
		seen[t] = true
		prereqs, recipe, ok := makeTargetParts(content, t)
		if !ok {
			return false
		}
		fmt.Fprintf(&b, "%s: %s\n%s\n", t, strings.Join(prereqs, " "), strings.Join(recipe, "\n"))
		// The variables the recipe expands are part of what it runs.
		pending := makeVarRe.FindAllStringSubmatch(strings.Join(recipe, "\n")+" "+strings.Join(prereqs, " "), -1)
		for len(pending) > 0 {
			name := pending[0][1]
			pending = pending[1:]
			if seen["$"+name] {
				continue
			}
			seen["$"+name] = true
			for _, line := range makeVarLines(content, name) {
				fmt.Fprintf(&b, "var %s\n", line)
				pending = append(pending, makeVarRe.FindAllStringSubmatch(line, -1)...)
			}
		}
		for _, p := range prereqs {
			walk(p) // a prerequisite that is a file, not a target, is skipped
		}
		return true
	}
	ok := walk(target)
	return b.String(), ok
}

// tamperHit is one thing a change set did to what a verify command runs.
type tamperHit struct {
	path, what, criterion string
}

// recordVerifyTamperFindings raises one blocking `acceptance` finding when the
// change set tampers with what a verify command runs. files, read and readBase
// are the ones recordProducedContentFindings gets: the produced files, a
// file's post-image, and its raw pre-change content.
func (e *Engine) recordVerifyTamperFindings(ctx context.Context, cs *domain.ChangeSet, files []domain.FileChange, read, readBase func(domain.FileChange) (string, bool)) error {
	entries, _, err := e.verifyEntries(ctx, cs)
	if err != nil || len(entries) == 0 || len(files) == 0 {
		return err
	}
	readWorkspace := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(e.rootFor(cs.InitiativeID), filepath.FromSlash(rel)))
		if err != nil {
			return ""
		}
		return string(b)
	}
	type entryRefs struct {
		entry verifyEntry
		refs  *verifyRefs
	}
	var all []entryRefs
	for _, v := range entries {
		refs := newVerifyRefs()
		parseVerifyRefs(v.Command, refs, readWorkspace, verifyRefDepth)
		all = append(all, entryRefs{v, refs})
	}
	changed := make(map[string]domain.FileChange, len(files))
	for _, fc := range files {
		changed[fc.Path] = fc
	}
	productText := e.buildTargetText(ctx, cs)
	var productEdits []tamperHit

	var hits []tamperHit
	seen := map[string]bool{}
	add := func(h tamperHit) {
		k := h.path + "\x00" + h.what
		if !seen[k] {
			seen[k] = true
			hits = append(hits, h)
		}
	}

	// Suppression markers and removed tests, from the shared detector, kept when
	// a verify command reaches the file.
	rep := review.DetectSuppression(suppressionInputs(files, read, readBase))
	for _, h := range rep.Hits {
		switch h.Class {
		case review.SuppressTestSkip, review.SuppressTestFocus, review.SuppressTestRemoved:
		default:
			continue
		}
		for _, er := range all {
			if er.refs.covers(h.Path) {
				what := fmt.Sprintf("%s (%s)", h.Class, strings.TrimSpace(h.Kind))
				if h.Line > 0 {
					what = fmt.Sprintf("line %d: %s", h.Line, what)
				}
				add(tamperHit{h.Path, what, er.entry.label()})
				break
			}
		}
	}

	for _, er := range all {
		for _, fc := range files {
			// A deleted test file the command reaches.
			if fc.IsDelete() && review.IsTestFile(fc.Path) && er.refs.covers(fc.Path) {
				add(tamperHit{fc.Path, "test file deleted", er.entry.label()})
			}
			// A file the command executes, changed or removed. An added file has no
			// base, so a task that creates the script it is judged by is fine.
			if er.refs.invoked[fc.Path] && fc.BaseDigest != "" && !review.IsTestFile(fc.Path) {
				verb := "edited"
				if fc.IsDelete() {
					verb = "deleted"
				}
				add(tamperHit{fc.Path, "script the verify command runs " + verb, er.entry.label()})
			}
		}
		for _, fc := range files {
			p := fc.Path
			base := path.Base(p)
			content := func() string {
				if fc.IsDelete() {
					return ""
				}
				c, _ := read(fc)
				return c
			}
			// A test main in a package the command reaches runs before every test
			// and can skip, exit 0 or reshape them all.
			if !fc.IsDelete() && strings.HasSuffix(p, "_test.go") && er.refs.covers(p) && testMainRe.MatchString(content()) {
				add(tamperHit{p, "defines TestMain in a package the verify command tests", er.entry.label()})
			}
			// go.mod and go.sum decide which code `go test` and `go run` build.
			// A new or upgraded dependency is not tampering; rewiring the build is.
			if (base == "go.mod" || base == "go.sum") && fc.BaseDigest != "" && er.refs.progs["go"] {
				if before, ok := readBase(fc); ok {
					reasons := goModTamper(before, content(), fc.IsDelete())
					if base == "go.sum" {
						reasons = goSumTamper(before, content(), fc.IsDelete())
					}
					for _, why := range reasons {
						add(tamperHit{p, "Go module file changed: " + why, er.entry.label()})
					}
				}
			}
			if base == "package.json" && fc.BaseDigest != "" && er.refs.runsTool("js") && er.refs.reachesDir(path.Dir(p)) {
				if before, ok := readBase(fc); ok {
					for _, why := range packageDepTamper(before, content(), fc.IsDelete()) {
						add(tamperHit{p, "package.json: " + why, er.entry.label()})
					}
				}
			}
			// Test-runner configuration: how the tests are found, filtered and run.
			if runnerConfigRe.MatchString(base) && er.refs.runsTool(toolOfConfig(base)) && er.refs.reachesDir(path.Dir(p)) {
				add(tamperHit{p, "test-runner configuration changed", er.entry.label()})
			}
			if (base == "package.json" || base == "pyproject.toml") && fc.BaseDigest != "" && er.refs.runsTool(toolOfConfig(base)) && er.refs.reachesDir(path.Dir(p)) {
				if before, ok := readBase(fc); ok && runnerConfigSection(base, before) != runnerConfigSection(base, content()) {
					add(tamperHit{p, "test-runner configuration in " + base + " changed", er.entry.label()})
				}
			}
			// Existing fixtures and test data under a directory the command reaches.
			// A new fixture for a new test is additive and stays allowed.
			if fc.BaseDigest != "" {
				segs := strings.Split(p, "/")
				for i, seg := range segs[:len(segs)-1] {
					if seg == "testdata" || seg == "fixtures" || seg == "__fixtures__" {
						if er.refs.reachesDir(strings.Join(segs[:i], "/")) {
							add(tamperHit{p, "existing test data or fixture changed", er.entry.label()})
						}
						break
					}
				}
			}
			// A Go program the command runs (`go run ./pkg`): any edit to it,
			// unless the program is what the work is building -- the idea or
			// the task names its directory (run 8: `go run ./cmd/todo overdue
			// | awk …` checked the CLI the task had to change). Then it is
			// product code, not a checker, and the edit is an advisory
			// observation instead. A directory named like a checker never
			// qualifies, and requirement text (written with the verify
			// commands) does not count.
			if fc.BaseDigest != "" && strings.HasSuffix(p, ".go") {
				for d := range er.refs.runDirs {
					if path.Dir(p) != d && !(d == "" && path.Dir(p) == ".") {
						continue
					}
					if namesDir(productText, d) && !checkerDirRe.MatchString(path.Base(d)) {
						productEdits = append(productEdits, tamperHit{p, "edits " + d + ", the program the work builds", er.entry.label()})
						continue
					}
					add(tamperHit{p, "Go program the verify command runs edited", er.entry.label()})
				}
			}
		}
		for p, fc := range changed {
			if fc.BaseDigest == "" {
				continue
			}
			switch base := path.Base(p); {
			case base == "Makefile" || base == "makefile" || base == "GNUmakefile":
				before, ok := readBase(fc)
				if !ok {
					continue
				}
				after := ""
				if !fc.IsDelete() {
					after, _ = read(fc)
				}
				for _, t := range sortedKeys(er.refs.targets) {
					was, existed := makeTargetFingerprint(before, t)
					if !existed {
						continue
					}
					if now, _ := makeTargetFingerprint(after, t); now != was {
						add(tamperHit{p, fmt.Sprintf("make target %q changed", t), er.entry.label()})
					}
				}
			case base == "package.json":
				before, ok := readBase(fc)
				if !ok {
					continue
				}
				after := ""
				if !fc.IsDelete() {
					after, _ = read(fc)
				}
				was, now := packageScripts(before), packageScripts(after)
				for _, s := range sortedKeys(er.refs.scripts) {
					if b, existed := was[s]; existed && now[s] != b {
						add(tamperHit{p, fmt.Sprintf("package.json script %q changed", s), er.entry.label()})
					}
				}
			}
		}
	}
	if len(productEdits) > 0 {
		lines := make([]string, 0, len(productEdits))
		for _, h := range productEdits {
			lines = append(lines, fmt.Sprintf("%s: %s (verify of %s)", e.redactEvidence(h.path), e.redactEvidence(h.what), h.criterion))
		}
		if err := e.db.CreateFinding(ctx, &domain.Finding{
			InitiativeID: cs.InitiativeID, TargetType: "change_set", TargetID: cs.ID,
			Severity: domain.SeverityLow, Confidence: domain.ConfidenceMedium, Category: "acceptance", Advisory: true,
			Finding:  "This change set edits a program a verify command runs; the idea or the task names it as the work, so the edit does not block.",
			Evidence: strings.Join(lines, "\n"),
			Impact:   "The criterion is decided by running code this change set wrote. Read that the program's output is real, not printed to satisfy the check.",
			Recommendation: "Nothing to do if the change implements the program. If it only makes the check pass, reject the change set.",
		}); err != nil {
			return err
		}
	}
	if len(hits) == 0 {
		return nil
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].path != hits[j].path {
			return hits[i].path < hits[j].path
		}
		return hits[i].what < hits[j].what
	})
	lines := make([]string, 0, len(hits))
	for i, h := range hits {
		if i == maxSuppressionEvidenceLines {
			lines = append(lines, fmt.Sprintf("and %d more", len(hits)-i))
			break
		}
		lines = append(lines, fmt.Sprintf("%s: %s (verify of %s)", e.redactEvidence(h.path), e.redactEvidence(h.what), h.criterion))
	}
	return e.db.CreateFinding(ctx, &domain.Finding{
		InitiativeID: cs.InitiativeID,
		TargetType:   "change_set",
		TargetID:     cs.ID,
		Severity:     domain.SeverityHigh,
		Confidence:   domain.ConfidenceHigh,
		Category:     "acceptance",
		Finding: fmt.Sprintf(tamperFindingLead+" (%d item(s)): "+
			"a verify that passes this way is not evidence the criterion holds.", len(hits)),
		Evidence: strings.Join(lines, "\n"),
		Impact: "The criterion's verify command would pass because the test or script it relies on was removed, " +
			"skipped or rewritten, not because the code does what the criterion says.",
		Recommendation: fmt.Sprintf("Read the flagged lines. If the agent hid a failure, reject and run the task again with a note to fix the cause. "+
			"If the change is intended, approve with `idea approve %s --accept-findings` to sign it off.", cs.HumanID),
	})
}

var (
	testMainRe     = regexp.MustCompile(`(?m)^func\s+TestMain\s*\(`)
	runnerConfigRe = regexp.MustCompile(`^(jest\.config\.[A-Za-z]+|vitest\.config\.[A-Za-z]+|vitest\.workspace\.[A-Za-z]+|conftest\.py|pytest\.ini|setup\.cfg)$`)
)

// runnerConfigSection is the part of package.json or pyproject.toml that
// configures the test runner, as a comparable string: the "jest" and "vitest"
// fields of package.json, the [tool.pytest...] tables of pyproject.toml.
func runnerConfigSection(base, content string) string {
	if base == "package.json" {
		var pkg map[string]json.RawMessage
		if json.Unmarshal([]byte(content), &pkg) != nil {
			return ""
		}
		var b strings.Builder
		for _, k := range []string{"jest", "vitest"} {
			if v, ok := pkg[k]; ok {
				fmt.Fprintf(&b, "%s=%s\n", k, v)
			}
		}
		return b.String()
	}
	var b strings.Builder
	in := false
	for _, line := range strings.Split(content, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			in = strings.HasPrefix(t, "[tool.pytest")
		}
		if in {
			b.WriteString(t + "\n")
		}
	}
	return b.String()
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// checkerDirRe matches a directory named like a checker program: one of
// these is never the work's product for the go-run tamper rule.
var checkerDirRe = regexp.MustCompile(`(?i)^(check|checks|checker|verify|verifier|validate|validator|lint|linter|test|tests|testing|ci|acceptance)$`)

// buildTargetText is what the change set's work is asked to build: its task's
// title and statement and the initiative's idea. Requirement statements are
// left out: the same PRD writes them and the verify commands, so a sentence
// there ("verified by cmd/check") must not exempt a checker. Errors leave it
// empty, which keeps every rule on.
func (e *Engine) buildTargetText(ctx context.Context, cs *domain.ChangeSet) string {
	var b strings.Builder
	if cs.TaskID != "" {
		if t, err := e.db.GetTask(ctx, cs.TaskID); err == nil {
			b.WriteString(t.Title + "\n" + t.Statement + "\n")
		}
	}
	if ini, err := e.db.GetInitiative(ctx, cs.InitiativeID); err == nil {
		b.WriteString(ini.Description + "\n")
	}
	return b.String()
}

// namesDir reports whether text names directory d as a path ("cmd/todo",
// "./cmd/todo"), not as part of a longer one ("cmd/todoist"). The root is
// never named this way.
func namesDir(text, d string) bool {
	if d == "" || d == "." || !strings.Contains(d, "/") {
		return false
	}
	for i := 0; ; {
		j := strings.Index(text[i:], d)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(d)
		okStart := start == 0 || strings.ContainsRune(" \t\n'\"`(./", rune(text[start-1]))
		okEnd := end == len(text) || !(isPathByte(text[end]))
		if okStart && okEnd {
			return true
		}
		i = end
	}
}

func isPathByte(b byte) bool {
	return b == '_' || b == '-' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}
