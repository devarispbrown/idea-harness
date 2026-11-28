package daemon

import (
	"context"
	"path/filepath"
	"testing"
)

func TestCreateProjectIdempotent(t *testing.T) {
	rt, err := NewRuntime(filepath.Join(t.TempDir(), "state"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rt.Close() })
	dir := t.TempDir()
	ctx := context.Background()
	a, err := rt.CreateProject(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := rt.CreateProject(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatalf("second init gave a new id: %s vs %s", a, b)
	}
	if all, _ := rt.global.ListProjects(ctx); len(all) != 1 {
		t.Fatalf("want 1 registry row, got %d", len(all))
	}
}
