package model

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// TestOllamaListSkipsEmbeddingModels: an embedding-only model (nomic-embed-text)
// cannot answer a chat or coding call, so it is not offered as a model. A model
// whose capabilities Ollama does not report, or whose /api/show fails, stays.
func TestOllamaListSkipsEmbeddingModels(t *testing.T) {
	caps := map[string][]string{
		"qwen4:35b":               {"completion", "tools", "thinking"},
		"nomic-embed-text:latest": {"embedding"},
		"old-ollama:7b":           nil, // an older Ollama reports no capabilities
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"qwen4:35b"},{"name":"nomic-embed-text:latest"},{"name":"old-ollama:7b"},{"name":"broken:1b"}]}`))
		case "/api/show":
			var req struct{ Model string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			c, ok := caps[req.Model]
			if !ok {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"capabilities": c})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	got, err := NewOllama(srv.URL + "/v1").ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"qwen4:35b", "old-ollama:7b", "broken:1b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListModels = %v, want %v", got, want)
	}
}

// A call to a local model may run far longer than a hosted API's.
func TestLocalModelCallsGetALongerTimeout(t *testing.T) {
	if got := NewOllama("").client.Timeout; got != localCallTimeout {
		t.Errorf("ollama call timeout = %s, want %s", got, localCallTimeout)
	}
	if got := NewOpenAICompat("lmstudio", "", "http://127.0.0.1:1234/v1").client.Timeout; got != localCallTimeout {
		t.Errorf("loopback call timeout = %s, want %s", got, localCallTimeout)
	}
	if got := NewAnthropic("k", "http://127.0.0.1:4000/v1").client.Timeout; got != localCallTimeout {
		t.Errorf("loopback anthropic-type call timeout = %s, want %s", got, localCallTimeout)
	}
	if got := NewOpenAI("k", "").client.Timeout; got != hostedCallTimeout {
		t.Errorf("hosted call timeout = %s, want %s", got, hostedCallTimeout)
	}
}
