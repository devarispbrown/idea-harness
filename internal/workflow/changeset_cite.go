package workflow

import (
	"context"
	"fmt"
	"strings"

	ccontext "github.com/devarispbrown/idea-harness/internal/context"
	"github.com/devarispbrown/idea-harness/internal/domain"
)

const (
	citeMaxRequirements = 8
	citeStatementRunes  = 160
)

// changeSetCitationInputs gives the change-set reviewer something to cite for
// a "missing X" blocker, which no line of the diff can point at: the task's
// code and the codes and statements of the requirements it implements. It is
// short (at most citeMaxRequirements one-line entries) and empty when the
// change set has no task, so such a review's prompt is exactly what it was.
func (e *Engine) changeSetCitationInputs(ctx context.Context, cs *domain.ChangeSet) []ccontext.Input {
	var b strings.Builder
	if cs.TaskID != "" {
		if t, err := e.db.GetTask(ctx, cs.TaskID); err == nil && t.Code != "" {
			fmt.Fprintf(&b, "Task %s: %s\n", t.Code, squashLine(t.Title, citeStatementRunes))
		}
	}
	reqs, err := e.implementedRequirements(ctx, cs)
	if err != nil {
		reqs = nil
	}
	// A superseded requirement's code is stale: citing it would point at
	// nothing live. (implementedRequirements itself is shared with verify and
	// left as it is.)
	reqs = activeRequirements(reqs)
	for i, r := range reqs {
		if i == citeMaxRequirements {
			fmt.Fprintf(&b, "- ... and %d more\n", len(reqs)-i)
			break
		}
		if r.Code != "" {
			fmt.Fprintf(&b, "- %s: %s\n", r.Code, squashLine(r.Statement, citeStatementRunes))
		}
	}
	if b.Len() == 0 {
		return nil
	}
	return []ccontext.Input{{Selector: "implements", Content: "The task and requirements this change set implements. " +
		"A critical/high finding about something missing or wrong that no line of the diff shows must set `requirement` to the code it is about " +
		"(a finding about a specific file sets `path` instead).\n" + b.String()}}
}

// squashLine collapses whitespace and cuts s to n runes.
func squashLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}
