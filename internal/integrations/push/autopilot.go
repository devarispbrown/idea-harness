package push

import "github.com/devarispbrown/idea-harness/internal/integrations"

func autopilotTitle(k integrations.Kind) string { return integrations.AutopilotHeadline(k) }

func autopilotBody(ev integrations.Event) string { return integrations.AutopilotDetail(ev) }
