package workflow

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/roles"
)

// contractAttempts is runModel's bound on model attempts for one step.
const contractAttempts = 3

// ContractViolationError is what a step fails with when the model's output
// kept breaking its role contract (internal/roles Outputs) through every
// attempt and nothing usable was produced. It names the role and every
// missing piece, so the failure reason shown on `idea status` and in the
// inbox says what to fix, not just that something was malformed.
type ContractViolationError struct {
	Role, Schema string
	Problems     []string
}

func (e *ContractViolationError) Error() string {
	return fmt.Sprintf("the %s output did not meet the %s role contract after every attempt: %s",
		e.Schema, e.Role, strings.Join(e.Problems, "; "))
}

// contractCheck is the acceptance gate for one step's decoded output. A zero
// Result means the role has no rule for the schema or the output meets it, so
// a valid output passes through unchanged.
//
// Citation is only demanded when the project's own convergence rules demand
// it: with require_citation=false, or the legacy loop, an uncited blocking
// finding is legitimate and must not be rejected here.
func contractCheck(rc roles.RoleContract, schemaName string, obj map[string]any, conv config.ConvergenceConfig) roles.Result {
	if len(rc.Outputs) == 0 || obj == nil {
		return roles.Result{}
	}
	eff := conv.Effective()
	return rc.Validate(schemaName, obj, roles.Options{
		CiteBlocking: eff.CitationRequired() && !eff.Legacy(),
		CriticalOnly: eff.GateSeverity == "critical",
	})
}

type contractOutcomeKey struct{}

// withContractOutcome asks runModel to report what the role-contract gate did
// to the accepted output. The caller that parses the output into findings
// passes the returned outcome to note(); nothing is kept anywhere else.
func withContractOutcome(ctx context.Context) (context.Context, *contractOutcome) {
	o := &contractOutcome{}
	return context.WithValue(ctx, contractOutcomeKey{}, o), o
}

func contractOutcomeFrom(ctx context.Context) *contractOutcome {
	o, _ := ctx.Value(contractOutcomeKey{}).(*contractOutcome)
	return o
}

// contractOutcome is what the gate did to an accepted output.
type contractOutcome struct {
	attempts   int            // model attempts made when the output was accepted
	uncited    map[int]bool   // blocking findings still uncited
	downgraded map[int]string // finding index -> severity it was raised at before the retry lowered it
}

// Pairing earlier findings with a retry's. A retry that adds a citation
// rewords as it goes ("handler.go: the handler panics on an empty body" for
// "The handler panics when the request body is empty"), so exact or
// near-exact text cannot say whether a finding survived.
const (
	pairThreshold = 0.4  // token Jaccard needed to pair two findings by text
	pairCategory  = 0.15 // bonus when the category matches too
)

type findingView struct {
	sev, category string
	toks          map[string]bool
}

var (
	pairWord   = regexp.MustCompile(`[a-z][a-z0-9_]*`)
	pairPath   = regexp.MustCompile(`[\w-]+(?:/[\w.-]+)+|\b[\w-]+\.[a-z]{1,5}\b`)
	pairCode   = regexp.MustCompile(`(?i)\b(?:REQ|TASK|OBJ|MET)[- ]?\d+\b`)
	pairNoise  = map[string]bool{"line": true, "file": true}
	severities = map[string]int{"critical": 2, "high": 1}
)

// findingTokens normalises a finding's text: lowercase, with file paths, line
// numbers and requirement codes -- the things a citation adds -- removed.
func findingTokens(text string) map[string]bool {
	text = strings.ToLower(text)
	text = pairPath.ReplaceAllString(text, " ")
	text = pairCode.ReplaceAllString(text, " ")
	out := map[string]bool{}
	for _, w := range pairWord.FindAllString(text, -1) {
		if !pairNoise[w] {
			out[w] = true
		}
	}
	return out
}

