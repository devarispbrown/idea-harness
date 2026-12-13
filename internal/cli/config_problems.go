package cli

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// validateConfig loads the portable config under root and renders its problems.
// It returns an error only when a problem is error-severity, so a warning (an
// unset API key — demo mode is a supported way to run) still exits 0.
//
// config.Load keeps loading a config it disagrees with, so this reports on a
// wrong config rather than refusing to open it (§D5).
func validateConfig(root string, stdout io.Writer) error {
	cfg, err := config.Load(filepath.Join(root, config.Dir))
	if err != nil {
		// A file that loads with an error (a negative cap, a value of the
		// wrong type, an inline secret) is exactly what this command is for:
		// exit 8 (config_invalid), as docs/cli.md says. It returned the bare
		// error, which exited 1 (UX pass 2026-12).
		return errorf(kindConfigInvalid, "%s", err.Error())
	}
	problems := append(cfg.ProblemsWithEnv(config.LoadDotEnv(root)), projectEnvProblems(cfg, root)...)
	renderConfigProblems(problems, stdout)
	// "valid" alone leaves an empty harness.yaml looking configured. Say what
	// the project actually falls back to.
	if note := fallbackNote(cfg); note != "" {
		fmt.Fprintln(stdout, muted("note: "+note))
	}
	if config.HasErrors(problems) {
		return errorf(kindConfigInvalid, "config: %d problem(s) must be fixed", countSeverity(problems, config.SeverityError))
	}
	return nil
}

// renderConfigProblems writes one line per problem, errors first so the thing
// that must be fixed is not buried under demo-mode warnings.
func renderConfigProblems(problems []config.Problem, stdout io.Writer) {
	if len(problems) == 0 {
		fmt.Fprintln(stdout, ok("config: valid"))
		return
	}
	for _, sev := range []config.Severity{config.SeverityError, config.SeverityWarn} {
		for _, p := range problems {
			if p.Severity != sev {
				continue
			}
			label := warn("warn ")
			if sev == config.SeverityError {
				label = errText("error")
			}
			fmt.Fprintf(stdout, "%s  %s: %s\n", label, code(p.Field), p.Message)
		}
	}
	if !config.HasErrors(problems) {
		fmt.Fprintln(stdout, ok("config: valid (with warnings)"))
	}
}

func countSeverity(problems []config.Problem, sev config.Severity) int {
	n := 0
	for _, p := range problems {
		if p.Severity == sev {
			n++
		}
	}
	return n
}
