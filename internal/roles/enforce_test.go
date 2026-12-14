package roles

import (
	"encoding/json"
	"strings"
	"testing"
)

func obj(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestValidateNonEmpty(t *testing.T) {
	pm := Must("product_manager")
	cases := []struct {
		name, body string
		want       string // substring of the single problem; "" means accepted
	}{
		{"populated", `{"requirements":[{"statement":"x"}]}`, ""},
		{"empty array", `{"requirements":[]}`, `"requirements"`},
		{"absent", `{"summary":"s"}`, `"requirements"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := pm.Validate("prd", obj(t, c.body), Options{CiteBlocking: true}).Problems()
			if c.want == "" {
				if len(got) != 0 {
					t.Fatalf("valid output rejected: %v", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], c.want) {
				t.Fatalf("got %v, want one problem naming %s", got, c.want)
			}
		})
	}
	if got := pm.Validate("discussion", obj(t, `{}`), Options{}); !got.OK() {
		t.Fatalf("a schema with no rule must pass, got %v", got)
	}
}

func TestValidateBlockingFindingsMustCite(t *testing.T) {
	rv := Must("adversarial_reviewer")
	on := Options{CiteBlocking: true}
	critOnly := Options{CiteBlocking: true, CriticalOnly: true}
	cases := []struct {
		name, schema, body string
		opt                Options
		bad                bool
	}{
		{"uncited high", "change_set_review", `{"findings":[{"severity":"high","finding":"bad"}]}`, on, true},
		{"uncited critical", "change_set_review", `{"findings":[{"severity":"critical","finding":"bad"}]}`, on, true},
		{"requirement field", "change_set_review", `{"findings":[{"severity":"high","finding":"bad","requirement":"REQ-2"}]}`, on, false},
		{"code in text", "change_set_review", `{"findings":[{"severity":"high","finding":"REQ-2 has no metric"}]}`, on, false},
		{"code in evidence", "change_set_review", `{"findings":[{"severity":"high","finding":"bad","evidence":"see obj-1"}]}`, on, false},
		{"uncited medium is advisory", "change_set_review", `{"findings":[{"severity":"medium","finding":"bad"}]}`, on, false},
		{"PRD review is left to the convergence classifier", "review", `{"findings":[{"severity":"high","finding":"bad","path":"a.go"}]}`, on, false},
		{"path cites a change set", "change_set_review", `{"findings":[{"severity":"high","finding":"bad","path":"a.go"}]}`, on, false},
		{"citation switched off", "change_set_review", `{"findings":[{"severity":"high","finding":"bad"}]}`, Options{}, false},
		{"high below a critical-only gate", "change_set_review", `{"findings":[{"severity":"high","finding":"bad"}]}`, critOnly, false},
		{"critical under a critical-only gate", "change_set_review", `{"findings":[{"severity":"critical","finding":"bad"}]}`, critOnly, true},
		{"no findings", "change_set_review", `{"findings":[]}`, on, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := rv.Validate(c.schema, obj(t, c.body), c.opt).Problems()
			if c.bad != (len(got) > 0) {
				t.Fatalf("problems = %v, want rejected=%v", got, c.bad)
			}
			if c.bad && !strings.Contains(got[0], "finding 1") {
				t.Errorf("message must name the finding: %q", got[0])
			}
		})
	}
}
