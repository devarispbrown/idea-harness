package daemon

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// CHG-n repeats per initiative. A reference that names two change sets is a
// 409 listing them, not a 404 (UX pass 2026-12: clients read the 404 as "no
// such change set").
func TestAmbiguousChangeSetRefIs409(t *testing.T) {
	rt, ts, token := newTestServer(t)
	projectID, pr := newDemoSteeredProject(t, rt, ts, token, "")
	for _, title := range []string{"one", "two"} {
		ini := &domain.Initiative{Title: title, Description: title}
		if err := pr.db.CreateInitiative(t.Context(), ini); err != nil {
			t.Fatal(err)
		}
		if err := pr.db.CreateChangeSet(t.Context(), &domain.ChangeSet{InitiativeID: ini.ID}); err != nil {
			t.Fatal(err)
		}
	}
	r := doReq(t, http.MethodGet, ts.URL+"/api/v1/projects/"+projectID+"/change-sets/CHG-1", token, "", "")
	body, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != http.StatusConflict || !strings.Contains(string(body), "ambiguous") {
		t.Fatalf("GET an ambiguous CHG-1 = %d %s, want 409", r.StatusCode, body)
	}
}

// POST /projects refuses a relative root_path, one it cannot create, and a
// malformed body, each with its own 400 (UX pass 2026-12: a 500, a project
// under the daemon's cwd, and "root_path is required").
func TestCreateProjectRefusesBadPaths(t *testing.T) {
	_, ts, token := newTestServer(t)
	blocker := t.TempDir() + "/file"
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for body, want := range map[string]string{
		`{"root_path":"relative/x"}`:          "absolute",
		`{"root_path":"` + blocker + `/sub"}`: "cannot be created",
		`{"root_path":`:                       "invalid body",
	} {
		r := doReq(t, http.MethodPost, ts.URL+"/api/v1/projects", token, "", body)
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest || !strings.Contains(string(b), want) {
			t.Errorf("POST %s = %d %s, want 400 %q", body, r.StatusCode, b, want)
		}
	}
}
