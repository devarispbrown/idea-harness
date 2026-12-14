package workflow

import (
	"context"
	"fmt"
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

// droppedOf lists the earlier uncited blocking findings that the output no
// longer contains at any severity: a retry that omits a blocker instead of
// citing it.
func droppedOf(prior []roles.Uncited, obj map[string]any) []roles.Uncited {
	var out []roles.Uncited
	items, _ := obj["findings"].([]any)
	for _, p := range prior {
		found := false
		for _, it := range items {
			m, _ := it.(map[string]any)
			if text, _ := m["finding"].(string); strings.TrimSpace(text) != "" && similarJudgment(text, p.Finding) {
				found = true
				break
			}
		}
		if !found {
			out = append(out, p)
		}
	}
	return out
}

// downgradesOf finds findings in the accepted output that a retry lowered
// from a blocking severity after the gate asked for a citation: the same
// finding text, now not critical/high.
func downgradesOf(prior []roles.Uncited, obj map[string]any) map[int]string {
	if len(prior) == 0 {
		return nil
	}
	out := map[int]string{}
	items, _ := obj["findings"].([]any)
	for i, it := range items {
		m, _ := it.(map[string]any)
		sev, _ := m["severity"].(string)
		if sev == "critical" || sev == "high" {
			continue
		}
		text, _ := m["finding"].(string)
		for _, p := range prior {
			if strings.TrimSpace(text) != "" && similarJudgment(text, p.Finding) {
				out[i] = p.Severity
				break
			}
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
