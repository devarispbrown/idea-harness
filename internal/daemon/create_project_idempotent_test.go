package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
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

// Running init again says so, and keeps the project's config: it used to
// overwrite harness.yaml (model, executor, caps) with defaults.
func TestInitProjectAgainKeepsConfig(t *testing.T) {
	rt, err := NewRuntime(filepath.Join(t.TempDir(), "state"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rt.Close() })
	dir := t.TempDir()
	ctx := context.Background()
	first, err := rt.InitProject(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if first.Existing || first.RootPath == "" {
		t.Fatalf("first init = %+v", first)
	}
	harness := filepath.Join(dir, ".idea-harness", "harness.yaml")
	b, err := os.ReadFile(harness)
	if err != nil {
		t.Fatal(err)
	}
	custom := strings.Replace(string(b), "max_cycles: 3", "max_cycles: 7", 1)
	if custom == string(b) {
		t.Fatalf("test premise: harness.yaml has max_cycles: 3:\n%s", b)
	}
	if err := os.WriteFile(harness, []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	again, err := rt.InitProject(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Existing || again.ProjectID != first.ProjectID || again.RootPath != first.RootPath {
		t.Fatalf("second init = %+v, first %+v", again, first)
	}
	if got, _ := os.ReadFile(harness); string(got) != custom {
		t.Fatalf("init overwrote harness.yaml:\n%s", got)
	}
}

// A registered folder deleted and made again gets new config, and init does
// not claim it was already initialized.
func TestInitProjectRecreatedFolderIsNotExisting(t *testing.T) {
	rt, err := NewRuntime(filepath.Join(t.TempDir(), "state"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rt.Close() })
	dir := filepath.Join(t.TempDir(), "proj")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := rt.InitProject(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := rt.InitProject(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if res.Existing {
		t.Fatalf("a recreated folder reported as already initialized: %+v", res)
	}
}
