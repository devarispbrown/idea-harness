package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

// A deterministic eval for the MCP tools, in the spirit of Anthropic's
// "Writing tools for agents": a table of agent tasks, each mapped to the tool
// and arguments a competent agent should pick, checked without any model in
// the loop. What is checked is what a model's choice depends on -- the tool
// exists, its description carries the words that make it the obvious pick, its
// arguments pass the schema -- and that every failure ends in a next step.

// listedTools returns the tools/list descriptors of an apply-tier server.
func listedTools(t *testing.T, s *mcpSession) map[string]map[string]any {
	t.Helper()
	res := s.request("tools/list", map[string]any{})["result"].(map[string]any)
	out := map[string]map[string]any{}
	for _, tl := range res["tools"].([]any) {
		m := tl.(map[string]any)
		out[m["name"].(string)] = m
	}
	return out
}

// Every tool says what it does, when to use it, and what comes back, and every
// argument says what it means.
func TestMCPToolDescriptionsAreComplete(t *testing.T) {
	for _, def := range mcpToolTable(mcpTierApply) {
		t.Run(def.Name, func(t *testing.T) {
			d := def.Description
			if !strings.Contains(d, "Use when") {
				t.Errorf("description lacks a \"Use when\" clause: %q", d)
			}
			if !strings.Contains(d, "Returns") {
				t.Errorf("description lacks a \"Returns\" clause: %q", d)
			}
			if _, ok := mcpToolHints[def.Name]; !ok {
				t.Errorf("no error next-step hint in mcpToolHints")
			}
			props, _ := def.InputSchema["properties"].(map[string]any)
			for name, p := range props {
				pm := p.(map[string]any)
				if desc, _ := pm["description"].(string); len(desc) < 20 {
					t.Errorf("argument %q has no real description: %q", name, desc)
				}
			}
			// A tool that takes response_format offers exactly the two values.
			if rf, ok := props["response_format"].(map[string]any); ok {
				if fmt.Sprint(rf["enum"]) != "[concise detailed]" {
					t.Errorf("response_format enum = %v", rf["enum"])
				}
			}
		})
	}
}

// Backward compatibility: the argument names that shipped before response_format
// are all still declared, with the same required set.
func TestMCPArgumentNamesAreBackwardCompatible(t *testing.T) {
	want := map[string][]string{
		"status": {"initiative"}, "next_step": {"initiative"}, "show_prd": {"kind", "initiative"},
		"list_tasks": {"initiative"}, "list_findings": {"initiative"}, "gaps": {"kind", "initiative"},
		"changed": {"initiative"}, "list_change_sets": {"initiative"}, "show_change_set": {"change_set"},
		"why": {"type", "ref", "initiative"}, "get_operation": {"operation_id"},
		"new_initiative": {"idea", "from"}, "answer_question": {"question", "answer", "initiative"},
		"resolve_decision":  {"decision", "resolution", "initiative"},
		"review_change_set": {"change_set", "verdict", "accept_findings"},
		"record_metric":     {"metric", "value", "note", "initiative"}, "verify": {"requirement", "initiative"},
		"apply_change_set": {"change_set"}, "revert_change_set": {"change_set"},
	}
	for _, def := range mcpToolTable(mcpTierApply) {
		props, _ := def.InputSchema["properties"].(map[string]any)
		for _, arg := range want[def.Name] {
			if _, ok := props[arg]; !ok {
				t.Errorf("%s lost argument %q", def.Name, arg)
			}
		}
	}
}

// agentTask is one row of the eval: what the agent is trying to do, the call a
// good agent makes, the daemon request that proves the call did the job, and
// the words that must be in the tool's description for the agent to find it.
type agentTask struct {
	task     string
	tool     string
	args     map[string]any
	wantReq  string   // substring of a daemon request the call must cause
	keywords []string // must appear in the tool's description
}

