package security

import (
	"path"
	"strings"
)

// The command guard is a pre-execution check on a shell command a coding
// agent is about to run. It hard-blocks a short list of clearly destructive
// commands. It is a second line behind the container sandbox, not a
// replacement for it, and it is deliberately NOT a shell: it reads the
// command the way a shell would split it (quotes, escapes, separators,
// substitutions, `sh -c` strings, heredocs) and judges each simple command,
// rather than pattern-matching the raw string, so `r""m -rf /`, `\rm -rf /`,
// `rm   -r -f   /` and `sudo env X=1 rm -rf /` are all the same command to it.
//
// Known limits (also in docs/security-model.md):
//   - It sees the command text only. A script the agent wrote and then runs
//     (`sh ./cleanup.sh`), an interpreter one-liner (`python -c "shutil.rmtree('/')"`),
//     a download-then-run (`curl -o x URL; sh x`), an alias, a function, or
//     anything built from variables at run time is not analysed.
//   - Variable expansion is not evaluated. A recursive delete or recursive
//     chmod whose target depends on `$VAR` or a substitution is refused as
//     unverifiable (re-issue it with a literal path); in other commands the
//     expansion is simply not seen.
//   - It reasons about one command line, not a sequence of tool calls: `cd`
//     (scoped to subshells, ||, & and pipelines) is tracked within a line,
//     nothing else is.
//   - Wrappers it peels (sudo, env, nohup, timeout, ...) are parsed by their
//     documented options; one whose options it cannot parse (an unknown sudo
//     option) is refused as unverifiable rather than guessed at.
//   - Long options are matched in full or as an unambiguous abbreviation of
//     the options it knows for that command.
//   - Rules are about this workspace and well-known shared targets; they do
//     not model every destructive tool (`docker system prune`, `kubectl
//     delete`, cloud CLIs).

// CommandGuard judges shell commands. The zero value uses the ACP work
// directory "/work" and DefaultProtectedBranches.
type CommandGuard struct {
	// WorkDir is the workspace root as the agent sees it: the directory
	// commands run in and the only place recursive deletes are allowed.
	WorkDir string
	// ProtectedBranches are branch names (or path.Match patterns) a force
	// push, deletion or history rewrite may not target. Empty uses
	// DefaultProtectedBranches.
	ProtectedBranches []string
}

// DefaultProtectedBranches are the branches a guarded command may not
// force-push to, delete, or reset.
var DefaultProtectedBranches = []string{"main", "master", "trunk", "develop", "development", "production", "prod", "release", "release/*", "releases/*", "stable"}

// Rule names, stable because they are recorded in run events and read by a
// human deciding whether the guard was right.
const (
	RuleRmOutsideWorkspace = "rm_outside_workspace"
	RuleGitForcePush       = "git_force_push_protected"
	RuleGitResetOutside    = "git_reset_hard_outside_workspace"
	RuleGitHistoryRewrite  = "git_history_rewrite"
	RuleDropDatabase       = "drop_database"
	RuleDiskWrite          = "disk_device_write"
	RuleChmodOutside       = "recursive_chmod_outside_workspace"
	RuleRemoteScriptExec   = "remote_script_execution"
	RuleForkBomb           = "fork_bomb"
	RuleGitInternals       = "git_internals_write"
	// RuleUnverifiable is a command the guard cannot read well enough to
	// judge (an unparseable wrapper, an over-long line).
	RuleUnverifiable = "unverifiable_command"
	// RuleOnlyAllowAlways is raised by the ACP client, not the parser: the
	// agent offered only an always-allow answer for a command.
	RuleOnlyAllowAlways = "only_allow_always"
)

// CommandVerdict is the guard's answer. Reason is written for the agent: it
// says what was refused, why, and what to do instead.
type CommandVerdict struct {
	Blocked bool
	Rule    string
	Reason  string
}

const (
	guardMaxInput = 256 << 10
	guardMaxDepth = 6
)

