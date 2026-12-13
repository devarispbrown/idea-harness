package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxErrBody bounds how much of a provider's error response is read into the
// message. Provider errors are short JSON objects; the cap exists so a provider
// answering an error with an HTML page or a stream cannot put a megabyte into a
// log line, a Finding, or a stored artifact.
const maxErrBody = 2048

// httpError builds the error for a non-200 provider response, including the
// body the provider sent.
//
// The body is the whole point. `openai: status 400` was the message for every
// OpenAI failure, and the response it discarded said:
//
//	max_tokens is too large: 32000. This model supports at most 16384
//	completion tokens, whereas you provided 32000.
//
// That defect was in the tree from the initial commit and shipped in v0.1.0.
// It took four DX audits to find because no audit had made a real provider
// call, and once found it was undiagnosable from inside the product -- `idea
// logs`, `idea doctor` and `idea status` all showed only `status 400`. Gemini
// already included its body, which is why the equivalent Gemini failure was
// diagnosed in minutes.
//
// A provider that echoes the request back can echo the Authorization header or
// an inline key, so the body is scrubbed for anything that looks like a
// credential before it goes anywhere. This is deliberately a local, dependency
// -free scrub rather than internal/security's catalog: internal/model must not
// import it (security imports config, config imports model), and the failure
// mode to avoid here is a key reaching a log, not a full redaction contract.
//
// model is the id that was actually sent (req.Model), so a 404 -- which is
// always the model id, every provider's own docs agree on that -- can name it
// and say how to change it. An ICP walkthrough hit exactly this: a stale
// catalog entry (gemini-2.5-flash, retired for new accounts) 404'd on the
// first real call, and the message was indistinguishable from any other
// non-200 status. Diagnosing "which config value do I even change" cost the
// walkthrough real time that `idea model set <provider>/<model>` or Settings
// -> Providers would have saved in one line.
func httpError(provider, model string, resp *http.Response) error {
	pe := readProviderError(provider, model, resp)
	// The full (scrubbed) provider text is kept for the log only; the error
	// shown to a person is the short, classified message.
	if pe.Raw != "" {
		slog.Warn("provider error response", "provider", provider, "model", model, "status", pe.Status, "body", pe.Raw)
	}
	return pe
}

// listError is httpError for a model-list call: same classification, but not
// logged, so a poll of a failing /models endpoint does not write a warning line
// per request (or print one to the CLI's stderr from doctor's probe).
func listError(provider string, resp *http.Response) error {
	return readProviderError(provider, "", resp)
}

func readProviderError(provider, model string, resp *http.Response) *ProviderError {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrBody))
	pe := classifyProviderError(provider, model, resp.StatusCode, scrubForLog(string(body)))
	pe.RetryAfter = resp.Header.Get("Retry-After")
	return pe
}

// ErrorKind classifies a provider failure so callers (and the doctor probe) can
// tell "your key is wrong" from "your account is out of credit".
type ErrorKind string

// Provider failure classes.
const (
	ErrKindOther    ErrorKind = "other"
	ErrKindBilling  ErrorKind = "billing"
	ErrKindAuth     ErrorKind = "auth"
	ErrKindRate     ErrorKind = "rate_limit"
	ErrKindNotFound ErrorKind = "model_not_found"
	// ErrKindUnverified is a 403 whose body is not the provider's own JSON
	// error (an HTML proxy or gateway page): the key was not judged at all.
	ErrKindUnverified ErrorKind = "unverified"
)

// ProviderError is a non-200 provider response reduced to a short message and a
// fix hint. Error() is what a person sees; Raw is the scrubbed provider text,
// for logs.
type ProviderError struct {
	Provider string
	Model    string
	Status   int
	Kind     ErrorKind
	Message  string // the provider's own message, parsed out of its JSON body
	Raw      string // scrubbed, bounded raw body; log-only
	// RetryAfter is the Retry-After header, when the provider sent one.
	RetryAfter string
}

// Error renders the short, classified message with a fix hint.
func (e *ProviderError) Error() string {
	name := providerDisplayName(e.Provider)
	switch e.Kind {
	case ErrKindBilling:
		return fmt.Sprintf("%s says the account is out of credit or over its quota (status %d): add credit or raise the limit with the provider, or switch with `idea setup model set <provider/model>`", name, e.Status)
	case ErrKindAuth:
		return fmt.Sprintf("%s rejected the API key (status %d)%s: check or replace the key (`idea setup`, or the key's environment variable), or switch with `idea setup model set <provider/model>`", name, e.Status, e.detail())
	case ErrKindRate:
		wait := ""
		if e.RetryAfter != "" {
			wait = " (retry after " + e.RetryAfter + "s)"
		}
		return fmt.Sprintf("%s is rate-limiting requests (status %d)%s%s: wait and retry, or switch with `idea setup model set <provider/model>`", name, e.Status, wait, e.detail())
	case ErrKindUnverified:
		return fmt.Sprintf("%s: status %d with a reply that is not the provider's own error format -- could not verify the key (is a proxy or gateway in the way?)", name, e.Status)
	case ErrKindNotFound:
		return fmt.Sprintf("%s: model %q not found (status 404)%s -- "+
			"this model id is unknown, retired, or unavailable on your account; "+
			"change it with `idea setup model set %s/<model>` (or Settings → Providers in the web UI)",
			e.Provider, e.Model, e.detail(), e.Provider)
	}
	if e.Message == "" {
		return fmt.Sprintf("%s: status %d (no response body)", e.Provider, e.Status)
	}
	return fmt.Sprintf("%s: status %d: %s", e.Provider, e.Status, e.Message)
}

