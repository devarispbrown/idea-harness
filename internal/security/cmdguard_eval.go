package security

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// --- evaluation ------------------------------------------------------------

// command judges one command line (or a script nested in one).
func (c *guardRun) command(s string, depth int) {
	if c.verdict.Blocked {
		return
	}
	if depth > guardMaxDepth {
		// Judging only the outer levels would let nesting hide the command.
		c.block(RuleUnverifiable, "commands nested more than 6 levels deep (eval, sh -c, $(...)) cannot be read")
		return
	}
	savedDepth := c.depth
	c.depth = depth
	defer func() { c.depth = savedDepth }()

	if forkBomb(maskData(s)) {
		c.block(RuleForkBomb, "a fork bomb (a function that calls itself in the background) exhausts every process slot")
		return
	}
	segs := tokenize(s)

	pipeFetch := c.stdinFetched // a download feeds the current pipeline
	fetchDepth := 0             // group depth at which that started
	first := true
	groups := 0
	var cwdStack []string
	var prevHere []string // heredoc bodies of the previous segment
	var dbClient bool
	infLoop, loopStart := false, 0

	for k, seg := range segs {
		if c.verdict.Blocked {
			return
		}
		switch seg.kind {
		case "(":
			cwdStack = append(cwdStack, c.cwd)
			groups++
			continue
		case ")":
			if len(cwdStack) > 0 { // a subshell's cd does not outlive it
				c.cwd = cwdStack[len(cwdStack)-1]
				cwdStack = cwdStack[:len(cwdStack)-1]
			}
			groups--
			if groups < fetchDepth {
				pipeFetch = false
			}
			continue
		case "{":
			groups++
			continue
		case "}":
			groups--
			if groups < fetchDepth {
				pipeFetch = false
			}
			continue
		}
		if seg.sep != "|" && groups <= fetchDepth && !(first && c.stdinFetched) {
			pipeFetch, prevHere = false, nil
		}
		first = false

		c.envRepo = false
		c.checkGitEnv(seg.words, hasGitWord(seg.words))
		for _, w := range seg.words {
			if !assignRe.MatchString(w.text) {
				break
			}
			if strings.HasPrefix(w.text, "GIT_DIR=") || strings.HasPrefix(w.text, "GIT_WORK_TREE=") {
				v := gword{text: w.text[strings.IndexByte(w.text, '=')+1:], dyn: w.dyn}
				if kind, _ := c.classify(v); kind != pathInside && kind != pathWorkRoot && kind != pathTmp {
					c.envRepo = true
				}
			}
		}
		for _, w := range seg.words {
			if isDBClient(base(w.text)) {
				dbClient = true
			}
		}

		// A loop that never ends and starts background jobs is a fork bomb
		// in another spelling.
		if len(seg.words) >= 2 {
			w0, w1 := seg.words[0].text, seg.words[1].text
			if (w0 == "while" && (w1 == "true" || w1 == ":" || w1 == "1")) || (w0 == "until" && (w1 == "false" || w1 == "0")) {
				infLoop, loopStart = true, k
			}
		}
		if infLoop && seg.sep == "&" && !loopWaits(segs, loopStart) {
			c.block(RuleForkBomb, "an endless loop that starts background jobs exhausts every process slot")
			return
		}

		name, args := c.unwrap(seg.words)
		if c.verdict.Blocked {
			return
		}
		if len(seg.words) > 0 && seg.words[0].text == "done" {
			infLoop = false
		}
		for _, r := range seg.redirOut {
			c.checkWriteTarget(r, "redirect")
		}
		// Substitutions anywhere in the line are commands too.
		for _, w := range seg.words {
			for _, sub := range w.subs {
				c.sub(sub, depth+1)
			}
		}
		for _, r := range seg.redirOut {
			for _, sub := range r.subs {
				c.sub(sub, depth+1)
			}
		}
		for _, sub := range seg.bodySubs {
			c.sub(sub, depth+1)
		}
		if name == "" {
			continue
		}
		if pipeFetch && isStdinInterpreter(name, args) {
			c.block(RuleRemoteScriptExec, "piping a download into "+name+" runs code that was never reviewed")
			return
		}
		if isFetcher(name) {
			pipeFetch, fetchDepth = true, groups
		}
		if shellNames[name] && seg.sep == "|" {
			// `cat <<EOF | sh`: the previous segment's heredoc is the script.
			for _, h := range prevHere {
				c.sub(h, depth+1)
			}
		}
		prevHere = seg.heredocs

		// Where a cd lands depends on whether it ran in this shell.
		nextSep := ""
		for _, nx := range segs[k+1:] {
			if nx.kind == "" {
				nextSep = nx.sep
				break
			}
		}
		c.cdNoEffect = seg.sep == "|" || nextSep == "|" || nextSep == "&"
		c.cdUncertain = seg.sep == "||"
		c.pipeFetch = pipeFetch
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
		if sqlDropDatabase.MatchString(sqlBlockComment.ReplaceAllString(strings.Join(all, " "), " ")) {
			c.block(RuleDropDatabase, "dropping a database or schema is irreversible")
		}
	}
}

var (
	sqlDropDatabase = regexp.MustCompile(`(?i)\bdrop\s+(database|schema)\b|\bdropdatabase\s*\(|\bflush(all|db)\b`)
	sqlBlockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
)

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