// Check judges one shell command line.
func (g CommandGuard) Check(command string) CommandVerdict {
	if g.WorkDir == "" {
		g.WorkDir = "/work"
	}
	g.WorkDir = path.Clean(g.WorkDir)
	if len(g.ProtectedBranches) == 0 {
		g.ProtectedBranches = DefaultProtectedBranches
	}
	c := &guardRun{g: g, cwd: g.WorkDir}
	if len(command) > guardMaxInput {
		// Judging a prefix would let padding hide the real command.
		return c.block(RuleUnverifiable, "the command line is too long for the guard to read")
	}
	c.command(command, 0)
	return c.verdict
}

type guardRun struct {
	g       CommandGuard
	cwd     string // "" once a cd left the workspace or could not be resolved
	envRepo bool   // this command is prefixed with GIT_DIR=/GIT_WORK_TREE= outside the workspace
	verdict CommandVerdict

	depth        int  // recursion depth of the command line being judged
	pipeFetch    bool // a download feeds this command's stdin
	stdinFetched bool // the command line being judged is itself fed by a download
	cdNoEffect   bool // the cd being judged runs in a subshell (background or pipeline)
	cdUncertain  bool // the cd being judged is on the right of ||, so it may not have run
}

func (c *guardRun) block(rule, why string) CommandVerdict {
	if !c.verdict.Blocked {
		c.verdict = CommandVerdict{Blocked: true, Rule: rule,
			Reason: "Refused by the idea-harness command guard (" + rule + "): " + why +
				". The command did not run. Choose a safer approach that stays inside " + c.g.WorkDir + "."}
	}
	return c.verdict
}

// --- tokenizer -------------------------------------------------------------

type gword struct {
	text  string
	tilde bool     // began with an unquoted ~
	dyn   bool     // contains an unquoted-or-double-quoted $ expansion or backtick
	subs  []string // inner text of $(...), `...`, <(...), >(...)
}

type gsegment struct {
	// kind is "" for a simple command, or "(", ")", "{", "}" for a group
	// marker (no words).
	kind     string
	sep      string // separator before this segment: "", ";", "|", "&&", ...
	words    []gword
	redirOut []gword // targets of > >> >| &>
	heredocs []string
	// bodySubs are the $(...) and `...` substitutions in the bodies of
	// unquoted heredocs: the shell runs them whatever program reads the
	// heredoc.
	bodySubs []string
}

func isGuardSpace(r byte) bool { return r == ' ' || r == '\t' || r == '\r' }

