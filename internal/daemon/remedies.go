package daemon

import (
	"regexp"
	"strings"
)

// Remedy is one way out of a 409, in both of the harness's surfaces: the CLI
// command the message names and the HTTP call that does the same thing. A 409
// body used to carry prose that named only the CLI command, which an API client
// or the web UI cannot run (UX pass, API audit).
type Remedy struct {
	CLI string `json:"cli"`
	API string `json:"api"`
}

// remedyTable maps a CLI command, matched as a prefix of the backticked text in
// a message, to the HTTP call that does the same thing. {projectId} and {id}
// are the request's own path parameters; they stay as templates because the
// message is written without them.
var remedyTable = []struct{ cli, api string }{
	{"idea reject PLAN", "POST /api/v1/projects/{projectId}/initiatives/{id}/revise-plan"},
	{"idea reject PRD", "POST /api/v1/projects/{projectId}/initiatives/{id}/revise"},
	{"idea approve PLAN", "POST /api/v1/projects/{projectId}/initiatives/{id}/approve-plan"},
	{"idea approve PRD", "POST /api/v1/projects/{projectId}/initiatives/{id}/approve"},
	{"idea verify", "POST /api/v1/projects/{projectId}/initiatives/{id}/verify"},
	{"idea budget", "PUT /api/v1/projects/{projectId}/initiatives/{id}/budget"},
	{"idea inbox", "GET /api/v1/projects/{projectId}/inbox"},
	{"idea status", "GET /api/v1/projects/{projectId}/initiatives/{id}/next"},
	{"idea review", "POST /api/v1/projects/{projectId}/change-sets/{id}/review"},
	{"idea pr", "POST /api/v1/projects/{projectId}/initiatives/{id}/pr"},
	{"idea release approve", "POST /api/v1/projects/{projectId}/initiatives/{id}/release/approve"},
	{"idea retry", "POST /api/v1/projects/{projectId}/initiatives/{id}/retry"},
}

var backticked = regexp.MustCompile("`([^`]+)`")

// remediesIn finds the CLI commands a message names in backticks and pairs each
// with its HTTP equivalent. A command with no entry in remedyTable is left out
// rather than guessed at; the prose still names it.
func remediesIn(msg string) []Remedy {
	var out []Remedy
	seen := map[string]bool{}
	for _, m := range backticked.FindAllStringSubmatch(msg, -1) {
		cmd := strings.TrimSpace(m[1])
		if !strings.HasPrefix(cmd, "idea ") {
			continue
		}
		// Longest prefix wins ("idea release approve" before "idea review").
		idx := -1
		for i, e := range remedyTable {
			if strings.HasPrefix(cmd, e.cli) && (idx < 0 || len(e.cli) > len(remedyTable[idx].cli)) {
				idx = i
			}
		}
		if idx < 0 || seen[remedyTable[idx].cli] {
			continue
		}
		seen[remedyTable[idx].cli] = true
		out = append(out, Remedy{CLI: cmd, API: remedyTable[idx].api})
	}
	return out
}