func TestMCPAgentTaskEval(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedMCP()
	f.seedTrace()
	s := startMCP(t, "--allow-apply")
	tools := listedTools(t, s)

	tasks := []agentTask{
		{"find out where the initiative stands", "status", nil, "/understanding", []string{"stands", "Start here"}},
		{"find out what to do next", "next_step", nil, "/next", []string{"next", "never runs"}},
		{"list initiatives to get an id", "list_initiatives", nil, "/initiatives", []string{"initiative id", "default"}},
		{"read the PRD before judging it", "show_prd", nil, "/artifacts/art-2/body", []string{"PRD", "requirements"}},
		{"read the execution plan", "show_prd", map[string]any{"kind": "execution_plan"}, "/artifacts", []string{"execution_plan"}},
		{"see the work breakdown", "list_tasks", nil, "/tasks", []string{"tasks", "TASK-n"}},
		{"see why a review failed", "list_findings", nil, "/findings", []string{"findings", "before review_change_set"}},
		{"see which decisions need an answer", "list_decisions", nil, "/decisions", []string{"decision", "option number"}},
		{"find questions awaiting a human", "list_questions", nil, "/questions", []string{"question", "ref"}},
		{"ask what is left across the initiative", "gaps", map[string]any{"kind": "unverified_requirement"}, "kind=unverified_requirement", []string{"what is left", "kind"}},
		{"find where a requirement came from", "why", map[string]any{"type": "requirement", "ref": "REQ-1"}, "/why?", []string{"provenance", "where did this come from"}},
		{"see what a requirement change would break", "impact", map[string]any{"type": "requirement", "ref": "REQ-1"}, "/impact?", []string{"depends", "invalidate"}},
		{"catch up after being away", "changed", nil, "/timeline", []string{"timeline", "away"}},
		{"find a change set to review", "list_change_sets", nil, "/change-sets", []string{"CHG-n", "await review"}},
		{"read what an agent changed", "show_change_set", map[string]any{"change_set": "CHG-1"}, "/change-sets/CHG-1/diff", []string{"diff", "before review_change_set"}},
		{"check on a background operation", "get_operation", map[string]any{"operation_id": "op-1"}, "/operations/op-1", []string{"operation_id", "poll"}},
		{"approve a change set the human accepted", "review_change_set", map[string]any{"change_set": "CHG-1", "verdict": "approve"}, "/change-sets/CHG-1/review", []string{"approve", "rerun", "accept_findings"}},
		{"answer a question the human answered", "answer_question", map[string]any{"question": "q-1", "answer": "yes"}, "/answer", []string{"human", "list_questions"}},
		{"choose option 2 of a decision", "resolve_decision", map[string]any{"decision": "DEC-1", "resolution": "2"}, "/decisions", []string{"option number", "list_decisions"}},
		{"check requirement coverage", "verify", nil, "/verify", []string{"coverage", "records no evidence"}},
		{"apply an approved change set", "apply_change_set", map[string]any{"change_set": "CHG-1"}, "/change-sets/CHG-1/apply", []string{"approved", "working tree"}},
		{"undo an applied change set", "revert_change_set", map[string]any{"change_set": "CHG-1"}, "/change-sets/CHG-1/revert", []string{"applied", "undone"}},
		{"start new work from an idea", "new_initiative", map[string]any{"idea": "Bill by usage"}, "POST /api/v1/projects/", []string{"operation_id", "list_initiatives"}},
	}
	// A route the seed does not serve is registered here so the call can land.
	f.json("POST /api/v1/projects/{projectId}/change-sets/{id}/apply", map[string]any{"operation_id": "op-9"})
	f.json("POST /api/v1/projects/{projectId}/change-sets/{id}/revert", map[string]any{"operation_id": "op-9"})
	f.json("POST /api/v1/projects/{projectId}/change-sets/{id}/review", map[string]any{})
	f.json("POST /api/v1/projects/{projectId}/initiatives", map[string]any{"initiative_id": "ini-2", "operation_id": "op-1"})
	f.json("GET /api/v1/operations/{id}", map[string]any{"status": "running", "type": "new_initiative"})
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/findings", []map[string]any{})
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/questions", []map[string]any{{"id": "q-1", "status": "open", "question": "Annual plans?"}})
	f.json("POST /api/v1/projects/{projectId}/questions/{id}/answer", map[string]any{})
	f.json("POST /api/v1/projects/{projectId}/initiatives/{id}/decisions/{d}/resolve", map[string]any{})

	covered := map[string]bool{}
	for _, tc := range tasks {
		t.Run(tc.task, func(t *testing.T) {
			desc, ok := tools[tc.tool]
			if !ok {
				t.Fatalf("tool %s is not listed", tc.tool)
			}
			d := strings.ToLower(desc["description"].(string))
			for _, k := range tc.keywords {
				if !strings.Contains(d, strings.ToLower(k)) {
					t.Errorf("description of %s lacks %q: %s", tc.tool, k, desc["description"])
				}
			}
			args := tc.args
			if args == nil {
				args = map[string]any{}
			}
			text, _, isErr := s.callTool(tc.tool, args)
			if strings.Contains(text, "invalid arguments") {
				t.Fatalf("schema refused the expected call %v: %s", args, text)
			}
			_ = isErr // a daemon-side refusal is covered elsewhere; the call shape is the subject here
			if !f.asked(tc.wantReq) {
				t.Errorf("%s %v caused no request containing %q; requests: %v", tc.tool, args, tc.wantReq, f.requests)
			}
		})
		covered[tc.tool] = true
	}
	// The table must not silently stop covering a tool that exists.
	for name := range tools {
		switch name {
		case "list_objectives", "list_metrics", "record_metric", "trace":
			continue // outcomes tools and trace (a superset of why+impact) are exercised in their own tests
		}
		if !covered[name] {
			t.Errorf("tool %s has no row in the agent-task eval", name)
		}
	}
}