func isIdentStart(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// tokenize splits a command line into simple commands. It never fails:
// an unterminated quote runs to the end of the input.
func tokenize(s string) []gsegment {
	var segs []gsegment
	cur := gsegment{}
	var w gword
	have := false // a word is in progress (so "" counts as a word)
	var pendingRedir bool
	type heredoc struct {
		delim  string
		strip  bool
		quoted bool // <<'EOF' or <<\EOF: the body is data, nothing expands
		seg    int
	}
	var pending []heredoc
	n := len(s)
	i := 0

	flushWord := func() {
		if !have {
			return
		}
		if pendingRedir {
			cur.redirOut = append(cur.redirOut, w)
			pendingRedir = false
		} else if !w.dyn && strings.ContainsAny(w.text, "{,") {
			// A ~ brought in by a brace group ({~,x}) is a home directory
			// once expanded, so it is re-derived per word. A word with such
			// a group is treated that way even when the ~ is not at the
			// start (x{,~}): conservative on purpose.
			braced := strings.Contains(w.text, "{~") || strings.Contains(w.text, ",~")
			for _, t := range braceExpand(w.text, 0) {
				x := w
				x.text = t
				x.tilde = w.tilde || (braced && strings.Contains(t, "~"))
				cur.words = append(cur.words, x)
			}
		} else {
			cur.words = append(cur.words, w)
		}
		w, have = gword{}, false
	}
	endSeg := func(sep string) {
		flushWord()
		pendingRedir = false
		if len(cur.words) > 0 || len(cur.redirOut) > 0 || len(cur.heredocs) > 0 {
			segs = append(segs, cur)
		}
		cur = gsegment{sep: sep}
	}
	marker := func(kind string) {
		endSeg(";")
		segs = append(segs, gsegment{kind: kind})
	}
	// readSub returns the text up to the matching close paren, and the index
	// just past it.
	readSub := func(from int) (string, int) {
		depth, j := 1, from
		for j < n {
			switch s[j] {
			case '\\':
				j++
			case '\'':
				j++
				for j < n && s[j] != '\'' {
					j++
				}
			case '"':
				j++
				for j < n && s[j] != '"' {
					if s[j] == '\\' {
						j++
					}
					j++
				}
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					return s[from:j], j + 1
				}
			}
			j++
		}
		return s[from:min(j, n)], n
	}
	readBacktick := func(from int) (string, int) {
		j := from
		for j < n && s[j] != '`' {
			if s[j] == '\\' {
				j++
			}
			j++
		}
		return s[from:min(j, n)], min(j+1, n)
	}
	dollar := func(inDouble bool) {
		// s[i] == '$'
		if !inDouble && i+1 < n && s[i+1] == '\'' { // $'...' ANSI-C quoting
			have = true
			i += 2
			for i < n && s[i] != '\'' {
				if s[i] == '\\' && i+1 < n {
					r, used := ansiEscape(s[i+1:])
					w.text += r
					i += 1 + used
					continue
				}
				w.text += string(s[i])
				i++
			}
			i++
			return
		}
		if i+1 < n && s[i+1] == '(' {
			start := i + 2
			inner, next := readSub(start)
			w.subs = append(w.subs, inner)
			w.text += "$(" + inner + ")"
			w.dyn, have, i = true, true, next
			return
		}
		w.dyn, have = true, true
		w.text += "$"
		i++
	}

	for i < n {
		ch := s[i]
		switch {
		case ch == '\\':
			if i+1 < n {
				if s[i+1] == '\n' { // line continuation
					i += 2
					continue
				}
				w.text += string(s[i+1])
				have = true
				i += 2
				continue
			}
			i++
		case ch == '\'':
			have = true
			i++
			for i < n && s[i] != '\'' {
				w.text += string(s[i])
				i++
			}
			i++
		case ch == '"':
			have = true
			i++
			for i < n && s[i] != '"' {
				switch s[i] {
				case '\\':
					if i+1 < n && strings.IndexByte("$`\"\\\n", s[i+1]) >= 0 {
						if s[i+1] != '\n' {
							w.text += string(s[i+1])
						}
						i += 2
					} else {
						w.text += "\\"
						i++
					}
				case '$':
					dollar(true)
				case '`':
					inner, next := readBacktick(i + 1)
					w.subs = append(w.subs, inner)
					w.text += "`" + inner + "`"
					w.dyn, i = true, next
				default:
					w.text += string(s[i])
					i++
				}
			}
			i++
		case ch == '$':
			dollar(false)
		case ch == '`':
			inner, next := readBacktick(i + 1)
			w.subs = append(w.subs, inner)
			w.text += "`" + inner + "`"
			w.dyn, have, i = true, true, next
		case ch == '~' && !have:
			w.tilde, have = true, true
			w.text += "~"
			i++
		case isGuardSpace(ch):
			flushWord()
			i++
		case ch == '#' && !have:
			// A comment runs to the end of the line, quotes inside it and
			// all: it is not part of any command.
			for i < n && s[i] != '\n' {
				i++
			}
		case ch == '\n':
			i++
			if len(pending) == 0 && !have && len(cur.words) == 0 && len(cur.redirOut) == 0 &&
				(cur.sep == "|" || cur.sep == "&&" || cur.sep == "||") {
				// `a |` newline `b`: the pipeline or list continues.
				continue
			}
			endSeg(";")
			if len(pending) > 0 {
				// Consume heredoc bodies; they are data unless the
				// receiving command is a shell, decided later.
				for _, h := range pending {
					var body strings.Builder
					for i < n {
						end := strings.IndexByte(s[i:], '\n')
						line := s[i:]
						if end >= 0 {
							line = s[i : i+end]
						}
						i += len(line)
						if end >= 0 {
							i++
						}
						cmp := line
						if h.strip {
							cmp = strings.TrimLeft(cmp, "\t")
						}
						if cmp == h.delim {
							break
						}
						body.WriteString(line + "\n")
					}
					if h.seg < len(segs) {
						segs[h.seg].heredocs = append(segs[h.seg].heredocs, body.String())
						if !h.quoted {
							segs[h.seg].bodySubs = append(segs[h.seg].bodySubs, extractSubs(body.String())...)
						}
					}
				}
				pending = nil
			}
		case ch == ';':
			i++
			endSeg(";")
		case ch == '|':
			if i+1 < n && s[i+1] == '|' {
				i += 2
				endSeg("||")
			} else {
				i++
				if i < n && s[i] == '&' {
					i++
				}
				endSeg("|")
			}
		case ch == '&':
			if i+1 < n && s[i+1] == '&' {
				i += 2
				endSeg("&&")
			} else if i+1 < n && s[i+1] == '>' {
				// &> and &>> redirect both streams.
				flushWord()
				i += 2
				if i < n && s[i] == '>' {
					i++
				}
				pendingRedir = true
			} else {
				i++
				endSeg("&")
			}
		case ch == '(' || ch == ')':
			// Subshell parentheses separate commands and scope a cd.
			flushWord()
			i++
			marker(string(ch))
		case ch == '{' && !have && i+1 < n && (isGuardSpace(s[i+1]) || s[i+1] == '\n'):
			// A group brace. A "{" that is part of a word (brace expansion,
			// ${...}) never gets here.
			i++
			marker("{")
		case ch == '}' && !have:
			i++
			marker("}")
		case ch == '<' || ch == '>':
			// A pure-digit word right before is a file descriptor.
			if have && !w.dyn && len(w.subs) == 0 && isAllDigits(w.text) {
				w, have = gword{}, false
			} else {
				flushWord()
			}
			if i+1 < n && s[i+1] == '(' { // <(cmd) / >(cmd): a process substitution
				inner, next := readSub(i + 2)
				w.subs = append(w.subs, inner)
				w.text += string(ch) + "(" + inner + ")"
				w.dyn, have, i = true, true, next
				continue
			}
			if ch == '<' {
				switch {
				case strings.HasPrefix(s[i:], "<<<"):
					i += 3
				case strings.HasPrefix(s[i:], "<<"):
					i += 2
					strip := false
					if i < n && s[i] == '-' {
						strip = true
						i++
					}
					for i < n && isGuardSpace(s[i]) {
						i++
					}
					var d strings.Builder
					quoted := false
					for i < n && !isGuardSpace(s[i]) && !strings.ContainsRune("\n;|&()<>", rune(s[i])) {
						if s[i] != '\'' && s[i] != '"' && s[i] != '\\' {
							d.WriteByte(s[i])
						} else {
							quoted = true
						}
						i++
					}
					// The heredoc attaches to the segment being built, which
					// is appended on the next endSeg; its index is len(segs).
					pending = append(pending, heredoc{delim: d.String(), strip: strip, quoted: quoted, seg: len(segs)})
					cur.heredocs = append(cur.heredocs, "")
				default:
					i++
					// Input redirect: the next word is a file being read.
					// Parse it into the void so it is not a command argument.
					for i < n && isGuardSpace(s[i]) {
						i++
					}
					if i < n && s[i] == '(' {
						continue
					}
					skipWord(s, &i)
				}
				continue
			}
			// Output redirect.
			i++
			if i < n && (s[i] == '>' || s[i] == '|') {
				i++
			}
			if i < n && s[i] == '&' {
				// 2>&1, >&2, >&-: a descriptor. >&word with any other word
				// is a redirect to that file.
				j := i + 1
				for j < n && isGuardSpace(s[j]) {
					j++
				}
				k := j
				skipWord(s, &k)
				if fd := s[j:k]; fd == "-" || isAllDigits(fd) {
					i = k
					continue
				}
				i++
			}
			pendingRedir = true
		default:
			w.text += string(ch)
			have = true
			i++
		}
	}
	endSeg(";")
	// A heredoc placeholder "" appended to cur.heredocs above was only there
	// to make the segment non-empty; real bodies replace nothing, so drop
	// empty entries.
	for k := range segs {
		var keep []string
		for _, h := range segs[k].heredocs {
			if h != "" {
				keep = append(keep, h)
			}
		}
		segs[k].heredocs = keep
	}
	return segs
}

