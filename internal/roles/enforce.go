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
	// CiteBlocking, on a findings list, asks every critical or high finding
	// to carry a citation: a `requirement` naming a REQ/TASK/OBJ/MET code, such
	// a code in its text, or -- when CitePath is set -- a `path`.
	CiteBlocking bool `yaml:"cite_blocking"`
	// CitePath accepts a file path as a citation (change-set review). Any
	// non-placeholder path counts: whether it is in the diff is the
	// classifier's call, not the gate's.
	CitePath bool `yaml:"cite_path"`
	// CiteIdea accepts "idea" as a citation. Set it only where the reviewer is
	// actually shown the idea text to quote.
	CiteIdea bool `yaml:"cite_idea"`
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

var (
	// citableCode finds a code in free text; fieldCode, in the `requirement`
	// field, also tolerates "REQ 2" and "REQ2", which a field can be trusted
	// to mean and prose cannot ("met 5 times").
	citableCode = regexp.MustCompile(`(?i)\b(?:REQ|TASK|OBJ|MET)-\d+\b`)
	fieldCode   = regexp.MustCompile(`(?i)\b(?:REQ|TASK|OBJ|MET)[- ]?\d+\b`)
	// placeholder is a value that fills a citation field without citing.
	placeholder = map[string]bool{"n/a": true, "na": true, "none": true, "null": true, "nil": true,
		"tbd": true, "unknown": true, "unspecified": true, "general": true, "various": true, "multiple": true}
)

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
	Index    int    // position in the findings array
	Severity string // the severity it was raised at
	Finding  string // its text, to recognise it in a retry
	Category string // its category, a weaker hint for the same
	Message  string // corrective instruction naming the finding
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
// Citation is checked by shape: that a real-looking citation is present.
// Whether a requirement code names a live requirement, or a path is in the
// diff, stays with the convergence classifier.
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
			if !cited(m, rule) {
				text, _ := m["finding"].(string)
				cat, _ := m["category"].(string)
				res.Uncited = append(res.Uncited, Uncited{Index: i, Severity: sev, Finding: text, Category: cat, Message: fmt.Sprintf(
					"finding %d (%s: %q) cites nothing usable: %s",
					i+1, sev, snippet(text), citeHint(rule))})
			}
		}
	}
	return res
}

func citeHint(r OutputRule) string {
	code := "set `requirement` to the REQ/TASK/OBJ/MET code it is about"
	if r.CiteIdea {
		code += " (or \"idea\" with evidence quoting the idea)"
	}
	if r.CitePath {
		return "set `path` to the file it is about, or " + code
	}
	return code
}

func cited(m map[string]any, r OutputRule) bool {
	if s, _ := m["requirement"].(string); !blankish(s) {
		if fieldCode.MatchString(s) || (r.CiteIdea && strings.EqualFold(strings.TrimSpace(s), "idea")) {
			return true
		}
	}
	if r.CitePath {
		if s, _ := m["path"].(string); !blankish(s) {
			return true
		}
	}
	f, _ := m["finding"].(string)
	e, _ := m["evidence"].(string)
	return citableCode.MatchString(f + " " + e)
}

// blankish is true for an empty value or one that only looks like an answer.
func blankish(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	if placeholder[s] {
		return true
	}
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return false
		}
	}
	return true // empty, "-", "--", "?", "...", ...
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

func snippet(v string) string {
	s := strings.Join(strings.Fields(v), " ")
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60]) + "..."
	}
	return s
}
