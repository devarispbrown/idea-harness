package roles

import (
	"fmt"
	"regexp"
	"strings"
)

// OutputRule is the enforceable part of a role contract: what one structured
// output (named by the schema name the workflow passes to the model) must
// contain to be accepted. It deliberately checks presence and shape, never
// quality -- a rule a valid output can fail is a rule that changes behaviour
// for valid outputs.
type OutputRule struct {
	// Schema is the workflow's schema name for the output ("prd", "review", ...).
	Schema string `yaml:"schema"`
	// NonEmpty lists top-level fields that must be present and non-empty: a
	// non-blank string or a non-empty array. The JSON schema only proves a
	// field exists, and `[]` exists.
	NonEmpty []string `yaml:"non_empty"`
	// CiteBlocking, on a findings list, requires every critical or high
	// finding to carry a citation: a `requirement` value, or a REQ/TASK/OBJ/MET
	// code in its text, or -- when CitePath is set -- a `path`.
	CiteBlocking bool `yaml:"cite_blocking"`
	// CitePath accepts a file path as a citation (change-set review).
	CitePath bool `yaml:"cite_path"`
}

// Options carries the run-time settings Validate honours.
type Options struct {
	// CiteBlocking is false when the project has turned citation off
	// (review.convergence.require_citation=false) or runs the legacy loop; an
	// uncited blocking finding is then legitimate and is not rejected.
	CiteBlocking bool
	// CriticalOnly narrows "blocking" to critical (review.convergence.gate_severity).
	CriticalOnly bool
}

var citableCode = regexp.MustCompile(`(?i)\b(?:REQ|TASK|OBJ|MET)-\d+\b`)

// RuleFor returns the contract's rule for a schema name.
func (rc RoleContract) RuleFor(schema string) (OutputRule, bool) {
	for _, r := range rc.Outputs {
		if r.Schema == schema {
			return r, true
		}
	}
	return OutputRule{}, false
}

// Result is what Validate found wrong with an output.
type Result struct {
	// Missing are required fields that are absent or empty. There is no usable
	// output without them, so a caller has nothing to fall back to.
	Missing []string
	// Uncited are blocking findings that cite nothing. The output is usable
	// as it stands (the finding blocks exactly as it always did), so a caller
	// may accept it once retries are spent.
	Uncited []Uncited
}

// Uncited is one blocking finding with no citation.
type Uncited struct {
	Index   int    // position in the findings array
	Message string // corrective instruction naming the finding
}

// OK reports whether nothing was found.
func (r Result) OK() bool { return len(r.Missing) == 0 && len(r.Uncited) == 0 }

// Problems lists every corrective message, missing fields first.
func (r Result) Problems() []string {
	out := append([]string(nil), r.Missing...)
	for _, u := range r.Uncited {
		out = append(out, u.Message)
	}
	return out
}

// Validate checks a decoded output against the role's rule for schema. Each
// problem is phrased as a corrective instruction to the model. No rule, or no
// violation, returns the zero Result.
//
// Citation is checked by shape only: that a citation is present, not that it
// names a live requirement. Resolving it needs the initiative's requirement
// set and stays with the convergence classifier, which demotes a dangling one.
func (rc RoleContract) Validate(schema string, obj map[string]any, opt Options) Result {
	var res Result
	rule, ok := rc.RuleFor(schema)
	if !ok {
		return res
	}
	for _, f := range rule.NonEmpty {
		if empty(obj[f]) {
			res.Missing = append(res.Missing, fmt.Sprintf("the %q field is required and must not be empty", f))
		}
	}
	if rule.CiteBlocking && opt.CiteBlocking {
		items, _ := obj["findings"].([]any)
		for i, it := range items {
			m, _ := it.(map[string]any)
			sev, _ := m["severity"].(string)
			if sev != "critical" && (sev != "high" || opt.CriticalOnly) {
				continue
			}
			if !cited(m, rule.CitePath) {
				res.Uncited = append(res.Uncited, Uncited{Index: i, Message: fmt.Sprintf(
					"finding %d (%s: %q) blocks but cites nothing: set `requirement` to the REQ/TASK/OBJ/MET code it is about, %s, or lower its severity to medium",
					i+1, sev, snippet(m["finding"]), pathHint(rule.CitePath))})
			}
		}
	}
	return res
}

func pathHint(path bool) string {
	if path {
		return "set `path` to the file it is about, use \"idea\" with evidence quoting the idea"
	}
	return "use \"idea\" with evidence quoting the idea"
}

func cited(m map[string]any, allowPath bool) bool {
	if s, _ := m["requirement"].(string); strings.TrimSpace(s) != "" {
		return true
	}
	if allowPath {
		if s, _ := m["path"].(string); strings.TrimSpace(s) != "" {
			return true
		}
	}
	f, _ := m["finding"].(string)
	e, _ := m["evidence"].(string)
	return citableCode.MatchString(f + " " + e)
}

func empty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(x) == ""
	case []any:
		return len(x) == 0
	}
	return false
}

func snippet(v any) string {
	s, _ := v.(string)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60]) + "..."
	}
	return s
}
