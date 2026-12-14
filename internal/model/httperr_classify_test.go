package model

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

// A real Gemini free-tier 429: the prose talks about quota and billing, but it
// is a rate limit that clears. It must be classified rate (retried), not billing.
func TestGeminiFreeTier429IsARateLimitNotBilling(t *testing.T) {
	body := `{"error":{"code":429,"message":"You exceeded your current quota, please check your plan and billing details. For more information on this error, head to: https://ai.google.dev/gemini-api/docs/rate-limits.","status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.QuotaFailure"}]}}`
	pe := classifyProviderError("gemini", "gemini-x", 429, scrubForLog(body))
	if pe.Kind != ErrKindRate {
		t.Fatalf("kind = %s, want rate", pe.Kind)
	}
	if strings.Contains(pe.Error(), "add credit") || strings.Contains(pe.Error(), "out of credit") {
		t.Errorf("wrong hint for a rate limit: %s", pe.Error())
	}
	if !strings.Contains(pe.Error(), "exceeded your current quota") {
		t.Errorf("the provider's own text is dropped: %s", pe.Error())
	}
}

func TestRetryAfterIsKept(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "17")
		w.WriteHeader(429)
		_, _ = w.Write([]byte(`{"error":{"message":"Rate limit reached","type":"requests"}}`))
	}))
	defer srv.Close()
	_, err := NewOpenAI("k", srv.URL).Complete(t.Context(), req())
	if err == nil || !strings.Contains(err.Error(), "retry after 17s") || !strings.Contains(err.Error(), "Rate limit reached") {
		t.Fatalf("err = %v", err)
	}
}

func TestForbiddenHTMLPageIsNotAKeyVerdict(t *testing.T) {
	pe := classifyProviderError("anthropic", "", 403, scrubForLog(`<html><body>Access denied by corporate proxy</body></html>`))
	if pe.Kind != ErrKindUnverified || !strings.Contains(pe.Error(), "could not verify") {
		t.Fatalf("kind=%s msg=%s", pe.Kind, pe.Error())
	}
	// The provider's own JSON 403 is still a key verdict.
	pe = classifyProviderError("gemini", "", 403, `{"error":{"code":403,"message":"denied","status":"PERMISSION_DENIED"}}`)
	if pe.Kind != ErrKindAuth {
		t.Fatalf("kind=%s", pe.Kind)
	}
}

func TestKeyEmbeddedInJSONIsRedactedAndStillParses(t *testing.T) {
	body := `{"error":{"message":"bad key","echo":"sk-ant-api03-AbCdEfGh1234567890XyZwVuTsRqPoNm"}}`
	scrubbed := scrubForLog(body)
	if strings.Contains(scrubbed, "AbCdEfGh1234567890") {
		t.Fatalf("key survived: %s", scrubbed)
	}
	if f, ok := extractProviderError(scrubbed); !ok || f.message != "bad key" {
		t.Fatalf("redaction broke the JSON: %q", scrubbed)
	}
}

func TestLongMessageIsCutOnARuneBoundary(t *testing.T) {
	msg := strings.Repeat("é", 400) // two bytes each
	pe := classifyProviderError("openai", "", 500, `{"error":{"message":"`+msg+`"}}`)
	if !utf8.ValidString(pe.Message) || len(pe.Message) > maxParsedMessage+len("…") {
		t.Fatalf("message not safely truncated: %d bytes, valid=%v", len(pe.Message), utf8.ValidString(pe.Message))
	}
}

func TestUnparseableBodyStillGivesAShortMessage(t *testing.T) {
	broken := `{"error":{"message":"short reason","detail": [unterminated`
	pe := classifyProviderError("openai", "", 500, scrubForLog(broken))
	if pe.Message != "short reason" {
		t.Fatalf("message = %q", pe.Message)
	}
}
