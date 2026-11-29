package review

import (
	"fmt"
	"strings"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// VerifyNotPOSIX is the category of the finding VerifyShellChecks raises for a
// verify command that uses shell syntax POSIX sh does not have.
const VerifyNotPOSIX = "verify_not_posix"

// VerifyShellChecks reports acceptance criteria whose verify command uses a
// bash-only construct. Verify commands run as `sh -c` in the check sandbox, and
// in the usual toolchain images (Debian, Alpine) sh is dash or busybox, which
// reject these with a syntax error, fail them as "not found" ([[, source), or
// read them differently (&> backgrounds the command). Such a criterion can never pass, whatever
// the implementer does, so under autopilot it would only burn fix rounds and
// park the task. The finding is high and blocking on the PRD review, so the
// PRD revision rewrites the command before anything is built on it.
func VerifyShellChecks(initiativeID string, reqs []domain.Requirement) []domain.Finding {
	var out []domain.Finding
	for _, r := range reqs {
		for i, ac := range r.AcceptanceCriteria {
			if !ac.MachineCheckable() {
				continue
			}
			what := BashOnlySyntax(ac.Verify)
			if what == "" {
				continue
			}
			out = append(out, domain.Finding{
				InitiativeID: initiativeID,
				Severity:     domain.SeverityHigh,
				Confidence:   domain.ConfidenceHigh,
				Category:     VerifyNotPOSIX,
				Finding:      fmt.Sprintf("%s acceptance criterion %d: the verify command uses %s, which POSIX sh does not have", r.Code, i+1, what),
				Evidence:     strings.TrimSpace(ac.Verify),
				Impact:       "verify commands run as sh -c (dash in most toolchain images), where this one fails or misbehaves every time, so the criterion can never pass",
				Recommendation: "rewrite the command in POSIX sh: no <( ) or >( ), [[ ]], (( )), <<<, |&, &>, arrays, " +
					"`function` or `source`; for example, chain simple commands with &&",
				TargetType: "requirement",
				TargetID:   r.ID,
			})
		}
	}
	return out
}

// BashOnlySyntax names the first bash-only construct in cmd, outside quotes,
// comments and here-document bodies, or returns "". It looks for what dash and
// busybox sh reject or read differently: process substitution, [[ ]], an
// (( )) arithmetic command, here-strings, |&, &>, == inside [ ], array
// assignment, the function keyword and source. It is a conservative scan, not
// a parser: it skips quoted text and does not flag what it cannot see clearly,
// because a false positive blocks the PRD review.
func BashOnlySyntax(cmd string) string {
	var quote byte
	wordStart := true // at the start of a command word
	var heredocs []string
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		rest := cmd[i:]
		switch {
		case c == '\\':
			i++
			wordStart = false
			continue
		case c == '\'' || c == '"':
			quote = c
			wordStart = false
			continue
		case c == '#' && (i == 0 || isBlankOrOp(cmd[i-1])):
			// A comment runs to the end of the line.
			if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
				i += nl - 1
				continue
			}
			return ""
		case c == '\n' && len(heredocs) > 0:
			// Skip each pending here-document body, up to its delimiter line.
			j := i + 1
			for _, delim := range heredocs {
				for j < len(cmd) {
					nl := strings.IndexByte(cmd[j:], '\n')
					line := cmd[j:]
					if nl >= 0 {
						line = cmd[j : j+nl]
					}
					if nl < 0 {
						j = len(cmd)
					} else {
						j += nl + 1
					}
					if strings.TrimLeft(line, "\t") == delim {
						break
					}
				}
			}
			heredocs = nil
			i = j - 1
			wordStart = true
			continue
		case strings.HasPrefix(rest, "<(") || strings.HasPrefix(rest, ">("):
			return "process substitution " + rest[:2] + " )"
		case strings.HasPrefix(rest, "<<<"):
			return "a here-string <<<"
		case strings.HasPrefix(rest, "<<"):
			if d, n := heredocDelimiter(rest[2:]); d != "" {
				heredocs = append(heredocs, d)
				i += 1 + n
				wordStart = false
				continue
			}
		case strings.HasPrefix(rest, "|&"):
			return "|&"
		case strings.HasPrefix(rest, "&>"):
			return "&>"
		case c == '$' && strings.HasPrefix(rest, "$(("):
			// POSIX arithmetic expansion: skip to its end.
			if end := strings.Index(rest, "))"); end > 0 {
				i += end + 1
			}
			wordStart = false
			continue
		case wordStart && (strings.HasPrefix(rest, "[[ ") || strings.HasPrefix(rest, "[[\t")):
			return "[[ ]]"
		case wordStart && strings.HasPrefix(rest, "[ "):
			if end := strings.Index(rest, " ]"); end > 0 && strings.Contains(rest[:end], " == ") {
				return "== inside [ ] (use =)"
			}
		case wordStart && strings.HasPrefix(rest, "((") && isArithmetic(rest):
			return "an (( )) arithmetic command"
		case wordStart && hasWord(rest, "function"):
			return "the function keyword"
		case wordStart && hasWord(rest, "source"):
			return "source (use . instead)"
		case wordStart && reservedWordAt(rest) > 0:
			// if, then, while, do, !: the next word starts a command too.
			i += reservedWordAt(rest) - 1
			continue
		}
		switch c {
		case ' ', '\t':
			// whitespace keeps wordStart as it is
		case ';', '&', '|', '\n', '(', '{':
			wordStart = true
		case '=':
			if i+1 < len(cmd) && cmd[i+1] == '(' && isAssignmentName(cmd, i) {
				return "an array assignment"
			}
			wordStart = false
		default:
			wordStart = false
		}
	}
	return ""
}

