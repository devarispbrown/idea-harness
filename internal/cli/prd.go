package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/glamour"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

type cliArtifact struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Version int    `json:"version"`
	Status  string `json:"status"`
}

type cliArtifactBody struct {
	Kind    string `json:"kind"`
	Version int    `json:"version"`
	Body    string `json:"body"`
}

// cmdPRD renders the PRD (or another artifact) with Glamour (§64). This used
// to duplicate cmdExport's bug: it indexed args[0] directly for the kind (so a
// stray flag was silently treated as one) and picked the last artifact of that
// kind in the whole project, with no initiative scoping — in a project with
// more than one initiative it could render an artifact from a different
// initiative than the one the caller is working on. It now shares
// resolveInitiative + resolveArtifact (explain_export.go) with cmdExport, so
// `idea prd`, `idea export prd` and `idea plan` all agree on which artifact to
// show — `idea prd [kind] [initiative]`.
func cmdPRD(a cmdArgs, stdout, stderr io.Writer) error {
	positional := a.positional
	kind := "prd"
	// The first argument is a kind only when it names one: `idea show prd
	// <initiative>` reaches here as [<initiative>], and reading the id as a
	// kind made the documented example fail with "no artifact yet".
	if len(positional) > 0 && domain.ArtifactKind(positional[0]).Valid() {
		kind = positional[0]
		positional = positional[1:]
	}

	c, projectID, err := connect()
	if err != nil {
		return err
	}
	iniID, err := resolveInitiative(c, projectID, positional)
	if err != nil {
		return err
	}
	target, err := resolveArtifact(c, projectID, iniID, kind)
	if err != nil {
		return err
	}

	var body cliArtifactBody
	if err := c.do("GET", "/api/v1/projects/"+projectID+"/artifacts/"+target.ID+"/body", nil, &body); err != nil {
		return err
	}

	// The PRD's own text names requirements by title, not by code, and the
	// codes are what `idea verify`, `idea trace` and the rest take -- and a
	// revision renumbers them. List the live ones under the document.
	// On a terminal it follows the document; piped (`idea show prd > prd.md`)
	// it goes to stderr so the file stays the PRD alone.
	var footerOut io.Writer = stderr
	if colorEnabled {
		footerOut = stdout
	}
	footer := ""
	if kind == "prd" {
		var u cliUnderstanding
		if err := c.do("GET", initiativeResource(projectID, iniID, "understanding"), nil, &u); err == nil && len(u.Requirements) > 0 {
			var b strings.Builder
			b.WriteString("\nRequirement codes (current):\n")
			for _, r := range u.Requirements {
				fmt.Fprintf(&b, "  %s  %s\n", r.Code, strings.SplitN(strings.TrimSpace(r.Statement), "\n", 2)[0])
			}
			footer = b.String()
		}
	}

	if !colorEnabled {
		fmt.Fprintln(stdout, body.Body)
		fmt.Fprint(footerOut, footer)
		return nil
	}
	rendered, err := glamour.Render(body.Body, "auto")
	if err != nil {
		// Fall back to plain markdown if glamour fails.
		fmt.Fprintln(stdout, body.Body)
		fmt.Fprint(footerOut, footer)
		return nil
	}
	fmt.Fprintln(stdout, rendered)
	fmt.Fprint(footerOut, footer)
	return nil
}
