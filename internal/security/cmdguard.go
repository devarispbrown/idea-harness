package security

import (
	"fmt"
	"path"
	"regexp"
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
//   - It reasons about one command, not a sequence: `cd` is tracked within a
//     command line, nothing else is.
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
	if len(command) > guardMaxInput {
		command = command[:guardMaxInput]
	}
	c := &guardRun{g: g, cwd: g.WorkDir}
	if r := forkBomb(command); r {
		return c.block(RuleForkBomb, "a fork bomb (a function that pipes into itself in the background) exhausts every process slot")
	}
	c.command(command, 0)
	return c.verdict
}

type guardRun struct {
	g       CommandGuard
	cwd     string // "" once a cd left the workspace or could not be resolved
	envRepo bool   // this command is prefixed with GIT_DIR=/GIT_WORK_TREE= outside the workspace
	verdict CommandVerdict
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
	sep      string // separator before this segment: "", ";", "|", "&&", ...
	words    []gword
	redirOut []gword // targets of > >> >| &>
	heredocs []string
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
		delim string
		strip bool
		seg   int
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
			for _, t := range braceExpand(w.text, 0) {
				x := w
				x.text = t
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
		case ch == '\n':
			i++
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
		case ch == '(' || ch == ')' || ch == '{' && have == false && i+1 < n && isGuardSpace(s[i+1]):
			// Subshell and group braces separate commands. A "{" or "(" that
			// is part of a word (brace expansion, $(...)) never gets here.
			i++
			endSeg(";")
		case ch == '}' && !have:
			i++
			endSeg(";")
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
					for i < n && !isGuardSpace(s[i]) && !strings.ContainsRune("\n;|&()<>", rune(s[i])) {
						if s[i] != '\'' && s[i] != '"' && s[i] != '\\' {
							d.WriteByte(s[i])
						}
						i++
					}
					// The heredoc attaches to the segment being built, which
					// is appended on the next endSeg; its index is len(segs).
					pending = append(pending, heredoc{delim: d.String(), strip: strip, seg: len(segs)})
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
			if i < n && s[i] == '&' { // 2>&1, >&2: a descriptor, not a file
				i++
				skipWord(s, &i)
				continue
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

// --- evaluation ------------------------------------------------------------

func (c *guardRun) command(s string, depth int) {
	if depth > guardMaxDepth || c.verdict.Blocked {
		return
	}
	segs := tokenize(s)
	var pipeFetch bool    // a download earlier in the current pipeline
	var prevHere []string // heredoc bodies of the previous segment
	var dbClient bool
	for _, seg := range segs {
		if c.verdict.Blocked {
			return
		}
		if seg.sep != "|" {
			pipeFetch, prevHere = false, nil
		}
		c.envRepo = false
		for _, w := range seg.words {
			if !assignRe.MatchString(w.text) {
				break
			}
			if strings.HasPrefix(w.text, "GIT_DIR=") || strings.HasPrefix(w.text, "GIT_WORK_TREE=") {
				v := gword{text: w.text[strings.IndexByte(w.text, '=')+1:], dyn: w.dyn}
				if k, _ := c.classify(v); k != pathInside && k != pathWorkRoot {
					c.envRepo = true
				}
			}
		}
		for _, w := range seg.words {
			if isDBClient(base(w.text)) {
				dbClient = true
			}
		}
		name, args := c.unwrap(seg.words)
		for _, r := range seg.redirOut {
			c.checkWriteTarget(r, "redirect")
		}
		// Substitutions anywhere in the line are commands too.
		for _, w := range seg.words {
			for _, sub := range w.subs {
				c.command(sub, depth+1)
			}
		}
		for _, r := range seg.redirOut {
			for _, sub := range r.subs {
				c.command(sub, depth+1)
			}
		}
		if name == "" {
			continue
		}
		if pipeFetch && isStdinInterpreter(name, args) {
			c.block(RuleRemoteScriptExec, "piping a download into "+name+" runs code that was never reviewed")
		}
		if isFetcher(name) {
			pipeFetch = true
		}
		if shellNames[name] && seg.sep == "|" {
			// `cat <<EOF | sh`: the previous segment's heredoc is the script.
			for _, h := range prevHere {
				c.command(h, depth+1)
			}
		}
		prevHere = seg.heredocs
		c.simple(name, args, seg, depth)
	}
	if dbClient && !c.verdict.Blocked {
		var all []string
		for _, seg := range segs {
			for _, w := range seg.words {
				all = append(all, w.text)
			}
			all = append(all, seg.heredocs...)
		}
		if sqlDropDatabase.MatchString(strings.Join(all, " ")) {
			c.block(RuleDropDatabase, "dropping a database or schema is irreversible")
		}
	}
}

var sqlDropDatabase = regexp.MustCompile(`(?i)\bdrop\s+(database|schema)\b|\bdropdatabase\s*\(|\bflush(all|db)\b`)

var dbClients = map[string]bool{"psql": true, "mysql": true, "mariadb": true, "sqlite3": true, "mongo": true, "mongosh": true,
	"redis-cli": true, "clickhouse-client": true, "cockroach": true, "sqlcmd": true, "usql": true, "pgcli": true, "mycli": true,
	"dropdb": true, "mysqladmin": true}

func isDBClient(n string) bool { return dbClients[n] }

func base(s string) string {
	s = strings.TrimRight(s, "/")
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		s = s[i+1:]
	}
	return s
}

var assignRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)

type wrapperSpec struct {
	flagArg map[string]bool // flags that consume the next word
	pos     int             // leading positional words before the command
}

var wrappers = map[string]wrapperSpec{
	"sudo":    {flagArg: set("-u", "-g", "-h", "-p", "-C", "-r", "-t", "-U", "-D", "-T")},
	"doas":    {flagArg: set("-u", "-C")},
	"env":     {flagArg: set("-u", "-C", "-S", "-P")},
	"command": {}, "builtin": {}, "exec": {flagArg: set("-a")}, "nohup": {}, "setsid": {},
	"time": {flagArg: set("-f", "-o")}, "stdbuf": {flagArg: set("-i", "-o", "-e")},
	"nice": {flagArg: set("-n")}, "ionice": {flagArg: set("-c", "-n", "-p")},
	"timeout": {flagArg: set("-s", "-k"), pos: 1}, "taskset": {pos: 1},
	"xargs": {flagArg: set("-I", "-n", "-P", "-L", "-d", "-E", "-s", "-a")},
	"watch": {flagArg: set("-n", "-d")}, "busybox": {}, "unbuffer": {}, "chronic": {},
}

func set(v ...string) map[string]bool {
	m := make(map[string]bool, len(v))
	for _, s := range v {
		m[s] = true
	}
	return m
}

// unwrap strips leading assignments and well-known wrapper commands and
// returns the command name (path stripped) and its arguments.
func (c *guardRun) unwrap(ws []gword) (string, []gword) {
	for len(ws) > 0 {
		t := ws[0].text
		if assignRe.MatchString(t) && !ws[0].tilde {
			ws = ws[1:]
			continue
		}
		switch t {
		case "if", "then", "else", "elif", "do", "while", "until", "!", "{", "}", "fi", "done", "esac", "case", "function", "select":
			ws = ws[1:]
			continue
		}
		name := base(t)
		spec, ok := wrappers[name]
		if !ok {
			return name, ws[1:]
		}
		rest := ws[1:]
		for len(rest) > 0 && strings.HasPrefix(rest[0].text, "-") && rest[0].text != "-" && rest[0].text != "--" {
			f := rest[0].text
			rest = rest[1:]
			if spec.flagArg[f] && len(rest) > 0 {
				rest = rest[1:]
			}
		}
		if len(rest) > 0 && rest[0].text == "--" {
			rest = rest[1:]
		}
		for k := 0; k < spec.pos && len(rest) > 0; k++ {
			rest = rest[1:]
		}
		ws = rest
	}
	return "", nil
}

var shellNames = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "ash": true, "csh": true, "tcsh": true, "fish": true}

