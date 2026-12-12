package daemon

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// POST …/verify decodes strictly: a misspelled field used to fall through to
// the bare gate run, answer 200 and record nothing (UX pass 2026-12, F7).
func TestVerifyRefusesAnUnknownField(t *testing.T) {
	rt, ts, token := newTestServer(t)
	projectID, iniID := newTestProjectInitiative(t, rt, ts, token)
	resp := doReq(t, http.MethodPost, ts.URL+"/api/v1/projects/"+projectID+"/initiatives/"+iniID+"/verify",
		token, "", `{"requirment":"REQ-1","pass":true}`)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), `unknown field \"requirment\"`) {
		t.Fatalf("verify with a typo = %d %s; want 400 naming the field", resp.StatusCode, body)
	}
}

// approve-plan at a PRD stop names the PRD commands, not `idea reject PLAN`
// (UX pass 2026-12, F6).
func TestApprovePlanAtAPRDStopNamesThePRD(t *testing.T) {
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
	if err := pr.db.NeedsHumanJudgment(t.Context(), created.ID, domain.JudgmentPRDGate, "orchestrator"); err != nil {
		t.Fatal(err)
	}
	r := doReq(t, http.MethodPost, ts.URL+"/api/v1/projects/"+projectID+"/initiatives/"+created.ID+"/approve-plan", token, "", `{}`)
	defer r.Body.Close()
	body, _ := io.ReadAll(r.Body)
	if r.StatusCode != http.StatusConflict || !strings.Contains(string(body), "idea approve PRD") || strings.Contains(string(body), "reject PLAN") {
		t.Fatalf("approve-plan at prd_gate = %d %s", r.StatusCode, body)
	}
}
