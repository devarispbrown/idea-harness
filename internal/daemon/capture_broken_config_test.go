package daemon

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// Capture names its project by token, so configGuard (which matches on the
// path) never saw it: with a harness.yaml that does not load it still created
// initiatives. It is refused like POST /initiatives, and works again once the
// file loads.
func TestCaptureRefusedWhileHarnessYAMLIsBroken(t *testing.T) {
	rt, ts, token, projectID := newIntegrationServer(t, "", "", nil)
	resp := doReq(t, "POST", ts.URL+"/api/v1/projects/"+projectID+"/capture-tokens", token, "", `{"label":"phone"}`)
	var minted struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&minted)
	resp.Body.Close()
	if minted.Token == "" {
		t.Fatal("mint returned no token")
	}
	capture := func() (int, string) {
		req, _ := http.NewRequest("POST", ts.URL+"/api/v1/capture",
			strings.NewReader(`{"token":"`+minted.Token+`","brief":"A recipe sharing app"}`))
		req.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}

	pr, err := rt.EnsureProject(t.Context(), projectID)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(pr.rootPath, config.Dir, "harness.yaml")
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write := func(b []byte, at time.Time) {
		t.Helper()
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	write(append(append([]byte{}, good...), []byte("\nbogus_key: 1\n")...), time.Now().Add(time.Hour))

	if code, body := capture(); code != http.StatusUnprocessableEntity || !strings.Contains(body, "no longer loads") || strings.Contains(body, pr.rootPath) {
		t.Fatalf("capture with a broken harness.yaml = %d %s", code, body)
	}
	inis, err := pr.db.ListInitiatives(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(inis) != 0 {
		t.Fatalf("the refused capture still created %d initiative(s)", len(inis))
	}

	write(good, time.Now().Add(2*time.Hour))
	if code, body := capture(); code != http.StatusCreated {
		t.Fatalf("capture after the fix = %d %s", code, body)
	}
}
