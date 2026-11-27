package workflow

import (
	"context"
	"strings"
)

// IsDriven reports whether autopilot runs an initiative: it has a release
// branch (idea/*) or any autopilot journal event. It is a cheap query, for the
// notification mute.
func (e *Engine) IsDriven(ctx context.Context, initiativeID string) bool {
	ini, err := e.db.GetInitiative(ctx, initiativeID)
	if err != nil {
		return false
	}
	if strings.HasPrefix(ini.GitBranch, "idea/") {
		return true
	}
	has, _ := e.db.HasEventPrefix(ctx, initiativeID, "autopilot.")
	return has
}
