package cli

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// `idea export` with no kind was the PRD; `show --export` keeps that.
func TestShowExportDefaultsToThePRD(t *testing.T) {
	f := newFakeDaemon(t)
	seedTwoInitiativesWithArtifacts(f)
	stdout, _, err := run(t, "show", "--export")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "NEW PRD content") {
		t.Errorf("show --export should print the PRD, got %q", stdout)
	}
	stdout, _, err = run(t, "show", "plan", "--export")
	if err != nil || !strings.Contains(stdout, "NEW PLAN content") {
		t.Errorf("show plan --export: %v %q", err, stdout)
	}
}

// A DEC- code is a decision whatever the answer says. "deferred" and "rejected"
// are dispositions, "accept" and "dispute" are assumption judgments, and all of
// them are also fine words to resolve a decision with.
func TestResolveDecisionWithADispositionWord(t *testing.T) {
	for _, word := range []string{"deferred", "rejected", "accept", "dispute"} {
		t.Run(word, func(t *testing.T) {
			f := newFakeDaemon(t)
			f.seedInitiative()
			f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/decisions", []map[string]any{
				{"id": "dec-uuid-1", "code": "DEC-1", "question": "Which db?", "status": "open"},
			})
			var body string
			f.mux.HandleFunc("POST /api/v1/projects/{projectId}/decisions/{id}/resolve", func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				body = string(raw)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{}`))
			})
			if _, _, err := run(t, "resolve", "DEC-1", word); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(body, `"`+word+`"`) {
				t.Errorf("DEC-1 was not resolved with %q: body %q, requests %v", word, body, f.requests)
			}
			if f.asked("/findings") || f.asked("/assertions") {
				t.Errorf("a decision code must never reach the finding or assumption paths: %v", f.requests)
			}
		})
	}
}

// An opaque finding id still reaches the disposition path, after the decision
// lookup comes up empty.
func TestResolveOpaqueFindingStillDispositions(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/decisions", []map[string]any{})
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/findings", []map[string]any{
		{"id": "ffff1111aaaa", "category": "scope", "finding": "x"},
	})
	f.json("POST /api/v1/projects/{projectId}/findings/{id}/disposition", map[string]any{})
	if _, _, err := run(t, "resolve", "ffff1111", "deferred"); err != nil {
		t.Fatal(err)
	}
	if !f.asked("/findings/ffff1111aaaa/disposition") {
		t.Errorf("finding not dispositioned: %v", f.requests)
	}
}
