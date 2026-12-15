package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"
)

// The CLI commands a daemon refusal names, as tool calls, for every tier.
func TestMCPRemedyMapping(t *testing.T) {
	const person = "a person runs `"
	cases := []struct {
		cli  string
		tier mcpTier
		want []string
		not  []string
	}{
		{"idea approve CHG-1", mcpTierJudgment, []string{`review_change_set {change_set: "CHG-1", verdict: "approve"}`}, []string{person}},
		{"idea approve CHG-1 --accept-findings", mcpTierJudgment, []string{`verdict: "approve", accept_findings: true}`}, []string{person}},
		{"idea approve CHG-1 --apply", mcpTierApply, []string{`verdict: "approve"}`, `apply_change_set {change_set: "CHG-1"}`}, []string{person}},
		{"idea approve CHG-1 --apply", mcpTierJudgment, []string{`verdict: "approve"}`, person + "idea approve CHG-1 --apply", "--allow-apply"}, []string{"no tool does this"}},
		{"idea apply CHG-1", mcpTierApply, []string{`apply_change_set {change_set: "CHG-1"}`}, []string{person}},
		{"idea apply CHG-1", mcpTierJudgment, []string{person + "idea apply CHG-1", "--allow-apply"}, []string{"no tool does this"}},
		{"idea approve CHG-1", mcpTierRead, []string{person + "idea approve CHG-1", "read-only"}, []string{"no tool does this"}},
		{"idea reject CHG-1", mcpTierJudgment, []string{`verdict: "reject"`}, nil},
		{"idea reject CHG-1 --changes", mcpTierJudgment, []string{`verdict: "changes_requested"`}, nil},
		{"idea review CHG-1 rerun", mcpTierJudgment, []string{`verdict: "rerun"`}, nil},
		{"idea verify", mcpTierJudgment, []string{"call verify"}, nil},
		{"idea status", mcpTierRead, []string{"call status"}, nil},
		{"idea approve PRD", mcpTierApply, []string{"no tool does this"}, nil},
		{"idea approve CHG-1 --note hi", mcpTierApply, []string{"no tool does this"}, nil},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s@%s", c.cli, c.tier), func(t *testing.T) {
			got := mcpRemedyText(c.cli, c.tier)
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("%q lacks %q", got, w)
				}
			}
			for _, n := range c.not {
				if strings.Contains(got, n) {
					t.Errorf("%q should not contain %q", got, n)
				}
			}
		})
	}

	// Every tool a mapping names exists in the tool table, so "no tool does
	// this" is only said after the table was checked.
	names := map[string]bool{}
	for _, d := range mcpToolDefs(mcpTierApply) {
		names[d.Name] = true
	}
	for _, c := range cases {
		steps, _ := mcpToolSteps(c.cli)
		for _, s := range steps {
			if !names[s.tool] {
				t.Errorf("%s maps to tool %q, which does not exist", c.cli, s.tool)
			}
		}
	}

	// next_step's hint uses the same mapping.
	if h := mcpNextHint("review CHG-2", "", mcpTierJudgment); !strings.Contains(h, `review_change_set {change_set: "CHG-2", verdict: "approve"}`) {
		t.Errorf("review hint = %q", h)
	}
	if h := mcpNextHint("apply CHG-2", "", mcpTierJudgment); !strings.Contains(h, "--allow-apply") {
		t.Errorf("apply hint without the apply tier = %q", h)
	}
}

// Approving a change set whose review never finished is a 400 with the command
// in the prose and no `remedies` (daemon handlers.go: the verdict path wraps a
// plain error). The agent must still be told which tool to call.
func TestMCPApprovalRefusedWith400NamesTheRerunTool(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedMCP()
	// The message is the daemon's own (internal/daemon/handlers.go, "never
	// finished its adversarial review"), status 400, no remedies key.
	f.fail("POST /api/v1/projects/{projectId}/change-sets/{id}/review", http.StatusBadRequest,
		"change set CHG-1 never finished its adversarial review (the reviewer timed out): `idea review CHG-1 rerun`, then approve")
	text, _, isErr := startMCP(t).callTool("review_change_set", map[string]any{"change_set": "CHG-1", "verdict": "approve"})
	if !isErr {
		t.Fatalf("expected a refusal: %s", text)
	}
	assertNextStep(t, text)
	if !strings.Contains(text, `review_change_set {change_set: "CHG-1", verdict: "rerun"}`) {
		t.Errorf("the rerun tool call should be offered: %q", text)
	}
}