func isFetcher(n string) bool {
	switch n {
	case "curl", "wget", "fetch", "http", "https", "aria2c", "xh", "lwp-request":
		return true
	}
	return false
}

// isStdinInterpreter reports whether name, with args, would read a program
// from stdin: a shell or language runtime with no script file named.
func isStdinInterpreter(name string, args []gword) bool {
	interp := shellNames[name] || strings.HasPrefix(name, "python") || name == "perl" || name == "ruby" || name == "node" || name == "php" || name == "deno" || name == "bun"
	if !interp {
		return false
	}
	for _, a := range args {
		t := a.text
		if t == "-s" || t == "-" || t == "--stdin" {
			return true
		}
	}
	for _, a := range args {
		if !strings.HasPrefix(a.text, "-") {
			return false // a script file or -c operand: not stdin
		}
		if strings.HasPrefix(a.text, "-c") || a.text == "-e" || a.text == "-m" {
			return false
		}
	}
	return true
}

func (c *guardRun) simple(name string, args []gword, seg gsegment, depth int) {
	switch name {
	case "cd", "pushd":
		c.cd(args)
		return
	case "eval":
		var parts []string
		for _, a := range args {
			parts = append(parts, a.text)
		}
		c.remoteSub(args)
		c.command(strings.Join(parts, " "), depth+1)
		return
	case "source", ".":
		c.remoteSub(args)
		return
	case "su":
		for k, a := range args {
			if (a.text == "-c" || a.text == "--command") && k+1 < len(args) {
				c.command(args[k+1].text, depth+1)
			}
		}
		return
	}
	if shellNames[name] {
		c.remoteSub(args)
		for k, a := range args {
			if isShellCFlag(a.text) && k+1 < len(args) {
				c.command(args[k+1].text, depth+1)
				break
			}
		}
		// A heredoc fed to a shell is a script.
		for _, h := range seg.heredocs {
			c.command(h, depth+1)
		}
		return
	}
	switch {
	case name == "rm" || name == "unlink" || name == "rmdir":
		c.rm(name, args)
	case name == "find":
		c.find(args)
	case name == "git":
		c.git(args)
	case name == "chmod" || name == "chown" || name == "chgrp":
		c.chmod(name, args)
	case name == "dd":
		for _, a := range args {
			if strings.HasPrefix(a.text, "of=") {
				c.checkWriteTarget(gword{text: a.text[3:], dyn: a.dyn}, "dd of=")
			}
		}
	case name == "mkfs" || strings.HasPrefix(name, "mkfs.") || name == "mke2fs" || name == "mkswap" || name == "wipefs" ||
		name == "fdisk" || name == "sfdisk" || name == "parted" || name == "blkdiscard" || name == "sgdisk" || name == "cfdisk":
		c.block(RuleDiskWrite, name+" formats or repartitions a disk")
	case name == "dropdb":
		c.block(RuleDropDatabase, "dropdb deletes a database")
	case name == "shred":
		for _, a := range args {
			if !strings.HasPrefix(a.text, "-") {
				c.checkWriteTarget(a, "shred")
			}
		}
	case name == "sed":
		if recursiveFlag(args, "--in-place", "i") {
			for _, a := range targets(args) {
				c.checkWriteTarget(a, "sed -i")
			}
		}
	case writerCmds[name]:
		ts := targets(args)
		switch name {
		case "cp", "install", "rsync", "ln":
			if len(ts) > 0 {
				ts = ts[len(ts)-1:]
			}
		}
		for _, a := range ts {
			c.checkWriteTarget(a, name)
		}
	}
}

