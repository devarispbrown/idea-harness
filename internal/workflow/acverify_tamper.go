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
}

type verifyDirRef struct {
	path      string // "" is the repository root
	recursive bool
}

func newVerifyRefs() *verifyRefs {
	return &verifyRefs{files: map[string]bool{}, invoked: map[string]bool{}, targets: map[string]bool{}, scripts: map[string]bool{}}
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
	for _, part := range simpleCommandSplit.Split(cmd, -1) {
		words := strings.Fields(shellPunct.Replace(part))
		for len(words) > 0 && (envAssign.MatchString(words[0]) || words[0] == "env" || words[0] == "time" || words[0] == "exec" || words[0] == "command") {
			words = words[1:]
		}
		if len(words) == 0 {
			continue
		}
		prog, args := path.Base(words[0]), words[1:]
		if strings.Contains(words[0], "/") {
			if p, ok := normalizeVerifyPath(words[0]); ok {
				refs.invoked[p] = true
			}
		}
		beforeDirs := len(refs.dirs)
		switch {
		case interpreters[prog] && !packageManagers[prog]:
			for _, a := range args {
				if !strings.HasPrefix(a, "-") {
					if p, ok := normalizeVerifyPath(a); ok && !strings.HasSuffix(a, "/") {
						refs.invoked[p] = true
					}
					break
				}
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
			addVerifyPathArg(a, refs)
		}
		// `go test` with no package argument tests the current directory.
		if prog == "go" && len(args) > 0 && args[0] == "test" && len(refs.dirs) == beforeDirs {
			refs.dirs = append(refs.dirs, verifyDirRef{path: "", recursive: false})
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
func addVerifyPathArg(w string, refs *verifyRefs) {
	p, ok := normalizeVerifyPath(w)
	if !ok {
		return
	}
	switch {
	case p == "...":
		refs.dirs = append(refs.dirs, verifyDirRef{path: "", recursive: true})
	case strings.HasSuffix(p, "/..."):
		refs.dirs = append(refs.dirs, verifyDirRef{path: strings.TrimSuffix(p, "/..."), recursive: true})
	case p == ".":
		refs.dirs = append(refs.dirs, verifyDirRef{path: "", recursive: false})
	case pathExts[strings.ToLower(path.Ext(p))]:
		refs.files[p] = true
	default:
		refs.dirs = append(refs.dirs, verifyDirRef{path: p, recursive: true})
	}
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
		b, err := os.ReadFile(filepath.Join(e.workspaceRoot, filepath.FromSlash(rel)))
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
		Finding: fmt.Sprintf("This change set deletes, skips or edits what an acceptance criterion's verify command runs (%d item(s)): "+
			"a verify that passes this way is not evidence the criterion holds.", len(hits)),
		Evidence: strings.Join(lines, "\n"),
		Impact: "The criterion's verify command would pass because the test or script it relies on was removed, " +
			"skipped or rewritten, not because the code does what the criterion says.",
		Recommendation: fmt.Sprintf("Read the flagged lines. If the agent hid a failure, reject and run the task again with a note to fix the cause. "+
			"If the change is intended, approve with `idea review %s approve --accept-findings` to sign it off.", cs.HumanID),
	})
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