// Every error path ends in a "Next:" step -- a daemon refusal, a reference that
// does not resolve, a missing route, a server fault -- for every tool.
func TestMCPEveryToolErrorHasANextStep(t *testing.T) {
	// A project exists but the daemon knows nothing else: lookups 404, POSTs
	// are refused. initiative "ini-nope" never resolves.
	f := newFakeDaemon(t)
	f.seedInitiative()
	s := startMCP(t, "--allow-apply")

	calls := map[string]map[string]any{
		"status":            {"initiative": "ini-nope"},
		"next_step":         {"initiative": "ini-nope"},
		"show_prd":          {"initiative": "ini-nope"},
		"list_tasks":        {"initiative": "ini-nope"},
		"list_findings":     {"initiative": "ini-nope"},
		"list_questions":    {"initiative": "ini-nope"},
		"list_decisions":    {"initiative": "ini-nope"},
		"why":               {"type": "requirement", "ref": "REQ-99"},
		"impact":            {"type": "requirement", "ref": "REQ-99"},
		"trace":             {"type": "requirement", "ref": "REQ-99"},
		"gaps":              {"initiative": "ini-nope"},
		"changed":           {"initiative": "ini-nope"},
		"list_change_sets":  {"initiative": "ini-nope"},
		"show_change_set":   {"change_set": "CHG-9"},
		"get_operation":     {"operation_id": "op-nope"},
		"list_objectives":   {"initiative": "ini-nope"},
		"list_metrics":      {"initiative": "ini-nope"},
		"new_initiative":    {"idea": "   "},
		"answer_question":   {"question": "q-nope", "answer": "x"},
		"resolve_decision":  {"decision": "DEC-9", "resolution": "1"},
		"review_change_set": {"change_set": "CHG-9", "verdict": "approve"},
		"record_metric":     {"metric": "MET-9", "value": 1},
		"verify":            {"initiative": "ini-nope"},
		"apply_change_set":  {"change_set": "CHG-9"},
		"revert_change_set": {"change_set": "CHG-9"},
	}
	for _, def := range mcpToolTable(mcpTierApply) {
		if def.Name == "list_initiatives" {
			continue // below: it needs a failing list, which this daemon serves
		}
		t.Run(def.Name, func(t *testing.T) {
			args, ok := calls[def.Name]
			if !ok {
				t.Fatalf("no failing call for %s; add one", def.Name)
			}
			text, _, isErr := s.callTool(def.Name, args)
			if !isErr {
				t.Fatalf("expected an error, got: %s", text)
			}
			assertNextStep(t, text)
		})
	}

	t.Run("schema violation", func(t *testing.T) {
		text, _, isErr := s.callTool("review_change_set", map[string]any{"change_set": "CHG-1", "verdict": "lgtm"})
		if !isErr {
			t.Fatal("expected isError")
		}
		assertNextStep(t, text)
		if !strings.Contains(text, "review_change_set") {
			t.Errorf("next step should name the tool to call again: %q", text)
		}
	})
	t.Run("handler-side argument error", func(t *testing.T) {
		text, _, _ := s.callTool("review_change_set", map[string]any{"change_set": "CHG-1", "verdict": "reject", "accept_findings": true})
		assertNextStep(t, text)
		if !strings.Contains(text, `"approve"`) {
			t.Errorf("hint should say what to do instead: %q", text)
		}
	})

	t.Run("list_initiatives on a failing daemon", func(t *testing.T) {
		f2 := newFakeDaemon(t)
		f2.initiatives = []map[string]any{}
		// connect() resolves the project; the list itself is what fails.
		f2.fail("GET /api/v1/projects/{projectId}/initiatives", http.StatusInternalServerError, "internal error (correlation id: abc)")
		text, _, isErr := startMCP(t).callTool("list_initiatives", nil)
		if !isErr {
			t.Skipf("fake daemon cannot fail the list and still resolve the project: %s", text)
		}
		assertNextStep(t, text)
	})
}

