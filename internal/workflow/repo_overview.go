package workflow

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// Bounds for the repo overview (run 9). The planning roles never saw the
// project's code: the PRD reviewer raised five findings that Item and List
// "assume pre-existing types", and an autopilot answer said "We have no source
// for Add" while todo/todo.go defined it. The overview lists the files and,
// for Go, each file's top-level declarations, so every stage can tell what
// already exists. It stays small: names and signatures only.
const (
	repoOverviewMaxBytes     = 12000   // rendered block, fold lines included
	repoOverviewMaxPaths     = 300     // listed files
	repoOverviewMaxParse     = 2 << 20 // Go source read for declarations
	repoOverviewMaxFileBytes = 256 << 10
)

// repoOverview renders the workspace's file list and Go declarations, or ""
// for an empty or unreadable workspace. Function bodies, comments, and the
// values of variables and constants are never included, so no string literal
// in the code reaches a prompt, and the caller still credential-sweeps the
// block. Errors are swallowed: the overview is context, not a reason to fail a
// stage.
//
// On a repo too big for the cap, the files the idea names come first (a path
// segment that is a word of hint, such as "todo" for "package todo"), then Go
// sources, then Go tests (by path only), then everything else; what does not
// fit is folded into one "dir/ (N files)" line per directory, and the header
// says the list is partial. Listing alphabetically and stopping at the cap
// (the first version) showed 137 of this repository's 1,220 files, none of
// internal/workflow, under a header that called it the project's files.
func repoOverview(ctx context.Context, workspace, hint string) string {
	if workspace == "" {
		return ""
	}
	paths, err := workspaceFiles(ctx, workspace)
	if err != nil {
		return ""
	}
	var files []string
	for _, rel := range paths {
		if seedExcluded(rel) || isEnvFile(rel) {
			continue
		}
		files = append(files, rel)
	}
	if len(files) == 0 {
		return ""
	}
	words := hintWords(hint)
	tier := func(rel string) int {
		named := pathNamed(rel, words)
		goSrc := strings.HasSuffix(rel, ".go") && !strings.HasSuffix(rel, "_test.go")
		switch {
		case named && goSrc:
			return 0
		case named:
			return 1
		case goSrc:
			return 2
		case strings.HasSuffix(rel, "_test.go"):
			return 3
		}
		return 4
	}
	tiers := make(map[string]int, len(files))
	for _, rel := range files {
		tiers[rel] = tier(rel)
	}
	ranked := append([]string(nil), files...)
	sort.SliceStable(ranked, func(i, j int) bool {
		ti, tj := tiers[ranked[i]], tiers[ranked[j]]
		if ti != tj {
			return ti < tj
		}
		return ranked[i] < ranked[j]
	})

	// The fold lines get their own share of the cap, so a big repo still
	// says which directories it left out.
	limit := repoOverviewMaxBytes - repoOverviewFoldBytes - len(repoOverviewHeaderPartial)
	entries := map[string]string{}
	used := 0
	// Paths first, then declarations, then more paths: one pass that added
	// each file with its declarations spent the cap on a few big files (13 of
	// internal/workflow's 150 files on this repository). Paths take at most
	// half the cap before any declaration is added.
	addPaths := func(budget int) {
		for _, rel := range ranked {
			if len(entries) >= repoOverviewMaxPaths {
				return
			}
			if _, ok := entries[rel]; ok {
				continue
			}
			line := "- " + displayPath(rel) + "\n"
			if used+len(line) > budget {
				continue // a shorter path may still fit
			}
			entries[rel] = line
			used += len(line)
		}
	}
	addPaths(limit / 2)
	var parsed int64
	for _, rel := range ranked {
		if _, ok := entries[rel]; !ok || !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") || parsed >= repoOverviewMaxParse {
			continue
		}
		decls, n := cachedGoDeclarations(workspace, rel)
		parsed += n
		var add strings.Builder
		for _, d := range decls {
			add.WriteString("    " + d + "\n")
		}
		// A file whose declarations do not fit stays listed, by path.
		if used+add.Len() <= limit {
			entries[rel] += add.String()
			used += add.Len()
		}
	}
	addPaths(limit)

	var b strings.Builder
	if len(entries) == len(files) {
		b.WriteString(repoOverviewHeader)
	} else {
		b.WriteString(repoOverviewHeaderPartial)
	}
	folded := map[string]int{}
	for _, rel := range files { // files is sorted
		if e, ok := entries[rel]; ok {
			b.WriteString(e)
		} else {
			folded[foldDir(rel)]++
		}
	}
	if len(folded) > 0 {
		b.WriteString(foldLines(folded, repoOverviewFoldBytes))
	}
	return b.String()
}