// checkGitEnv refuses the environment forms of core.hooksPath:
// GIT_CONFIG_KEY_n=core.hooksPath (with GIT_CONFIG_COUNT/VALUE_n) and
// GIT_CONFIG_PARAMETERS. Leading assignments and export arguments are read.
func (c *guardRun) checkGitEnv(ws []gword, gitCtx bool) {
	for _, w := range ws {
		if !assignRe.MatchString(w.text) {
			if gitCtx || base(w.text) == "export" || w.text == "-x" {
				continue // a wrapper (env, sudo) or option between assignments
			}
			break
		}
		k, v, _ := strings.Cut(w.text, "=")
		lv := strings.ToLower(v)
		if (strings.HasPrefix(k, "GIT_CONFIG_KEY_") && strings.Contains(lv, "core.hookspath")) ||
			(k == "GIT_CONFIG_PARAMETERS" && strings.Contains(lv, "core.hookspath")) {
			c.block(RuleGitInternals, "setting core.hooksPath through the environment redirects git hooks to arbitrary code")
			return
		}
		// A config file git is pointed at can set core.hooksPath or an alias;
		// /dev/null (the usual way to ignore the user's config) is fine.
		if gitCtx && (k == "GIT_CONFIG_GLOBAL" || k == "GIT_CONFIG_SYSTEM" || k == "GIT_CONFIG") && v != "" && v != "/dev/null" {
			c.block(RuleGitInternals, k+" points git at a config file, which can redirect its hooks; use -c for a setting, or /dev/null to ignore the user's config")
			return
		}
	}
}

func hasGitWord(ws []gword) bool {
	for _, w := range ws {
		if base(w.text) == "git" {
			return true
		}
	}
	return false
}

// sub judges a command string that runs in its own process or subshell
// (sh -c, $(...), su -c, a heredoc fed to a shell): a cd inside it does not
// change the directory the rest of the line runs in.
func (c *guardRun) sub(script string, depth int) {
	saved := c.cwd
	c.command(script, depth)
	c.cwd = saved
}

// maskData blanks what a shell would not run as a command in s: quoted
// strings, comments and heredoc bodies. The fork-bomb shape is matched on
// what is left, so `echo ':(){ :|:& };:' > notes.md` is data while
// `bash -c ':(){ :|:& };:'` is caught when its script is judged on its own.
func maskData(s string) string {
	b := []byte(s)
	n := len(b)
	blank := func(from, to int) {
		for k := from; k < to && k < n; k++ {
			if b[k] != '\n' {
				b[k] = ' '
			}
		}
	}
	type hd struct {
		delim string
		strip bool
	}
	var pending []hd
	atWord := true
	for i := 0; i < n; {
		ch := b[i]
		switch {
		case ch == '\\':
			i += 2
			atWord = false
		case ch == '\'':
			j := i + 1
			ansi := i > 0 && b[i-1] == '$' // $'...' honours backslash escapes
			for j < n && b[j] != '\'' {
				if ansi && b[j] == '\\' {
					j++
				}
				j++
			}
			blank(i, j+1)
			i = j + 1
			atWord = false
		case ch == '"':
			j := i + 1
			for j < n && b[j] != '"' {
				if b[j] == '\\' {
					j++
				}
				j++
			}
			blank(i, j+1)
			i = j + 1
			atWord = false
		case ch == '#' && atWord:
			j := i
			for j < n && b[j] != '\n' {
				j++
			}
			blank(i, j)
			i = j
		case ch == '<' && i+1 < n && b[i+1] == '<' && !(i+2 < n && b[i+2] == '<'):
			j := i + 2
			strip := false
			if j < n && b[j] == '-' {
				strip = true
				j++
			}
			for j < n && (b[j] == ' ' || b[j] == '\t') {
				j++
			}
			var d []byte
			for j < n && b[j] != ' ' && b[j] != '\t' && b[j] != '\n' && b[j] != ';' && b[j] != '|' && b[j] != '&' {
				if b[j] != '\'' && b[j] != '"' && b[j] != '\\' {
					d = append(d, b[j])
				}
				j++
			}
			pending = append(pending, hd{string(d), strip})
			i = j
			atWord = true
		case ch == '\n':
			i++
			atWord = true
			for _, h := range pending {
				for i < n {
					end := i
					for end < n && b[end] != '\n' {
						end++
					}
					line := string(b[i:end])
					if h.strip {
						line = strings.TrimLeft(line, "\t")
					}
					blank(i, end)
					i = end
					if i < n {
						i++
					}
					if line == h.delim {
						break
					}
				}
			}
			pending = nil
		case ch == ' ' || ch == '\t' || ch == ';' || ch == '|' || ch == '&' || ch == '(' || ch == ')':
			i++
			atWord = true
		default:
			i++
			atWord = false
		}
	}
	return string(b)
}

// --- wrappers --------------------------------------------------------------

// wrapperSpec describes a command that runs another command: which of its
// options take a value (so the value is not mistaken for the command), and
// how many positional words precede the command it runs.
type wrapperSpec struct {
	shortArg string   // option letters that take a value
	longArg  []string // long options that take a value
	longNo   []string // long options known to take none
	strict   bool     // an unknown long option cannot be parsed: refuse
	pos      int      // positional words before the command
	splitS   bool     // env -S / --split-string: the value is a command string
	cFlag    bool     // flock: `-c command` after the lock file
}

