package review

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// VerifySourceGrep is the category of the finding VerifySourceGrepChecks
// raises for a verify command that only searches source text.
const VerifySourceGrep = "verify_source_grep"

// VerifySourceGrepChecks reports acceptance criteria whose verify command is
// nothing but a text search over source files (`grep -q 'todo.Item{'
// cmd/todo/main.go`). Code that merely contains the text passes, whether or
// not it works: in real run 13 the implementer added unused `todo.Item{}`
// values to main.go so such a command would pass, and the change-set reviewer
// could only call the frozen command weak, which never blocks. The finding is
// high and blocking on the PRD review, so the PRD revision turns the
// criterion into a check of behavior before anything is built on it.
func VerifySourceGrepChecks(initiativeID string, reqs []domain.Requirement) []domain.Finding {
	var out []domain.Finding
	for _, r := range reqs {
		for i, ac := range r.AcceptanceCriteria {
			if !ac.MachineCheckable() {
				continue
			}
			files := SourceGrepOnly(ac.Verify)
			if len(files) == 0 {
				continue
			}
			out = append(out, domain.Finding{
				InitiativeID: initiativeID,
				Severity:     domain.SeverityHigh,
				Confidence:   domain.ConfidenceHigh,
				Category:     VerifySourceGrep,
				Finding: fmt.Sprintf("%s acceptance criterion %d: the verify command only searches the source text of %s, so code that contains the text passes whether or not it works",
					r.Code, i+1, strings.Join(files, ", ")),
				Evidence: strings.TrimSpace(ac.Verify),
				Impact:   "the implementer can satisfy the criterion by writing the text anywhere, even in unused code, and the command is frozen once the PRD is approved",
				Recommendation: "check behavior instead: run the program or a test and check its output or exit status " +
					"(for example `go run ./cmd/x | grep -q '^1 '` or `go test -run TestName ./pkg`). " +
					"A criterion about how the code is written, not what it does, belongs in a unit test or should be dropped",
				TargetType: "requirement",
				TargetID:   r.ID,
			})
		}
	}
	return out
}

var (
	// grepWordRe is a text-search command, optionally negated.
	grepWordRe = regexp.MustCompile(`^(!\s+)?(git\s+grep|grep|egrep|fgrep|rg|ag|ack)\s`)
	// sourceExtRe is a source file a grep reads.
	sourceExtRe = regexp.MustCompile(`\.(go|py|js|jsx|ts|tsx|mjs|cjs|rb|rs|java|kt|kts|cs|php|c|h|cc|cpp|hpp|swift|scala|ex|exs|dart|vue|svelte|sh|sql|proto)$`)
	// quietRedirectRe is a redirect that only silences a grep.
	quietRedirectRe = regexp.MustCompile(`\s[12]?>\s*/dev/null|\s2>&1`)
)

// SourceGrepOnly returns the source files cmd searches when cmd is nothing but
// text searches over source files: every segment joined by && || ; is a grep
// family command whose last operand is a source file, or a no-op (true, :,
// echo, cd) that cannot make the check stronger. A pipe, a command
// substitution, a redirect other than to /dev/null, or any other command
// makes it something else, and nil is returned; so does a grep over docs,
// output or a test log. Quoted text (a pattern such as 'Shuffle|Sample') is
// not read as shell syntax.
func SourceGrepOnly(cmd string) []string {
	c := strings.TrimSpace(cmd)
	if c == "" {
		return nil
	}
	bare := quietRedirectRe.ReplaceAllString(" "+unquoted(c), " ")
	if strings.ContainsAny(bare, "`<>") || strings.Contains(bare, "$(") ||
		strings.Contains(strings.ReplaceAll(bare, "||", ""), "|") {
		return nil
	}
	var files []string
	for _, seg := range splitSequence(c) {
		seg = strings.TrimSpace(quietRedirectRe.ReplaceAllString(" "+seg, " "))
		words := shellWords(seg)
		if len(words) == 0 {
			continue
		}
		switch words[0] {
		case "true", ":", "echo", "cd", "printf":
			continue // cannot make the check stronger
		}
		if !grepWordRe.MatchString(seg + " ") {
			return nil
		}
		var operands []string
		for _, w := range words[1:] {
			if w == "grep" && words[0] == "git" {
				continue
			}
			if !strings.HasPrefix(w, "-") && w != "!" {
				operands = append(operands, w)
			}
		}
		// A pattern and at least one file: `grep -q 'main.go'` reads stdin.
		if len(operands) < 2 || words[0] == "!" && len(operands) < 3 {
			return nil
		}
		last := operands[len(operands)-1]
		if !sourceExtRe.MatchString(last) {
			return nil
		}
		files = append(files, path.Clean(last))
	}
	return files
}

// unquoted is c with the text inside quotes removed (the quotes kept).
func unquoted(c string) string {
	var b strings.Builder
	var quote byte
	for i := 0; i < len(c); i++ {
		ch := c[i]
		switch {
		case quote != 0:
			if ch == quote {
				quote = 0
				b.WriteByte(ch)
			}
		case ch == '\'' || ch == '"':
			quote = ch
			b.WriteByte(ch)
		default:
			b.WriteByte(ch)
		}
	}
	return b.String()
}

// shellWords splits seg into words, keeping quoted text in one word without
// its quotes. It is enough for the flags and operands of a grep, not a shell.
func shellWords(seg string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	in := false
	for i := 0; i < len(seg); i++ {
		ch := seg[i]
		switch {
		case quote != 0:
			if ch == quote {
				quote = 0
			} else {
				cur.WriteByte(ch)
			}
		case ch == '\'' || ch == '"':
			quote, in = ch, true
		case ch == ' ' || ch == '\t':
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteByte(ch)
			in = true
		}
	}
	if in {
		out = append(out, cur.String())
	}
	return out
}

// splitSequence splits c on && || ; and newline, outside quotes.
func splitSequence(c string) []string {
	var out []string
	var quote byte
	start := 0
	for i := 0; i < len(c); i++ {
		ch := c[i]
		switch {
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case ch == '\'' || ch == '"':
			quote = ch
		case ch == ';' || ch == '\n':
			out = append(out, c[start:i])
			start = i + 1
		case (ch == '&' || ch == '|') && i+1 < len(c) && c[i+1] == ch:
			out = append(out, c[start:i])
			start = i + 2
			i++
		}
	}
	return append(out, c[start:])
}
