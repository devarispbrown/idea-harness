package executor

import (
	"fmt"
	"path"
	"strings"
	"testing"
)

// ModelCompat is a verdict on one executor-kind/model combination: whether it
// is known to fail deterministically, or simply untested (§ docs/agents.md
// "Known executor/model compatibility").
type ModelCompat struct {
	// Blocked means the combination is known to fail every time -- a real
	// call, not a flaky one -- and the caller should refuse rather than spend
	// an image pull or a paid call on it.
	Blocked bool
	// Message explains why, and how to change it. Empty when the combination
	// is verified and nothing needs to be said.
	Message string
}

// modelIncompatibility is one row of the known-bad table: an executor kind
// paired with a "provider/model" spec (or "provider/*" for the whole
// provider) that fails deterministically, and why.
type modelIncompatibility struct {
	kind, spec, reason string
}

// knownIncompatible is intentionally small and data-driven (ICP walkthrough
// finding: "hermes + gpt-4.1-mini failed deterministically every time", with
// no preflight to catch it before a paid call). Add a row here only once a
// combination has actually been observed to fail every time, with a reason --
// this is not a place to guess at every model nobody has tried yet; that is
// what the "untested" warning below is for.
//
// Empty today. hermes + openai/gpt-4.1-mini is what motivated this table, but
// investigating it found a root cause this codebase could actually fix
// (hermescfg.go now declares model.context_length explicitly -- see its own
// doc comment and model.ContextWindowFor), not a real model limitation:
// gpt-4.1-mini has roughly a 1M-token context window, well above Hermes's own
// 64,000-token floor, and only failed because nothing told Hermes that and its
// own auto-detection guessed wrong. The table -- and this function -- stay for
// the next combination that turns out to be genuinely, unfixably incompatible
// rather than the same shape of bug.
var knownIncompatible = []modelIncompatibility{}

// verifiedModels lists the "provider/model" specs docs/agents.md's compatibility
// table names as actually run end-to-end (`--smoke`) against the pinned image.
// Anything else is not known-bad, just untested -- CheckModelCompat warns and
// recommends the same smoke test rather than refusing.
var verifiedModels = map[string][]string{
	"hermes": {
		"openai/gpt-5.6-luna",
		"anthropic/claude-sonnet-5",
		"gemini/gemini-3.6-flash",
		"deepseek/deepseek-v4-pro",
		"openrouter/anthropic/claude-sonnet-5",
		// Ollama's verified model is a local pull, matched by prefix below
		// rather than an exact spec (ollama/qwen3.8:latest, qwen3.8, etc. all
		// name the same pull).
		"ollama/qwen3.8",
	},
	// Empty on purpose: an ACP agent is verified as an agent plus a model, so
	// acp is checked by CheckCompat against verifiedACP, never by model alone
	// (any ACP agent -- codex-acp, gemini -- could be configured with the same
	// model, and none of those was run).
	"acp": {},
	// The same, for openhands: the protocol is tested against a fake Agent
	// Server, and no real server has run a real model through `--smoke` yet.
	"openhands": {},
}

// acpVerified is one ACP agent and model run end to end. Binary is the
// agent's executable (the base name of an argv token); ModelEnv, when set, is
// the variable the argv must set from {bare_model} or {model} for the agent
// to use the configured model at all (claude-agent-acp ignores the model
// otherwise).
type acpVerified struct {
	Binary, Model, ModelEnv string
}

// verifiedACP: Claude Code over ACP (@agentclientprotocol/claude-agent-acp
// 0.95.0) passed `--smoke` with this model on 2026-11-29 and ran a full
// autopilot release to a merge, with the argv
// [env, ANTHROPIC_MODEL={bare_model}, claude-agent-acp].
var verifiedACP = []acpVerified{
	{Binary: "claude-agent-acp", Model: "anthropic/claude-sonnet-5", ModelEnv: "ANTHROPIC_MODEL"},
}

// CheckCompat is CheckModelCompat with the ACP agent's argv: an acp
// combination is verified only when the argv runs a verified agent, sets its
// model variable, and the model matches. Every other kind ignores acpCommand.
func CheckCompat(kind, modelSpec string, acpCommand []string) ModelCompat {
	c := CheckModelCompat(kind, modelSpec)
	if kind != "acp" || c.Blocked || c.Message == "" {
		return c
	}
	for _, v := range verifiedACP {
		if modelSpec == v.Model && argvRuns(acpCommand, v.Binary) && (v.ModelEnv == "" || argvSetsModel(acpCommand, v.ModelEnv)) {
			return ModelCompat{}
		}
	}
	return c
}