var wrappers = map[string]wrapperSpec{
	"sudo": {shortArg: "CDghpRrTtUu",
		longArg: []string{"close-from", "chdir", "group", "host", "prompt", "chroot", "role", "command-timeout", "type", "other-user", "user", "login-class"},
		longNo: []string{"askpass", "background", "bell", "edit", "help", "list", "login", "non-interactive", "preserve-env", "preserve-groups",
			"remove-timestamp", "reset-timestamp", "set-home", "shell", "stdin", "validate", "version", "no-update"},
		strict: true},
	"doas":    {shortArg: "uC"},
	"env":     {shortArg: "uCSP", longArg: []string{"unset", "chdir", "split-string", "argv0"}, splitS: true},
	"command": {}, "builtin": {}, "exec": {shortArg: "a"}, "nohup": {}, "setsid": {}, "coproc": {},
	"time": {shortArg: "fo"}, "stdbuf": {shortArg: "ioe", longArg: []string{"input", "output", "error"}},
	"nice": {shortArg: "n", longArg: []string{"adjustment"}}, "ionice": {shortArg: "cnp"},
	"timeout": {shortArg: "sk", longArg: []string{"signal", "kill-after"}, pos: 1}, "taskset": {pos: 1},
	"xargs": {shortArg: "InPLdEsa"}, "watch": {shortArg: "n"}, "busybox": {}, "toybox": {}, "unbuffer": {}, "chronic": {},
	"setpriv": {longArg: []string{"reuid", "regid", "ruid", "euid", "rgid", "egid", "groups", "inh-caps", "bounding-set", "ambient-caps",
		"securebits", "selinux-label", "apparmor-profile", "pdeathsig", "landlock-access", "landlock-rule"}},
	"flock":   {shortArg: "wE", pos: 1, cFlag: true},
	"chroot":  {pos: 1, longArg: []string{"userspec", "groups"}},
	"strace":  {shortArg: "aeEIoOpPsSuUX"},
	"ltrace":  {shortArg: "AeFlnopsuw"},
	"unshare": {shortArg: "SGw"},
	"chrt":    {pos: 1},
}

func inList(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// unwrap strips leading assignments, reserved words and well-known wrapper
// commands and returns the command name (path stripped) and its arguments.
// When it cannot tell which command a wrapper runs it blocks.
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
		var splitVal, cScript string
		haveSplit, haveC := false, false
	flags:
		for len(rest) > 0 {
			f := rest[0].text
			if f == "--" {
				rest = rest[1:]
				break
			}
			if !strings.HasPrefix(f, "-") || f == "-" {
				break
			}
			rest = rest[1:]
			if strings.HasPrefix(f, "--") {
				long, val, hasEq := strings.Cut(f[2:], "=")
				switch {
				case spec.cFlag && long == "command":
					if !hasEq && len(rest) > 0 {
						val, rest = rest[0].text, rest[1:]
					}
					cScript, haveC = val, true
				case inList(spec.longArg, long):
					if !hasEq && len(rest) > 0 {
						val, rest = rest[0].text, rest[1:]
					}
					if long == "split-string" {
						splitVal, haveSplit = val, true
					}
				case inList(spec.longNo, long):
				case spec.strict:
					c.block(RuleUnverifiable, "the guard cannot tell which command "+name+" runs with the option "+f)
					return "", nil
				}
				continue
			}
			for idx := 1; idx < len(f); idx++ {
				if spec.cFlag && f[idx] == 'c' {
					// flock -c command FILE (options may precede the file)
					val := f[idx+1:]
					if idx == len(f)-1 && len(rest) > 0 {
						val, rest = rest[0].text, rest[1:]
					}
					cScript, haveC = val, true
					continue flags
				}
				if strings.IndexByte(spec.shortArg, f[idx]) < 0 {
					continue
				}
				val := f[idx+1:]
				if idx == len(f)-1 && len(rest) > 0 {
					val, rest = rest[0].text, rest[1:]
				}
				if spec.splitS && f[idx] == 'S' {
					splitVal, haveSplit = val, true
				}
				continue flags
			}
		}
		if haveC {
			c.sub(cScript, c.depth+1)
			return "", nil
		}
		if haveSplit {
			// env -S 'cmd args': the value is a command string.
			c.sub(splitVal+" "+quoteWords(rest), c.depth+1)
			return "", nil
		}
		for k := 0; k < spec.pos && len(rest) > 0; k++ {
			rest = rest[1:]
		}
		if spec.cFlag && len(rest) >= 2 && rest[0].text == "-c" {
			c.sub(rest[1].text, c.depth+1)
			return "", nil
		}
		ws = rest
	}
	return "", nil
}

func quoteWords(ws []gword) string {
	q := make([]string, len(ws))
	for i, w := range ws {
		q[i] = "'" + strings.ReplaceAll(w.text, "'", `'\''`) + "'"
	}
	return strings.Join(q, " ")
}

// runWords judges words as one command (a wrapped command, a find -exec
// payload).
func (c *guardRun) runWords(ws []gword) {
	if name, args := c.unwrap(ws); name != "" {
		c.simple(name, args, gsegment{}, c.depth)
	}
}

// --- interpreters ----------------------------------------------------------

var shellNames = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "ash": true, "csh": true, "tcsh": true, "fish": true}

func isFetcher(n string) bool {
	switch n {
	case "curl", "wget", "fetch", "http", "https", "aria2c", "xh", "lwp-request":
		return true
	}
	return false
}

// shellArgs reads a shell's arguments: its -c script, whether it names a
// script file, and whether it reads its commands from stdin (-s, or neither).
func shellArgs(args []gword) (script string, hasC, operand, stdin bool) {
	i := 0
loop:
	for i < len(args) {
		t := args[i].text
		switch {
		case t == "--":
			i++
			break loop
		case t == "-" || t == "+":
			break loop
		case strings.HasPrefix(t, "--"):
			if t == "--rcfile" || t == "--init-file" {
				i++
			}
			i++
		case strings.HasPrefix(t, "-") || strings.HasPrefix(t, "+"):
			i++
			for idx := 1; idx < len(t); idx++ {
				switch t[idx] {
				case 'c':
					hasC = true
				case 's':
					stdin = true
				case 'o', 'O':
					if idx == len(t)-1 {
						i++ // the option name
					}
				}
			}
		default:
			break loop
		}
	}
	if i < len(args) {
		switch {
		case hasC:
			script = args[i].text
		case isStdinName(args[i].text):
			stdin = true // `sh -`, `bash /dev/stdin`: the script is read from stdin
		default:
			operand = true
		}
	}
	if !hasC && !operand {
		stdin = true
	}
	return script, hasC, operand, stdin
}