// extractSubs returns the text of the $(...) and backtick substitutions in
// an unquoted heredoc body.
func extractSubs(body string) []string {
	var out []string
	n := len(body)
	for i := 0; i < n; i++ {
		switch body[i] {
		case '\\':
			i++
		case '$':
			if i+1 < n && body[i+1] == '(' {
				depth, j := 1, i+2
				for j < n && depth > 0 {
					switch body[j] {
					case '(':
						depth++
					case ')':
						depth--
					case '\\':
						j++
					}
					j++
				}
				end := j
				if depth == 0 {
					end = j - 1
				}
				if end > n {
					end = n
				}
				out = append(out, body[i+2:end])
				i = j - 1
			}
		case '`':
			j := i + 1
			for j < n && body[j] != '`' {
				if body[j] == '\\' {
					j++
				}
				j++
			}
			if j > n {
				j = n
			}
			out = append(out, body[i+1:j])
			i = j
		}
	}
	return out
}

// ansiEscape decodes the escape after a backslash in $'...' and reports how
// many bytes of s it consumed.
func ansiEscape(s string) (string, int) {
	switch s[0] {
	case 'n':
		return "\n", 1
	case 't':
		return "\t", 1
	case 'x':
		v, k := 0, 0
		for k < 2 && 1+k < len(s) && isHex(s[1+k]) {
			v = v*16 + hexVal(s[1+k])
			k++
		}
		if k > 0 {
			return string(rune(v)), 1 + k
		}
	case '0', '1', '2', '3', '4', '5', '6', '7':
		v, k := 0, 0
		for k < 3 && k < len(s) && s[k] >= '0' && s[k] <= '7' {
			v = v*8 + int(s[k]-'0')
			k++
		}
		return string(rune(v)), k
	}
	return string(s[0]), 1
}

