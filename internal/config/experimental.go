package config

import (
	"sort"
	"strings"
)

// Experimental flag names (milestone 10, §4.9). Each gates one deferred
// feature: it leaves default `idea help`, the web sidebar, Settings and the
// docs index until `experimental.<name>: true` is set. The API endpoints and
// the commands keep working either way, so nobody who already uses a feature
// loses it.
//
// Web push and Slack notify-only are deliberately not here (they stay always
// available), and neither is anything the autopilot loop needs.
const (
	// ExpOutcomes gates objectives, outcome metrics and the Outcomes page.
	ExpOutcomes = "outcomes"
	// ExpChannels gates the Telegram and email channels.
	ExpChannels = "channels"
	// ExpCapture gates capture tokens.
	ExpCapture = "capture"
	// ExpRemote gates remote access over Tailscale.
	ExpRemote = "remote"
	// ExpPairing gates UI pairing and remote browser sessions.
	ExpPairing = "pairing"
	// ExpAutomations gates scheduled eval automations and the Automations page.
	ExpAutomations = "automations"
	// ExpOpenHands gates OpenHands remote runs.
	ExpOpenHands = "openhands"
)

// ExperimentalNames lists every flag, in the order docs and Settings show them.
func ExperimentalNames() []string {
	return []string{ExpOutcomes, ExpChannels, ExpCapture, ExpRemote, ExpPairing, ExpAutomations, ExpOpenHands}
}

// ExperimentalConfig is harness.yaml's `experimental` section: one boolean per
// deferred feature, all false by default.
type ExperimentalConfig struct {
	Outcomes    bool `json:"outcomes,omitempty" yaml:"outcomes,omitempty"`
	Channels    bool `json:"channels,omitempty" yaml:"channels,omitempty"`
	Capture     bool `json:"capture,omitempty" yaml:"capture,omitempty"`
	Remote      bool `json:"remote,omitempty" yaml:"remote,omitempty"`
	Pairing     bool `json:"pairing,omitempty" yaml:"pairing,omitempty"`
	Automations bool `json:"automations,omitempty" yaml:"automations,omitempty"`
	OpenHands   bool `json:"openhands,omitempty" yaml:"openhands,omitempty"`
}

// IsZero lets yaml.v3's omitempty drop an untouched block.
func (e ExperimentalConfig) IsZero() bool { return e == ExperimentalConfig{} }

// Flag reports whether the named flag is set in config, ignoring in-use
// detection. An unknown name is false.
func (e ExperimentalConfig) Flag(name string) bool {
	switch name {
	case ExpOutcomes:
		return e.Outcomes
	case ExpChannels:
		return e.Channels
	case ExpCapture:
		return e.Capture
	case ExpRemote:
		return e.Remote
	case ExpPairing:
		return e.Pairing
	case ExpAutomations:
		return e.Automations
	case ExpOpenHands:
		return e.OpenHands
	}
	return false
}

// InUse names the experimental features the configuration already shows in
// use: a configured Telegram or email channel, a scheduled automation, an
// OpenHands executor, an outcomes section. A project that relies on one must
// not lose it from help and the UI because a flag did not exist when it set
// the feature up, so these count as enabled (ExperimentalState.Enabled). State
// a config cannot show (objectives, capture tokens, browser sessions) is
// added by the daemon, which can read it.
func (h HarnessConfig) InUse() []string {
	var out []string
	if h.Outcomes != (OutcomesConfig{}) {
		out = append(out, ExpOutcomes)
	}
	if h.Integrations.Telegram != nil || h.Integrations.Email != nil {
		out = append(out, ExpChannels)
	}
	if !h.Automations.IsZero() {
		out = append(out, ExpAutomations)
	}
	if h.Executor.Kind == ExecutorOpenHands || !h.Executor.OpenHands.IsZero() {
		out = append(out, ExpOpenHands)
	}
	return out
}

// ExperimentalState is the effective answer for one project: which flags are
// set, and which features are on only because they are already in use.
type ExperimentalState struct {
	// Set holds the flags harness.yaml turns on.
	Set map[string]bool
	// InUse holds the features detected as in use whose flag is not set. The
	// caller prints one line suggesting the flag for these.
	InUse []string
}

// NewExperimentalState combines the config flags with detected use. detected
// is HarnessConfig.InUse plus anything the caller read from state.
func NewExperimentalState(e ExperimentalConfig, detected []string) ExperimentalState {
	st := ExperimentalState{Set: map[string]bool{}}
	for _, n := range ExperimentalNames() {
		if e.Flag(n) {
			st.Set[n] = true
		}
	}
	seen := map[string]bool{}
	for _, n := range detected {
		if !st.Set[n] && !seen[n] {
			seen[n] = true
			st.InUse = append(st.InUse, n)
		}
	}
	sort.Strings(st.InUse)
	return st
}

// Enabled reports whether a feature is available: flagged on, or in use.
func (s ExperimentalState) Enabled(name string) bool {
	if s.Set[name] {
		return true
	}
	for _, n := range s.InUse {
		if n == name {
			return true
		}
	}
	return false
}

// Suggestion is the one line printed when features are on only because they
// are in use, or "" when there is nothing to suggest.
func (s ExperimentalState) Suggestion() string {
	if len(s.InUse) == 0 {
		return ""
	}
	return "note: " + strings.Join(s.InUse, ", ") + " in use here, so shown; set `experimental." +
		s.InUse[0] + ": true` in .idea-harness/harness.yaml to keep it explicit (docs/configuration.md)"
}