func assertNextStep(t *testing.T, text string) {
	t.Helper()
	i := strings.Index(text, "\nNext: ")
	if i < 0 {
		t.Errorf("error has no next step: %q", text)
		return
	}
	if strings.TrimSpace(text[i+len("\nNext: "):]) == "" {
		t.Errorf("next step is empty: %q", text)
	}
}

// A 409's remedies reach the agent as the tool that does the same, or the
// command a person runs when no tool does.
func TestMCPRemediesBecomeNextSteps(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedMCP()
	f.mux.HandleFunc("POST /api/v1/projects/{projectId}/change-sets/{id}/review", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": "CHG-1 never finished its adversarial review; `idea review CHG-1 rerun` runs it, or `idea approve PRD` first",
			"remedies": []map[string]any{
				{"cli": "idea review CHG-1 rerun", "api": map[string]any{"method": "POST", "path": "/x"}},
				{"cli": "idea approve PRD"},
			},
		})
	})
	s := startMCP(t)
	text, _, isErr := s.callTool("review_change_set", map[string]any{"change_set": "CHG-1", "verdict": "approve"})
	if !isErr {
		t.Fatalf("expected a refusal: %s", text)
	}
	assertNextStep(t, text)
	if !strings.Contains(text, `review_change_set {change_set: "CHG-1", verdict: "rerun"}`) {
		t.Errorf("rerun remedy should be offered as a tool call: %q", text)
	}
	if !strings.Contains(text, "a person runs `idea approve PRD`") {
		t.Errorf("a remedy with no tool should be offered as a command for a person: %q", text)
	}

	// Read-only servers cannot call review_change_set, so the same remedy is a
	// command for a person.
	if got := mcpRemedyText("idea review CHG-1 rerun", mcpTierRead); !strings.Contains(got, "a person runs") {
		t.Errorf("read-only remedy = %q", got)
	}
}

func TestMCPNextStepClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"no project", &httpError{Status: 404, Message: "no project registered for /x; run `idea init` first"}, "idea init"},
		{"daemon down", errors.New("dial tcp 127.0.0.1:1: connection refused"), "idea doctor"},
		{"server fault", &httpError{Status: 500, Message: "internal error"}, "idea doctor"},
		{"bad config", &httpError{Status: 422, Message: "harness.yaml: bad"}, "harness.yaml"},
		{"not found", &httpError{Status: 404, Message: "nope"}, "list_change_sets"},
		{"conflict", &httpError{Status: 409, Message: "refused"}, "next_step"},
		{"unknown plain", errors.New("something odd"), "list_change_sets"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := mcpActionable("show_change_set", mcpTierJudgment, c.err)
			if !strings.Contains(err.Error(), "\nNext: ") || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error = %q; want a Next: step mentioning %q", err, c.want)
			}
			// Idempotent: wrapping twice adds no second step.
			if again := mcpActionable("show_change_set", mcpTierJudgment, err); strings.Count(again.Error(), "Next:") != 1 {
				t.Errorf("wrapped twice: %q", again)
			}
		})
	}
}