func (e *ProviderError) detail() string {
	if e.Message == "" {
		return ""
	}
	return ": " + e.Message
}

func providerDisplayName(p string) string {
	switch p {
	case "anthropic":
		return "Anthropic"
	case "openai":
		return "OpenAI"
	case "gemini":
		return "Gemini"
	}
	return p
}

// maxParsedMessage bounds the provider's own message in a shown error.
const maxParsedMessage = 300

// classifyProviderError parses the provider body (Anthropic, OpenAI-compatible
// and Gemini shapes) and classifies the failure on structured fields -- the
// provider's error type, code and status -- not on prose. Prose is used only
// where a provider has no structured marker (Anthropic's credit-balance text).
func classifyProviderError(provider, model string, status int, raw string) *ProviderError {
	pe := &ProviderError{Provider: provider, Model: model, Status: status, Raw: raw, Kind: ErrKindOther}
	f, parsed := extractProviderError(raw)
	pe.Message = f.message
	if pe.Message == "" {
		pe.Message = fallbackMessage(raw)
	}
	pe.Message = truncateRunes(pe.Message, maxParsedMessage)

	marker := strings.ToLower(f.typ + " " + f.code + " " + f.status)
	has := func(s string) bool { return strings.Contains(marker, s) }
	lowMsg := strings.ToLower(f.message)
	switch {
	case status == http.StatusPaymentRequired,
		has("insufficient_quota"), has("billing_hard_limit"), has("insufficient_credit"),
		strings.Contains(lowMsg, "credit balance"):
		pe.Kind = ErrKindBilling
	case has("resource_exhausted"), status == http.StatusTooManyRequests:
		// Gemini's free-tier 429 says "exceeded your current quota ... billing
		// details" and is a rate limit that clears; it is not an empty account.
		pe.Kind = ErrKindRate
	case status == http.StatusUnauthorized, status == http.StatusForbidden,
		has("api_key_invalid"), has("invalid_api_key"), has("authentication_error"),
		strings.Contains(lowMsg, "api key not valid"),
		strings.Contains(lowMsg, "invalid x-api-key"):
		pe.Kind = ErrKindAuth
		if status == http.StatusForbidden && !parsed {
			pe.Kind = ErrKindUnverified
		}
	case status == http.StatusNotFound:
		pe.Kind = ErrKindNotFound
	}
	return pe
}

type providerErrFields struct{ message, typ, code, status string }

// extractProviderError pulls message, type, code and status out of the error
// body shapes: {"error":{"message","type","code","status"}} (OpenAI, Gemini,
// Anthropic), {"error":".."} and {"message":".."}. parsed is false when the
// body is not JSON of that shape.
func extractProviderError(raw string) (f providerErrFields, parsed bool) {
	var v struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if json.Unmarshal([]byte(raw), &v) != nil {
		return f, false
	}
	f.message = v.Message
	if len(v.Error) > 0 {
		var obj struct {
			Message string          `json:"message"`
			Type    string          `json:"type"`
			Code    json.RawMessage `json:"code"`
			Status  string          `json:"status"`
		}
		var str string
		switch {
		case json.Unmarshal(v.Error, &obj) == nil:
			f.message, f.typ, f.status = obj.Message, obj.Type, obj.Status
			f.code = strings.Trim(string(obj.Code), `"`)
		case json.Unmarshal(v.Error, &str) == nil:
			f.message = str
		}
	}
	return f, f.message != "" || f.typ != "" || f.status != ""
}

var messageFieldRE = regexp.MustCompile(`"message"\s*:\s*"([^"]*)`)

// fallbackMessage is the short message for a body that did not parse as JSON
// (an HTML page, or JSON the redactor broke): a "message" field if one can be
// found, else the head of the text -- never the whole blob.
func fallbackMessage(raw string) string {
	if m := messageFieldRE.FindStringSubmatch(raw); m != nil && m[1] != "" {
		return m[1]
	}
	return raw
}

