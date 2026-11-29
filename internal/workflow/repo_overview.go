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
	repoOverviewMaxBytes     = 12000   // rendered block
	repoOverviewMaxPaths     = 300     // listed files
	repoOverviewMaxParse     = 2 << 20 // Go source read for declarations
	repoOverviewMaxFileBytes = 256 << 10
)

// repoOverview renders the workspace's file list and Go declarations, or ""
// for an empty or unreadable workspace. Function bodies, comments, and the
// values of variables and constants are never included, so no string literal
// in the code reaches a prompt, and the caller still credential-sweeps the block. Errors are swallowed: the overview is context,
// not a reason to fail a stage.
func repoOverview(ctx context.Context, workspace string) string {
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
	sort.Strings(files)

	var b strings.Builder
	b.WriteString("Files that already exist in this project. For Go files, the top-level declarations (signatures only; bodies, comments, tags and literal values omitted). " +
		"Build on these: a type or function listed here exists, and is not an assumption.\n")
	limit := repoOverviewMaxBytes - 64 // room for the "more files" line
	var parsed int64
	shown := 0
	for _, rel := range files {
		if shown >= repoOverviewMaxPaths {
			break
		}
		pathLine := "- " + displayPath(rel) + "\n"
		if b.Len()+len(pathLine) > limit {
			break
		}
		line := pathLine
		if strings.HasSuffix(rel, ".go") && parsed < repoOverviewMaxParse {
			decls, n := cachedGoDeclarations(workspace, rel)
			parsed += n
			for _, d := range decls {
				line += "    " + d + "\n"
			}
		}
		// A file whose declarations do not fit is still listed, by path.
		if b.Len()+len(line) > limit {
			line = pathLine
		}
		b.WriteString(line)
		shown++
	}
	if n := len(files) - shown; n > 0 {
		fmt.Fprintf(&b, "…(%d more files not shown)\n", n)
	}
	return b.String()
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

// declCache keeps each Go file's declarations by path, size and mtime, so the
// overview built for every model call parses only files that changed.
var declCache sync.Map // declKey -> []string

type declKey struct {
	path  string
	size  int64
	mtime int64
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
	key := declKey{full, fi.Size(), fi.ModTime().UnixNano()}
	if v, ok := declCache.Load(key); ok {
		return v.([]string), 0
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
	declCache.Store(key, decls)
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
