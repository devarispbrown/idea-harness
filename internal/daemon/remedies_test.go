package daemon

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestRemedyFollowedLiterallyIsExact(t *testing.T) {
	cases := []struct {
		cmd    string
		method string
		path   string
		body   string // JSON, "" for none
	}{
		{"idea reject PLAN", "POST", "/api/v1/projects/{projectId}/initiatives/{initiativeId}/revise-plan", ""},
		{"idea inbox", "GET", "/api/v1/projects/{projectId}/inbox", ""},
		// The change set is the one the command names, not the request's id,
		// and the verdict is the API's word.
		{"idea review CHG-3 rerun", "POST", "/api/v1/projects/{projectId}/change-sets/CHG-3/review", `{"verdict":"rerun"}`},
		{"idea review CHG-3 approve", "POST", "/api/v1/projects/{projectId}/change-sets/CHG-3/review", `{"verdict":"approved"}`},
		// Without --pr the call merges; with it, opens a pull request.
		{"idea release approve", "POST", "/api/v1/projects/{projectId}/initiatives/{initiativeId}/release/approve", `{"pr":false}`},
		{"idea release approve --pr", "POST", "/api/v1/projects/{projectId}/initiatives/{initiativeId}/release/approve", `{"pr":true}`},
	}
	for _, c := range cases {
		got := remedyFor(c.cmd)
		if got == nil || got.Method != c.method || got.Path != c.path {
			t.Errorf("%q = %+v", c.cmd, got)
			continue
		}
		b := ""
		if got.Body != nil {
			raw, _ := json.Marshal(got.Body)
			b = string(raw)
		}
		if b != c.body {
			t.Errorf("%q body = %s, want %s", c.cmd, b, c.body)
		}
	}
}

// A command whose flags or arguments change the call in a way the table cannot
// express gets no API remedy at all: a wrong call is worse than none.
func TestRemedyOmittedWhenNotExact(t *testing.T) {
	for _, cmd := range []string{
		"idea verify REQ-1 --fail",
		"idea verify --pass",
		"idea approve CHG-3 --accept-findings",
		"idea release approve --pr 3",
		"idea reject PLAN --note x",
		"idea budget ini-1 --set <usd>",
		"idea review CHG-3 explode",
		"idea nonsense",
	} {
		if got := remedyFor(cmd); got != nil {
			t.Errorf("%q = %+v, want no API remedy", cmd, got)
		}
	}
	// The CLI text still comes through.
	r := remediesIn("run `idea approve CHG-3 --accept-findings` or `idea inbox`")
	if len(r) != 2 || r[0].API != nil || r[1].API == nil {
		t.Fatalf("remediesIn = %+v", r)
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
	if len(body.Remedies) != 1 || body.Remedies[0].API == nil || body.Remedies[0].API.Path != "/api/v1/projects/{projectId}/initiatives/{initiativeId}/approve" {
		t.Fatalf("remedies = %+v", body.Remedies)
	}

	// A message that names no command stays the plain shape.
	rec = httptest.NewRecorder()
	s.writeErr(rec, 400, preconditionf("initiative is already running"))
	if got := rec.Body.String(); got != "{\"error\":\"initiative is already running\"}\n" {
		t.Fatalf("plain body = %q", got)
	}
}