// Large results are bounded and say how to get the rest.
func TestMCPResultsAreBoundedAndPageable(t *testing.T) {
	f := newFakeDaemon(t)
	// Not seedInitiative: it registers tasks and timeline, which this test
	// serves in bulk (ServeMux refuses a second registration).
	f.json("GET /api/v1/projects/{projectId}/initiatives", []map[string]any{{"id": "ini-1", "title": "Billing", "status": "plan_approved"}})
	tasks := make([]map[string]any, 120)
	for i := range tasks {
		tasks[i] = map[string]any{"id": fmt.Sprintf("task-%d", i), "code": fmt.Sprintf("TASK-%d", i+1), "title": "T", "statement": "long statement", "priority": "must", "status": "todo"}
	}
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/tasks", tasks)
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/timeline", func() []map[string]any {
		out := make([]map[string]any, 80)
		for i := range out {
			out[i] = map[string]any{"at": fmt.Sprintf("t%02d", i), "title": "e"}
		}
		return out
	}())
	s := startMCP(t)

	text, st, _ := s.callTool("list_tasks", nil)
	items := st["tasks"].([]any)
	if len(items) != mcpDefaultLimit {
		t.Fatalf("default page = %d items, want %d", len(items), mcpDefaultLimit)
	}
	if !strings.Contains(text, "showing 1-50 of 120") || !strings.Contains(text, "offset 50") {
		t.Errorf("page note missing: %q", text[len(text)-200:])
	}
	if _, has := items[0].(map[string]any)["statement"]; has {
		t.Errorf("concise item carries detailed fields: %v", items[0])
	}
	if items[0].(map[string]any)["code"] != "TASK-1" {
		t.Errorf("concise item lost its code: %v", items[0])
	}

	_, st, _ = s.callTool("list_tasks", map[string]any{"offset": 100, "limit": 50, "response_format": "detailed"})
	items = st["tasks"].([]any)
	if len(items) != 20 || items[0].(map[string]any)["code"] != "TASK-101" {
		t.Errorf("last page = %d items starting %v", len(items), items[0])
	}
	if _, has := items[0].(map[string]any)["statement"]; !has {
		t.Errorf("detailed item lost fields: %v", items[0])
	}

	text, _, isErr := s.callTool("list_tasks", map[string]any{"limit": 500})
	if !isErr || !strings.Contains(text, "invalid arguments") {
		t.Errorf("limit above the ceiling should be refused: %q", text)
	}

	// The timeline keeps the recent end.
	text, st, _ = s.callTool("changed", map[string]any{"limit": 10})
	entries := st["entries"].([]any)
	if len(entries) != 10 || entries[9].(map[string]any)["at"] != "t79" || st["omitted_earlier"].(float64) != 70 {
		t.Errorf("changed tail = %d entries, omitted %v", len(entries), st["omitted_earlier"])
	}
	if !strings.Contains(text, "70 earlier") {
		t.Errorf("changed should say what it left out: %q", text)
	}
}

func TestMCPLargeDocumentsAreClippedWithANote(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedInitiative()
	big := strings.Repeat("é123456789", 3000) // ~33 KB, multi-byte on purpose
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/artifacts", []map[string]any{{"id": "art-1", "kind": "prd", "version": 1, "status": "approved"}})
	f.json("GET /api/v1/projects/{projectId}/artifacts/{id}/body", map[string]any{"kind": "prd", "version": 1, "body": big})
	f.json("GET /api/v1/projects/{projectId}/change-sets/{id}", map[string]any{"id": "cs-1", "human_id": "CHG-1", "status": "review_required"})
	f.json("GET /api/v1/projects/{projectId}/change-sets/{id}/diff", map[string]any{"patch": big, "files": []map[string]any{}, "total_files": 1})
	s := startMCP(t)

	for _, tool := range []string{"show_prd", "show_change_set"} {
		args := map[string]any{}
		if tool == "show_change_set" {
			args["change_set"] = "CHG-1"
		}
		concise, _, _ := s.callTool(tool, args)
		if len(concise) > 17<<10+600 || !strings.Contains(concise, "truncated at 16 KiB") || !strings.Contains(concise, `"detailed"`) {
			t.Errorf("%s concise: %d bytes, note missing or body unbounded: %q", tool, len(concise), concise[len(concise)-250:])
		}
		if !utf8.ValidString(concise) {
			t.Errorf("%s clipped inside a rune", tool)
		}
		args["response_format"] = "detailed"
		detailed, _, _ := s.callTool(tool, args)
		if len(detailed) <= len(concise) || strings.Contains(detailed, "truncated at 16 KiB") {
			t.Errorf("%s detailed should return more than concise: %d vs %d", tool, len(detailed), len(concise))
		}
	}
}
