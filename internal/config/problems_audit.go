package config

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/roles"
)

// extraModelRoles are role keys the workflow resolves a model for that have no
// role contract of their own: the coding agent's implementer and the
// image-description (vision) model.
var extraModelRoles = []string{"implementer", "vision"}

// modelRoleNames is every key under `models:` that something reads.
func modelRoleNames() []string {
	return append(roles.Names(), extraModelRoles...)
}

// imageRefPattern is the conservative shape of a container image reference:
// [registry[:port]/]repo[:tag][@sha256:digest]. It exists to catch a typo, a
// stray space, or a value that begins with "-" (which `docker run` would read
// as a flag), not to re-implement docker's grammar.
var imageRefPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\-/]*(:[A-Za-z0-9._\-]+)?(@sha256:[0-9a-f]{64})?$`)

// validImageRef reports whether ref looks like a usable image reference.
func validImageRef(ref string) bool {
	if strings.Contains(ref, "//") || strings.HasSuffix(ref, "/") {
		return false
	}
	// A registry host with a port puts a colon before the first slash.
	// Accept "host:5000/repo[:tag]" by testing the part after the first slash.
	if i := strings.Index(ref, "/"); i > 0 && strings.Contains(ref[:i], ":") {
		host, rest, _ := strings.Cut(ref, "/")
		hostName, port, _ := strings.Cut(host, ":")
		if hostName == "" || port == "" || !imageRefPattern.MatchString(hostName) || !imageRefPattern.MatchString(rest) {
			return false
		}
		return strings.Trim(port, "0123456789") == ""
	}
	return imageRefPattern.MatchString(ref)
}

// auditProblems are the findings that were silently accepted before: a role
// name nothing reads, and an image reference docker would refuse.
func auditProblems(h HarnessConfig) []Problem {
	var problems []Problem
	valid := map[string]bool{}
	for _, r := range modelRoleNames() {
		valid[r] = true
	}
	for _, role := range sortedKeys(h.Models) {
		if valid[role] {
			continue
		}
		problems = append(problems, Problem{
			Severity: SeverityWarn,
			Field:    fmt.Sprintf("harness.models.%s", role),
			Message: fmt.Sprintf("%q is not a role the harness reads, so this override is ignored (a typo?). Roles: %s",
				role, strings.Join(modelRoleNames(), ", ")),
		})
	}
	for _, f := range []struct{ field, image string }{
		{"harness.check.image", h.Check.Image},
		{"harness.executor.image", h.Executor.Image},
	} {
		if f.image != "" && !validImageRef(f.image) {
			problems = append(problems, Problem{
				Severity: SeverityWarn,
				Field:    f.field,
				Message: fmt.Sprintf("%q is not a valid container image reference (expected [registry/]name[:tag][@sha256:…]); docker will refuse it at the first run",
					f.image),
			})
		}
	}
	return problems
}