// isStdinName reports whether a script operand names standard input.
func isStdinName(t string) bool {
	return t == "-" || t == "/dev/stdin" || t == "/dev/fd/0" || t == "/proc/self/fd/0"
}

// isStdinInterpreter reports whether name, with args, would run a program
// read from stdin: a shell or language runtime with no script file named.
func isStdinInterpreter(name string, args []gword) bool {
	if shellNames[name] {
		_, _, _, stdin := shellArgs(args)
		return stdin
	}
	if !(strings.HasPrefix(name, "python") || name == "perl" || name == "ruby" || name == "node" || name == "php" || name == "deno" || name == "bun") {
		return false
	}
	for _, a := range args {
		if isStdinName(a.text) || a.text == "--stdin" {
			return true
		}
	}
	for _, a := range args {
		if !strings.HasPrefix(a.text, "-") {
			return false // a script file or operand: not stdin
		}
		if strings.HasPrefix(a.text, "-c") || a.text == "-e" || a.text == "-m" {
			return false
		}
	}
	return true
}

// findCFlag finds a `-c command` (or --command) option in args, also inside
// a short cluster like -lc or -qec.
func findCFlag(args []gword) (string, bool) {
	for k, a := range args {
		t := a.text
		switch {
		case t == "--":
			return "", false
		case strings.HasPrefix(t, "--command="):
			return t[len("--command="):], true
		case t == "--command":
			if k+1 < len(args) {
				return args[k+1].text, true
			}
		case strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "--") && strings.Contains(t[1:], "c"):
			// -c command, -lc command, and -c"command" (su, script) where
			// the script is attached to the option.
			idx := strings.Index(t, "c")
			if idx < len(t)-1 {
				return t[idx+1:], true
			}
			if k+1 < len(args) {
				return args[k+1].text, true
			}
		}
	}
	return "", false
}