func findingViews(obj map[string]any) []findingView {
	items, _ := obj["findings"].([]any)
	out := make([]findingView, len(items))
	for i, it := range items {
		m, _ := it.(map[string]any)
		text, _ := m["finding"].(string)
		out[i].toks = findingTokens(text)
		out[i].sev, _ = m["severity"].(string)
		out[i].category, _ = m["category"].(string)
		out[i].category = strings.ToLower(strings.TrimSpace(out[i].category))
	}
	return out
}

func tokenJaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for t := range a {
		if b[t] {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}

// pairFindings maps each earlier finding's index to its counterpart in the
// retry: greedily by best text score (so a reorder pairs correctly), then, if
// both lists are the same length, whatever is left by position.
func pairFindings(prior, next []findingView) map[int]int {
	type cand struct {
		i, j  int
		score float64
	}
	var cands []cand
	for i := range prior {
		for j := range next {
			sc := tokenJaccard(prior[i].toks, next[j].toks)
			if prior[i].category != "" && prior[i].category == next[j].category {
				sc += pairCategory
			}
			if sc >= pairThreshold {
				cands = append(cands, cand{i, j, sc})
			}
		}
	}
	sort.SliceStable(cands, func(x, y int) bool { return cands[x].score > cands[y].score })
	pairs := map[int]int{}
	usedNext := map[int]bool{}
	for _, c := range cands {
		if _, ok := pairs[c.i]; ok || usedNext[c.j] {
			continue
		}
		pairs[c.i], usedNext[c.j] = c.j, true
	}
	if len(prior) == len(next) {
		j := 0
		for i := range prior {
			if _, ok := pairs[i]; ok {
				continue
			}
			for usedNext[j] {
				j++
			}
			pairs[i], usedNext[j] = j, true
		}
	}
	return pairs
}

// atLeast counts findings at or above a blocking severity.
func atLeast(vs []findingView, sev string) int {
	n := 0
	for _, v := range vs {
		if severities[v.sev] >= severities[sev] && severities[v.sev] > 0 {
			n++
		}
	}
	return n
}

// droppedOf lists the earlier uncited blocking findings that a retry's output
// no longer carries: with no counterpart in it, and with fewer findings at
// that severity or higher than before. A retry that omits a blocker instead
// of citing it has not fixed it.
func droppedOf(prior []roles.Uncited, priorObj, obj map[string]any) []roles.Uncited {
	pv, nv := findingViews(priorObj), findingViews(obj)
	pairs := pairFindings(pv, nv)
	var out []roles.Uncited
	for _, p := range prior {
		if _, ok := pairs[p.Index]; ok {
			continue
		}
		if atLeast(nv, p.Severity) < atLeast(pv, p.Severity) {
			out = append(out, p)
		}
	}
	return out
}

// downgradesOf finds findings in the accepted output that a retry lowered
// from a blocking severity after the gate asked for a citation.
func downgradesOf(prior []roles.Uncited, priorObj, obj map[string]any) map[int]string {
	if len(prior) == 0 || priorObj == nil {
		return nil
	}
	pv, nv := findingViews(priorObj), findingViews(obj)
	pairs := pairFindings(pv, nv)
	out := map[int]string{}
	for _, p := range prior {
		if j, ok := pairs[p.Index]; ok && severities[nv[j].sev] == 0 {
			out[j] = p.Severity
		}
	}
	return out
}

// note adds a visible note to the findings the gate touched: an uncited
// blocking finding that survived every retry (it still blocks), or a blocking
// finding the reviewer lowered rather than cite. Built from what runModel
// actually did. Safe on a nil outcome.
func (o *contractOutcome) note(findings []domain.Finding) {
	if o == nil {
		return
	}
	for i := range findings {
		f := &findings[i]
		switch {
		case o.uncited[i]:
			f.Note = joinNote(f.Note, fmt.Sprintf("the reviewer did not cite a file or requirement for this blocking finding after %d attempt(s); it blocks as raised", o.attempts))
		case o.downgraded[i] != "":
			f.Note = joinNote(f.Note, fmt.Sprintf("raised as %s, then lowered to %s when asked to cite it; the reviewer gave no citation", o.downgraded[i], f.Severity))
		}
	}
}
