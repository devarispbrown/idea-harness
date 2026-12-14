package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

// A dangling symlink that was already there is not ours to delete when the
// create fails beneath it.
func TestMkdirAllOrCleanKeepsADanglingSymlink(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	// Dangling: its target sits under a regular file, so it can never exist.
	if err := os.Symlink(filepath.Join(file, "x"), link); err != nil {
		t.Fatal(err)
	}
	if err := mkdirAllOrClean(filepath.Join(link, "a", "b"), 0o755); err == nil {
		t.Fatal("expected the create under a dangling symlink to fail")
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("the pre-existing symlink was removed: %v", err)
	}
}

// A deep path that fails partway must not leave the directories this request
// created. The failing component here has a NUL byte, which Mkdir refuses
// after its parents were made.
func TestMkdirAllOrCleanRemovesWhatItCreated(t *testing.T) {
	base := t.TempDir()
	existing := filepath.Join(base, "existing")
	if err := os.Mkdir(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existing, "keep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	bad := filepath.Join(existing, "new1", "new2", "bad\x00name")
	if err := mkdirAllOrClean(bad, 0o755); err == nil {
		t.Fatal("expected the NUL path to fail")
	}
	if _, err := os.Stat(filepath.Join(existing, "new1")); !os.IsNotExist(err) {
		t.Fatalf("the failed request left %s behind (stat err=%v)", filepath.Join(existing, "new1"), err)
	}
	if _, err := os.Stat(filepath.Join(existing, "keep.txt")); err != nil {
		t.Fatalf("cleanup touched what already existed: %v", err)
	}

	// Success creates the whole path and keeps it.
	good := filepath.Join(existing, "a", "b")
	if err := mkdirAllOrClean(good, 0o755); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(good); err != nil || !st.IsDir() {
		t.Fatalf("a successful create did not leave the directory: %v", err)
	}
}
