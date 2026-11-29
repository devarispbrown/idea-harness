package workflow

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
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
// in the code reaches a prompt. Errors are swallowed: the overview is context,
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
	b.WriteString("Files that already exist in this project. For Go files, the top-level declarations (signatures only; bodies, comments and values omitted). " +
		"Build on these: a type or function listed here exists, and is not an assumption.\n")
	listed := files
	if len(listed) > repoOverviewMaxPaths {
		listed = listed[:repoOverviewMaxPaths]
	}
	var parsed int64
	for _, rel := range listed {
		line := "- " + rel + "\n"
		var decls []string
		if strings.HasSuffix(rel, ".go") && parsed < repoOverviewMaxParse {
			full := filepath.Join(workspace, filepath.FromSlash(rel))
			if fi, err := os.Lstat(full); err == nil && fi.Mode().IsRegular() && fi.Size() <= repoOverviewMaxFileBytes {
				if src, err := os.ReadFile(full); err == nil {
					parsed += int64(len(src))
					decls = goDeclarations(rel, src)
				}
			}
		}
		for _, d := range decls {
			line += "    " + d + "\n"
		}
		if b.Len()+len(line) > repoOverviewMaxBytes {
			fmt.Fprintf(&b, "…(%d more files not shown)\n", len(files)-countListed(&b))
			return b.String()
		}
		b.WriteString(line)
	}
	if n := len(files) - len(listed); n > 0 {
		fmt.Fprintf(&b, "…(%d more files not shown)\n", n)
	}
	return b.String()
}

// countListed counts the file lines already written to b.
func countListed(b *strings.Builder) int {
	n := 0
	for _, l := range strings.Split(b.String(), "\n") {
		if strings.HasPrefix(l, "- ") {
			n++
		}
	}
	return n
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
			if s := render(&fn); s != "" {
				out = append(out, s)
			}
		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				for _, sp := range d.Specs {
					ts := *sp.(*ast.TypeSpec)
					ts.Doc, ts.Comment = nil, nil
					stripFieldComments(ts.Type)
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
						s += " " + render(vs.Type)
					}
					out = append(out, s)
				}
			}
		}
	}
	return out
}

// stripFieldComments drops field and method comments from a struct or
// interface type, so only names and types are printed.
func stripFieldComments(t ast.Expr) {
	var fl *ast.FieldList
	switch t := t.(type) {
	case *ast.StructType:
		fl = t.Fields
	case *ast.InterfaceType:
		fl = t.Methods
	}
	if fl == nil {
		return
	}
	for _, fd := range fl.List {
		fd.Doc, fd.Comment = nil, nil
		fd.Tag = nil
	}
}
