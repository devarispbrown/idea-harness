package store

import (
	"context"
	"os"
	"path/filepath"
	"sync"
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

// Two registrations of one new folder at once, from two handles on the same
// global.db (as two processes would have), still make one project.
func TestRegisterProjectConcurrentFirstInit(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "global.db")
	dbs := make([]*DB, 4)
	for i := range dbs {
		db, err := OpenGlobal(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		dbs[i] = db
	}
	for round := 0; round < 10; round++ {
		root := t.TempDir()
		ids := make(chan string, 2*len(dbs))
		errs := make(chan error, 2*len(dbs))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < 2*len(dbs); i++ {
			wg.Add(1)
			go func(db *DB) {
				defer wg.Done()
				<-start
				id, err := db.RegisterProject(ctx, "p", root, "")
				if err != nil {
					errs <- err
					return
				}
				ids <- id
			}(dbs[i%len(dbs)])
		}
		close(start)
		wg.Wait()
		close(ids)
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for id := range ids {
			seen[id] = true
		}
		if len(seen) != 1 {
			t.Fatalf("round %d: one folder got %d ids: %v", round, len(seen), seen)
		}
	}
}

// On a case-insensitive volume /Users/x and /users/x are one folder.
func TestRegisterProjectCaseInsensitiveVolume(t *testing.T) {
	ctx := context.Background()
	db, err := OpenGlobal(filepath.Join(t.TempDir(), "global.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	root := filepath.Join(t.TempDir(), "MixedCase")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(root), "mixedcase")
	if _, err := os.Stat(other); err != nil {
		t.Skip("volume is case-sensitive")
	}
	a, err := db.RegisterProject(ctx, "a", root, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := db.RegisterProject(ctx, "b", other, "")
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatalf("%s and %s are one folder but got ids %s and %s", root, other, a, b)
	}
}
