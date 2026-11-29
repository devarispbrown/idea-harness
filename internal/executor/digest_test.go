package executor

import (
	"strings"
	"testing"
)

func TestVerifyPinnedDigest(t *testing.T) {
	const d = "sha256:b6e41c155d6bfce5ad83c5d0fec670086db8a43250e4511c9474134be5482d33"
	for _, tc := range []struct {
		ref     string
		digests []string
		ok      bool
	}{
		{"nousresearch/hermes-agent:v2026.5.16@" + d, []string{"nousresearch/hermes-agent@" + d}, true},
		{"docker.io/library/alpine:3.20@" + d, []string{"alpine@" + d}, true},
		{"registry.local:5000/x:tag@" + d, []string{"registry.local:5000/x@" + d}, true},
		// The same digest under another repository is not this image.
		{"nousresearch/hermes-agent:v2026.5.16@" + d, []string{"evil/hermes-agent@" + d}, false},
		{"nousresearch/hermes-agent:v2026.5.16@" + d, []string{"nousresearch/hermes-agent@sha256:0000"}, false},
		{"nousresearch/hermes-agent:v2026.5.16@" + d, nil, false},
		// Nothing pinned, nothing to verify.
		{"ghcr.io/x/omp:latest", nil, true},
	} {
		err := VerifyPinnedDigest(tc.ref, tc.digests)
		if (err == nil) != tc.ok {
			t.Errorf("VerifyPinnedDigest(%q, %v) = %v, want ok=%v", tc.ref, tc.digests, err, tc.ok)
		}
	}
}

// TestACPIsUntestedNotUnknown: an acp model outside the verified list warns,
// with a setup command that names the flags acp actually needs; the model
// Claude Code over ACP was smoke-tested with does not.
func TestACPIsUntestedNotUnknown(t *testing.T) {
	c := CheckModelCompat("acp", "openai/gpt-5.6-luna")
	if c.Blocked || !strings.Contains(c.Message, "untested") || !strings.Contains(c.Message, "--acp-command") {
		t.Fatalf("CheckModelCompat(acp) = %+v", c)
	}
	good := []string{"env", "ANTHROPIC_MODEL={bare_model}", "claude-agent-acp"}
	if c := CheckCompat("acp", "anthropic/claude-sonnet-5", good); c.Message != "" || c.Blocked {
		t.Fatalf("verified acp agent warned: %+v", c)
	}
	// The model alone is not the verification: another agent, or the verified
	// agent without its model variable, still warns.
	for _, argv := range [][]string{nil, {"codex-acp"}, {"claude-code-acp"}, {"claude-agent-acp"}} {
		if c := CheckCompat("acp", "anthropic/claude-sonnet-5", argv); !strings.Contains(c.Message, "untested") {
			t.Fatalf("argv %v: want untested, got %+v", argv, c)
		}
	}
}

// TestDefaultHermesImageIsDigestPinned: a tag alone is mutable, so the image
// `idea executors setup` downloads by default must carry a digest.
func TestDefaultHermesImageIsDigestPinned(t *testing.T) {
	img := DefaultAgentImage("hermes")
	if _, _, ok := splitDigestRef(img); !ok {
		t.Fatalf("default Hermes image %q is not pinned by digest", img)
	}
	if !strings.HasPrefix(img, "nousresearch/hermes-agent:v") {
		t.Fatalf("default Hermes image %q lost its human-readable version tag", img)
	}
}
