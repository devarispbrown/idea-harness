// Package project initializes the portable project configuration
// (.idea-harness/) and manages the global/per-project runtime layout (§30).
package project

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/git"
	"github.com/devarispbrown/idea-harness/internal/roles"
)

const (
	configDir   = config.Dir // ".idea-harness"
	projectYAML = "project.yaml"
	harnessYAML = "harness.yaml"
)

// gitignoreContent is written to .idea-harness/.gitignore by InitConfig
// (review defect D). It draws the line between what belongs in the user's
// history and what doesn't: project.yaml, harness.yaml, and roles/*.yaml are
// portable config, meant to be committed like any other project file --
// nothing here ignores them. tmp/ is the harness's own scratch space
// (fsdiff's atomic-write staging area, internal/fsdiff.writeAtomic), never
// meant to be committed at all, and standards/ policies/ schemas/ artifacts/
// are empty placeholders until a user populates them, so there is nothing
// there yet to make a decision about.
//
// Without this, a fresh .idea-harness/ is entirely untracked, and a
// founder-journey run turning on git.branch_per_initiative before ever
// running `git add .idea-harness` had EVERY apply refuse with "uncommitted
// changes outside this change set" naming the harness's own config -- fixed
// independently in internal/git (dirtyPathsOutside never reports a
// .idea-harness/ path as dirty at all), but a .gitignore here is still the
// right hygiene regardless: without it, a plain `git add -A` sweeps tmp/'s
// scratch files into the user's own commit.
const gitignoreContent = "# idea-harness's own scratch space -- never part of your project's history.\n" +
	"# project.yaml, harness.yaml, and roles/ above are meant to be committed.\n" +
	"/tmp/\n"

var subdirs = []string{"roles", "standards", "policies", "schemas", "artifacts"}

// InitConfig creates the portable .idea-harness/ tree in rootPath. A config
// file that is already there (project.yaml, harness.yaml, a role contract) is
// kept; only the harness's own .gitignore is rewritten. It never initializes
// Git, creates a remote, or pushes (§24).
//
// .idea-harness/ is meant to be committed, so a cloned repository can carry
// it, symlinks included. Nothing here is written through a symlink: a
// symlinked .idea-harness/ or subfolder is refused, .gitignore is replaced
// by a rename (which replaces a symlink rather than following it), and each
// YAML file is created with O_EXCL.
func InitConfig(rootPath string) error {
	_, err := InitConfigReport(rootPath)
	return err
}

// InitConfigReport is InitConfig, and also says whether harness.yaml was
// already there: false means this call created the project's config.
func InitConfigReport(rootPath string) (existed bool, err error) {
	dir := filepath.Join(rootPath, configDir)
	if err := refuseSymlink(dir); err != nil {
		return false, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, fmt.Errorf("project: mkdir %s: %w", dir, err)
	}
	for _, s := range subdirs {
		if err := refuseSymlink(filepath.Join(dir, s)); err != nil {
			return false, err
		}
		if err := os.MkdirAll(filepath.Join(dir, s), 0o755); err != nil {
			return false, fmt.Errorf("project: mkdir %s: %w", s, err)
		}
	}
	if fi, err := os.Lstat(filepath.Join(dir, harnessYAML)); err == nil && fi.Size() > 0 {
		existed = true
	}

	// .gitignore (review defect D): drawn between committable config
	// (project.yaml, harness.yaml, roles/) and the harness's own local
	// scratch state (tmp/) -- see gitignoreContent's doc comment.
	if err := replaceFile(filepath.Join(dir, ".gitignore"), []byte(gitignoreContent)); err != nil {
		return false, err
	}

	// project.yaml
	name := filepath.Base(filepath.Clean(rootPath))
	pCfg := config.ProjectConfig{Name: name}
	if err := writeYAMLIfAbsent(filepath.Join(dir, projectYAML), pCfg); err != nil {
		return false, err
	}

	// harness.yaml (safe defaults: network disabled, internal executor)
	hCfg := config.Default().Harness
	hCfg.Network = config.NetworkDisabled
	hCfg.Review = config.ReviewConfig{MaxCycles: 3}
	hCfg.Providers = map[string]config.ProviderConfig{}
	// New projects start with autopilot on and every cap written out, plus a
	// measured-spend cap (milestone 10, §2). Existing projects keep their file.
	//
	// Autopilot runs in a git worktree started from HEAD, so it is switched on
	// only where one is possible right now: a git repository with a commit. In
	// any other folder the file carries no autopilot block at all, because
	// `enabled: true` there would make every execute refuse until someone
	// edited the file; making a first commit and setting autopilot.enabled
	// turns it on later. The spend cap is written either way.
	if git.IsRepository(rootPath) && git.HasCommits(context.Background(), rootPath) {
		hCfg.Autopilot = config.NewProjectAutopilot()
	}
	hCfg.Budget.DefaultInitiativeUSD = config.InitDefaultInitiativeUSD
	if err := writeYAMLIfAbsent(filepath.Join(dir, harnessYAML), hCfg); err != nil {
		return false, err
	}

	// Instantiate bundled role contracts into roles/.
	for _, name := range roles.Names() {
		rc, err := roles.Load(name)
		if err != nil {
			return false, err
		}
		if err := writeYAMLIfAbsent(filepath.Join(dir, "roles", name+".yaml"), rc); err != nil {
			return false, err
		}
	}
	return existed, nil
}

// writeYAMLIfAbsent writes v to path only when nothing is there yet. Running
// `idea init` again in a project must keep its project.yaml, harness.yaml
// (model, executor, caps) and role contracts: it used to overwrite all three
// with defaults.
//
// The file is created with O_EXCL, so the check and the create are one step:
// a file (or a symlink) that appears at path in between is kept, never
// written through.
//
// An empty regular file -- what a crash between the create and the write
// leaves -- counts as absent and is replaced, or the project would load
// defaults from it forever.
func writeYAMLIfAbsent(path string, v any) error {
	data, err := yaml.Marshal(v)
	if err != nil {
		return fmt.Errorf("project: marshal %s: %w", path, err)
	}
	if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() && fi.Size() == 0 {
		return replaceFile(path, data)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("project: create %s: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("project: write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("project: write %s: %w", path, err)
	}
	return nil
}

// refuseSymlink fails when path is a symlink (a missing path is fine).
func refuseSymlink(path string) error {
	fi, err := os.Lstat(path)
	if err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("project: %s is a symlink; idea init does not write through symlinks", path)
	}
	return nil
}

// replaceFile writes data to a temp file beside path and renames it into
// place: atomic, and a symlink at path is replaced, never followed.
func replaceFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("project: write %s: %w", path, err)
	}
	name := tmp.Name()
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(name, 0o644)
	}
	if werr == nil {
		werr = os.Rename(name, path)
	}
	if werr != nil {
		_ = os.Remove(name)
		return fmt.Errorf("project: write %s: %w", path, werr)
	}
	return nil
}