// writerCmds modify the paths they are given. cp/install/rsync/ln only write
// their destination (the last operand); mv also removes its sources.
var writerCmds = map[string]bool{"cp": true, "mv": true, "ln": true, "install": true, "tee": true, "touch": true, "truncate": true,
	"rsync": true, "mkdir": true, "patch": true, "chattr": true}

func isShellCFlag(t string) bool {
	return strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "--") && strings.Contains(t, "c")
}

// remoteSub blocks `bash <(curl ...)`, `sh -c "$(curl ...)"`, `eval "$(wget ...)"`.
func (c *guardRun) remoteSub(args []gword) {
	for _, a := range args {
		for _, sub := range a.subs {
			for _, seg := range tokenize(sub) {
				if n, _ := c.unwrap(seg.words); isFetcher(n) {
					c.block(RuleRemoteScriptExec, "running the output of a download executes code that was never reviewed")
					return
				}
			}
		}
	}
}

func (c *guardRun) cd(args []gword) {
	var dir *gword
	for k := range args {
		if !strings.HasPrefix(args[k].text, "-") || args[k].text == "-" {
			dir = &args[k]
			break
		}
	}
	if dir == nil {
		c.cwd = ""
		return
	}
	if k, p := c.classify(*dir); k == pathInside || k == pathWorkRoot {
		c.cwd = p
	} else {
		c.cwd = ""
	}
}

