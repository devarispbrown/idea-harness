package model

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestProviderErrorsCarryTheResponseBody pins audit 5's B2.
//
// `openai: status 400` was the message for every OpenAI failure, and the body
// it discarded named the cause exactly. That is why the 32000-token defect --
// present since the initial commit, shipped in v0.1.0 -- was undiagnosable from
// inside the product through four audits.
func req() Request {
	return Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}, MaxOutput: 100}
}

func TestProviderErrorsCarryTheResponseBody(t *testing.T) {
	const upstream = `{"error":{"message":"max_tokens is too large: 32000. This model supports at most 16384 completion tokens."}}`

	for _, c := range []struct {
		name string
		call func(baseURL string) error
	}{
		{"openai", func(u string) error {
			_, err := NewOpenAI("k", u).Complete(context.Background(), req())
			return err
		}},
		{"anthropic", func(u string) error {
			_, err := NewAnthropic("k", u).Complete(context.Background(), req())
			return err
		}},
		{"gemini", func(u string) error {
			_, err := NewGemini("k", u).Complete(context.Background(), req())
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(upstream))
			}))
			defer ts.Close()

			err := c.call(ts.URL)
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), "400") {
				t.Errorf("error does not carry the status: %v", err)
			}
			if !strings.Contains(err.Error(), "max_tokens is too large") {
				t.Errorf("error discards the body that names the cause: %v", err)
			}
		})
	}
}

// TestModelNotFoundErrorNamesTheModelAndHowToFixIt pins the ICP walkthrough
// finding: a retired/unknown model id 404s at call time (a stale catalog
// entry, or a config left pointing at a model the provider withdrew), and the
// message must name the model and how to change it -- not just "status 404".
func TestModelNotFoundErrorNamesTheModelAndHowToFixIt(t *testing.T) {
	const upstream = `{"error":{"message":"The model ` + "`gemini-2.5-flash`" + ` is not available to your project"}}`

	for _, c := range []struct {
		name string
		call func(baseURL string) error
	}{
		{"openai", func(u string) error {
			_, err := NewOpenAI("k", u).Complete(context.Background(), Request{Model: "gemini-2.5-flash", Messages: []Message{{Role: "user", Content: "hi"}}, MaxOutput: 100})
			return err
		}},
		{"anthropic", func(u string) error {
			_, err := NewAnthropic("k", u).Complete(context.Background(), Request{Model: "gemini-2.5-flash", Messages: []Message{{Role: "user", Content: "hi"}}, MaxOutput: 100})
			return err
		}},
		{"gemini", func(u string) error {
			_, err := NewGemini("k", u).Complete(context.Background(), Request{Model: "gemini-2.5-flash", Messages: []Message{{Role: "user", Content: "hi"}}, MaxOutput: 100})
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(upstream))
			}))
			defer ts.Close()

			err := c.call(ts.URL)
			if err == nil {
				t.Fatal("expected an error")
			}
			msg := err.Error()
			if !strings.Contains(msg, "gemini-2.5-flash") {
				t.Errorf("error does not name the model that 404'd: %v", err)
			}
			if !strings.Contains(msg, "404") {
				t.Errorf("error does not carry the status: %v", err)
			}
			if !strings.Contains(msg, "idea setup model set") {
				t.Errorf("error does not say how to change the model: %v", err)
			}
			if !strings.Contains(msg, "not available to your project") {
				t.Errorf("error discards the upstream body: %v", err)
			}
		})
	}
}