func argvRuns(argv []string, binary string) bool {
	for _, a := range argv {
		if path.Base(a) == binary {
			return true
		}
	}
	return false
}

func argvSetsModel(argv []string, env string) bool {
	for _, a := range argv {
		if strings.HasPrefix(a, env+"=") && (strings.Contains(a, "{bare_model}") || strings.Contains(a, "{model}")) {
			return true
		}
	}
	return false
}

// CheckModelCompat reports whether kind (hermes|omp) paired with modelSpec
// ("provider/model") is known to fail, or merely untested. modelSpec with no
// provider prefix (a bare model, or "" when nothing is configured yet) is
// always treated as untested -- there is nothing to match in either table.
func CheckModelCompat(kind, modelSpec string) ModelCompat {
	for _, row := range knownIncompatible {
		if row.kind != kind {
			continue
		}
		if row.spec == modelSpec || (len(row.spec) > 2 && row.spec[len(row.spec)-2:] == "/*" && hasProviderPrefix(modelSpec, row.spec)) {
			return ModelCompat{Blocked: true, Message: fmt.Sprintf(
				"%s + %s is a known-incompatible combination: %s", kind, modelSpec, row.reason)}
		}
	}
	verified := verifiedModels[kind]
	if verified == nil || modelSpec == "" {
		return ModelCompat{}
	}
	for _, v := range verified {
		if v == modelSpec || (len(modelSpec) >= len(v) && modelSpec[:len(v)] == v) {
			return ModelCompat{}
		}
	}
	if kind == "openhands" {
		return ModelCompat{Message: fmt.Sprintf(
			"openhands + %s is untested (no Agent Server run is in docs/agents.md's verified list yet); run `idea setup executor --kind openhands --url <agent-server-url> --model %s --smoke --yes` "+
				"to confirm it can produce a real file change before relying on it for a real run.", modelSpec, modelSpec)}
	}
	if kind == "acp" {
		return ModelCompat{Message: fmt.Sprintf(
			"acp + %s is untested with this agent (docs/agents.md's verified list names claude-agent-acp with ANTHROPIC_MODEL={bare_model} only); run `idea setup executor --kind acp --image <image> --acp-command <argv> --model %s --smoke --yes` "+
				"to confirm it can produce a real file change before relying on it for a real run.", modelSpec, modelSpec)}
	}
	return ModelCompat{Message: fmt.Sprintf(
		"%s + %s is untested (not in docs/agents.md's verified list); run `idea setup executor --kind %s --model %s --smoke --yes` "+
			"to confirm it can produce a real file change before relying on it for a real run.", kind, modelSpec, kind, modelSpec)}
}

// hasProviderPrefix reports whether modelSpec's provider matches a
// "provider/*" wildcard row.
func hasProviderPrefix(modelSpec, wildcardSpec string) bool {
	provider := wildcardSpec[:len(wildcardSpec)-2]
	return len(modelSpec) > len(provider) && modelSpec[:len(provider)+1] == provider+"/"
}

// TestOnlySetKnownIncompatible appends a fixture row to the known-incompatible
// table and returns a func that restores it -- for a test outside this
// package (internal/cli's, internal/daemon's and internal/workflow's own
// executor-setup tests) that needs to prove the refusal mechanism still
// works, without the test depending on knownIncompatible actually holding a
// real row (it does not, as of the fix that made gpt-4.1-mini's context
// window explicit instead of refusing it -- see knownIncompatible's own doc
// comment).
//
// This mutates package-level state with no synchronization, so calling it
// from anything other than a test would be a real, exploitable defect: any
// importer of this package could silently poison every other caller's
// CheckModelCompat result. It cannot simply move into a `_test.go` file the
// way an internal-only test seam normally would (LOW, release-gate report,
// "move it behind a test-only file") -- Go never links one package's
// `_test.go` files into another package's build, and the three callers named
// above are in different packages, so a `_test.go` version of this function
// would compile clean for `go test ./internal/executor` and then fail to
// resolve for every other package that needs it. testing.Testing() (stable
// since Go 1.21, and this module already requires 1.25) is the enforcement a
// file rename can't provide here: it reports whether the CURRENT BINARY was
// built by `go test`, not merely whether this call happens to be reachable
// from test code, so a production `idea`/`idea-harness` build panics instead
// of quietly accepting the mutation.
func TestOnlySetKnownIncompatible(kind, spec, reason string) (restore func()) {
	if !testing.Testing() {
		panic("executor: TestOnlySetKnownIncompatible must only be called from a test binary")
	}
	saved := knownIncompatible
	knownIncompatible = append(append([]modelIncompatibility{}, saved...), modelIncompatibility{kind: kind, spec: spec, reason: reason})
	return func() { knownIncompatible = saved }
}
