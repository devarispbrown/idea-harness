package config

import (
	"strings"
	"testing"
)

func TestUnknownModelRoleIsWarned(t *testing.T) {
	h := HarnessConfig{Models: map[string]string{
		"implementer":          "ollama/qwen",
		"adversarial_reviewer": "ollama/qwen",
		"vision":               "ollama/qwen",
		"architet":             "ollama/qwen", // typo
	}}
	got := auditProblems(h)
	if len(got) != 1 || got[0].Field != "harness.models.architet" || got[0].Severity != SeverityWarn {
		t.Fatalf("problems = %+v, want one warn for models.architet", got)
	}
}

func TestMalformedImageRefsAreWarned(t *testing.T) {
	bad := []string{"golang 1.25", "-v /:/x", "gol ang", "repo//x", "UPPER:tag:x", "repo@sha256:short"}
	for _, img := range bad {
		if validImageRef(img) {
			t.Errorf("validImageRef(%q) = true", img)
		}
		h := HarnessConfig{Check: CheckConfig{Image: img}}
		if p := auditProblems(h); len(p) != 1 || p[0].Field != "harness.check.image" {
			t.Errorf("check.image %q: problems = %+v", img, p)
		}
	}
	good := []string{
		"golang:1.25", "golang", "node:22-alpine", "ghcr.io/org/img:v1",
		"localhost:5000/team/img:dev", "idea-local/hermes-go:v2026.5.16-go1.25",
		"nousresearch/hermes-agent:v2026.5.16@sha256:b6e41c155d6bfce5ad83c5d0fec670086db8a43250e4511c9474134be5482d33",
	}
	for _, img := range good {
		if !validImageRef(img) {
			t.Errorf("validImageRef(%q) = false", img)
		}
	}
}

func TestOMPWithoutImageIsAnError(t *testing.T) {
	got := executorProblems(ExecutorConfig{Kind: ExecutorOMP}, nil)
	if len(got) != 1 || got[0].Severity != SeverityError || !strings.Contains(got[0].Message, "executor.image is empty") {
		t.Fatalf("problems = %+v", got)
	}
	if got := executorProblems(ExecutorConfig{Kind: ExecutorOMP, Image: "x/omp:1"}, nil); len(got) != 0 {
		t.Fatalf("with an image: %+v", got)
	}
}

func TestBaseURLWithCredentialsIsRefused(t *testing.T) {
	err := ValidateProvider("acme", ProviderConfig{BaseURL: "https://user:hunter2@api.acme.test/v1", APIKeyEnv: "ACME_KEY"})
	if err == nil || !strings.Contains(err.Error(), "credentials") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("the refusal echoes the password: %v", err)
	}
	if err := ValidateProvider("acme", ProviderConfig{BaseURL: "https://api.acme.test/v1", APIKeyEnv: "ACME_KEY"}); err != nil {
		t.Fatalf("plain URL refused: %v", err)
	}
}
