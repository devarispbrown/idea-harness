package daemon

import (
	"encoding/json"
	"net/http"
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
		if resp.StatusCode < 400 || resp.StatusCode >= 500 {
			t.Errorf("PUT %s = %d %v, want a 4xx refusal", name, resp.StatusCode, e)
		}
	}
}
