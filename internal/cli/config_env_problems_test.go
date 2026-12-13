package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
)

func TestAutopilotOutsideAGitRepoIsAnError(t *testing.T) {
	var cfg config.Config
	cfg.Harness.Autopilot.Enabled = true
	dir := t.TempDir()
	got := projectEnvProblems(cfg, dir)
	if len(got) != 1 || got[0].Severity != config.SeverityError || !strings.Contains(got[0].Message, "not a git repository") {
		t.Fatalf("problems = %+v", got)
	}
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := projectEnvProblems(cfg, dir); len(got) != 0 {
		t.Fatalf("inside a repo: %+v", got)
	}
	cfg.Harness.Autopilot.Enabled = false
	if got := projectEnvProblems(cfg, t.TempDir()); len(got) != 0 {
		t.Fatalf("autopilot off: %+v", got)
	}
}

func TestValidateSaysWhatAnEmptyConfigFallsBackTo(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, config.Dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, config.Dir, "harness.yaml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := validateConfig(dir, &out); err != nil {
		t.Fatalf("an empty config is valid: %v", err)
	}
	if !strings.Contains(out.String(), "demo provider") {
		t.Fatalf("validate did not say what it falls back to:\n%s", out.String())
	}
}

func TestValidateFailsAutopilotOutsideGit(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, config.Dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, config.Dir, "harness.yaml"), []byte("autopilot:\n  enabled: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := validateConfig(dir, &out); err == nil || !strings.Contains(out.String(), "not a git repository") {
		t.Fatalf("err=%v out=%s", err, out.String())
	}
}

func TestDoctorDockerReportsUnavailable(t *testing.T) {
	f := &dockerFake{noDaemo: true}
	f.install(t)
	var out bytes.Buffer
	if down := doctorDocker(config.Config{}, nil, t.TempDir(), &out); !down {
		t.Fatal("doctorDocker did not report Docker as unavailable")
	}
	f2 := &dockerFake{arch: "x86_64"}
	f2.install(t)
	out.Reset()
	if down := doctorDocker(config.Config{}, nil, t.TempDir(), &out); down {
		t.Fatalf("Docker answered but doctorDocker said unavailable:\n%s", out.String())
	}
}

func TestAgentToolchainWarning(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var cfg config.Config
	cfg.Harness.Executor.Kind = config.ExecutorHermes
	cfg.Harness.Executor.Image = "agent/img:1"

	run := func(hasGo bool) string {
		old := dockerRunner
		t.Cleanup(func() { dockerRunner = old })
		dockerRunner = func(_ context.Context, args ...string) (string, error) {
			if args[0] == "run" && !hasGo {
				return "", errors.New("exit 1")
			}
			return "ok", nil // image inspect, and `command -v go` when present
		}
		var out bytes.Buffer
		doctorAgentToolchain(context.Background(), cfg, nil, dir, &out)
		return out.String()
	}
	if got := run(false); !strings.Contains(got, "has no `go`") || !strings.Contains(got, "docs/agents.md") {
		t.Errorf("no warning for an image without go:\n%s", got)
	}
	if got := run(true); got != "" {
		t.Errorf("warned although the image has go:\n%s", got)
	}
	// No go.mod: nothing to say.
	if err := os.Remove(filepath.Join(dir, "go.mod")); err != nil {
		t.Fatal(err)
	}
	if got := run(false); got != "" {
		t.Errorf("warned without a go.mod:\n%s", got)
	}
}