// TestProviderErrorBodyIsScrubbed: a provider that echoes the request can echo
// the credential with it. An error travels into logs, Findings and stored
// artifacts, so a key must not travel with it.
func TestProviderErrorBodyIsScrubbed(t *testing.T) {
	body := `{"error":"bad auth for sk-ant-api03-AbCdEfGh1234567890XyZwVuTsRqPoNmLkJiHgFeDcBa9876543210"}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(body))
	}))
	defer ts.Close()

	_, err := NewOpenAI("k", ts.URL).Complete(context.Background(), req())
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "AbCdEfGh1234567890") {
		t.Fatalf("the credential travelled with the error: %v", err)
	}
	if !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("expected the secret to be replaced, got: %v", err)
	}
}

// TestErrorBodyIsBounded: a provider answering with an HTML page or a stream
// must not put unbounded content into a log line or an artifact.
func TestErrorBodyIsBounded(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(strings.Repeat("x", 100_000)))
	}))
	defer ts.Close()

	_, err := NewOpenAI("k", ts.URL).Complete(context.Background(), req())
	if err == nil {
		t.Fatal("expected an error")
	}
	if len(err.Error()) > maxErrBody+128 {
		t.Fatalf("error is %d bytes; the body is not bounded", len(err.Error()))
	}
}

// TestScrubLeavesProseAlone is the other direction: the whole value of the fix
// is the prose in the body, so the scrub must not eat it.
func TestScrubLeavesProseAlone(t *testing.T) {
	// Long, secret-shaped-but-not-secret tokens included deliberately. A first
	// version of this test used only short words, so it passed while
	// `claude-3-7-sonnet-latest` -- 24 characters of letters, digits and
	// hyphens, and the single most useful token in a provider error -- was
	// being redacted.
	for _, in := range []string{
		"max_tokens is too large: 32000. This model supports at most 16384 completion tokens.",
		"The model claude-3-7-sonnet-latest does not exist or you do not have access to it.",
		"model gpt-4o-mini-2024-07-18 is not available; try models/gemini-2.5-flash instead",
		"invalid_request_error: unsupported_parameter",
	} {
		if got := scrubForLog(in); got != in {
			t.Errorf("scrub rewrote ordinary prose:\n  in:  %s\n  out: %s", in, got)
		}
	}
}

// TestScrubStillCatchesSecrets is the other half: loosening the rule above must
// not let a credential through.
func TestScrubStillCatchesSecrets(t *testing.T) {
	for _, secret := range []string{
		"sk-ant-api03-AbCdEfGh1234567890XyZwVuTsRqPoNmLkJiHgFeDcBa98765",
		"sk-proj-AbCdEfGh1234567890XyZwVuTsRqPoNmLkJi",
		"AbCdEfGh1234567890XyZwVuTsRqPoNmLkJi",
		"ghp_AbCdEfGh1234567890XyZwVuTsRqPoNmLkJi",
	} {
		got := scrubForLog("upstream said " + secret + " was rejected")
		if strings.Contains(got, secret) {
			t.Errorf("credential survived the scrub: %s", got)
		}
	}
}

// TestTruncationIsDetected pins the safety net under the stage-budget cap.
//
// Capping a request to the provider's ceiling turns a guaranteed 400 into a
// request that succeeds — but a structured reply cut mid-object is not caught
// downstream: repairJSON closes unterminated containers and the review schema
// has no minItems, so a findings list truncated from 15 to 1 validates clean.
// A review flagged that the cap, shipped alone, traded a loud failure for a
// quietly diminished artifact. Each provider now reports it from its own finish
// reason.
func TestTruncationIsDetected(t *testing.T) {
	for _, c := range []struct {
		name, body string
		call       func(u string) error
	}{
		{
			name: "openai finish_reason=length",
			body: `{"choices":[{"message":{"content":"{\"findings\":[]"},"finish_reason":"length"}],"usage":{"completion_tokens":8192}}`,
			call: func(u string) error { _, err := NewOpenAI("k", u).Complete(context.Background(), req()); return err },
		},
		{
			name: "anthropic stop_reason=max_tokens",
			body: `{"content":[{"type":"text","text":"{\"findings\":["}],"stop_reason":"max_tokens","usage":{"output_tokens":8192}}`,
			call: func(u string) error { _, err := NewAnthropic("k", u).Complete(context.Background(), req()); return err },
		},
		{
			name: "gemini finishReason=MAX_TOKENS",
			body: `{"candidates":[{"content":{"parts":[{"text":"{\"findings\":["}]},"finishReason":"MAX_TOKENS"}],"usageMetadata":{"candidatesTokenCount":8192}}`,
			call: func(u string) error { _, err := NewGemini("k", u).Complete(context.Background(), req()); return err },
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(c.body))
			}))
			defer ts.Close()

			err := c.call(ts.URL)
			if err == nil {
				t.Fatal("a truncated reply was accepted as a successful one")
			}
			if !errors.Is(err, ErrTruncated) {
				t.Fatalf("error is not ErrTruncated: %v", err)
			}
			if !strings.Contains(err.Error(), "100") {
				t.Errorf("the message should name the budget that was hit: %v", err)
			}
		})
	}
}

// TestTruncationIsDetectedWhenContentIsEmpty pins D1 of the 2026-09-21
// live-probe follow-up: TestTruncationIsDetected above already covers a
// length-stop with SOME text content (a partial JSON string); this covers
// the case actually observed on the wire, where the reply has NO text
// content at all -- for Anthropic, a lone "thinking" block with a
// length-stop and zero text blocks (observed: {"max_tokens": 4096,
// "stop_reason": "max_tokens", "out_tokens": 4096, "blocks": [["thinking",
// 0]]}). Before the fix, each provider checked for empty content BEFORE
// checking its own finish/stop reason, so this exact shape produced a
// generic "empty content" error that never satisfied
// errors.Is(err, ErrTruncated) -- silently skipping runModel's
// retry-with-a-smaller-ask and every layer built on top of it (see
// internal/workflow/review_truncation_test.go's end-to-end pin of the same
// defect through the real Anthropic client).
//
// Restoring the old check order (empty-content check before the finish/stop
// reason check) in any of these three providers must fail this test.
func TestTruncationIsDetectedWhenContentIsEmpty(t *testing.T) {
	for _, c := range []struct {
		name, body string
		call       func(u string) error
	}{
		{
			name: "openai finish_reason=length, no message content",
			body: `{"choices":[{"message":{"content":""},"finish_reason":"length"}],"usage":{"completion_tokens":4096}}`,
			call: func(u string) error { _, err := NewOpenAI("k", u).Complete(context.Background(), req()); return err },
		},
		{
			// The exact shape observed on the wire: a lone thinking block
			// (no "text" field, only "thinking"), so anthropicResponse
			// decodes it with Text == "" and the concatenated content is
			// empty even though the model produced 4096 tokens of output.
			name: "anthropic stop_reason=max_tokens, lone thinking block",
			body: `{"content":[{"type":"thinking","thinking":"partial reasoning, cut off"}],"stop_reason":"max_tokens","usage":{"output_tokens":4096}}`,
			call: func(u string) error { _, err := NewAnthropic("k", u).Complete(context.Background(), req()); return err },
		},
		{
			name: "gemini finishReason=MAX_TOKENS, no text parts",
			body: `{"candidates":[{"content":{"parts":[]},"finishReason":"MAX_TOKENS"}],"usageMetadata":{"candidatesTokenCount":4096}}`,
			call: func(u string) error { _, err := NewGemini("k", u).Complete(context.Background(), req()); return err },
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(c.body))
			}))
			defer ts.Close()

			err := c.call(ts.URL)
			if err == nil {
				t.Fatal("a truncated, content-free reply was accepted as a successful one")
			}
			if !errors.Is(err, ErrTruncated) {
				t.Fatalf("error does not wrap ErrTruncated (the empty-content check ran first): %v", err)
			}
		})
	}
}

// TestAnUntruncatedReplyIsNotFlagged is the other direction: the ordinary stop
// reason must pass through.
func TestAnUntruncatedReplyIsNotFlagged(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{}"},"finish_reason":"stop"}],"usage":{"completion_tokens":2}}`))
	}))
	defer ts.Close()
	if _, err := NewOpenAI("k", ts.URL).Complete(context.Background(), req()); err != nil {
		t.Fatalf("a complete reply was rejected: %v", err)
	}
}

