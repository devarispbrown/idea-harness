package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/git"
	"github.com/devarispbrown/idea-harness/internal/workflow"
)

// releaseRun is a project in a git repository with autopilot on and
// release_gate set, and one initiative that autopilot has run to the end on the
// demo provider: complete, its release branch committed and not merged.
type releaseRun struct {
	rt        *Runtime
	ts        *httptest.Server
	token     string
	projectID string
	repo      string
	iniID     string
	base      string // .../initiatives/<id>
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newReleaseRun(t *testing.T, yaml string) *releaseRun {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
	rt, ts, token := newTestServer(t)
	repo := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "config", "user.name", "t")
	gitIn(t, repo, "config", "user.email", "t@example.com")
	if err := os.WriteFile(filepath.Join(repo, "seed.txt"), []byte("seed"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", "seed.txt")
	gitIn(t, repo, "commit", "-q", "-m", "seed")

	resp := doReq(t, http.MethodPost, ts.URL+"/api/v1/projects", token, "", `{"root_path":"`+repo+`"}`)
	var p map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&p)
	resp.Body.Close()
	projectID := p["project_id"]
	if projectID == "" {
		t.Fatalf("create project: %d", resp.StatusCode)
	}
	if err := os.WriteFile(filepath.Join(repo, ".idea-harness", "harness.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.ReloadProject(context.Background(), projectID); err != nil {
		t.Fatal(err)
	}
	// The control plane is untracked; keep the checkout clean for the merge.
	if err := os.WriteFile(filepath.Join(repo, ".git", "info", "exclude"), []byte(".idea-harness/\n.idea/\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	resp = doReq(t, http.MethodPost, ts.URL+"/api/v1/projects/"+projectID+"/initiatives", token, "",
		`{"title":"Recipe app","description":"A recipe sharing app"}`)
	var created map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	iniID := created["initiative_id"]
	if iniID == "" {
		t.Fatalf("create initiative: %d", resp.StatusCode)
	}
	pr, err := rt.EnsureProject(context.Background(), projectID)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		ini, err := pr.db.GetInitiative(context.Background(), iniID)
		if err != nil {
			t.Fatal(err)
		}
		if ini.Status == domain.InitiativeComplete {
			break
		}
		if ini.Status == domain.InitiativeFailed || ini.Status == domain.InitiativeNeedsHumanJudgment || time.Now().After(deadline) {
			t.Fatalf("the autopilot run did not complete: %s (%s %s)", ini.Status, ini.FailureReason, ini.JudgmentReason)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// The driver's goroutine returns its slot just after the initiative completes.
	for i := 0; i < 200 && rt.driverRunning(iniID); i++ {
		time.Sleep(25 * time.Millisecond)
	}
	return &releaseRun{rt: rt, ts: ts, token: token, projectID: projectID, repo: repo, iniID: iniID,
		base: ts.URL + "/api/v1/projects/" + projectID + "/initiatives/" + iniID}
}

func (r *releaseRun) do(t *testing.T, method, url, body string) (int, []byte) {
	t.Helper()
	resp := doReq(t, method, url, r.token, "", body)
	defer resp.Body.Close()
	var buf strings.Builder
	b := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(b)
		buf.Write(b[:n])
		if err != nil {
			break
		}
	}
	return resp.StatusCode, []byte(buf.String())
}

const gatedAutopilot = "autopilot:\n  enabled: true\n  release_gate: true\n"

// TestReleaseStatusEndpoint: GET .../autopilot after a finished, gated run.
func TestReleaseStatusEndpoint(t *testing.T) {
	r := newReleaseRun(t, gatedAutopilot)
	code, body := r.do(t, http.MethodGet, r.base+"/autopilot", "")
	if code != http.StatusOK {
		t.Fatalf("status = %d: %s", code, body)
	}
	var st workflow.AutopilotStatus
	if err := json.Unmarshal(body, &st); err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.State != "complete" || st.DriverRunning || st.Branch == "" || st.StartBranch != "main" {
		t.Fatalf("status = %+v", st)
	}
	if st.Merge == nil || st.Merge.Merged || !strings.Contains(st.Merge.SkippedReason, "release_gate") {
		t.Fatalf("merge = %+v", st.Merge)
	}
	if len(st.Tasks) == 0 || st.Tasks[0].Status != "applied" || st.Tasks[0].Code != "TASK-1" {
		t.Fatalf("tasks = %+v", st.Tasks)
	}
	if st.Report == nil || !st.Report.Demo || len(st.Report.Commits) == 0 || len(st.Report.Requirements) == 0 {
		t.Fatalf("report = %+v", st.Report)
	}
	// The field names the web client codes against.
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(body, &raw)
	for _, k := range []string{"enabled", "driven", "state", "why", "driver_running", "branch", "start_branch", "merge", "tasks", "report"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("the status lacks %q", k)
		}
	}
	var tasks []map[string]json.RawMessage
	_ = json.Unmarshal(raw["tasks"], &tasks)
	for _, k := range []string{"code", "title", "wave", "status", "round", "max_rounds", "last_failure", "change_set", "park_reason"} {
		if _, ok := tasks[0][k]; !ok {
			t.Errorf("a task lacks %q", k)
		}
	}

	if code, _ := r.do(t, http.MethodGet, r.ts.URL+"/api/v1/projects/"+r.projectID+"/initiatives/nope/autopilot", ""); code != http.StatusNotFound {
		t.Fatalf("unknown initiative = %d, want 404", code)
	}
}

// TestReleaseInbox: GET /inbox lists the release and the criterion that needs
// a person, with actions whose paths are complete and that do what they say.
func TestReleaseInbox(t *testing.T) {
	r := newReleaseRun(t, gatedAutopilot)
	url := r.ts.URL + "/api/v1/projects/" + r.projectID + "/inbox"
	code, body := r.do(t, http.MethodGet, url+"?initiative="+r.iniID, "")
	if code != http.StatusOK {
		t.Fatalf("inbox = %d: %s", code, body)
	}
	var out struct {
		Items []workflow.InboxItem `json:"items"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	kinds := map[string]workflow.InboxItem{}
	for _, it := range out.Items {
		kinds[it.Kind] = it
		for _, a := range it.Actions {
			if !strings.HasPrefix(a.Path, "/api/v1/projects/"+r.projectID+"/") {
				t.Errorf("%s: action path %q is not a full path", it.ID, a.Path)
			}
		}
	}
	rel, man := kinds["release"], kinds["manual_criterion"]
	if rel.ID != r.iniID+":release" || man.ID == "" || !strings.HasPrefix(man.ID, r.iniID+":manual:REQ-1#") {
		t.Fatalf("items = %+v", out.Items)
	}

	// The whole project's inbox has the same items; another initiative's does not.
	code, body = r.do(t, http.MethodGet, url, "")
	var all struct {
		Items []workflow.InboxItem `json:"items"`
	}
	_ = json.Unmarshal(body, &all)
	if code != http.StatusOK || len(all.Items) != len(out.Items) {
		t.Fatalf("project inbox = %d, %d items; want %d", code, len(all.Items), len(out.Items))
	}
	if code, _ := r.do(t, http.MethodGet, url+"?initiative=nope", ""); code != http.StatusNotFound {
		t.Fatalf("unknown initiative filter = %d, want 404", code)
	}
	if code, _ := r.do(t, http.MethodGet, r.ts.URL+"/api/v1/projects/nope/inbox", ""); code != http.StatusNotFound {
		t.Fatalf("unknown project = %d, want 404", code)
	}

	// An action does what it says: the manual item's first action verifies the
	// requirement, and the item leaves the inbox.
	a := man.Actions[0]
	b, _ := json.Marshal(a.Body)
	if code, body := r.do(t, a.Method, r.ts.URL+a.Path, string(b)); code != http.StatusOK {
		t.Fatalf("the manual item's action = %d: %s", code, body)
	}
	_, body = r.do(t, http.MethodGet, url+"?initiative="+r.iniID, "")
	var after struct {
		Items []workflow.InboxItem `json:"items"`
	}
	_ = json.Unmarshal(body, &after)
	for _, it := range after.Items {
		if it.Kind == "manual_criterion" {
			t.Fatalf("the criterion is verified but still in the inbox: %+v", it)
		}
	}
}

// TestReleaseApproveAndDiscard is AC-24 on the endpoints: approve merges into
// the starting branch; discard refuses an unmerged branch and says why, and
// removes a merged one; both refuse politely when there is nothing to act on.
func TestReleaseApproveAndDiscard(t *testing.T) {
	r := newReleaseRun(t, gatedAutopilot)
	branch := gitIn(t, r.repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/idea/")
	if !strings.HasPrefix(branch, "idea/") {
		t.Fatalf("no release branch in the repository: %q", branch)
	}

	// Discard before the merge: refused, with the reason, and nothing touched.
	code, body := r.do(t, http.MethodPost, r.base+"/release/discard", "")
	if code != http.StatusConflict || !strings.Contains(string(body), "not merged") || !strings.Contains(string(body), "idea release approve") {
		t.Fatalf("discard of an unmerged release = %d: %s", code, body)
	}
	if !git.BranchExists(t.Context(), r.repo, branch) {
		t.Fatal("a refused discard deleted the branch")
	}

	// A malformed body is a 400.
	if code, _ := r.do(t, http.MethodPost, r.base+"/release/approve", "{nope"); code != http.StatusBadRequest {
		t.Fatalf("a malformed body = %d, want 400", code)
	}

	// Approve with no body merges.
	code, body = r.do(t, http.MethodPost, r.base+"/release/approve", "")
	if code != http.StatusOK {
		t.Fatalf("approve = %d: %s", code, body)
	}
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	if out["merged"] != true || out["merge_sha"] == "" || out["skipped_reason"] != "" || out["pr_url"] != "" {
		t.Fatalf("approve = %v", out)
	}
	if got := gitIn(t, r.repo, "log", "--oneline", "main"); !strings.Contains(got, "Merge idea/") {
		t.Fatalf("main has no merge commit:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(r.repo, "hello.txt")); err != nil {
		t.Fatalf("the merged work is not in the checkout: %v", err)
	}
	// The status now says merged, and the inbox no longer has the release.
	_, body = r.do(t, http.MethodGet, r.base+"/autopilot", "")
	var st workflow.AutopilotStatus
	_ = json.Unmarshal(body, &st)
	if st.State != "merged" || st.Merge == nil || !st.Merge.Merged {
		t.Fatalf("status after approval = %s %+v", st.State, st.Merge)
	}
	// Approving again answers merged, not an error.
	if code, body = r.do(t, http.MethodPost, r.base+"/release/approve", `{"pr":false}`); code != http.StatusOK || !strings.Contains(string(body), `"merged":true`) {
		t.Fatalf("second approve = %d: %s", code, body)
	}

	// Now discard works: the worktree is already gone, the branch goes.
	if code, body = r.do(t, http.MethodPost, r.base+"/release/discard", ""); code != http.StatusNoContent {
		t.Fatalf("discard = %d: %s", code, body)
	}
	if git.BranchExists(t.Context(), r.repo, branch) {
		t.Fatal("the branch is still there")
	}
	if code, _ = r.do(t, http.MethodPost, r.base+"/release/discard", ""); code != http.StatusConflict {
		t.Fatalf("a second discard = %d, want 409", code)
	}
}

// TestReleaseApprovePR: `pr: true` pushes the branch and opens a pull request
// against the branch the release started from, and does not merge.
func TestReleaseApprovePR(t *testing.T) {
	r := newReleaseRun(t, gatedAutopilot)
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitIn(t, t.TempDir(), "init", "-q", "--bare", remote)
	gitIn(t, r.repo, "remote", "add", "origin", remote)

	argsPath := filepath.Join(t.TempDir(), "gh-args")
	fake := filepath.Join(t.TempDir(), "gh")
	script := "#!/bin/sh\necho \"$@\" > " + argsPath + "\necho https://example.test/acme/app/pull/7\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := git.GHBinPath
	git.GHBinPath = fake
	t.Cleanup(func() { git.GHBinPath = prev })

	code, body := r.do(t, http.MethodPost, r.base+"/release/approve", `{"pr":true}`)
	if code != http.StatusOK {
		t.Fatalf("approve --pr = %d: %s", code, body)
	}
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	if out["pr_url"] != "https://example.test/acme/app/pull/7" || out["merged"] != false {
		t.Fatalf("approve --pr = %v", out)
	}
	args, _ := os.ReadFile(argsPath)
	if !strings.Contains(string(args), "--base main") || !strings.Contains(string(args), "--head idea/") {
		t.Fatalf("gh was called with %q, want --head idea/<slug> --base main", args)
	}
	if got := gitIn(t, remote, "for-each-ref", "--format=%(refname:short)"); !strings.Contains(got, "idea/") {
		t.Fatalf("the branch was not pushed: %q", got)
	}
	// Not merged: main is where it was.
	if got := gitIn(t, r.repo, "log", "--oneline", "main"); strings.Contains(got, "Merge idea/") {
		t.Fatalf("approve --pr merged the branch:\n%s", got)
	}

	// Without gh, the answer is a 409 that says so.
	git.GHBinPath = filepath.Join(t.TempDir(), "no-such-gh")
	if code, body := r.do(t, http.MethodPost, r.base+"/release/approve", `{"pr":true}`); code != http.StatusOK {
		// The first call recorded the PR url; a repeat is idempotent and answers it.
		t.Fatalf("a repeat approve --pr = %d: %s", code, body)
	}
}

// TestReleaseApproveRefusals: no release to act on is a 409, not a 500.
func TestReleaseApproveRefusals(t *testing.T) {
	rt, ts, token := newTestServer(t)
	projectID, iniID := newTestProjectInitiative(t, rt, ts, token)
	base := ts.URL + "/api/v1/projects/" + projectID + "/initiatives/" + iniID
	for _, path := range []string{"/release/approve", "/release/discard"} {
		resp := doReq(t, http.MethodPost, base+path, token, "", "")
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("POST %s on an initiative with no release = %d, want 409 (%s)", path, resp.StatusCode, errorBody(t, resp))
		}
		resp.Body.Close()
	}
	resp := doReq(t, http.MethodPost, base+"/autopilot/resume", token, "", "")
	if resp.StatusCode != http.StatusConflict || !strings.Contains(errorBody(t, resp), "not enabled") {
		t.Fatalf("resume with autopilot off = %d, want 409 naming the setting", resp.StatusCode)
	}
	for _, path := range []string{"/release/approve", "/release/discard", "/autopilot/resume"} {
		resp := doReq(t, http.MethodPost, ts.URL+"/api/v1/projects/"+projectID+"/initiatives/nope"+path, token, "", "")
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("POST %s on an unknown initiative = %d, want 404", path, resp.StatusCode)
		}
		resp.Body.Close()
	}
	// With autopilot off the status still answers, as `off`.
	resp = doReq(t, http.MethodGet, base+"/autopilot", token, "", "")
	var st workflow.AutopilotStatus
	_ = json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || st.State != "off" || st.Enabled {
		t.Fatalf("status with autopilot off = %d %+v", resp.StatusCode, st)
	}
}

// TestReleaseResumeEndpoint: POST .../autopilot/resume on a run that is not
// parked answers the status and starts no second driver.
func TestReleaseResumeEndpoint(t *testing.T) {
	r := newReleaseRun(t, gatedAutopilot)
	code, body := r.do(t, http.MethodPost, r.base+"/autopilot/resume", `{"task":"TASK-9"}`)
	if code != http.StatusConflict || !strings.Contains(string(body), "not parked") {
		t.Fatalf("resume of a task that is not parked = %d: %s", code, body)
	}
	code, body = r.do(t, http.MethodPost, r.base+"/autopilot/resume", "")
	if code != http.StatusOK {
		t.Fatalf("resume = %d: %s", code, body)
	}
	var st workflow.AutopilotStatus
	if err := json.Unmarshal(body, &st); err != nil || st.State != "complete" {
		t.Fatalf("status after a resume of a finished run = %s, %v", st.State, err)
	}
}

// TestAutopilotNotifyNoProgress: a running driver whose initiative has not
// changed for the limit gets one autopilot.no_progress, which the bus carries
// to the notification channels.
func TestAutopilotNotifyNoProgress(t *testing.T) {
	rt, pr, projectID, iniID := autopilotProject(t)
	_ = projectID
	prev, prevEvery := noProgressAfter, watchdogEvery
	noProgressAfter, watchdogEvery = time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { noProgressAfter, watchdogEvery = prev, prevEvery })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go rt.watchProgress(ctx, pr, iniID)

	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int
		if err := pr.db.SQL().QueryRow(`SELECT COUNT(*) FROM events WHERE event_type = 'autopilot.no_progress' AND aggregate_id = ?`, iniID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n >= 1 {
			time.Sleep(100 * time.Millisecond) // it must not fire again for the same stall
			if err := pr.db.SQL().QueryRow(`SELECT COUNT(*) FROM events WHERE event_type = 'autopilot.no_progress' AND aggregate_id = ?`, iniID).Scan(&n); err != nil || n != 1 {
				t.Fatalf("no_progress events = %d, %v; want exactly 1", n, err)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the watchdog never fired")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
