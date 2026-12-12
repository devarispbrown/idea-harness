package config

import (
	"strings"
	"testing"
)

// A token pasted where a variable NAME belongs is refused on every `*_env`
// field, and never quoted back (UX pass 2026-12: `--key-env ghp_…` was saved
// to harness.yaml and printed in full by `idea config validate`).
func TestEnvFieldsRefuseAPastedCredential(t *testing.T) {
	const tok = "ghp_" + "0123456789abcdefghijABCDEFGHIJ0123"
	check := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: a pasted token was accepted", what)
			return
		}
		if !strings.Contains(err.Error(), "looks like a credential") {
			t.Errorf("%s: refused for another reason: %v", what, err)
		}
		if strings.Contains(err.Error(), tok) || strings.Contains(err.Error(), tok[:12]) {
			t.Errorf("%s: the error quotes the token: %v", what, err)
		}
	}
	check("provider", ValidateProvider("groq2", ProviderConfig{BaseURL: "https://api.example.com/v1", APIKeyEnv: tok}))
	check("slack", IntegrationsConfig{Slack: &SlackConfig{Channel: "C0123456789", BotTokenEnv: tok}}.validate())
	check("email", IntegrationsConfig{Email: &EmailConfig{SMTPPasswordEnv: tok}}.validate())
	check("telegram", IntegrationsConfig{Telegram: &TelegramChannelConfig{BotTokenEnv: tok}}.validate())
	check("acp", validateExecutorExtras(ExecutorConfig{ACP: ACPConfig{KeyEnv: tok}}))
	check("mcp", validateNameValue("harness.executor.mcp_servers[0].env[0]", MCPNameValue{Name: "GITHUB_TOKEN", ValueEnv: tok}))

	h := HarnessConfig{Providers: map[string]ProviderConfig{"groq2": {BaseURL: "https://api.example.com/v1", APIKeyEnv: tok}}}
	for _, p := range providerProblems("groq2", h.Providers["groq2"], nil) {
		if strings.Contains(p.Message, tok[:12]) {
			t.Errorf("problem quotes the token: %+v", p)
		}
	}
	if err := ValidateProvider("groq2", ProviderConfig{BaseURL: "https://api.example.com/v1", APIKeyEnv: "GROQ_API_KEY"}); err != nil {
		t.Errorf("a real variable name was refused: %v", err)
	}
}