func isBlankOrOp(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == ';' || b == '&' || b == '|' || b == '(' || b == ')'
}

// reservedWords are the POSIX words after which a command word follows.
var reservedWords = []string{"if", "then", "else", "elif", "while", "until", "do", "!"}

// reservedWordAt is the length of the reserved word s starts with, followed by
// a blank, or 0.
func reservedWordAt(s string) int {
	for _, w := range reservedWords {
		if hasWord(s, w) {
			return len(w)
		}
	}
	return 0
}

// isArithmetic reports whether s, which starts with "((", reads as an
// arithmetic command rather than two nested subshells: it closes with "))"
// and holds an operator but no command separator.
func isArithmetic(s string) bool {
	end := strings.Index(s, "))")
	if end < 0 {
		return false
	}
	inner := s[2:end]
	return !strings.ContainsAny(inner, "&;|") && strings.ContainsAny(inner, "+-*/<>=%")
}

// heredocDelimiter reads the delimiter after "<<" (or "<<-"): an optionally
// quoted word. It returns the delimiter and how many bytes of s it used.
func heredocDelimiter(s string) (string, int) {
	n := 0
	if strings.HasPrefix(s, "-") {
		n++
	}
	for n < len(s) && (s[n] == ' ' || s[n] == '\t') {
		n++
	}
	start := n
	var b strings.Builder
	for n < len(s) && !isBlankOrOp(s[n]) && s[n] != '<' && s[n] != '>' {
		if s[n] != '\'' && s[n] != '"' && s[n] != '\\' {
			b.WriteByte(s[n])
		}
		n++
	}
	if n == start {
		return "", 0
	}
	return b.String(), n
}

// hasWord reports whether s starts with word followed by whitespace.
func hasWord(s, word string) bool {
	if !strings.HasPrefix(s, word) || len(s) == len(word) {
		return false
	}
	next := s[len(word)]
	return next == ' ' || next == '\t'
}

// isAssignmentName reports whether the text just before cmd[eq] (an '=') is a
// shell variable name that starts a word: `arr=(`.
func isAssignmentName(cmd string, eq int) bool {
	j := eq
	for j > 0 {
		b := cmd[j-1]
		if b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') {
			j--
			continue
		}
		break
	}
	if j == eq {
		return false
	}
	return j == 0 || cmd[j-1] == ' ' || cmd[j-1] == '\t' || cmd[j-1] == ';' || cmd[j-1] == '&' || cmd[j-1] == '|' || cmd[j-1] == '\n'
}
