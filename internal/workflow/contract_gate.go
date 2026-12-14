package workflow

import (
	"fmt"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/config"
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

// contractProblems is the acceptance gate for one step's decoded output. It
// returns nil when the role has no rule for the schema (or the output meets
// it), so a valid output passes through unchanged.
//
// Citation is only demanded when the project's own convergence rules demand
// it: with require_citation=false, or the legacy loop, an uncited blocking
// finding is legitimate and must not be rejected here.
func contractProblems(roleName, schemaName string, obj map[string]any, conv config.ConvergenceConfig) []string {
	rc, err := roles.Load(roleName)
	if err != nil || obj == nil {
		return nil
	}
	eff := conv.Effective()
	return rc.Validate(schemaName, obj, roles.Options{
		CiteBlocking: eff.CitationRequired() && !eff.Legacy(),
		CriticalOnly: eff.GateSeverity == "critical",
	})
}
