package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRegisterProjectIdempotentByRoot(t *testing.T) {
	ctx := context.Background()
	db, err := OpenGlobal(filepath.Join(t.TempDir(), "global.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	root := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	a, err := db.RegisterProject(ctx, "first", root, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{root, root + "/", filepath.Join(root, "sub", ".."), link} {
		b, err := db.RegisterProject(ctx, "other-name", p, "")
		if err != nil {
			t.Fatal(err)
		}
		if b != a {
			t.Fatalf("path %q: id %s, want %s", p, b, a)
		}
	}
	all, _ := db.ListProjects(ctx)
	if len(all) != 1 || all[0].Name != "first" {
		t.Fatalf("want one row named first, got %+v", all)
	}
	// A different folder still gets its own project; an explicit id is honored.
	c, _ := db.RegisterProject(ctx, "c", t.TempDir(), "")
	if c == a {
		t.Fatal("different folder shared an id")
	}
	if d, _ := db.RegisterProject(ctx, "d", t.TempDir(), "fixed-id"); d != "fixed-id" {
		t.Fatalf("explicit id lost: %s", d)
	}
}

// Rows written by older versions: duplicates for one folder. They are left in
// place (each may own per-project state) and lookup resolves to the oldest.
func TestRegisterProjectWithLegacyDuplicates(t *testing.T) {
	ctx := context.Background()
	db, err := OpenGlobal(filepath.Join(t.TempDir(), "global.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	root := t.TempDir()
	for i, pid := range []string{"old", "newer", "newest"} {
		if _, err := db.SQL().ExecContext(ctx, `INSERT INTO projects (id, name, root_path, project_id, created_at, updated_at) VALUES (?, 'p', ?, ?, ?, ?)`,
			pid, root, pid, int64(1000+i), int64(1000+i)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.RegisterProject(ctx, "p", root, "")
	if err != nil || got != "old" {
		t.Fatalf("got %q err %v, want oldest", got, err)
	}
	if all, _ := db.ListProjects(ctx); len(all) != 3 {
		t.Fatalf("legacy rows must not be deleted, have %d", len(all))
	}
}