// TestTruncatedErrorNamesOnlyReachableActions is the "the error must never
// recommend an action that cannot be taken" requirement (round-6 B1).
// model.truncatedError used to say "raise the stage budget or use a model
// with a larger output ceiling" -- and the first half was a dead end: no
// config field in this codebase raised the number this package actually
// sent (MaxOutput was a hardcoded provider constant, and harness.yaml's
// review.max_tokens, the one field a human would try, was read nowhere near
// here). This package has no idea whether a caller is even running inside
// the workflow engine, so it must not name a workflow-level remediation
// (review.max_tokens, harness.yaml) it cannot verify applies or exists --
// that is workflow.wrapTruncationGuidance's job, one layer up, where it IS
// reachable. This test pins truncatedError to naming only what is true and
// actionable at ITS layer: which model, which provider, and the exact
// budget that was hit.
func TestTruncatedErrorNamesOnlyReachableActions(t *testing.T) {
	err := truncatedError("anthropic", "claude-sonnet-5", 16384)
	msg := err.Error()

	for _, unreachable := range []string{"review.max_tokens", "harness.yaml", "raise the stage budget"} {
		if strings.Contains(msg, unreachable) {
			t.Errorf("truncatedError names %q, which this package cannot verify is reachable "+
				"(that is workflow.wrapTruncationGuidance's job, one layer up): %q", unreachable, msg)
		}
	}
	for _, fact := range []string{"anthropic", "claude-sonnet-5", "16384"} {
		if !strings.Contains(msg, fact) {
			t.Errorf("truncatedError does not name %q, a fact this layer does know: %q", fact, msg)
		}
	}
}