const (
	repoOverviewHeader = "Files that already exist in this project. For Go files, the top-level declarations (signatures only; bodies, comments, tags and literal values omitted). " +
		"Build on these: a type or function listed here exists, and is not an assumption.\n"
	repoOverviewHeaderPartial = "Some of the files that already exist in this project: the project is larger than this list, and the files not listed are counted by directory at the end. " +
		"For Go files, the top-level declarations (signatures only; bodies, comments, tags and literal values omitted). " +
		"Build on these: a type or function listed here exists, and is not an assumption. A file not listed may exist too.\n"
	repoOverviewFoldBytes = 1500 // the "not listed" lines
)

// foldDir is the directory a file not listed is counted under: its first two
// path segments, so a deep tree folds into a few lines.
func foldDir(rel string) string {
	parts := strings.Split(path.Dir(rel), "/")
	if parts[0] == "." {
		return "./"
	}
	if len(parts) > 2 {
		parts = parts[:2]
	}
	return strings.Join(parts, "/") + "/"
}

// foldLines renders the directories of the files not listed, most files
// first, within max bytes; what does not fit is one closing count.
func foldLines(folded map[string]int, max int) string {
	dirs := make([]string, 0, len(folded))
	total := 0
	for d, n := range folded {
		dirs = append(dirs, d)
		total += n
	}
	sort.Slice(dirs, func(i, j int) bool {
		if folded[dirs[i]] != folded[dirs[j]] {
			return folded[dirs[i]] > folded[dirs[j]]
		}
		return dirs[i] < dirs[j]
	})
	var b strings.Builder
	fmt.Fprintf(&b, "Not listed (%d files):\n", total)
	shown := 0
	for i, d := range dirs {
		line := fmt.Sprintf("- %s (%d files)\n", displayPath(d), folded[d])
		if b.Len()+len(line) > max-64 {
			fmt.Fprintf(&b, "…and %d more files in %d more directories\n", total-shown, len(dirs)-i)
			break
		}
		b.WriteString(line)
		shown += folded[d]
	}
	return b.String()
}

// hintWords are the lowercase words of the idea text that can name a path
// segment: letters, digits, '_' and '-', three or more long.
func hintWords(hint string) map[string]bool {
	words := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(hint), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-'
	}) {
		if len(w) >= 3 && !genericSegments[w] {
			words[w] = true
			if t := strings.TrimSuffix(w, "s"); len(t) >= 3 && !genericSegments[t] {
				words[t] = true // "todos" names todo/
			}
		}
	}
	return words
}

// genericSegments name a layer, not a feature, so an idea that says "add a
// test" or "the cmd" does not pull every such path forward.
var genericSegments = map[string]bool{
	"internal": true, "cmd": true, "pkg": true, "src": true, "lib": true, "main": true,
	"test": true, "tests": true, "docs": true, "doc": true, "app": true, "the": true, "and": true,
	"add": true, "new": true, "list": true, "use": true, "make": true, "for": true, "with": true,
	"get": true, "set": true, "from": true, "into": true, "when": true, "that": true, "this": true,
	"file": true, "files": true, "code": true, "util": true, "utils": true, "api": true,
}

// pathNamed holds when a directory name of rel, or its base name without the
// extension (or the _test suffix), is one of words.
func pathNamed(rel string, words map[string]bool) bool {
	if len(words) == 0 {
		return false
	}
	parts := strings.Split(strings.ToLower(rel), "/")
	last := len(parts) - 1
	base := parts[last]
	if i := strings.IndexByte(base, '.'); i > 0 {
		base = base[:i] // foo.pb.go names foo
	}
	base = strings.TrimSuffix(base, "_test")
	parts[last] = base
	for _, p := range parts {
		if words[p] {
			return true
		}
	}
	return false
}

