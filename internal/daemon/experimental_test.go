package daemon

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

type experimentalBody struct {
	Flags   map[string]bool `json:"flags"`
	InUse   []string        `json:"in_use"`
	Enabled map[string]bool `json:"enabled"`
}

func getExperimentalBody(t *testing.T, base, token, projectID string) experimentalBody {
	t.Helper()
	resp := doReq(t, "GET", base+"/api/v1/projects/"+projectID+"/experimental", token, "", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET experimental: %d %s", resp.StatusCode, b)
	}
	var out experimentalBody
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestExperimentalEndpoint: a fresh project has every deferred feature off, and
// using one (here, minting a capture token) turns it on without a flag and says
// so in in_use, so the UI keeps the user's data visible. The feature's own
// endpoint answered all along.
func TestExperimentalEndpoint(t *testing.T) {
	_, ts, token, projectID := newIntegrationServer(t, "", "", nil)

	before := getExperimentalBody(t, ts.URL, token, projectID)
	if len(before.InUse) != 0 {
		t.Fatalf("a fresh project uses nothing: %+v", before)
	}
	for _, name := range []string{"outcomes", "channels", "capture", "remote", "pairing", "automations", "openhands"} {
		on, present := before.Enabled[name]
		if !present || on {
			t.Errorf("%s: enabled = %v (present %v), want an explicit false", name, on, present)
		}
		if _, present := before.Flags[name]; !present {
			t.Errorf("%s missing from flags", name)
		}
	}
	// The API stays open while the feature is hidden.
	resp := doReq(t, "GET", ts.URL+"/api/v1/projects/"+projectID+"/capture-tokens", token, "", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("capture-tokens must answer while capture is off, got %d", resp.StatusCode)
	}

	resp = doReq(t, "POST", ts.URL+"/api/v1/projects/"+projectID+"/capture-tokens", token, "", `{"label":"x"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("mint: %d", resp.StatusCode)
	}

	after := getExperimentalBody(t, ts.URL, token, projectID)
	if !after.Enabled["capture"] || after.Flags["capture"] {
		t.Errorf("a token in use must enable capture without setting the flag: %+v", after)
	}
	if len(after.InUse) != 1 || after.InUse[0] != "capture" {
		t.Errorf("in_use = %v, want [capture]", after.InUse)
	}
}
