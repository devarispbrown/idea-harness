package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A healthy daemon from another state directory holds the address. Every
// surface must say that, not "not running" and not "stop it".
func TestAnotherStateDirsDaemonIsNamedAsSuch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/health" {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()
	t.Setenv("IDEA_HARNESS_ADDR", strings.TrimPrefix(srv.URL, "http://"))
	t.Setenv("IDEA_HARNESS_STATE", t.TempDir()) // no token here: another state dir owns this daemon

	if healthy() {
		t.Skip("this state directory unexpectedly has a token for the stub")
	}
	if !anotherDaemonHolds() {
		t.Fatal("anotherDaemonHolds() = false for a healthy foreign daemon")
	}
	err := ensureDaemon()
	if err == nil || !strings.Contains(err.Error(), "not started from this state directory") || strings.Contains(err.Error(), "address already in use") {
		t.Fatalf("ensureDaemon err = %v", err)
	}
	var out strings.Builder
	err = runDaemon(cmdArgs{sub: "status"}, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "not started from this state directory") {
		t.Fatalf("daemon status err = %v", err)
	}
}
