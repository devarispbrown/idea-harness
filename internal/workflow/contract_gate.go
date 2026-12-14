package workflow

import (
	"fmt"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/roles"
)

// ContractViolationError is what a step fails with when the model's output
// kept breaking its role contract (internal/roles Outputs) through every
// attempt. It names the role and every missing piece, so the failure reason
// shown on `idea status` and in the inbox says what to fix, not just that
// something was malformed.
type ContractViolationError struct {
	Role, Schema string
	Problems     []string
}

func (e *ContractViolationError) Error() string {
	return fmt.Sprintf("the %s output did not meet the %s role contract after every attempt: %s",
		e.Schema, e.Role, strings.Join(e.Problems, "; "))
}

// contractAttempts is runModel's bound on model attempts for one step.
const contractAttempts = 3

// contractCheck is the acceptance gate for one step's decoded output. A zero
// Result means the role has no rule for the schema or the output meets it, so
// a valid output passes through unchanged.
//
// Citation is only demanded when the project's own convergence rules demand
// it: with require_citation=false, or the legacy loop, an uncited blocking
// finding is legitimate and must not be rejected here.
func contractCheck(roleName, schemaName string, obj map[string]any, conv config.ConvergenceConfig) roles.Result {
	rc, err := roles.Load(roleName)
	if err != nil || obj == nil {
		return roles.Result{}
	}
	eff := conv.Effective()
	return rc.Validate(schemaName, obj, roles.Options{
		CiteBlocking: eff.CitationRequired() && !eff.Legacy(),
		CriticalOnly: eff.GateSeverity == "critical",
	})
}

// uncitedNote is recorded on a blocking finding the reviewer never cited
// despite every retry. The finding still blocks, exactly as before the gate.
const uncitedNote = "the reviewer did not cite a path or requirement for this blocking finding after %d attempts; it blocks as raised"

// noteUncitedFindings marks the findings contractCheck would have rejected.
// It runs on an accepted output, where any uncited blocking finding can only
// be one that survived every retry.
func noteUncitedFindings(roleName, schemaName string, obj map[string]any, findings []domain.Finding, conv config.ConvergenceConfig) {
	for _, u := range contractCheck(roleName, schemaName, obj, conv).Uncited {
		if u.Index < len(findings) {
			f := &findings[u.Index]
			f.Note = joinNote(f.Note, fmt.Sprintf(uncitedNote, contractAttempts))
		}
	}
}
