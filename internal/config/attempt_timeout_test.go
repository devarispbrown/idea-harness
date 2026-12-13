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