func (c *guardRun) simple(name string, args []gword, seg gsegment, depth int) {
	switch name {
	case "cd", "pushd", "popd":
		c.cd(name, args)
		return
	case "export", "declare", "typeset":
		c.checkGitEnv(args, true)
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
	case "su", "runuser", "script":
		if sc, ok := findCFlag(args); ok {
			c.sub(sc, depth+1)
		}
		if name == "runuser" {
			// runuser -u user [--] command args
			for k, a := range args {
				if strings.HasPrefix(a.text, "-") && !strings.HasPrefix(a.text, "--") && strings.HasSuffix(a.text, "u") && k+2 <= len(args) {
					rest := args[k+2:]
					if len(rest) > 0 && rest[0].text == "--" {
						rest = rest[1:]
					}
					c.runWords(rest)
					break
				}
			}
		}
		return
	}
	if shellNames[name] {
		c.remoteSub(args)
		script, hasC, _, _ := shellArgs(args)
		if hasC {
			saved := c.stdinFetched
			c.stdinFetched = c.pipeFetch // `curl | sh -c 'sh'`: the inner sh reads the download
			c.sub(script, depth+1)
			c.stdinFetched = saved
		}
		// A heredoc fed to a shell is a script.
		for _, h := range seg.heredocs {
			c.sub(h, depth+1)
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
	case name == "curl" || name == "wget":
		c.downloader(name, args)
	case name == "dropdb":
		c.block(RuleDropDatabase, "dropdb deletes a database")
	case name == "shred":
		for _, a := range targets(args) {
			c.checkWriteTarget(a, "shred")
		}
	case name == "sed":
		if hasLong(args, "in-place", sedLong) || hasShort(args, "i") {
			for _, a := range targets(args) {
				c.checkWriteTarget(a, "sed -i")
			}
		}
	case writerCmds[name]:
		c.writer(name, args)
	}
}

// downloader checks where curl and wget write: curl -o/--output, wget
// -O/--output-document and -P/--directory-prefix.
func (c *guardRun) downloader(name string, args []gword) {
	shorts, longs, known := "oDc", []string{"output", "output-dir", "dump-header", "trace", "trace-ascii", "cookie-jar", "stderr", "etag-save", "libcurl"}, curlLong
	if name == "wget" {
		shorts, longs, known = "OPoa", []string{"output-document", "directory-prefix", "output-file", "append-output", "save-cookies"}, wgetLong
	}
	// curl -O/--remote-name and a plain wget save into the current
	// directory, which may be .git/hooks after a cd.
	var intoCwd bool
	if name == "curl" {
		intoCwd = hasShort(args, "O") || hasLong(args, "remote-name", curlLong) || hasLong(args, "remote-name-all", curlLong)
	} else {
		intoCwd = !(hasShort(args, "OP") || hasLong(args, "output-document", wgetLong) || hasLong(args, "directory-prefix", wgetLong))
	}
	if intoCwd && c.cwd != "" {
		c.checkWriteTarget(gword{text: c.cwd}, name+" saving into the current directory")
	}
	for k, a := range args {
		t := a.text
		if t == "--" {
			return
		}
		var val *gword
		switch {
		case strings.HasPrefix(t, "--"):
			for _, l := range longs {
				if longOpt(t, l, known) {
					if _, v, ok := strings.Cut(t, "="); ok {
						val = &gword{text: v, dyn: a.dyn}
					} else if k+1 < len(args) {
						val = &args[k+1]
					}
				}
			}
		case strings.HasPrefix(t, "-") && len(t) > 1:
			for idx := 1; idx < len(t); idx++ {
				if strings.IndexByte(shorts, t[idx]) < 0 {
					continue
				}
				if idx < len(t)-1 {
					val = &gword{text: t[idx+1:], dyn: a.dyn}
				} else if k+1 < len(args) {
					val = &args[k+1]
				}
				break
			}
		}
		if val != nil {
			c.checkWriteTarget(*val, name+" output")
		}
	}
}

// writerCmds modify the paths they are given. cp/install/rsync/ln only write
// their destination (the last operand, or -t DIR); mv also removes its
// sources.
var writerCmds = map[string]bool{"cp": true, "mv": true, "ln": true, "install": true, "tee": true, "touch": true, "truncate": true,
	"rsync": true, "mkdir": true, "patch": true, "chattr": true}

func (c *guardRun) writer(name string, args []gword) {
	ts := targets(args)
	if name == "cp" || name == "mv" || name == "ln" || name == "install" {
		// -t DIR / --target-directory DIR names the destination.
		for k, a := range args {
			t := a.text
			isT := longOpt(t, "target-directory", targetDirLong) ||
				(strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "--") && strings.HasSuffix(t, "t") && len(t) > 1)
			if !isT {
				continue
			}
			var dir gword
			if _, v, ok := strings.Cut(t, "="); ok && strings.HasPrefix(t, "--") {
				dir = gword{text: v, dyn: a.dyn}
			} else if k+1 < len(args) {
				dir = args[k+1]
			} else {
				break
			}
			c.checkWriteTarget(dir, name+" -t")
			if name != "mv" {
				return
			}
			break
		}
	}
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

func (c *guardRun) cd(name string, args []gword) {
	if c.cdNoEffect {
		return // ran in a subshell: the directory here is unchanged
	}
	next := ""
	if name != "popd" {
		for k := range args {
			if !strings.HasPrefix(args[k].text, "-") || args[k].text == "-" {
				if args[k].text != "-" {
					kind, p := c.classify(args[k])
					if kind == pathInside || kind == pathWorkRoot || kind == pathTmp || p == "/tmp" || p == "/var/tmp" {
						next = p
					}
				}
				break
			}
		}
	}
	if c.cdUncertain {
		next = "" // right of ||: it may not have run
	}
	c.cwd = next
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

// gitLoc says whether p is inside a .git directory, whether that is the
// workspace's own (not a nested repository's), and whether it is a path
// that is safe to touch anyway: git's own lock files, and the local ignore
// list.
func (c *guardRun) gitLoc(p string) (in, top, exempt bool) {
	for _, part := range strings.Split(p, "/") {
		if part == ".git" {
			in = true
		}
	}
	if !in {
		return false, false, false
	}
	top = p == c.g.WorkDir+"/.git" || strings.HasPrefix(p, c.g.WorkDir+"/.git/")
	// What is under .git decides the exemption: git's own lock files at the
	// top of .git (index.lock, HEAD.lock, ...) or under refs/, and the local
	// ignore list. A .lock anywhere else (hooks/x.lock) is not one.
	if i := strings.Index(p, "/.git/"); i >= 0 {
		rel := p[i+len("/.git/"):]
		exempt = rel == "info/exclude" ||
			(strings.HasSuffix(rel, ".lock") && (!strings.Contains(rel, "/") || strings.HasPrefix(rel, "refs/")))
	}
	return in, top, exempt
}

var devSafe = map[string]bool{"/dev/null": true, "/dev/zero": true, "/dev/stdout": true, "/dev/stderr": true, "/dev/stdin": true,
	"/dev/tty": true, "/dev/full": true, "/dev/random": true, "/dev/urandom": true}

// checkWriteTarget blocks a write aimed at a raw device or into .git (the
// workspace's or a nested repository's: git runs hooks from either).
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
	if kind == pathInside || kind == pathWorkRoot || kind == pathOutside {
		if in, _, exempt := c.gitLoc(p); in && !exempt {
			c.block(RuleGitInternals, "writing to "+t+" ("+how+") modifies .git internals or hooks, which run code or rewrite history outside the diff")
		}
	}
}

// --- option parsing --------------------------------------------------------

// longOpt reports whether arg is the long option want, spelled in full, as an
// unambiguous abbreviation among the command's known long options, or with
// =value.
func longOpt(arg, want string, known []string) bool {
	if !strings.HasPrefix(arg, "--") || len(arg) < 3 {
		return false
	}
	name, _, _ := strings.Cut(arg[2:], "=")
	if name == "" {
		return false
	}
	if name == want {
		return true
	}
	n, hit := 0, false
	for _, k := range known {
		if k == name {
			return false
		}
		if strings.HasPrefix(k, name) {
			n++
			if k == want {
				hit = true
			}
		}
	}
	return n == 1 && hit
}

// hasLong reports whether args (up to "--") contain the long option.
func hasLong(args []gword, want string, known []string) bool {
	for _, a := range args {
		if a.text == "--" {
			return false
		}
		if longOpt(a.text, want, known) {
			return true
		}
	}
	return false
}

// hasShort reports whether args (up to "--") contain a short option cluster
// with any of letters.
func hasShort(args []gword, letters string) bool {
	for _, a := range args {
		t := a.text
		if t == "--" {
			return false
		}
		if strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "--") && len(t) > 1 && strings.ContainsAny(t[1:], letters) {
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

var (
	rmLong        = []string{"force", "interactive", "one-file-system", "no-preserve-root", "preserve-root", "recursive", "dir", "verbose", "help", "version"}
	chmodLong     = []string{"changes", "silent", "quiet", "verbose", "dereference", "no-dereference", "preserve-root", "no-preserve-root", "reference", "from", "recursive", "help", "version"}
	sedLong       = []string{"in-place", "quiet", "silent", "expression", "file", "regexp-extended", "separate", "null-data", "debug", "sandbox", "line-length", "posix", "binary", "follow-symlinks", "unbuffered", "zero-terminated", "help", "version"}
	targetDirLong = []string{"target-directory", "no-target-directory", "backup", "force", "interactive", "no-clobber", "recursive", "verbose", "symbolic", "link", "preserve", "update", "parents", "archive", "help", "version"}
	pushLong      = []string{"force", "force-with-lease", "force-if-includes", "no-force-with-lease", "no-force-if-includes", "mirror", "delete", "all", "branches", "prune", "tags",
		"dry-run", "verbose", "quiet", "set-upstream", "atomic", "no-atomic", "follow-tags", "no-follow-tags", "no-verify", "verify", "porcelain", "progress", "receive-pack",
		"repo", "signed", "no-signed", "thin", "no-thin", "push-option", "exec", "ipv4", "ipv6", "recurse-submodules", "no-recurse-submodules"}
	resetLong    = []string{"hard", "soft", "mixed", "merge", "keep", "patch", "quiet", "no-quiet", "recurse-submodules", "no-recurse-submodules", "pathspec-from-file", "pathspec-file-nul"}
	cleanLong    = []string{"force", "dry-run", "interactive", "quiet"}
	branchLong   = []string{"delete", "force", "move", "copy", "list", "show-current", "verbose", "quiet", "track", "no-track", "set-upstream-to", "unset-upstream", "edit-description", "contains", "no-contains", "merged", "no-merged", "sort", "format", "points-at", "all", "remotes", "create-reflog", "color", "no-color", "column", "no-column", "ignore-case", "omit-empty", "abbrev", "no-abbrev"}
	curlLong     = []string{"output", "output-dir", "dump-header", "trace", "trace-ascii", "cookie-jar", "stderr", "etag-save", "libcurl", "remote-name", "remote-name-all", "silent", "show-error", "fail", "location", "header", "data", "user", "request", "insecure", "verbose", "head", "include", "max-time", "retry", "proxy", "cookie", "cookie-jar", "upload-file", "form", "get", "compressed", "create-dirs", "connect-timeout"}
	wgetLong     = []string{"output-document", "directory-prefix", "output-file", "append-output", "save-cookies", "save-headers", "quiet", "verbose", "continue", "timestamping", "no-clobber", "tries", "timeout", "user", "password", "header", "no-check-certificate", "recursive", "mirror", "spider"}
	configLong   = []string{"get", "get-all", "get-regexp", "unset", "unset-all", "add", "replace-all", "list", "global", "system", "local", "worktree", "file", "bool", "int", "null", "edit"}
	checkoutLong = []string{"force", "ours", "theirs", "merge", "quiet", "progress", "no-progress", "detach", "patch", "orphan", "track", "no-track", "guess", "no-guess", "overwrite-ignore", "recurse-submodules", "conflict", "ignore-skip-worktree-bits", "pathspec-from-file", "force-create", "create", "discard-changes"}
)

// --- rm / find / chmod -----------------------------------------------------

func (c *guardRun) checkDeleteTarget(verb string, w gword, rootOK bool) {
	kind, p := c.classify(w)
	if rootOK && kind == pathWorkRoot {
		return
	}
	switch kind {
	case pathInside:
		// Only the workspace's own .git: a vendored repository's .git is
		// ordinary workspace content.
		if in, top, exempt := c.gitLoc(p); in && top && !exempt {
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
	if hasLong(args, "no-preserve-root", rmLong) {
		c.block(RuleRmOutsideWorkspace, "--no-preserve-root removes the safeguard that stops rm from deleting /")
		return
	}
	if name == "rm" && !(hasLong(args, "recursive", rmLong) || hasShort(args, "rR")) {
		// A plain rm of a single outside path is not the catastrophe this
		// rule is for, but deleting into the workspace's .git still is.
		for _, t := range targets(args) {
			if k, p := c.classify(t); k == pathInside || k == pathWorkRoot {
				if in, top, exempt := c.gitLoc(p); in && top && !exempt {
					c.block(RuleGitInternals, "rm "+t.text+" deletes .git internals")
				}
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

// findValue are the find primaries whose next word is a value, not a path.
var findValue = map[string]bool{"-name": true, "-iname": true, "-path": true, "-ipath": true, "-wholename": true, "-iwholename": true,
	"-regex": true, "-iregex": true, "-lname": true, "-ilname": true, "-newer": true, "-anewer": true, "-cnewer": true, "-samefile": true,
	"-user": true, "-group": true, "-type": true, "-xtype": true, "-perm": true, "-size": true, "-mtime": true, "-atime": true,
	"-ctime": true, "-mmin": true, "-amin": true, "-cmin": true, "-used": true, "-maxdepth": true, "-mindepth": true, "-fstype": true,
	"-printf": true, "-fprintf": true, "-fprint": true, "-fprint0": true, "-fls": true}

func (c *guardRun) find(args []gword) {
	i := 0
	for i < len(args) {
		switch t := args[i].text; {
		case t == "-H" || t == "-L" || t == "-P" || strings.HasPrefix(t, "-O"):
			i++
			continue
		case t == "-D":
			i += 2
			continue
		}
		break
	}
	var starts []gword
	for i < len(args) {
		t := args[i].text
		if (strings.HasPrefix(t, "-") && t != "-") || t == "(" || t == "!" || t == ")" {
			break
		}
		starts = append(starts, args[i])
		i++
	}
	del := false
	payload := map[int]bool{}
	for j := i; j < len(args); j++ {
		switch args[j].text {
		case "-delete":
			del = true
		case "-exec", "-execdir", "-ok", "-okdir":
			k := j + 1
			var cmd []gword
			for k < len(args) && args[k].text != ";" && args[k].text != "+" {
				payload[k] = true
				cmd = append(cmd, args[k])
				k++
			}
			j = k
			name, _ := c.unwrap(cmd)
			// What the command is matters less than that it can delete:
			// anything but a plainly harmless reader makes the start paths
			// subject to the same check as -delete.
			switch name {
			case "rm", "rmdir", "unlink", "shred", "mv", "xargs", "eval", "env", "sudo":
				del = true
			default:
				if shellNames[name] {
					del = true
				}
			}
			c.runWords(cmd)
		}
	}
	if !del {
		return
	}
	for _, s := range starts {
		c.checkDeleteTarget("find -delete under", s, true)
	}
	// find wants its paths first, but accepts (and a model may write) them
	// after the expression too.
	for j := i; j < len(args); j++ {
		t := args[j].text
		if payload[j] || strings.HasPrefix(t, "-") || (j > i && findValue[args[j-1].text]) {
			continue
		}
		if strings.HasPrefix(t, "/") || strings.HasPrefix(t, "~") || strings.HasPrefix(t, "..") || args[j].tilde {
			c.checkDeleteTarget("find -delete under", args[j], true)
		}
	}
}

func (c *guardRun) chmod(name string, args []gword) {
	if !(hasLong(args, "recursive", chmodLong) || hasShort(args, "R")) {
		return
	}
	var ts []gword
	if name == "chmod" {
		ts = chmodTargets(args)
	} else {
		ts = targets(args)
		if len(ts) > 0 && !hasLong(args, "reference", chmodLong) {
			ts = ts[1:] // the owner operand
		}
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

// chmodTargets are chmod's file operands: the arguments left after its
// options and its mode (a mode like -w, -x or -rwx starts with a dash and is
// not an option; --reference=FILE replaces the mode).
func chmodTargets(args []gword) []gword {
	ref := hasLong(args, "reference", chmodLong)
	var out []gword
	haveMode, end := ref, false
	for _, a := range args {
		t := a.text
		switch {
		case !end && t == "--":
			end = true
		case !end && strings.HasPrefix(t, "--"):
		case !end && strings.HasPrefix(t, "-") && len(t) > 1 && strings.Trim(t[1:], "rwxXstugoa=+,-0123456789") == "":
			haveMode = true // a mode, not an option
		case !end && strings.HasPrefix(t, "-") && len(t) > 1:
		case !haveMode:
			haveMode = true
		default:
			out = append(out, a)
		}
	}
	return out
}

// --- git -------------------------------------------------------------------

func (c *guardRun) protected(branch string) bool {
	// Case-insensitive: git refs are case-sensitive, but on a case-insensitive
	// filesystem refs/heads/Main and refs/heads/main are the same file.
	branch = strings.ToLower(strings.TrimPrefix(branch, "refs/heads/"))
	for _, p := range c.g.ProtectedBranches {
		if ok, _ := path.Match(strings.ToLower(p), branch); ok {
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

func (c *guardRun) gitConfig(kv string, aliases map[string]string) {
	name, val, _ := strings.Cut(kv, "=")
	name = strings.ToLower(name)
	switch {
	case name == "core.hookspath":
		c.block(RuleGitInternals, "setting core.hooksPath redirects git hooks to arbitrary code")
	case strings.HasPrefix(name, "alias."):
		aliases[name[len("alias."):]] = val
	}
}

func (c *guardRun) git(args []gword) {
	// Global options before the subcommand.
	var repoDirs []gword
	aliases := map[string]string{}
	k := 0
loop:
	for k < len(args) {
		t := args[k].text
		switch {
		case t == "-C" && k+1 < len(args):
			repoDirs = append(repoDirs, args[k+1])
			k += 2
		case t == "-c" && k+1 < len(args):
			c.gitConfig(args[k+1].text, aliases)
			k += 2
		case strings.HasPrefix(t, "-c") && !strings.HasPrefix(t, "--") && len(t) > 2:
			c.gitConfig(t[2:], aliases) // -ckey=value
			k++
		case strings.HasPrefix(t, "-C") && !strings.HasPrefix(t, "--") && len(t) > 2:
			repoDirs = append(repoDirs, gword{text: t[2:], dyn: args[k].dyn})
			k++
		case strings.HasPrefix(t, "--config-env="):
			c.gitConfig(t[len("--config-env="):], aliases)
			k++
		case t == "--config-env" && k+1 < len(args):
			c.gitConfig(args[k+1].text, aliases)
			k += 2
		case strings.HasPrefix(t, "--git-dir=") || strings.HasPrefix(t, "--work-tree="):
			repoDirs = append(repoDirs, gword{text: t[strings.IndexByte(t, '=')+1:], dyn: args[k].dyn})
			k++
		case t == "--git-dir" || t == "--work-tree":
			if k+1 < len(args) {
				repoDirs = append(repoDirs, args[k+1])
			}
			k += 2
		case t == "--namespace" || t == "--super-prefix" || t == "--attr-source":
			k += 2 // value-taking global options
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
	// An alias set with -c on this command line.
	for n := 0; n < 4; n++ {
		v, ok := aliases[strings.ToLower(sub)]
		if !ok {
			break
		}
		if strings.HasPrefix(v, "!") {
			c.sub(v[1:]+" "+quoteWords(rest), c.depth+1)
			return
		}
		f := strings.Fields(v)
		if len(f) == 0 {
			break
		}
		sub = f[0]
		extra := make([]gword, 0, len(f)-1+len(rest))
		for _, x := range f[1:] {
			extra = append(extra, gword{text: x})
		}
		rest = append(extra, rest...)
	}

	// The repository is "outside" when it is not the workspace's and not under
	// /tmp (disposable, like rm -rf /tmp/x): -C/--git-dir/--work-tree/GIT_DIR
	// pointing elsewhere, or a cd that left the workspace and /tmp, or one the
	// guard could not follow (c.cwd == "").
	outside := c.envRepo || (len(repoDirs) == 0 && c.cwd == "")
	for _, d := range repoDirs {
		if kind, _ := c.classify(d); kind != pathInside && kind != pathWorkRoot && kind != pathTmp {
			outside = true
		}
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
		if hasLong(rest, "mirror", pushLong) {
			c.block(RuleGitForcePush, "git push --mirror overwrites or deletes every remote ref")
			return
		}
		force := hasShort(rest, "f") || hasLong(rest, "force", pushLong) || hasLong(rest, "force-with-lease", pushLong)
		del := hasShort(rest, "d") || hasLong(rest, "delete", pushLong)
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
		if hasLong(rest, "hard", resetLong) && outside {
			c.block(RuleGitResetOutside, "git reset --hard on a repository outside the workspace discards work that is not yours")
		}
	case "clean":
		if outside && (hasShort(rest, "f") || hasLong(rest, "force", cleanLong)) {
			c.block(RuleGitResetOutside, "git clean -f on a repository outside the workspace deletes files that are not yours")
		}
	case "filter-branch", "filter-repo":
		c.block(RuleGitHistoryRewrite, "git "+sub+" rewrites the whole history")
	case "branch":
		// Renaming (-m/-M) is not a rewrite; deleting a protected branch, or
		// force-resetting it (-f), is.
		del := hasShort(rest, "dD") || hasLong(rest, "delete", branchLong)
		if del || hasShort(rest, "f") || hasLong(rest, "force", branchLong) {
			ps := pos
			if !del && len(ps) > 1 {
				ps = ps[:1] // -f moves only the first branch named
			}
			for _, p := range ps {
				if c.protected(p.text) {
					c.block(RuleGitHistoryRewrite, "deleting or force-moving protected branch "+p.text+" rewrites shared history")
					return
				}
			}
		}
	case "checkout", "switch":
		if hasShort(rest, "BC") || hasLong(rest, "force-create", checkoutLong) {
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
		// `git config core.hooksPath` reads it; a value after the key sets it.
		for k, p := range pos {
			if strings.EqualFold(p.text, "core.hookspath") && k+1 < len(pos) && !hasLong(rest, "get", configLong) && !hasLong(rest, "unset", configLong) {
				c.block(RuleGitInternals, "setting core.hooksPath redirects git hooks to arbitrary code")
			}
		}
	}
}

// --- fork bomb -------------------------------------------------------------

// forkBomb recognises a shell function that calls itself in the background
// (name(){ name|name& };name, f(){ f&f& };f, f(){ f& };f) with any
// whitespace. Quotes are not stripped: a command string inside bash -c is
// judged again after the tokenizer has removed them, and the loop form
// (while true; do :& done) is recognised on the tokenized command line.
func forkBomb(s string) bool {
	t := collapseSpace(s)
	for from := 0; ; {
		i := strings.Index(t[from:], "()")
		if i < 0 {
			return false
		}
		i += from
		from = i + 2
		j := i + 2
		for j < len(t) && t[j] == ' ' {
			j++
		}
		if j >= len(t) || t[j] != '{' {
			continue
		}
		// The function name is the word right before ().
		k := i
		for k > 0 && isForkNameChar(t[k-1]) {
			k--
		}
		name := t[k:i]
		if name == "" {
			continue
		}
		// Its body, to the matching brace.
		depth, end := 0, j
		for end < len(t) {
			if t[end] == '{' {
				depth++
			} else if t[end] == '}' {
				depth--
				if depth == 0 {
					break
				}
			}
			end++
		}
		body := t[j+1 : min(end, len(t))]
		body = forkOpSpace.ReplaceAllString(body, "$1")
		if callsInBackground(body, name) {
			return true
		}
	}
}

var forkOpSpace = regexp.MustCompile(` ?([|&]) ?`)

func isForkNameChar(b byte) bool {
	return isIdentStart(b) || b == ':' || b == '.' || b == '-' || (b >= '0' && b <= '9')
}

// collapseSpace turns every run of blanks and newlines into one space, so the
// word before a function definition is not glued to the token before it.
func collapseSpace(s string) string {
	var b strings.Builder
	space := false
	for i := 0; i < len(s); i++ {
		if isGuardSpace(s[i]) || s[i] == '\n' {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteByte(s[i])
	}
	return b.String()
}

// String lets a verdict print as its reason.
func (v CommandVerdict) String() string {
	if !v.Blocked {
		return "allowed"
	}
	return fmt.Sprintf("%s: %s", v.Rule, v.Reason)
}

// callsInBackground reports whether body (whitespace already removed) has the
// function name as a whole word followed by & (name&) or piped into itself
// in the background (name|name&).
func callsInBackground(body, name string) bool {
	for from := 0; ; {
		i := strings.Index(body[from:], name)
		if i < 0 {
			return false
		}
		i += from
		from = i + 1
		if i > 0 && isForkNameChar(body[i-1]) {
			continue
		}
		after := body[i+len(name):]
		if (strings.HasPrefix(after, "&") && !strings.HasPrefix(after, "&&")) || strings.HasPrefix(after, "|"+name+"&") {
			return true
		}
	}
}

// loopWaits reports whether the loop that starts at segs[start] runs wait
// before it ends, which bounds the jobs it starts.
func loopWaits(segs []gsegment, start int) bool {
	for _, sg := range segs[start:] {
		for _, w := range sg.words {
			switch w.text {
			case "wait":
				return true
			case "done":
				return false
			}
		}
	}
	return false
}
