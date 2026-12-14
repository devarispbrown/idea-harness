package daemon

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// PUT with a malformed address or a channel name is refused, not written.
func TestPutIntegrationValidatesAddressesAndChannels(t *testing.T) {
	_, ts, token, projectID := newIntegrationServer(t, "network: disabled\n", "", nil)
	base := ts.URL + "/api/v1/projects/" + projectID + "/integrations/"
	for name, body := range map[string]string{
		"email": `{"config":{"to":"not-an-email","from":"idea@example.com","smtp_host":"smtp.example.com"}}`,
		"slack": `{"config":{"channel":"#general"}}`,
	} {
		resp := doReq(t, http.MethodPut, base+name, token, "", body)
		var e map[string]string
		_ = json.NewDecoder(resp.Body).Decode(&e)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("PUT %s = %d %v, want 400", name, resp.StatusCode, e)
		}
	}
}

// An existing "#general" still loads; the status reports it as a problem.
func TestOldSlackChannelNameIsReportedNotFatal(t *testing.T) {
	_, ts, token, projectID := newIntegrationServer(t, "integrations:\n  slack:\n    channel: \"#general\"\n", "", nil)
	resp := doReq(t, http.MethodGet, ts.URL+"/api/v1/projects/"+projectID+"/integrations", token, "", "")
	var st struct {
		Integrations []IntegrationStatus `json:"integrations"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(st.Integrations) == 0 {
		t.Fatalf("status = %d %+v", resp.StatusCode, st)
	}
	found := false
	for _, p := range st.Integrations[0].Problems {
		if strings.Contains(p, "channel ID") {
			found = true
		}
	}
	if !found {
		t.Fatalf("slack problems = %v, want the channel-ID problem", st.Integrations[0].Problems)
	}
}