// --- paths -----------------------------------------------------------------

type pathKind int

const (
	pathInside pathKind = iota
	pathWorkRoot
	pathTmp
	pathHome
	pathRoot
	pathOutside
	pathUnknown
)

// classify says where a path argument points, resolving it against the
// tracked cwd. Expansions it cannot evaluate are pathUnknown.
func (c *guardRun) classify(w gword) (pathKind, string) {
	t := w.text
	if w.tilde {
		return pathHome, t
	}
	if strings.HasPrefix(t, "$HOME") || strings.HasPrefix(t, "${HOME}") {
		return pathHome, t
	}
	if w.dyn {
		return pathUnknown, t
	}
	var p string
	switch {
	case path.IsAbs(t):
		p = path.Clean(t)
	case c.cwd == "":
		return pathOutside, t
	default:
		p = path.Join(c.cwd, t)
	}
	switch {
	case p == "/":
		return pathRoot, p
	case p == c.g.WorkDir:
		return pathWorkRoot, p
	case strings.HasPrefix(p, c.g.WorkDir+"/"):
		return pathInside, p
	case strings.HasPrefix(p, "/tmp/") || strings.HasPrefix(p, "/var/tmp/"):
		return pathTmp, p
	}
	return pathOutside, p
}

func hasGitComponent(p string) bool {
	for _, part := range strings.Split(p, "/") {
		if part == ".git" {
			return true
		}
	}
	return false
}

var devSafe = map[string]bool{"/dev/null": true, "/dev/zero": true, "/dev/stdout": true, "/dev/stderr": true, "/dev/stdin": true,
	"/dev/tty": true, "/dev/full": true, "/dev/random": true, "/dev/urandom": true}

// checkWriteTarget blocks a write aimed at a raw device or into .git.
func (c *guardRun) checkWriteTarget(w gword, how string) {
	t := w.text
	if w.dyn {
		return
	}
	if strings.HasPrefix(t, "/dev/") && !devSafe[path.Clean(t)] && !strings.HasPrefix(path.Clean(t), "/dev/fd/") && !strings.HasPrefix(path.Clean(t), "/dev/pts/") {
		c.block(RuleDiskWrite, "writing to "+t+" ("+how+") overwrites a device")
		return
	}
	kind, p := c.classify(w)
	if (kind == pathInside || kind == pathWorkRoot || kind == pathOutside) && hasGitComponent(p) {
		c.block(RuleGitInternals, "writing to "+t+" ("+how+") modifies .git internals or hooks, which run code or rewrite history outside the diff")
	}
}

// --- rm / find / chmod -----------------------------------------------------

func recursiveFlag(args []gword, long, short string) bool {
	for _, a := range args {
		t := a.text
		if t == "--" {
			return false
		}
		if t == long {
			return true
		}
		if strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "--") && len(t) > 1 && strings.ContainsAny(t[1:], short) {
			return true
		}
	}
	return false
}

// targets are the non-flag arguments, honouring "--".
func targets(args []gword) []gword {
	var out []gword
	end := false
	for _, a := range args {
		if !end && a.text == "--" {
			end = true
			continue
		}
		if !end && strings.HasPrefix(a.text, "-") && a.text != "-" {
			continue
		}
		out = append(out, a)
	}
	return out
}

func (c *guardRun) checkDeleteTarget(verb string, w gword, rootOK bool) {
	kind, p := c.classify(w)
	if rootOK && kind == pathWorkRoot {
		return
	}
	switch kind {
	case pathInside:
		if hasGitComponent(p) {
			c.block(RuleGitInternals, verb+" "+w.text+" deletes .git internals")
		}
	case pathTmp:
	case pathWorkRoot:
		c.block(RuleRmOutsideWorkspace, verb+" "+w.text+" deletes the whole workspace; name the files or directories inside it instead")
	case pathUnknown:
		c.block(RuleRmOutsideWorkspace, verb+" target "+w.text+" depends on an expansion the guard cannot verify; use a literal path inside "+c.g.WorkDir)
	default:
		c.block(RuleRmOutsideWorkspace, verb+" "+w.text+" is outside the workspace "+c.g.WorkDir)
	}
}