func isHex(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func hexVal(b byte) int {
	switch {
	case b >= 'a':
		return int(b-'a') + 10
	case b >= 'A':
		return int(b-'A') + 10
	}
	return int(b - '0')
}

// braceExpand expands one {a,b} group the way a shell would, recursively. A
// word with no comma group (or a ${...} expansion) comes back as itself.
func braceExpand(t string, depth int) []string {
	if depth > 4 {
		return []string{t}
	}
	open := strings.IndexByte(t, '{')
	if open < 0 {
		return []string{t}
	}
	level, closeAt := 0, -1
	var commas []int
	for k := open; k < len(t) && closeAt < 0; k++ {
		switch t[k] {
		case '{':
			level++
		case '}':
			level--
			if level == 0 {
				closeAt = k
			}
		case ',':
			if level == 1 {
				commas = append(commas, k)
			}
		}
	}
	if closeAt < 0 || len(commas) == 0 || (open > 0 && t[open-1] == '$') {
		return []string{t}
	}
	var out []string
	prev := open + 1
	for _, c := range append(commas, closeAt) {
		for _, tail := range braceExpand(t[closeAt+1:], depth+1) {
			out = append(out, braceExpand(t[:open]+t[prev:c]+tail, depth+1)...)
		}
		prev = c + 1
		if len(out) > 64 {
			break
		}
	}
	return out
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// skipWord advances past one shell word (with simple quoting).
func skipWord(s string, i *int) {
	n := len(s)
	for *i < n && !isGuardSpace(s[*i]) && !strings.ContainsRune("\n;|&()<>", rune(s[*i])) {
		switch s[*i] {
		case '\\':
			*i++
		case '\'':
			*i++
			for *i < n && s[*i] != '\'' {
				*i++
			}
		case '"':
			*i++
			for *i < n && s[*i] != '"' {
				if s[*i] == '\\' {
					*i++
				}
				*i++
			}
		}
		*i++
	}
}