// truncateRunes cuts s to at most n bytes without splitting a rune.
func truncateRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// secretTokenRE splits text into the runs a credential could be, so one inside
// a JSON string ("key":"sk-...") is tested on its own, not as part of a field
// that merely contains it.
var secretTokenRE = regexp.MustCompile(`[^\s"'=:,{}\[\]()]+`)

// scrubForLog collapses whitespace and removes anything shaped like a bearer
// token or an API key, so an echoed credential does not travel with the error.
func scrubForLog(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return secretTokenRE.ReplaceAllStringFunc(s, func(tok string) string {
		if looksLikeSecret(tok) {
			return "[REDACTED]"
		}
		return tok
	})
}

// looksLikeSecret is deliberately blunt: a long unbroken run of credential-ish
// characters carrying both letters and digits, or any known key prefix. A false
// positive costs one word of an error message; a false negative writes a live
// key into a log.
func looksLikeSecret(field string) bool {
	trimmed := strings.Trim(field, `"',.:;{}[]()`)
	for _, prefix := range []string{"sk-", "sk_", "Bearer", "bearer", "AKIA", "ghp_", "xox"} {
		if strings.HasPrefix(trimmed, prefix) && len(trimmed) > len(prefix)+8 {
			return true
		}
	}
	if len(trimmed) < 24 {
		return false
	}
	var upper, lower, digits, other int
	for _, r := range trimmed {
		switch {
		case unicode.IsUpper(r):
			upper++
		case unicode.IsLower(r):
			lower++
		case unicode.IsDigit(r):
			digits++
		case r == '-' || r == '_':
		default:
			other++
		}
	}
	// Mixed case is what separates a key from the thing most worth keeping in a
	// provider error: the model id. `claude-3-7-sonnet-latest` is 24 characters
	// of letters, digits and hyphens and was redacted by an earlier version of
	// this rule -- eating the one token the reader needs. A lowercase slug is
	// never a key; a base64url secret essentially always carries both cases.
	return other == 0 && upper > 0 && lower > 0 && digits > 0
}

// ErrTruncated reports that the provider stopped because it hit the output
// budget rather than because the model finished.
//
// This is the safety net under the stage-budget cap. Capping a request to the
// provider's ceiling turns a guaranteed 400 into a request that succeeds -- but
// a structured reply cut mid-object is NOT reliably caught downstream:
// repairJSON closes unterminated strings and containers, and the review schema
// has no minItems, so a findings list truncated from 15 entries to 1 validates
// clean. The result would be a silently shorter adversarial review.
//
// So truncation is detected where it is actually visible -- the provider's own
// finish reason -- and raised loudly. The engine's retry loop resends the same
// request, so a truncation surfaces as a real failure with a message naming the
// cause instead of a quietly diminished artifact.
var ErrTruncated = errors.New("model: output truncated at the token budget")

// truncatedError names the model and the budget that was actually sent (not
// the stage's raw "want" -- capOutput may already have reduced it), because
// that is the number that was actually hit.
//
// It deliberately does NOT suggest a fix: this package has no idea whether
// the caller can raise the ceiling, split the request, or is even running
// inside the workflow engine at all, and a suggestion this layer cannot back
// is exactly the defect being closed here (model.truncatedError used to say
// "raise the stage budget", and harness.yaml's review.max_tokens -- the one
// config field a human would try -- did nothing: internal/workflow/engine.go
// computed the request's MaxOutput without ever reading it). The caller that
// DOES know what is reachable (internal/workflow.wrapTruncationGuidance)
// adds that guidance when it surfaces this to a human.
func truncatedError(provider, model string, sentMaxOutput int) error {
	return fmt.Errorf("%s: %w: model %q hit its %d-token output budget and was cut off mid-structure, "+
		"so the reply is not safe to use", provider, ErrTruncated, model, sentMaxOutput)
}

// capOutput bounds a requested budget by ceiling -- the model's real output
// ceiling, already resolved by the caller (MaxOutputFor(req.Model, ...)) so
// this function stays a pure, providerless clamp. A ceiling of 0 means "not
// stated" and is left alone.
//
// This is deliberately duplicated with workflow.effectiveMaxOutput rather than
// replacing it. The workflow cap is what lets a stage ask for more than one
// provider allows and still work across all of them; this one makes the
// invariant true at the boundary that actually owns the number, so no caller --
// including a future one that is not the workflow engine -- can emit a request
// the provider will reject. The defect this closes shipped in v0.1.0 and took
// four audits and a real API key to find, so both halves stay.
//
// Capping here is safe only because truncation is now detected from the
// provider's finish reason: a reply cut short raises ErrTruncated instead of
// being quietly accepted.
func capOutput(want, ceiling int) int {
	if ceiling > 0 && want > ceiling {
		return ceiling
	}
	return want
}
