package roles

import (
	"strings"
	"testing"
)

func TestCitationShapeIsChecked(t *testing.T) {
	rv := Must("adversarial_reviewer")
	opt := Options{CiteBlocking: true}
	cases := []struct {
		name, body string
		bad        bool
	}{
		{"placeholder path", `{"findings":[{"severity":"high","finding":"bad","path":"n/a"}]}`, true},
		{"dash path", `{"findings":[{"severity":"high","finding":"bad","path":"-"}]}`, true},
		{"placeholder requirement", `{"findings":[{"severity":"high","finding":"bad","requirement":"none"}]}`, true},
		{"prose is not a code", `{"findings":[{"severity":"high","finding":"bad","requirement":"the login flow"}]}`, true},
		{"idea is not citable here", `{"findings":[{"severity":"high","finding":"bad","requirement":"idea"}]}`, true},
		{"any real path", `{"findings":[{"severity":"high","finding":"bad","path":"pkg/other.go"}]}`, false},
		{"spaced code", `{"findings":[{"severity":"high","finding":"bad","requirement":"req 3"}]}`, false},
		{"code with trailing text", `{"findings":[{"severity":"high","finding":"bad","requirement":"REQ-2: user can log in"}]}`, false},
		{"list of codes", `{"findings":[{"severity":"high","finding":"bad","requirement":"REQ-2, REQ-3"}]}`, false},
		{"code in parentheses", `{"findings":[{"severity":"high","finding":"bad","requirement":"REQ-2 (login)"}]}`, false},
		{"prose in the text is not a spaced code", `{"findings":[{"severity":"high","finding":"it met 5 times"}]}`, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := rv.Validate("change_set_review", obj(t, c.body), opt)
			if c.bad != (len(got.Uncited) > 0) {
				t.Fatalf("uncited = %v, want rejected=%v", got.Uncited, c.bad)
			}
			for _, u := range got.Uncited {
				if strings.Contains(u.Message, "medium") || strings.Contains(u.Message, "lower") || strings.Contains(u.Message, "idea") {
					t.Errorf("message offers a downgrade or an unavailable citation: %q", u.Message)
				}
			}
		})
	}
}

func TestIdeaCitableOnlyWhenTheRuleSaysSo(t *testing.T) {
	rc := RoleContract{Outputs: []OutputRule{{Schema: "r", CiteBlocking: true, CiteIdea: true}}}
	body := obj(t, `{"findings":[{"severity":"high","finding":"bad","requirement":"idea"}]}`)
	if r := rc.Validate("r", body, Options{CiteBlocking: true}); !r.OK() {
		t.Fatalf("idea must be citable when cite_idea is set: %v", r.Problems())
	}
}