func TestMCPPagingArgumentsMustBeWholeNumbersInRange(t *testing.T) {
	for _, c := range []struct {
		name         string
		limit, off   string
		wantErr      bool
		wantL, wantO int
	}{
		{"plain", "5", "2", false, 5, 2},
		{"whole float", "2.0", "0", false, 2, 0},
		{"exponent whole", "1e2", "0", false, 100, 0},
		{"huge limit", "1e20", "", true, 0, 0},
		{"fraction", "2.5", "", true, 0, 0},
		{"zero limit", "0", "", true, 0, 0},
		{"negative offset", "", "-1", true, 0, 0},
		{"huge offset", "", "1e20", true, 0, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			var a mcpArgs
			if c.limit != "" {
				n := json.Number(c.limit)
				a.LimitRaw = &n
			}
			if c.off != "" {
				n := json.Number(c.off)
				a.OffsetRaw = &n
			}
			err := a.normalizePaging()
			if c.wantErr {
				var ue *mcpUsageError
				if !errors.As(err, &ue) || ue.Hint == "" {
					t.Fatalf("want a usage error with a hint, got %v", err)
				}
				return
			}
			if err != nil || *a.Limit != c.wantL || *a.Offset != c.wantO {
				t.Errorf("got %v %v %v", err, a.Limit, a.Offset)
			}
		})
	}

	// Through the server: a whole float is accepted, an out-of-range one is
	// refused with a next step instead of a decode error.
	f := newFakeDaemon(t)
	f.seedMCP()
	s := startMCP(t)
	text, _, isErr := s.callTool("list_tasks", map[string]any{"limit": json.Number("2.0"), "offset": json.Number("0.0")})
	if isErr {
		t.Errorf("whole-number floats should be accepted: %s", text)
	}
	for _, args := range []map[string]any{{"limit": json.Number("1e20")}, {"offset": json.Number("1e20")}} {
		text, _, isErr = s.callTool("list_tasks", args)
		if !isErr || strings.Contains(text, "cannot unmarshal") {
			t.Errorf("%v: isError=%v %q", args, isErr, text)
		}
		assertNextStep(t, text)
	}
}

func TestMCPConciseFindingsKeepTheirCodes(t *testing.T) {
	f := newFakeDaemon(t)
	f.seedMCP()
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/findings", []map[string]any{
		{"id": "f-1", "severity": "high", "finding": "key in diff", "code": "secret_sweep", "secret_kind": "aws", "secret_overridable": true, "category": "security"},
	})
	s := startMCP(t)
	_, st, _ := s.callTool("list_findings", nil)
	it := st["findings"].([]any)[0].(map[string]any)
	if it["code"] != "secret_sweep" || it["secret_kind"] != "aws" || it["secret_overridable"] != true {
		t.Errorf("concise finding lost its code fields: %v", it)
	}
	if _, has := it["category"]; has {
		t.Errorf("concise finding should drop category: %v", it)
	}
}

// A multibyte rune straddles each cap exactly, so the clip has to back up.
func TestMCPLargeDocumentsAreClippedWithANote(t *testing.T) {
	for _, tc := range []struct {
		tool  string
		limit int
	}{{"show_prd", mcpConciseBodyBytes}, {"show_change_set", mcpConcisePatchBytes}} {
		t.Run(tc.tool, func(t *testing.T) {
			// limit-1 ASCII bytes, then a 2-byte rune occupying bytes limit-1
			// and limit: cutting at limit would split it.
			big := strings.Repeat("a", tc.limit-1) + "é" + strings.Repeat("b", 5000)
			f := newFakeDaemon(t)
			f.seedInitiative()
			f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/artifacts", []map[string]any{{"id": "art-1", "kind": "prd", "version": 1, "status": "approved"}})
			f.json("GET /api/v1/projects/{projectId}/artifacts/{id}/body", map[string]any{"kind": "prd", "version": 1, "body": big})
			f.json("GET /api/v1/projects/{projectId}/change-sets/{id}", map[string]any{"id": "cs-1", "human_id": "CHG-1", "status": "review_required"})
			f.json("GET /api/v1/projects/{projectId}/change-sets/{id}/diff", map[string]any{"patch": big, "files": []map[string]any{}, "total_files": 1})
			s := startMCP(t)

			args := map[string]any{}
			if tc.tool == "show_change_set" {
				args["change_set"] = "CHG-1"
			}
			concise, _, _ := s.callTool(tc.tool, args)
			if !utf8.ValidString(concise) || strings.ContainsRune(concise, utf8.RuneError) {
				t.Errorf("clipped inside the rune")
			}
			if strings.Contains(concise, "é") && strings.Count(concise, "a") >= tc.limit {
				t.Errorf("the rune should have been dropped whole")
			}
			wantKiB := tc.limit >> 10
			if !strings.Contains(concise, fmt.Sprintf("truncated at %d KiB of %d KiB", wantKiB, wantKiB+5)) {
				t.Errorf("note should round the total up and differ from the cut: %q", concise[len(concise)-300:])
			}
			if strings.Contains(concise, fmt.Sprintf("at %d KiB of %d KiB", wantKiB, wantKiB)) {
				t.Errorf("the note reads as no cut at all")
			}
			args["response_format"] = "detailed"
			detailed, _, _ := s.callTool(tc.tool, args)
			if len(detailed) <= len(concise) {
				t.Errorf("detailed should return more: %d vs %d", len(detailed), len(concise))
			}
		})
	}
}

