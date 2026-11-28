package workflow

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// The matching below is shared by the daemon's accept-recommendations batch
// and by autopilot, which resolves decisions the same way for a run with no
// human gate.

// optionRefRe matches a recommendation that names an option by position
// instead of by text: "Option B", "Choice 2", "option #3", with optional
// surrounding punctuation ("(B)", "2.", "B:"). Group 1 is the letter or
// number. Used by MatchRecommendationOption's index-reference path (review
// #2, ICP re-run: the model's recommendation prose never matched an option
// verbatim, so accept-recommendations skipped every decision that had
// options).
var optionRefRe = regexp.MustCompile(`(?i)^\(?(?:option|choice)\b\s*#?\s*([a-z]|[0-9]+)\b\)?\s*[.:)\-–—]?\s*.*$`)

// bareIndexRe matches a recommendation that is NOTHING BUT a letter or number
// reference ("B", "2", "(b)", "3.") -- accepted only when the option-keyword
// form above didn't match, and only as the entire trimmed string, so an
// option whose real text happens to be a single word is never misread as an
// index.
var bareIndexRe = regexp.MustCompile(`(?i)^\(?([a-z]|[0-9]+)\)?[.:]?$`)

// optionIndexFromRef resolves a letter ("a".."z") or 1-based number token to
// a 0-based index into an n-long options list, or (-1, false) if it names
// nothing in range.
func optionIndexFromRef(token string, n int) (int, bool) {
	if len(token) == 1 && unicode.IsLetter(rune(token[0])) {
		idx := int(unicode.ToUpper(rune(token[0])) - 'A')
		if idx >= 0 && idx < n {
			return idx, true
		}
		return -1, false
	}
	num, err := strconv.Atoi(token)
	if err != nil {
		return -1, false
	}
	idx := num - 1 // options are named 1-based ("Option 1") in prose.
	if idx >= 0 && idx < n {
		return idx, true
	}
	return -1, false
}

// normalizeForMatch folds recommendation/option text for a loose comparison:
// lowercased, trimmed, internal whitespace collapsed, and every rune that is
// neither a letter, digit nor space dropped -- so "Use Postgres." and "use
// postgres" (or "use, postgres!") compare equal.
func normalizeForMatch(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastSpace = false
		case unicode.IsSpace(r):
			if !lastSpace {
				b.WriteRune(' ')
				lastSpace = true
			}
		default:
			// Punctuation is dropped, not replaced by a space, so "don't" and
			// "dont" compare equal along with "Use Postgres." and "use postgres".
		}
	}
	return strings.TrimSpace(b.String())
}

// MatchRecommendationOption maps a decision's free-text Recommendation onto
// one of its Options for accept-recommendations (review M3, and its ICP
// re-run follow-up review #2): the single-resolve path (handleResolveDecision)
// already refuses, via offers(), to record an answer that is not one of a
// decision's options, and batch-accepting recommendations must not silently
// bypass that guard just because there is no human present to notice.
//
// Tried in order, the first that resolves uniquely wins:
//  1. An exact, verbatim match.
//  2. An "Option B" / "Choice 2" / "(3)" style reference naming an option by
//     position (optionRefRe) -- what the schema now asks the model to prefer.
//  3. A bare letter/number ("B", "2") naming an option by position, when
//     nothing else in the recommendation could itself be prose.
//  4. Case/whitespace/punctuation-normalized equality (the common case: the
//     model's own recommendation text drifts in casing/whitespace/punctuation
//     from the option list it produced in the same response).
//  5. One option containing the other after the same normalization -- the
//     recommendation restates an option with extra framing ("I'd go with
//     using Postgres for this" containing option "Use Postgres"), or an
//     option is itself a prefix of a longer recommendation.
//
// Anything else -- no candidate at any step, or more than one -- is not
// resolved automatically; reason explains why (empty when ok is true).
func MatchRecommendationOption(options []string, recommendation string) (matched string, ok bool, reason string) {
	rec := strings.TrimSpace(recommendation)
	if rec == "" {
		return "", false, "no recommendation was given"
	}
	for _, o := range options {
		if o == rec {
			return o, true, ""
		}
	}
	if m := optionRefRe.FindStringSubmatch(rec); m != nil {
		if idx, ok := optionIndexFromRef(m[1], len(options)); ok {
			return options[idx], true, ""
		}
	}
	if m := bareIndexRe.FindStringSubmatch(rec); m != nil {
		if idx, ok := optionIndexFromRef(m[1], len(options)); ok {
			return options[idx], true, ""
		}
	}
	normRec := normalizeForMatch(rec)
	var exact []string
	for _, o := range options {
		if normalizeForMatch(o) == normRec {
			exact = append(exact, o)
		}
	}
	if len(exact) == 1 {
		return exact[0], true, ""
	}
	if len(exact) > 1 {
		return "", false, "the recommendation matches more than one option once case/punctuation is ignored"
	}
	var contained []string
	for _, o := range options {
		no := normalizeForMatch(o)
		if no == "" || normRec == "" {
			continue
		}
		if strings.Contains(normRec, no) || strings.Contains(no, normRec) {
			contained = append(contained, o)
		}
	}
	if len(contained) == 1 {
		return contained[0], true, ""
	}
	if len(contained) > 1 {
		return "", false, "the recommendation is ambiguous between more than one option"
	}
	return "", false, "the recommendation does not match any option"
}
