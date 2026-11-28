package workflow

import (
	"regexp"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// ReviewOnlyTask is the category of the advisory plan finding raised for a task
// whose only job reads as reviewing or verifying work. The harness already runs
// the build, the tests, every verify command and an adversarial review after
// every task, so such a task changes nothing and, under autopilot, can only be
// closed as satisfied or parked.
const ReviewOnlyTask = "review_only_task"

var (
	reviewOnlyLead  = regexp.MustCompile(`(?i)^\s*(independently\s+)?(re-?verify|verify|validate|review|audit|confirm|double-check|check)\b`)
	reviewOnlyBody  = regexp.MustCompile(`(?i)(run the verify|run all verify|fix only if|only if a defect|if a defect is found)`)
	buildsSomething = regexp.MustCompile(`(?i)\b(add|write|create|implement|build|introduce|refactor|extend)\b`)
)

// reviewOnlyTaskFinding flags a task whose title starts with a review or
// verification verb, or whose statement says to run the verify commands and fix
// only if something is wrong, and that names nothing to add, write or build.
// Heuristic and advisory: a person decides.
func reviewOnlyTaskFinding(t domain.Task) (domain.Finding, bool) {
	stmt := strings.TrimSpace(t.Statement)
	if !(reviewOnlyLead.MatchString(t.Title) || reviewOnlyBody.MatchString(stmt)) || buildsSomething.MatchString(t.Title+" "+stmt) {
		return domain.Finding{}, false
	}
	return domain.Finding{
		Severity: domain.SeverityLow, Confidence: domain.ConfidenceMedium,
		Category: ReviewOnlyTask, Advisory: true,
		Finding:        t.Code + " only reviews or verifies; it produces no code or test change",
		Evidence:       t.Title,
		Impact:         "the harness already runs build, tests, every verify command and an adversarial review after each task, so this task will change nothing",
		Recommendation: "merge it into the task that implements the requirement, or make it add a concrete code or test change",
		Note:           "heuristic: keyword match on the task title and statement",
	}, true
}