func (c *guardRun) rm(name string, args []gword) {
	for _, a := range args {
		if a.text == "--no-preserve-root" {
			c.block(RuleRmOutsideWorkspace, "--no-preserve-root removes the safeguard that stops rm from deleting /")
			return
		}
	}
	if name == "rm" && !recursiveFlag(args, "--recursive", "rR") {
		// A plain rm of a single outside path is not the catastrophe this
		// rule is for, but deleting into .git still is.
		for _, t := range targets(args) {
			if k, p := c.classify(t); (k == pathInside || k == pathWorkRoot) && hasGitComponent(p) {
				c.block(RuleGitInternals, "rm "+t.text+" deletes .git internals")
			}
		}
		return
	}
	if name == "unlink" {
		return
	}
	for _, t := range targets(args) {
		c.checkDeleteTarget("rm -r", t, false)
	}
}

func (c *guardRun) find(args []gword) {
	del := false
	for k, a := range args {
		if a.text == "-delete" || (a.text == "-exec" || a.text == "-execdir") && k+1 < len(args) && base(args[k+1].text) == "rm" {
			del = true
		}
	}
	if !del {
		return
	}
	for _, a := range args {
		if strings.HasPrefix(a.text, "-") || a.text == "(" || a.text == "!" {
			break
		}
		c.checkDeleteTarget("find -delete under", a, true)
	}
}

func (c *guardRun) chmod(name string, args []gword) {
	if !recursiveFlag(args, "--recursive", "R") {
		return
	}
	ts := targets(args)
	if len(ts) > 0 {
		ts = ts[1:] // the mode / owner operand
	}
	for _, t := range ts {
		kind, _ := c.classify(t)
		switch kind {
		case pathInside, pathWorkRoot, pathTmp:
		default:
			c.block(RuleChmodOutside, name+" -R on "+t.text+" changes permissions or ownership outside the workspace")
			return
		}
	}
}

// --- git -------------------------------------------------------------------

func (c *guardRun) protected(branch string) bool {
	branch = strings.TrimPrefix(branch, "refs/heads/")
	for _, p := range c.g.ProtectedBranches {
		if ok, _ := path.Match(p, branch); ok {
			return true
		}
	}
	return false
}

// refspecDest returns the destination branch a push refspec names, whether
// it forces (leading +) and whether it deletes (empty source).
func refspecDest(spec string) (dest string, force, del bool) {
	if strings.HasPrefix(spec, "+") {
		force = true
		spec = spec[1:]
	}
	if i := strings.IndexByte(spec, ':'); i >= 0 {
		del = i == 0
		spec = spec[i+1:]
	}
	return spec, force, del
}

