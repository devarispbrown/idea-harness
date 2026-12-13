package cli

import (
	"os"
	"path/filepath"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// projectEnvProblems are settings that load and validate as a schema yet refuse
// every run, because they depend on the directory the project lives in rather
// than on the file. config.Problems cannot see the directory; the CLI can.
//
// Only autopilot outside a git repository today: autopilot cuts a release
// branch and merges into the checked-out one, so with no repository every run
// stops at its first step.
func projectEnvProblems(cfg config.Config, root string) []config.Problem {
	var out []config.Problem
	if cfg.Harness.Autopilot.Enabled {
		top, ok := gitRepoRoot(root)
		switch {
		case !ok:
			out = append(out, config.Problem{
				Severity: config.SeverityError,
				Field:    "harness.autopilot.enabled",
				Message:  root + " is not inside a git repository, and autopilot needs one (it cuts a release branch and merges back); run `git init` and commit, or set autopilot.enabled: false",
			})
		case isHomeDir(top):
			out = append(out, config.Problem{
				Severity: config.SeverityWarn,
				Field:    "harness.autopilot.enabled",
				Message:  "the git repository containing this project is your home directory (" + top + "), probably a dotfiles repo; autopilot would branch and merge there. Run `git init` in the project directory to give it its own",
			})
		}
	}
	return out
}

func isHomeDir(dir string) bool {
	home, err := os.UserHomeDir()
	return err == nil && filepath.Clean(home) == filepath.Clean(dir)
}

// gitRepoRoot finds the repository containing dir the way `git rev-parse
// --show-toplevel` does: the nearest directory at or above dir holding a .git
// (a directory, or a file for a worktree or submodule).
func gitRepoRoot(dir string) (string, bool) {
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// fallbackNote says what the project runs on when harness.yaml names no model
// or provider: the question an empty (or near-empty) file leaves open, which
// `config validate` used to answer with a bare "valid".
func fallbackNote(cfg config.Config) string {
	h := cfg.Harness
	if h.DefaultModel == "" && len(h.Providers) == 0 {
		return "no default_model and no providers: every role uses the built-in demo provider (deterministic, synthetic output), " +
			"and executor.kind auto falls back to the placeholder. Set one with `idea setup model set <provider>/<model>`."
	}
	if h.DefaultModel == "" {
		return "no default_model: roles without an override use the first configured provider (alphabetical) with its catalog default model."
	}
	return ""
}
