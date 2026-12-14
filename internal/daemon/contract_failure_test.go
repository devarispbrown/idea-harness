package daemon

import (
	"net/http"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/model"
)

// A step whose output keeps breaking its role contract (here a PRD with no
// requirements, on every attempt) has no usable output, so the run stops. The
// reason must reach the stored failure_reason -- the text `idea status` and
// the inbox show -- naming the role and the missing field.
func TestContractViolationReasonReachesStoredFailureReason(t *testing.T) {
	rt, ts, token := newTestServer(t)

	resp := doReq(t, http.MethodPost, ts.URL+"/api/v1/projects", token, "",
		`{"name":"p","root_path":"`+t.TempDir()+`"}`)
	var project struct {
		ProjectID string `json:"project_id"`
	}
	decode(t, resp, &project)

	pr, err := rt.EnsureProject(t.Context(), project.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	prov, ok := pr.registry.Get("idea-harness-default")
	if !ok {
		t.Fatal("the demo provider is not registered")
	}
	fake, ok := prov.(*model.FakeProvider)
	if !ok {
		t.Fatalf("the demo provider is %T, not the fake", prov)
	}
	fake.SetResponse("prd", `{"summary":"PRD","requirements":[],"decisions":[],"open_questions":[],"risks":[]}`)

	resp = doReq(t, http.MethodPost, ts.URL+"/api/v1/projects/"+project.ProjectID+"/initiatives",
		token, "", `{"title":"billing","description":"meter usage"}`)
	var created struct {
		ID          string `json:"initiative_id"`
		OperationID string `json:"operation_id"`
	}
	decode(t, resp, &created)
	waitForOperation(t, ts, token, created.OperationID)

	ini, err := pr.db.GetInitiative(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ini.Status != domain.InitiativeFailed {
		t.Fatalf("status = %q, want failed", ini.Status)
	}
	for _, want := range []string{"product_manager role contract", `"requirements" field is required`} {
		if !strings.Contains(ini.FailureReason, want) {
			t.Errorf("failure_reason %q lacks %q", ini.FailureReason, want)
		}
	}
}