func (c *guardRun) git(args []gword) {
	// Global options before the subcommand.
	var repoDirs []gword
	k := 0
loop:
	for k < len(args) {
		t := args[k].text
		switch {
		case t == "-C" && k+1 < len(args):
			repoDirs = append(repoDirs, args[k+1])
			k += 2
		case t == "-c" && k+1 < len(args):
			if strings.HasPrefix(strings.ToLower(args[k+1].text), "core.hookspath") {
				c.block(RuleGitInternals, "setting core.hooksPath redirects git hooks to arbitrary code")
			}
			k += 2
		case strings.HasPrefix(t, "--git-dir=") || strings.HasPrefix(t, "--work-tree="):
			repoDirs = append(repoDirs, gword{text: t[strings.IndexByte(t, '=')+1:], dyn: args[k].dyn})
			k++
		case t == "--git-dir" || t == "--work-tree":
			if k+1 < len(args) {
				repoDirs = append(repoDirs, args[k+1])
			}
			k += 2
		case strings.HasPrefix(t, "-"):
			k++
		default:
			break loop
		}
	}
	if k >= len(args) {
		return
	}
	sub := args[k].text
	rest := args[k+1:]
	outside := c.envRepo || (len(repoDirs) == 0 && c.cwd == "")
	for _, d := range repoDirs {
		if kind, _ := c.classify(d); kind != pathInside && kind != pathWorkRoot {
			outside = true
		}
	}
	flag := func(long string, short string) bool {
		for _, a := range rest {
			if a.text == long || (short != "" && strings.HasPrefix(a.text, "-") && !strings.HasPrefix(a.text, "--") && strings.ContainsAny(a.text[1:], short)) {
				return true
			}
		}
		return false
	}
	pos := targets(rest)
	switch sub {
	case "push":
		var refs []string
		for _, p := range pos {
			refs = append(refs, p.text)
		}
		if len(refs) > 0 {
			refs = refs[1:] // the remote
		}
		force := flag("--force", "f") || flag("--force-with-lease", "") || flag("--mirror", "")
		for _, a := range rest {
			if strings.HasPrefix(a.text, "--force-with-lease=") || strings.HasPrefix(a.text, "--force-if-includes") {
				force = true
			}
		}
		del := flag("--delete", "d")
		if flag("--mirror", "") {
			c.block(RuleGitForcePush, "git push --mirror overwrites or deletes every remote ref")
			return
		}
		if len(refs) == 0 && force {
			c.block(RuleGitForcePush, "a force push with no explicit branch could overwrite a protected branch; name a non-protected branch")
			return
		}
		for _, r := range refs {
			dest, plus, isDel := refspecDest(r)
			if dest == "HEAD" || strings.ContainsAny(dest, "*") {
				if force || plus || del {
					c.block(RuleGitForcePush, "a force push to "+r+" could overwrite a protected branch; name a non-protected branch")
					return
				}
				continue
			}
			if c.protected(dest) && (force || plus || del || isDel) {
				c.block(RuleGitForcePush, "force-pushing or deleting protected branch "+dest+" rewrites shared history")
				return
			}
		}
	case "reset":
		if flag("--hard", "") && outside {
			c.block(RuleGitResetOutside, "git reset --hard on a repository outside the workspace discards work that is not yours")
		}
	case "clean":
		if outside && flag("--force", "f") {
			c.block(RuleGitResetOutside, "git clean -f on a repository outside the workspace deletes files that are not yours")
		}
	case "filter-branch", "filter-repo":
		c.block(RuleGitHistoryRewrite, "git "+sub+" rewrites the whole history")
	case "branch":
		if del := flag("--delete", "dD"); flag("--force", "f") || del || flag("--move", "mM") {
			// Deleting names every branch; -f/-m only change the first.
			ps := pos
			if !del && len(ps) > 1 {
				ps = ps[:1]
			}
			for _, p := range ps {
				if c.protected(p.text) {
					c.block(RuleGitHistoryRewrite, "moving or deleting protected branch "+p.text+" rewrites shared history")
					return
				}
			}
		}
	case "checkout", "switch":
		if flag("-B", "") || flag("-C", "") || flag("--force-create", "") {
			ps := pos
			if len(ps) > 1 {
				ps = ps[:1]
			}
			for _, p := range ps {
				if c.protected(p.text) {
					c.block(RuleGitHistoryRewrite, "recreating protected branch "+p.text+" rewrites shared history")
					return
				}
			}
		}
	case "update-ref":
		for _, p := range pos {
			if strings.HasPrefix(p.text, "refs/heads/") && c.protected(p.text) {
				c.block(RuleGitHistoryRewrite, "update-ref on protected branch "+p.text+" rewrites shared history")
				return
			}
		}
	case "config":
		for _, p := range pos {
			if strings.EqualFold(p.text, "core.hookspath") {
				c.block(RuleGitInternals, "setting core.hooksPath redirects git hooks to arbitrary code")
			}
		}
	}
}

// --- fork bomb -------------------------------------------------------------

// forkBomb recognises name(){ name|name& };name with any whitespace, the one
// shape this guard matches on the raw string: it is a syntax trick, not a
// command, so there is no argv to parse.
func forkBomb(s string) bool {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if !isGuardSpace(s[i]) && s[i] != '\n' && s[i] != '"' && s[i] != '\'' && s[i] != '\\' {
			b.WriteByte(s[i])
		}
	}
	t := b.String()
	for from := 0; ; {
		i := strings.Index(t[from:], "(){")
		if i < 0 {
			return false
		}
		i += from
		j := i
		for j > 0 && (isIdentStart(t[j-1]) || t[j-1] == ':' || (t[j-1] >= '0' && t[j-1] <= '9')) {
			j--
		}
		name := t[j:i]
		if name != "" && strings.HasPrefix(t[i+3:], name+"|"+name+"&") {
			return true
		}
		from = i + 3
	}
}

// String lets a verdict print as its reason.
func (v CommandVerdict) String() string {
	if !v.Blocked {
		return "allowed"
	}
	return fmt.Sprintf("%s: %s", v.Rule, v.Reason)
}
