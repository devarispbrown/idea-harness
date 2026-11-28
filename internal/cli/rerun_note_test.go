package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestExecuteSendsNote pins D-a: `idea execute --note` puts the note in the
// POST body; without the flag, no body is sent at all (not `{"note":""}`),
// matching the endpoint's lenient decode.
func TestExecuteSendsNote(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	var bodies []string
	f.mux.HandleFunc("POST /api/v1/projects/{projectId}/initiatives/{id}/execute",
		func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(raw))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"operation_id": "", "executor_kind": "internal"})
		})

	if _, _, err := run(t, "execute", "--note", "add a rate limit header"); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 1 {
		t.Fatalf("got %d execute requests, want 1", len(bodies))
	}
	if !strings.Contains(bodies[0], `"note":"add a rate limit header"`) {
		t.Fatalf("execute body = %q, want it to carry the note", bodies[0])
	}

	if _, _, err := run(t, "execute"); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 {
		t.Fatalf("got %d execute requests, want 2", len(bodies))
	}
	if bodies[1] != "" {
		t.Fatalf("execute with no --note sent a body: %q, want none", bodies[1])
	}
}

// TestRetrySendsNote pins D-a for `idea retry --note`.
func TestRetrySendsNote(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	f.providers = cliProvidersView{DefaultModel: "openai/gpt-5"}
	var bodies []string
	f.mux.HandleFunc("POST /api/v1/projects/{projectId}/initiatives/{id}/retry",
		func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(raw))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"operation_id": ""})
		})

	if _, _, err := run(t, "retry", "--note", "try a smaller diff this time"); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 1 {
		t.Fatalf("got %d retry requests, want 1", len(bodies))
	}
	if !strings.Contains(bodies[0], `"note":"try a smaller diff this time"`) {
		t.Fatalf("retry body = %q, want it to carry the note", bodies[0])
	}
	if !strings.Contains(bodies[0], `"model":"openai/gpt-5"`) {
		t.Fatalf("retry body = %q, want the default model", bodies[0])
	}
}

// TestVerifyConfirmPassingTestsFlag pins the CLI's --confirm-passing-tests.
func TestVerifyConfirmPassingTestsFlag(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()

	if _, _, err := run(t, "verify", "--confirm-passing-tests"); err != nil {
		t.Fatal(err)
	}
	if len(f.verifyBodies) != 1 {
		t.Fatalf("got %d verify requests, want 1", len(f.verifyBodies))
	}
	if !strings.Contains(f.verifyBodies[0], `"confirm_passing_tests":true`) {
		t.Fatalf("verify body = %q, want confirm_passing_tests", f.verifyBodies[0])
	}
}

// TestRunNoteRidesFirstExecute pins `idea run --note`: with autopilot off, the
// note goes in the body of the first execute the loop starts.
func TestRunNoteRidesFirstExecute(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	var bodies []string
	f.mux.HandleFunc("GET /api/v1/projects/{projectId}/initiatives/{id}/autopilot",
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"state": "off"})
		})
	f.mux.HandleFunc("GET /api/v1/projects/{projectId}/initiatives/{id}/next",
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"action": "execute"})
		})
	f.mux.HandleFunc("POST /api/v1/projects/{projectId}/initiatives/{id}/execute",
		func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(raw))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"operation_id": "", "executor_kind": "internal"})
		})
	if _, _, err := run(t, "run", "--note", "keep the diff small"); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 1 || !strings.Contains(bodies[0], `"note":"keep the diff small"`) {
		t.Fatalf("execute bodies = %q, want one carrying the note", bodies)
	}
	if _, _, err := run(t, "run", "--model", "x/y"); err == nil {
		t.Fatal("--model without --retry must be a usage error")
	}
}

// runNoteDaemon is a fake daemon whose autopilot state and next action are
// fixed, and which counts the execute and advance requests it gets.
func runNoteDaemon(t *testing.T, apState, nextAction string) (execs, advances *int) {
	t.Helper()
	f := newFakeDaemon(t)
	f.seedInitiative()
	execs, advances = new(int), new(int)
	f.mux.HandleFunc("GET /api/v1/projects/{projectId}/initiatives/{id}/autopilot",
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"state": apState})
		})
	f.mux.HandleFunc("GET /api/v1/projects/{projectId}/initiatives/{id}/next",
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"action": nextAction})
		})
	f.mux.HandleFunc("POST /api/v1/projects/{projectId}/initiatives/{id}/execute",
		func(w http.ResponseWriter, r *http.Request) {
			*execs++
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"operation_id": "", "executor_kind": "internal"})
		})
	f.mux.HandleFunc("POST /api/v1/projects/{projectId}/initiatives/{id}/advance",
		func(w http.ResponseWriter, r *http.Request) {
			*advances++
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"operation_id": ""})
		})
	return execs, advances
}

// TestRunNoteRefusedUnderAutopilot: the driver starts the tasks, so a note on
// `idea run` would be dropped; it is refused and nothing runs.
func TestRunNoteRefusedUnderAutopilot(t *testing.T) {
	execs, advances := runNoteDaemon(t, "running", "execute")
	_, _, err := run(t, "run", "--note", "keep it small")
	if err == nil || !strings.Contains(err.Error(), "idea steer current") {
		t.Fatalf("err = %v, want a refusal naming idea steer current", err)
	}
	if *execs != 0 || *advances != 0 {
		t.Fatalf("a refused run started work: %d execute, %d advance", *execs, *advances)
	}
}

// TestRunNoteRefusedWhenNextStepIsNotATask: with autopilot off and the next
// step an advance, the note has nowhere to go; refuse it rather than drop it.
func TestRunNoteRefusedWhenNextStepIsNotATask(t *testing.T) {
	execs, advances := runNoteDaemon(t, "off", "advance")
	_, _, err := run(t, "run", "--note", "keep it small")
	if err == nil || !strings.Contains(err.Error(), `"advance"`) || !strings.Contains(err.Error(), "--until-done") {
		t.Fatalf("err = %v, want a refusal that names the advance step and --until-done", err)
	}
	if *execs != 0 || *advances != 0 {
		t.Fatalf("a refused run started work: %d execute, %d advance", *execs, *advances)
	}
}

// TestRunNoteUntilDoneRefusedAtAPersonStep: --until-done cannot reach a task
// when the next step waits for a person.
func TestRunNoteUntilDoneRefusedAtAPersonStep(t *testing.T) {
	execs, _ := runNoteDaemon(t, "off", "approve_prd")
	_, _, err := run(t, "run", "--until-done", "--note", "keep it small")
	if err == nil || !strings.Contains(err.Error(), "waits for you") {
		t.Fatalf("err = %v, want a refusal that says the step waits for you", err)
	}
	if *execs != 0 {
		t.Fatalf("a refused run started %d execute(s)", *execs)
	}
}
