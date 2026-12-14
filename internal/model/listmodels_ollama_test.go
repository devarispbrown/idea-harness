package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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

// TestOllamaShowCallsRunConcurrentlyAndBounded: capability lookups must not run
// one after another (the daemon's list deadline is short), and must not fan out
// without bound either.
func TestOllamaShowCallsRunConcurrentlyAndBounded(t *testing.T) {
	var cur, peak atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			var names []string
			for i := 0; i < 12; i++ {
				names = append(names, fmt.Sprintf(`{"name":"m%d"}`, i))
			}
			_, _ = w.Write([]byte(`{"models":[` + strings.Join(names, ",") + `]}`))
		case "/api/show":
			n := cur.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(30 * time.Millisecond)
			cur.Add(-1)
			_, _ = w.Write([]byte(`{"capabilities":["completion"]}`))
		}
	}))
	defer srv.Close()
	got, err := NewOllama(srv.URL + "/v1").ListModels(context.Background())
	if err != nil || len(got) != 12 {
		t.Fatalf("got %d models, err %v", len(got), err)
	}
	if p := peak.Load(); p < 2 || p > ollamaShowConcurrency {
		t.Fatalf("peak concurrent /api/show = %d, want 2..%d", p, ollamaShowConcurrency)
	}
}

// TestOllamaPartialListIsFlagged: when the deadline ends mid-filter the list
// comes back with ErrPartialList, which callers must not cache.
func TestOllamaPartialListIsFlagged(t *testing.T) {
	// One server per context: each cancels only its own, so no goroutine
	// reads a cancel func the test swaps under it (that race made the
	// Registry half flaky under load).
	cancellingServer := func(cancel context.CancelFunc) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/tags":
				_, _ = w.Write([]byte(`{"models":[{"name":"a"},{"name":"b"}]}`))
			case "/api/show":
				cancel() // the deadline fires while filtering
				http.Error(w, "gone", http.StatusInternalServerError)
			}
		}))
	}

	ctx, cancel := context.WithCancel(context.Background())
	srv := cancellingServer(cancel)
	defer srv.Close()
	got, err := NewOllama(srv.URL + "/v1").ListModels(ctx)
	if !errors.Is(err, ErrPartialList) || len(got) != 2 {
		t.Fatalf("got %v, %v; want both models and ErrPartialList", got, err)
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	srv2 := cancellingServer(cancel2)
	defer srv2.Close()
	r := NewRegistry("ollama")
	r.Add("ollama", NewOllama(srv2.URL+"/v1"))
	if _, err := r.ListModels(ctx2, "ollama"); !errors.Is(err, ErrPartialList) {
		t.Fatalf("Registry.ListModels err = %v, want ErrPartialList", err)
	}
}
