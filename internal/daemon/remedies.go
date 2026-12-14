package daemon

import (
	"regexp"
	"strings"
)

// Remedy is one way out of a 409, in both of the harness's surfaces: the CLI
// command the message names and the HTTP call that does the same thing. A 409
// body used to carry prose that named only the CLI command, which an API client
// or the web UI cannot run (UX pass, API audit).
//
// API is the call, followed literally: Method, Path and Body. It is nil when
// the command cannot be turned into one call exactly (an unknown command, a
// flag or argument that changes what the call does). A wrong call is worse than
// none, so the CLI text is then all there is.
type Remedy struct {
	CLI string   `json:"cli"`
	API *APICall `json:"api,omitempty"`
}

// APICall is one HTTP request. {projectId} is the project the request was made
// against. {initiativeId} stands for the initiative the command works on (the
// CLI's "current initiative"); an id the command text names is filled in.
type APICall struct {
	Method string         `json:"method"`
	Path   string         `json:"path"`
	Body   map[string]any `json:"body,omitempty"`
}

const (
	pIni  = "/api/v1/projects/{projectId}/initiatives/{initiativeId}"
	pProj = "/api/v1/projects/{projectId}"
)

var (
	backticked = regexp.MustCompile("`([^`]+)`")
	changeRef  = regexp.MustCompile(`^CHG-\d+$`)
)

// remedyFor maps one command (the text inside backticks) to the call that
// does the same thing, or nil. It matches the whole token list: any flag or
// positional argument it does not know makes the answer nil.
func remedyFor(cmd string) *APICall {
	t := strings.Fields(cmd)
	if len(t) < 2 || t[0] != "idea" {
		return nil
	}
	post := func(path string, body map[string]any) *APICall {
		return &APICall{Method: "POST", Path: path, Body: body}
	}
	switch strings.Join(t[1:], " ") {
	case "verify":
		return post(pIni+"/verify", nil)
	case "reject PLAN":
		return post(pIni+"/revise-plan", nil)
	case "reject PRD":
		return post(pIni+"/revise", nil)
	case "approve PLAN":
		return post(pIni+"/approve-plan", nil)
	case "approve PRD":
		return post(pIni+"/approve", nil)
	case "retry":
		return post(pIni+"/retry", nil)
	case "pr":
		return post(pIni+"/pr", nil)
	case "release approve":
		return post(pIni+"/release/approve", map[string]any{"pr": false})
	case "release approve --pr":
		return post(pIni+"/release/approve", map[string]any{"pr": true})
	case "inbox":
		return &APICall{Method: "GET", Path: pProj + "/inbox"}
	case "status":
		return &APICall{Method: "GET", Path: pIni + "/next"}
	}
	// idea review CHG-n rerun|approve|reject: the change set is named in the
	// command, and the API's verdict words are not the CLI's.
	if len(t) == 4 && t[1] == "review" && changeRef.MatchString(t[2]) {
		verdict := map[string]string{"rerun": "rerun", "approve": "approved", "reject": "rejected"}[t[3]]
		if verdict != "" {
			return post(pProj+"/change-sets/"+t[2]+"/review", map[string]any{"verdict": verdict})
		}
	}
	return nil
}

// remediesIn finds the CLI commands a message names in backticks and pairs each
// with its HTTP equivalent where there is an exact one.
func remediesIn(msg string) []Remedy {
	var out []Remedy
	seen := map[string]bool{}
	for _, m := range backticked.FindAllStringSubmatch(msg, -1) {
		cmd := strings.TrimSpace(m[1])
		if !strings.HasPrefix(cmd, "idea ") || seen[cmd] {
			continue
		}
		seen[cmd] = true
		out = append(out, Remedy{CLI: cmd, API: remedyFor(cmd)})
	}
	return out
}
