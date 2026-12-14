package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// The package's doctor tests name real providers; none may reach one.
func init() {
	doctorProbe = func(context.Context, config.HarnessConfig, map[string]string) []probeResult { return nil }
}

func probeServer(t *testing.T, status int, body string) (*httptest.Server, *int) {
	t.Helper()
	calls := 0
	paths := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/models") {
			paths++ // anything but GET /models would be a billed or unknown call
			t.Errorf("probe made %s %s; only GET /models is allowed", r.Method, r.URL.Path)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func probeHarness(base, typ string) config.HarnessConfig {
	return config.HarnessConfig{
		DefaultModel: "acme/m1",
		Providers: map[string]config.ProviderConfig{
			"acme": {Type: config.ProviderType(typ), BaseURL: base, APIKeyEnv: "ACME_PROBE_KEY"},
		},
	}
}

func TestDoctorProbeReportsRefusedKeyAndNeverBills(t *testing.T) {
	t.Setenv("ACME_PROBE_KEY", "k-test")
	for _, c := range []struct {
		typ, body string
		status    int
		want      probeState
		text      string
	}{
		{"anthropic", `{"data":[{"id":"claude-x"}]}`, 200, probeAccepted, ""},
		{"anthropic", `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`, 401, probeRejected, "rejected the API key"},
		{"openai", `{"error":{"message":"Incorrect API key provided.","code":"invalid_api_key"}}`, 401, probeRejected, "rejected the API key"},
		{"gemini", `{"error":{"code":400,"message":"API key not valid. Please pass a valid API key."}}`, 400, probeRejected, "rejected the API key"},
		{"openai", `not found`, 404, probeNotVerified, "no model list"},
		{"openai", `oops`, 500, probeNotVerified, "status 500"},
	} {
		srv, _ := probeServer(t, c.status, c.body)
		got := probeProviderKeys(context.Background(), probeHarness(srv.URL, c.typ), nil)
		if len(got) != 1 || got[0].State != c.want {
			t.Fatalf("%s/%d: got %+v, want state %v", c.typ, c.status, got, c.want)
		}
		if !strings.Contains(got[0].Detail, c.text) {
			t.Errorf("%s/%d: detail %q missing %q", c.typ, c.status, got[0].Detail, c.text)
		}
	}
}

func TestDoctorProbeSkipsWhatItCannotCheck(t *testing.T) {
	// No key: nothing is sent anywhere.
	t.Setenv("ACME_PROBE_KEY", "")
	srv, calls := probeServer(t, 200, `{}`)
	got := probeProviderKeys(context.Background(), probeHarness(srv.URL, "openai"), nil)
	if len(got) != 1 || got[0].State != probeNotApplicable || *calls != 0 {
		t.Fatalf("keyless probe = %+v, calls=%d", got, *calls)
	}
	// A keyless local provider (ollama) has nothing to verify.
	got = probeProviderKeys(context.Background(), config.HarnessConfig{DefaultModel: "ollama/qwen"}, nil)
	if len(got) != 1 || got[0].State != probeNotApplicable {
		t.Fatalf("ollama probe = %+v", got)
	}
}

func TestRenderProbesFailsOnARefusedKeyOnly(t *testing.T) {
	var out bytes.Buffer
	err := renderProbes([]probeResult{
		{Provider: "a", Field: "default_model", State: probeAccepted},
		{Provider: "b", Field: "executor.model", State: probeNotVerified, Detail: "no answer"},
	}, &out)
	if err != nil || !strings.Contains(out.String(), "credit balance is not visible") || !strings.Contains(out.String(), "set, not verified") {
		t.Fatalf("err=%v out=%s", err, out.String())
	}
	err = renderProbes([]probeResult{{Provider: "a", Field: "default_model", State: probeRejected, Detail: "Anthropic rejected the API key"}}, &out)
	if err == nil {
		t.Fatal("a refused key must fail doctor")
	}
}
