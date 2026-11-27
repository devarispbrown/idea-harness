package workflow

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/git"
)

// commitMessage is cs's commit subject, `<TASK-n>: <title> [REQ-a, REQ-b]
// (CHG-n)` (milestone 10, AC-8). A lookup failure is non-fatal, as it always
// was: the pieces that could not be read are left out rather than failing the
// apply.
func (e *Engine) commitMessage(ctx context.Context, cs *domain.ChangeSet) string {
	var taskCode, title string
	var reqCodes []string
	if cs.TaskID != "" {
		if tasks, err := e.db.ListTasks(ctx, cs.InitiativeID); err == nil {
			for _, t := range tasks {
				if t.ID != cs.TaskID {
					continue
				}
				taskCode, title = t.Code, sanitizeCommitTitle(t.Title)
				if reqs, err := e.db.ListRequirements(ctx, cs.InitiativeID); err == nil {
					byID := make(map[string]string, len(reqs))
					for _, r := range reqs {
						byID[r.ID] = r.Code
					}
					// ListTasks leaves RequirementIDs empty (they are graph edges).
					linked, _, _ := e.db.TaskEdges(ctx, cs.InitiativeID, t.ID)
					for _, id := range linked {
						if code := byID[id]; code != "" {
							reqCodes = append(reqCodes, code)
						}
					}
					sort.Slice(reqCodes, func(i, j int) bool { return codeLess(reqCodes[i], reqCodes[j]) })
				}
				break
			}
		}
	}
	return git.CommitMessage(taskCode, title, reqCodes, cs.HumanID)
}

// codeLess orders human codes numerically, so REQ-2 sorts before REQ-10.
func codeLess(a, b string) bool {
	ap, an := splitCode(a)
	bp, bn := splitCode(b)
	if ap != bp {
		return ap < bp
	}
	if an != bn {
		return an < bn
	}
	return a < b
}

func splitCode(c string) (prefix string, n int) {
	i := strings.LastIndex(c, "-")
	if i < 0 {
		return c, 0
	}
	n, err := strconv.Atoi(c[i+1:])
	if err != nil {
		return c, 0
	}
	return c[:i], n
}