// A typical PRD fits one concise call.
func TestMCPConcisePRDCapHoldsATypicalDocument(t *testing.T) {
	if mcpConciseBodyBytes < 64<<10 {
		t.Errorf("concise show_prd cap = %d, want at least 64 KiB", mcpConciseBodyBytes)
	}
}

func TestMCPChangedAtTheCapDoesNotDeadEnd(t *testing.T) {
	f := newFakeDaemon(t)
	f.json("GET /api/v1/projects/{projectId}/initiatives", []map[string]any{{"id": "ini-1", "title": "B", "status": "plan_approved"}})
	entries := make([]map[string]any, 250)
	for i := range entries {
		entries[i] = map[string]any{"at": fmt.Sprint(i), "title": "e"}
	}
	f.json("GET /api/v1/projects/{projectId}/initiatives/{id}/timeline", entries)
	s := startMCP(t)
	text, _, _ := s.callTool("changed", map[string]any{"limit": 200})
	if strings.Contains(text, "larger limit") || !strings.Contains(text, "idea status --changed") {
		t.Errorf("at the cap the hint must name another route: %q", text[:200])
	}
	text, _, _ = s.callTool("changed", map[string]any{"limit": 100})
	if !strings.Contains(text, "larger limit (up to 200)") {
		t.Errorf("below the cap a larger limit is the hint: %q", text[:200])
	}
}

func TestMCPInstructionsNameOnlyToolsThatTakeTheArguments(t *testing.T) {
	has := func(tool, arg string) bool {
		for _, d := range mcpToolDefs(mcpTierApply) {
			if d.Name == tool {
				_, ok := d.InputSchema["properties"].(map[string]any)[arg]
				return ok
			}
		}
		return false
	}
	for _, tool := range []string{"list_tasks", "list_findings", "gaps", "list_change_sets", "show_prd", "show_change_set"} {
		if !strings.Contains(mcpInstructions, tool) || !has(tool, "response_format") {
			t.Errorf("%s: named in the instructions and takes response_format must agree", tool)
		}
	}
	for _, tool := range []string{"list_tasks", "list_findings", "gaps", "list_change_sets"} {
		if !has(tool, "limit") || !has(tool, "offset") {
			t.Errorf("%s should take limit and offset", tool)
		}
	}
	if !has("changed", "limit") || has("changed", "offset") || has("status", "response_format") {
		t.Errorf("changed takes limit only; status takes no response_format")
	}
}

func TestMCPConnectionErrorsAreTypedNotSubstrings(t *testing.T) {
	yes := []error{
		fmt.Errorf("get: %w", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}),
		fmt.Errorf("x: %w", syscall.ECONNRESET),
		io.ErrUnexpectedEOF,
		errorf(kindDaemonUnavailable, "daemon not initialized"),
	}
	for _, e := range yes {
		if !isConnectionError(e) {
			t.Errorf("%v should be a connection error", e)
		}
	}
	no := []error{
		errors.New("the daemon said no, EOF of the plan"), // words, not a type
		errors.New("connection refused by policy"),
		&httpError{Status: 404, Message: "daemon: no such change set"},
		errors.New("something odd"),
	}
	for _, e := range no {
		if isConnectionError(e) {
			t.Errorf("%v is not a connection error", e)
		}
	}
}
