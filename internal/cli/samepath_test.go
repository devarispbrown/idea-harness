package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSamePathCaseInsensitiveVolume(t *testing.T) {
	root := filepath.Join(t.TempDir(), "MixedCase")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(root), "mixedcase")
	if _, err := os.Stat(other); err != nil {
		t.Skip("volume is case-sensitive")
	}
	if !samePath(root, other) {
		t.Fatalf("%s and %s are one folder", root, other)
	}
	if samePath(root, t.TempDir()) {
		t.Fatal("different folders matched")
	}
}
