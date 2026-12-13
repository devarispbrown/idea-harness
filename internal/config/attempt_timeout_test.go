package config

import (
	"strings"
	"testing"
	"time"
)

// A local coding model gets a longer attempt limit than a hosted one, and
// executor.timeout_minutes overrides both (real run 21: an Ollama round ran
// past the fixed 15 minutes and failed the initiative).
func TestAttemptTimeoutFollowsWhereTheModelRuns(t *testing.T) {
	h := HarnessConfig{Providers: map[string]ProviderConfig{
		"lmstudio": {Type: ProviderOpenAI, BaseURL: "http://127.0.0.1:1234/v1"},
		"groq":     {Type: ProviderOpenAI, BaseURL: "https://api.groq.com/openai/v1"},
	}}
	cases := []struct {
		model string
		want  time.Duration
	}{
		{"ollama/qwen4:35b", DefaultLocalAttemptTimeout},
		{"lmstudio/some-model", DefaultLocalAttemptTimeout},
		{"anthropic/claude-sonnet-5", DefaultAttemptTimeout},
		{"groq/llama-3.3-70b", DefaultAttemptTimeout},
		{"", DefaultAttemptTimeout},
	}
	for _, c := range cases {
		if got := h.AttemptTimeout(c.model); got != c.want {
			t.Errorf("AttemptTimeout(%q) = %s, want %s", c.model, got, c.want)
		}
	}
	h.Executor.TimeoutMinutes = 30
	if got := h.AttemptTimeout("ollama/qwen4:35b"); got != 30*time.Minute {
		t.Errorf("with timeout_minutes 30 = %s", got)
	}
}

func TestTimeoutMinutesIsBounded(t *testing.T) {
	for _, m := range []int{-1, MaxAttemptTimeoutMinutes + 1} {
		err := ValidateExecutor(ExecutorConfig{TimeoutMinutes: m})
		if err == nil || !strings.Contains(err.Error(), "timeout_minutes") {
			t.Errorf("timeout_minutes %d: err = %v, want a timeout_minutes error", m, err)
		}
	}
	if err := ValidateExecutor(ExecutorConfig{TimeoutMinutes: 90}); err != nil {
		t.Errorf("timeout_minutes 90: %v", err)
	}
}

// A bare model runs on the default model's provider, so a bare implementer
// under an Ollama default is local too.
func TestBareModelTakesTheDefaultProvider(t *testing.T) {
	h := HarnessConfig{DefaultModel: "ollama/llama3"}
	if got := h.AttemptTimeout("qwen3-coder:30b"); got != DefaultLocalAttemptTimeout {
		t.Errorf("bare model under an ollama default = %s, want %s", got, DefaultLocalAttemptTimeout)
	}
}

// An acp or openhands run's own default ends a minute before the engine's
// limit, so it gets its clean cancel first; a tiny limit still leaves half.
func TestAgentTurnEndsBeforeTheAttempt(t *testing.T) {
	h := HarnessConfig{}
	if got := h.AgentTurnTimeout("anthropic/claude-sonnet-5"); got != 840*time.Second {
		t.Errorf("hosted = %s, want 840s (the old default)", got)
	}
	if got := h.AgentTurnTimeout("ollama/qwen4:35b"); got != 59*time.Minute {
		t.Errorf("local = %s, want 59m", got)
	}
	h.Executor.TimeoutMinutes = 1
	if got := h.AgentTurnTimeout("ollama/qwen4:35b"); got != 30*time.Second {
		t.Errorf("1-minute limit = %s, want 30s", got)
	}
}

func TestAgentTimeoutMustEndBeforeTheAttempt(t *testing.T) {
	e := ExecutorConfig{TimeoutMinutes: 10}
	e.ACP.TimeoutSeconds = 600
	if err := ValidateExecutor(e); err == nil || !strings.Contains(err.Error(), "acp.timeout_seconds") {
		t.Errorf("acp 600s under a 10-minute limit: err = %v", err)
	}
	e.ACP.TimeoutSeconds = 540
	e.OpenHands.TimeoutSeconds = 900
	if err := ValidateExecutor(e); err == nil || !strings.Contains(err.Error(), "openhands.timeout_seconds") {
		t.Errorf("openhands 900s under a 10-minute limit: err = %v", err)
	}
}
