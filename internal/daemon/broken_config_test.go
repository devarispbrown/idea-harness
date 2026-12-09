package daemon

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// A hand edit that breaks harness.yaml is not silently ignored: reads keep
// working on the previous config, but initiative work is refused with 422
// until the file loads again (UX pass 2026-12: the old config kept running,
// so a requested prd_gate was skipped and the run merged).
func TestBrokenHarnessYAMLRefusesNewWork(t *testing.T) {
	rt, ts, token := newTestServer(t)
	projectID, iniID := newTestProjectInitiative(t, rt, ts, token)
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

	base := ts.URL + "/api/v1/projects/" + projectID + "/initiatives/" + iniID
	r := doReq(t, http.MethodPost, base+"/advance", token, "", `{}`)
	body, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(body), "no longer loads") || strings.Contains(string(body), pr.rootPath) {
		t.Fatalf("advance with a broken harness.yaml = %d %s", r.StatusCode, body)
	}
	if g := doReq(t, http.MethodGet, base, token, "", ""); g.StatusCode != http.StatusOK {
		t.Fatalf("a read with a broken harness.yaml = %d, want 200", g.StatusCode)
	}

	write(good, time.Now().Add(2*time.Hour))
	r = doReq(t, http.MethodPost, base+"/advance", token, "", `{}`)
	body, _ = io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode == http.StatusUnprocessableEntity {
		t.Fatalf("advance after the fix is still refused: %s", body)
	}
}
