package daemon

import (
	"net/http"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// A captured draft is not "in progress": /next says start and the guidance
// names how to start it (UX pass 2026-12, a poller waited forever).
func TestDraftSaysStart(t *testing.T) {
	rt, ts, token := newTestServer(t)
	projectID, pr := newDemoSteeredProject(t, rt, ts, token, "")
	resp := doReq(t, http.MethodPost, ts.URL+"/api/v1/projects/"+projectID+"/initiatives",
		token, "", `{"title":"billing","description":"usage-based billing"}`)
	var created struct {
		ID          string `json:"initiative_id"`
		OperationID string `json:"operation_id"`
	}
	decode(t, resp, &created)
	waitForOperation(t, ts, token, created.OperationID)
	if err := pr.db.SetInitiativeStatus(t.Context(), created.ID, domain.InitiativeDraft, "orchestrator"); err != nil {
		t.Fatal(err)
	}
	base := ts.URL + "/api/v1/projects/" + projectID + "/initiatives/" + created.ID
	var next struct {
		Action string `json:"action"`
	}
	decode(t, doReq(t, http.MethodGet, base+"/next", token, "", ""), &next)
	if next.Action != "start" {
		t.Errorf("next for a draft = %q, want start", next.Action)
	}
	var g struct {
		Action string `json:"action"`
	}
	decode(t, doReq(t, http.MethodGet, base+"/guidance", token, "", ""), &g)
	if g.Action != "Start this captured idea" {
		t.Errorf("guidance for a draft = %q", g.Action)
	}
}
