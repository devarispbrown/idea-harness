package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
)

func TestAutopilotOutsideAGitRepoIsAnError(t *testing.T) {
	var cfg config.Config
	cfg.Harness.Autopilot.Enabled = true
	dir := t.TempDir()
	got := projectEnvProblems(cfg, dir)
	if len(got) != 1 || got[0].Severity != config.SeverityError || !strings.Contains(got[0].Message, "not inside a git repository") {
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
	if err := validateConfig(dir, &out); err == nil || !strings.Contains(out.String(), "not inside a git repository") {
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
				return "", exitErr(t, 1)
			}
			return "ok", nil // image inspect, and `command -v go` when present
		}
		var out bytes.Buffer
		doctorAgentToolchain(cfg, nil, dir, &out)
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

func exitErr(t *testing.T, code int) error {
	t.Helper()
	err := exec.Command("sh", "-c", "exit "+strconv.Itoa(code)).Run()
	if err == nil {
		t.Fatal("expected an exit error")
	}
	return err
}

func TestDockerRequiredDecision(t *testing.T) {
	mk := func(f func(*config.Config)) config.Config {
		var c config.Config
		f(&c)
		return c
	}
	for name, c := range map[string]struct {
		cfg  config.Config
		want bool
	}{
		"planning only":   {mk(func(*config.Config) {}), false},
		"auto":            {mk(func(c *config.Config) { c.Harness.Executor.Kind = config.ExecutorAuto }), false},
		"internal":        {mk(func(c *config.Config) { c.Harness.Executor.Kind = config.ExecutorInternal }), false},
		"hermes":          {mk(func(c *config.Config) { c.Harness.Executor.Kind = config.ExecutorHermes }), true},
		"omp":             {mk(func(c *config.Config) { c.Harness.Executor.Kind = config.ExecutorOMP }), true},
		"acp":             {mk(func(c *config.Config) { c.Harness.Executor.Kind = config.ExecutorACP }), true},
		"container":       {mk(func(c *config.Config) { c.Harness.Executor.Kind = config.ExecutorContainer }), true},
		"autopilot":       {mk(func(c *config.Config) { c.Harness.Autopilot.Enabled = true }), true},
		"check image set": {mk(func(c *config.Config) { c.Harness.Check.Image = "golang:1.25" }), true},
	} {
		if got := dockerRequired(c.cfg, nil); got != c.want {
			t.Errorf("%s: dockerRequired = %v, want %v", name, got, c.want)
		}
	}
	if dockerRequired(mk(func(c *config.Config) { c.Harness.Executor.Kind = config.ExecutorHermes }), errors.New("bad config")) {
		t.Error("an unreadable config must not claim Docker is required")
	}
}

func TestDockerDownIsAWarningWhenNothingNeedsIt(t *testing.T) {
	f := &dockerFake{noDaemo: true}
	f.install(t)
	var out bytes.Buffer
	doctorDocker(config.Config{}, nil, t.TempDir(), &out)
	if strings.Contains(out.String(), "✗") || !strings.Contains(out.String(), "unavailable") {
		t.Fatalf("want a warning, got:\n%s", out.String())
	}
	var hermes config.Config
	hermes.Harness.Executor.Kind = config.ExecutorHermes
	out.Reset()
	doctorDocker(hermes, nil, t.TempDir(), &out)
	if !strings.Contains(out.String(), "✗") {
		t.Fatalf("want a failure when hermes needs Docker, got:\n%s", out.String())
	}
}

func TestToolchainProbeThatCannotRunSaysCouldNotCheck(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var cfg config.Config
	cfg.Harness.Executor.Kind = config.ExecutorHermes
	cfg.Harness.Executor.Image = "agent/img:1"
	old := dockerRunner
	t.Cleanup(func() { dockerRunner = old })
	dockerRunner = func(_ context.Context, args ...string) (string, error) {
		if args[0] == "run" {
			return "", errors.New("docker: daemon went away") // not an exit status
		}
		return "ok", nil
	}
	var out bytes.Buffer
	doctorAgentToolchain(cfg, nil, dir, &out)
	if !strings.Contains(out.String(), "could not check") || strings.Contains(out.String(), "has no `go`") {
		t.Fatalf("got:\n%s", out.String())
	}
}
