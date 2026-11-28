package domain

import (
	"strings"
	"unicode"
)

// subjectLeadIns are first-person and politeness phrases dropped from a git
// subject. Unlike leadIns (a UI label), imperative verbs such as "add" or
// "build" stay: "Add a Reverse function" is a good commit subject.
var subjectLeadIns = []string{
	"i would like to ", "i'd like to ", "i want to ", "i need to ",
	"we would like to ", "we want to ", "we need to ",
	"can you ", "could you ", "would you ",
	"please ", "let's ", "lets ",
}

// CommitSubject derives a git commit subject (<=60 characters) from an idea's
// full text: the first sentence or clause, with first-person and politeness
// lead-ins dropped but the imperative verb kept, first letter capitalized,
// trimmed at a word boundary. Same input, same output. Returns "" for blank
// input. GenerateShortTitle remains the UI label.
func CommitSubject(idea string) string {
	s := strings.TrimSpace(strings.ReplaceAll(idea, "’", "'"))
	for {
		lower := strings.ToLower(s)
		stripped := false
		for _, lead := range subjectLeadIns {
			bare := strings.TrimSuffix(lead, " ")
			if strings.HasPrefix(lower, lead) || strings.HasPrefix(lower, bare+", ") {
				s = strings.TrimLeft(strings.TrimSpace(s[len(bare):]), ", ")
				stripped = true
				break
			}
		}
		if !stripped {
			break
		}
	}
	clause := firstClause(s)
	if clause == "" {
		clause = firstClause(strings.TrimSpace(idea))
	}
	out := TrimToWordBoundary(clause, 60)
	r := []rune(out)
	// Leave names like iOS or eBay alone: their second letter is upper case.
	if len(r) > 0 && (len(r) == 1 || !unicode.IsUpper(r[1])) {
		r[0] = unicode.ToUpper(r[0])
	}
	return string(r)
}