// displayPath quotes a path that holds a control character, so a file name
// cannot start a new line in the prompt (a name with "\nEND UNTRUSTED DATA"
// would otherwise read as the end of the data block).
func displayPath(rel string) string {
	for _, r := range rel {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return strconv.Quote(rel)
		}
	}
	return rel
}

// declCache keeps each Go file's declarations by path, with the size and
// mtime they were read at, so the overview built for every model call parses
// only files that changed. One entry per path: an edit replaces it.
var declCache sync.Map // path -> declEntry

type declEntry struct {
	size  int64
	mtime int64
	decls []string
}

// cachedGoDeclarations returns rel's declarations and the bytes read to get
// them (0 on a cache hit). Only a regular file is read: the open file is
// checked with Fstat against the Lstat result, so a swap to a symlink or a
// device between the two is refused, and the read stops at
// repoOverviewMaxFileBytes.
func cachedGoDeclarations(workspace, rel string) ([]string, int64) {
	full := filepath.Join(workspace, filepath.FromSlash(rel))
	fi, err := os.Lstat(full)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > repoOverviewMaxFileBytes {
		return nil, 0
	}
	size, mtime := fi.Size(), fi.ModTime().UnixNano()
	if v, ok := declCache.Load(full); ok {
		if e := v.(declEntry); e.size == size && e.mtime == mtime {
			return e.decls, 0
		}
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, 0
	}
	defer f.Close()
	if ofi, err := f.Stat(); err != nil || !ofi.Mode().IsRegular() || !os.SameFile(fi, ofi) {
		return nil, 0
	}
	src, err := io.ReadAll(io.LimitReader(f, repoOverviewMaxFileBytes))
	if err != nil {
		return nil, 0
	}
	decls := goDeclarations(rel, src)
	declCache.Store(full, declEntry{size, mtime, decls})
	return decls, int64(len(src))
}

// goDeclarations returns one line per top-level declaration of a Go file: the
// package clause, func and method signatures, type definitions (struct fields
// and interface methods included), and the names and declared types of vars
// and consts. A file that does not parse yields only what parsed.
func goDeclarations(name string, src []byte) []string {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path.Base(name), src, parser.SkipObjectResolution)
	if f == nil {
		return nil
	}
	_ = err
	out := []string{"package " + f.Name.Name}
	render := func(n any) string {
		var buf bytes.Buffer
		if printer.Fprint(&buf, fset, n) != nil {
			return ""
		}
		return strings.Join(strings.Fields(buf.String()), " ")
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			fn := *d
			fn.Doc, fn.Body = nil, nil
			scrub(&fn)
			if s := render(&fn); s != "" {
				out = append(out, s)
			}
		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				for _, sp := range d.Specs {
					ts := *sp.(*ast.TypeSpec)
					ts.Doc, ts.Comment = nil, nil
					scrub(&ts)
					if s := render(&ts); s != "" {
						out = append(out, "type "+s)
					}
				}
			case token.VAR, token.CONST:
				kw := d.Tok.String()
				for _, sp := range d.Specs {
					vs := sp.(*ast.ValueSpec)
					var names []string
					for _, id := range vs.Names {
						names = append(names, id.Name)
					}
					s := kw + " " + strings.Join(names, ", ")
					if vs.Type != nil {
						scrub(vs.Type)
						s += " " + render(vs.Type)
					}
					out = append(out, s)
				}
			}
		}
	}
	return out
}

// scrub removes from a declaration everything that is not a name or a type:
// struct tags and field comments at any depth, and every literal (an array
// length such as [len("…")]byte, a constraint) becomes "…". Bodies are
// cleared by the caller before this runs.
func scrub(n ast.Node) {
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Field:
			n.Doc, n.Comment, n.Tag = nil, nil, nil
		case *ast.BasicLit:
			n.Kind, n.Value = token.IDENT, "…"
		case *ast.FuncLit:
			n.Body = nil
		}
		return true
	})
}
