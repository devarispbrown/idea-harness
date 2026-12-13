package daemon

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestRemediesInPairsCLIWithHTTP(t *testing.T) {
	got := remediesIn("waiting on plan_dependencies, which only `idea reject PLAN` resolves; `idea inbox` lists it; `idea release approve --pr 3` merges; `idea nonsense` is unknown")
	want := map[string]string{
		"idea reject PLAN":            "POST /api/v1/projects/{projectId}/initiatives/{id}/revise-plan",
		"idea inbox":                  "GET /api/v1/projects/{projectId}/inbox",
		"idea release approve --pr 3": "POST /api/v1/projects/{projectId}/initiatives/{id}/release/approve",
	}
	if len(got) != len(want) {
		t.Fatalf("remedies = %+v, want %d", got, len(want))
	}
	for _, r := range got {
		if want[r.CLI] != r.API {
			t.Errorf("remedy %+v, want api %q", r, want[r.CLI])
		}
	}
}

func TestPreconditionBodyCarriesRemedies(t *testing.T) {
	s := &Server{}
	rec := httptest.NewRecorder()
	s.writeErr(rec, 400, preconditionf("no plan to approve; `idea approve PRD` approves the PRD"))
	if rec.Code != 409 {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	var body struct {
		Error    string   `json:"error"`
		Remedies []Remedy `json:"remedies"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Remedies) != 1 || body.Remedies[0].API != "POST /api/v1/projects/{projectId}/initiatives/{id}/approve" {
		t.Fatalf("remedies = %+v", body.Remedies)
	}

	// A message that names no command stays the plain shape.
	rec = httptest.NewRecorder()
	s.writeErr(rec, 400, preconditionf("initiative is already running"))
	if got := rec.Body.String(); got != "{\"error\":\"initiative is already running\"}\n" {
		t.Fatalf("plain body = %q", got)
	}
}
