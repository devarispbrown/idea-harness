package daemon

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestGuidanceSaysAPersonRejectedTheChangeSet: after `idea reject CHG-n`,
// status blamed "a check or the review found a problem it would not pass",
// which is false when a person made the call.
func TestGuidanceSaysAPersonRejectedTheChangeSet(t *testing.T) {
	rt, ts, token := newTestServer(t)
	projectID, iniID, csID := reviewRequiredChangeSet(t, rt, ts, token)

	resp := doReq(t, http.MethodPost, ts.URL+"/api/v1/projects/"+projectID+"/change-sets/"+csID+"/review", token, "",
		`{"verdict":"rejected","note":"wrong approach"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reject: status %d (%s)", resp.StatusCode, errorBody(t, resp))
	}
	resp.Body.Close()

	resp = doReq(t, http.MethodGet, ts.URL+"/api/v1/projects/"+projectID+"/initiatives/"+iniID+"/guidance", token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("guidance: %d", resp.StatusCode)
	}
	var g struct {
		Why string `json:"why"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&g); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if strings.Contains(g.Why, "a check or the review found a problem") {
		t.Errorf("a person's rejection was blamed on a check or the review: %q", g.Why)
	}
	if !strings.Contains(g.Why, "rejected by a person") || !strings.Contains(g.Why, "wrong approach") {
		t.Errorf("guidance does not say a person rejected it, with their note: %q", g.Why)
	}
}