// TestProviderErrorBodiesAreClassified feeds recorded provider bodies through
// every hosted adapter's error path and checks the shown message is short,
// classified and carries a fix hint -- never the raw JSON.
func TestProviderErrorBodiesAreClassified(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		kind     ErrorKind
		contains []string
	}{
		{"anthropic credit", 400,
			`{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API. Please go to Plans & Billing to upgrade or purchase credits."}}`,
			ErrKindBilling, []string{"Anthropic says the account is out of credit", "idea setup model set"}},
		{"openai quota", 429,
			`{"error":{"message":"You exceeded your current quota, please check your plan and billing details.","type":"insufficient_quota","code":"insufficient_quota"}}`,
			ErrKindBilling, []string{"OpenAI says the account is out of credit"}},
		{"openai bad key", 401,
			`{"error":{"message":"Incorrect API key provided.","type":"invalid_request_error","code":"invalid_api_key"}}`,
			ErrKindAuth, []string{"OpenAI rejected the API key", "Incorrect API key provided"}},
		{"anthropic revoked key", 401,
			`{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`,
			ErrKindAuth, []string{"Anthropic rejected the API key"}},
		{"gemini bad key", 400,
			`{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT"}}`,
			ErrKindAuth, []string{"Gemini rejected the API key"}},
		{"gemini forbidden", 403,
			`{"error":{"code":403,"message":"Method doesn't allow unregistered callers.","status":"PERMISSION_DENIED"}}`,
			ErrKindAuth, []string{"Gemini rejected the API key"}},
		{"anthropic rate limit", 429,
			`{"type":"error","error":{"type":"rate_limit_error","message":"Number of request tokens has exceeded your per-minute rate limit"}}`,
			ErrKindRate, []string{"Anthropic is rate-limiting"}},
		{"gemini model missing", 404,
			`{"error":{"code":404,"message":"models/gemini-9 is not found for API version v1beta","status":"NOT_FOUND"}}`,
			ErrKindNotFound, []string{`model "m-1" not found`, "models/gemini-9 is not found"}},
		{"plain 500", 500, `{"error":{"message":"overloaded"}}`, ErrKindOther, []string{"status 500: overloaded"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			provider := strings.Fields(c.name)[0]
			pe := classifyProviderError(provider, "m-1", c.status, scrubForLog(c.body))
			if pe.Kind != c.kind {
				t.Fatalf("kind = %s, want %s (%v)", pe.Kind, c.kind, pe)
			}
			msg := pe.Error()
			for _, want := range c.contains {
				if !strings.Contains(msg, want) {
					t.Errorf("message %q missing %q", msg, want)
				}
			}
			if strings.Contains(msg, `{"`) || strings.Contains(msg, "invalid_request_error") {
				t.Errorf("message shows raw JSON: %s", msg)
			}
			if len(msg) > 700 {
				t.Errorf("message is %d bytes, want it short", len(msg))
			}
			if c.kind == ErrKindBilling && !strings.Contains(pe.Raw, "billing") && !strings.Contains(pe.Raw, "credit") && !strings.Contains(pe.Raw, "quota") {
				t.Errorf("raw text not preserved for logs: %q", pe.Raw)
			}
		})
	}
}
