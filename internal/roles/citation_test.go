package roles

import (
	"strings"
	"testing"
)

func TestCitationShapeIsChecked(t *testing.T) {
	rv := Must("adversarial_reviewer")
	plain := Options{CiteBlocking: true}
	files := Options{CiteBlocking: true, PathOK: func(p string) bool { return p == "main.go" }}
	cases := []struct {
		name, body string
		opt        Options
		bad        bool
	}{
		{"placeholder path", `{"findings":[{"severity":"high","finding":"bad","path":"n/a"}]}`, plain, true},
		{"dash path", `{"findings":[{"severity":"high","finding":"bad","path":"-"}]}`, plain, true},
		{"placeholder requirement", `{"findings":[{"severity":"high","finding":"bad","requirement":"none"}]}`, plain, true},
		{"prose is not a code", `{"findings":[{"severity":"high","finding":"bad","requirement":"the login flow"}]}`, plain, true},
		{"idea", `{"findings":[{"severity":"high","finding":"bad","requirement":"idea"}]}`, plain, false},
		{"spaced code", `{"findings":[{"severity":"high","finding":"bad","requirement":"req 3"}]}`, plain, false},
		{"path in the change set", `{"findings":[{"severity":"high","finding":"bad","path":"main.go"}]}`, files, false},
		{"path outside the change set", `{"findings":[{"severity":"high","finding":"bad","path":"ghost.go"}]}`, files, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := rv.Validate("change_set_review", obj(t, c.body), c.opt)
			if c.bad != (len(got.Uncited) > 0) {
				t.Fatalf("uncited = %v, want rejected=%v", got.Uncited, c.bad)
			}
			for _, u := range got.Uncited {
				if strings.Contains(u.Message, "medium") || strings.Contains(u.Message, "lower") {
					t.Errorf("message offers a downgrade: %q", u.Message)
				}
			}
		})
	}
}
