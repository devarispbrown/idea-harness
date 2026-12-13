package config

import (
	"strings"
	"time"
)

// ProviderType is the wire protocol a provider speaks.
type ProviderType string

const (
	ProviderOpenAI    ProviderType = "openai"    // OpenAI-compatible chat completions
	ProviderAnthropic ProviderType = "anthropic" // Anthropic messages API
	ProviderGemini    ProviderType = "gemini"    // Google generative-language API
)

func (t ProviderType) Valid() bool {
	switch t {
	case ProviderOpenAI, ProviderAnthropic, ProviderGemini:
		return true
	}
	return false
}

// Preset is a well-known provider preset used for config resolution and UI.
type Preset struct {
	Key           string
	Label         string
	Type          ProviderType
	BaseURL       string
	DefaultKeyEnv string
	NeedsKey      bool
}

// Presets are the built-in providers (§10, §41). OpenRouter and Ollama speak
// the OpenAI-compatible wire format with different endpoints; Gemini and
// Anthropic use native APIs.
var Presets = []Preset{
	{Key: "openai", Label: "OpenAI", Type: ProviderOpenAI, BaseURL: "https://api.openai.com/v1", DefaultKeyEnv: "OPENAI_API_KEY", NeedsKey: true},
	{Key: "anthropic", Label: "Anthropic", Type: ProviderAnthropic, BaseURL: "https://api.anthropic.com/v1", DefaultKeyEnv: "ANTHROPIC_API_KEY", NeedsKey: true},
	{Key: "gemini", Label: "Google Gemini", Type: ProviderGemini, BaseURL: "https://generativelanguage.googleapis.com/v1beta", DefaultKeyEnv: "GOOGLE_API_KEY", NeedsKey: true},
	{Key: "deepseek", Label: "DeepSeek", Type: ProviderOpenAI, BaseURL: "https://api.deepseek.com/v1", DefaultKeyEnv: "DEEPSEEK_API_KEY", NeedsKey: true},
	{Key: "openrouter", Label: "OpenRouter", Type: ProviderOpenAI, BaseURL: "https://openrouter.ai/api/v1", DefaultKeyEnv: "OPENROUTER_API_KEY", NeedsKey: true},
	{Key: "ollama", Label: "Ollama (local)", Type: ProviderOpenAI, BaseURL: "http://localhost:11434/v1", DefaultKeyEnv: "", NeedsKey: false},
}

// PresetFor returns the preset matching a provider key, or nil for a custom key.
func PresetFor(key string) *Preset {
	for i := range Presets {
		if Presets[i].Key == key {
			return &Presets[i]
		}
	}
	return nil
}

// PresetForBaseURL returns the preset whose BaseURL matches baseURL (a
// trailing-slash-insensitive comparison), or nil if none does.
//
// This recovers a provider's underlying built-in KIND when its harness.yaml
// key does not name one directly (review MEDIUM #6): a `providers:` entry can
// be renamed to anything (`providers: openai-work: base_url:
// https://api.openai.com/v1`, docs/configuration.md's own example shape),
// and PresetFor("openai-work") is nil even though the endpoint is plainly
// OpenAI's. A caller that needs to know WHICH of the six built-in providers
// this actually talks to -- not just its wire Type, which only distinguishes
// three API shapes and cannot tell deepseek/openrouter/ollama apart, all
// ProviderOpenAI -- matches on BaseURL instead, since a renamed provider
// still points at the same real endpoint.
func PresetForBaseURL(baseURL string) *Preset {
	base := strings.TrimRight(baseURL, "/")
	if base == "" {
		return nil
	}
	for i := range Presets {
		if strings.TrimRight(Presets[i].BaseURL, "/") == base {
			return &Presets[i]
		}
	}
	return nil
}

// ResolveProvider derives the effective type, base URL, and key-env name for a
// provider entry, falling back to the preset for known keys (§40).
func ResolveProvider(key string, pc ProviderConfig) (ProviderType, string, string) {
	typ := pc.Type
	base := pc.BaseURL
	keyEnv := pc.APIKeyEnv

	if p := PresetFor(key); p != nil {
		if typ == "" {
			typ = p.Type
		}
		if base == "" {
			base = p.BaseURL
		}
		if keyEnv == "" {
			keyEnv = p.DefaultKeyEnv
		}
	}
	if typ == "" {
		typ = ProviderOpenAI // custom providers default to OpenAI-compatible
	}
	return typ, base, keyEnv
}

// ParseModelSpec splits a "provider/model" default-model string into its
// provider and model parts. A model with no "/" returns ("", model); the
// caller applies the default provider. Splitting is on the FIRST slash so
// OpenRouter model ids like "anthropic/claude-3.7-sonnet" remain intact.
func ParseModelSpec(spec string) (provider, model string) {
	spec = strings.TrimSpace(spec)
	if i := strings.Index(spec, "/"); i >= 0 {
		return spec[:i], spec[i+1:]
	}
	return "", spec
}

// Attempt bounds for one agent run (executor.timeout_minutes).
const (
	DefaultAttemptTimeout      = 15 * time.Minute
	DefaultLocalAttemptTimeout = 60 * time.Minute
	MaxAttemptTimeoutMinutes   = 240
)

// ModelIsLocal reports whether spec ("provider/model") is served on this
// machine: its provider's effective base URL is loopback (the ollama preset,
// or any provider pointed at localhost). Such calls cost nothing and are
// often much slower than a hosted API.
func (h HarnessConfig) ModelIsLocal(spec string) bool {
	name, _ := ParseModelSpec(spec)
	if name == "" {
		// A bare model runs on the default model's provider, as the agent
		// provider resolution does.
		name, _ = ParseModelSpec(h.DefaultModel)
	}
	if name == "" {
		return false
	}
	_, base, _ := ResolveProvider(name, h.Providers[name])
	return base != "" && isLoopbackURL(base)
}

// AgentTurnTimeout is the default bound an acp or openhands run gets when its
// own timeout_seconds is unset: one minute under AttemptTimeout, so the agent
// is cancelled cleanly (session/cancel, or an interrupt on the server) before
// the engine's hard stop. With the 15-minute default it is 840 s, as before.
func (h HarnessConfig) AgentTurnTimeout(codingModel string) time.Duration {
	attempt := h.AttemptTimeout(codingModel)
	if d := attempt - time.Minute; d >= attempt/2 {
		return d
	}
	return attempt / 2 // a 1-minute limit still leaves the agent time to stop
}

// AttemptTimeout is how long one agent attempt running codingModel may take
// before it is stopped: executor.timeout_minutes when set, else 60 minutes for
// a local coding model and 15 for a hosted one.
func (h HarnessConfig) AttemptTimeout(codingModel string) time.Duration {
	if m := h.Executor.TimeoutMinutes; m > 0 {
		return time.Duration(m) * time.Minute
	}
	if h.ModelIsLocal(codingModel) {
		return DefaultLocalAttemptTimeout
	}
	return DefaultAttemptTimeout
}
