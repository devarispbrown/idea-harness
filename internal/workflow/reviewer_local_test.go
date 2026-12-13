package workflow

import (
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/model"
)

func TestReviewerIsLocalFollowsTheReviewerModel(t *testing.T) {
	cfg := config.HarnessConfig{
		Network:      config.NetworkDisabled,
		Review:       config.ReviewConfig{MaxCycles: 3},
		DefaultModel: "openai/gpt-4o",
	}
	eng, _ := newTestEngine(t, model.NewFakeProvider(), cfg)
	if eng.ReviewerIsLocal() {
		t.Fatal("a hosted default model reported as local")
	}
	cfg.Models = map[string]string{RoleAdversarialReviewer: "ollama/qwen3"}
	eng, _ = newTestEngine(t, model.NewFakeProvider(), cfg)
	if !eng.ReviewerIsLocal() {
		t.Fatal("an ollama reviewer was not reported as local")
	}
}
