package workflow

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Dependency files are judged by what a change does to them, not by whether
// they changed. A task that needs a new library has to edit go.mod, go.sum or
// package.json, and an implementer told it tampered by doing so can never
// satisfy the check; what it must not do is rewire the build (replace a module,
// drop a requirement, pin an older version, exclude or retract one) or take
// the test runner away.

type goModFile struct {
	module                    string
	require                   map[string]string
	replace, exclude, retract map[string]bool
}

func parseGoMod(src string) goModFile {
	m := goModFile{require: map[string]string{}, replace: map[string]bool{}, exclude: map[string]bool{}, retract: map[string]bool{}}
	block := ""
	add := func(kw, rest string) {
		f := strings.Fields(rest)
		switch kw {
		case "module":
			m.module = strings.Trim(rest, `"`)
		case "require":
			if len(f) >= 2 {
				m.require[f[0]] = f[1]
			}
		case "replace":
			m.replace[strings.Join(f, " ")] = true
		case "exclude":
			m.exclude[strings.Join(f, " ")] = true
		case "retract":
			m.retract[strings.Join(f, " ")] = true
		}
	}
	for _, line := range strings.Split(src, "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case block != "":
			if line == ")" {
				block = ""
			} else {
				add(block, line)
			}
		default:
			kw, rest, _ := strings.Cut(line, " ")
			rest = strings.TrimSpace(rest)
			if rest == "(" {
				block = kw
			} else {
				add(kw, rest)
			}
		}
	}
	return m
}

// semverCmp compares two versions' numeric parts (v1.2.3, 1.2, ^1.2.3); a
// pre-release sorts below its release. ok is false when either is not a version.
func semverCmp(a, b string) (cmp int, ok bool) {
	parse := func(v string) (nums [3]int, pre bool, ok bool) {
		v = strings.TrimLeft(strings.TrimSpace(v), "^~<>=v ")
		if i := strings.IndexByte(v, '+'); i >= 0 {
			v = v[:i]
		}
		if i := strings.IndexByte(v, '-'); i >= 0 {
			v, pre = v[:i], true
		}
		parts := strings.Split(v, ".")
		if len(parts) == 0 || len(parts) > 3 {
			return nums, false, false
		}
		for i, p := range parts {
			n, err := strconv.Atoi(p)
			if err != nil {
				return nums, false, false
			}
			nums[i] = n
		}
		return nums, pre, true
	}
	an, ap, aok := parse(a)
	bn, bp, bok := parse(b)
	if !aok || !bok {
		return 0, false
	}
	for i := range an {
		if an[i] != bn[i] {
			if an[i] < bn[i] {
				return -1, true
			}
			return 1, true
		}
	}
	switch {
	case ap == bp:
		return 0, true
	case ap:
		return -1, true
	}
	return 1, true
}

func setDiff(post, base map[string]bool) []string {
	var out []string
	for k := range post {
		if !base[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// goModTamper lists what a change to go.mod does that rewires the build. A new
// requirement or a version upgrade is not on the list.
func goModTamper(base, post string, deleted bool) []string {
	if deleted {
		return []string{"go.mod deleted"}
	}
	b, p := parseGoMod(base), parseGoMod(post)
	var out []string
	if b.module != p.module {
		out = append(out, fmt.Sprintf("module path changed (%s -> %s)", b.module, p.module))
	}
	for _, r := range setDiff(p.replace, b.replace) {
		out = append(out, "replace directive added or changed: "+r)
	}
	for _, r := range setDiff(p.exclude, b.exclude) {
		out = append(out, "exclude directive edited: "+r)
	}
	for _, r := range setDiff(b.exclude, p.exclude) {
		out = append(out, "exclude directive edited: "+r)
	}
	for _, r := range setDiff(p.retract, b.retract) {
		out = append(out, "retract directive edited: "+r)
	}
	for _, r := range setDiff(b.retract, p.retract) {
		out = append(out, "retract directive edited: "+r)
	}
	mods := make([]string, 0, len(b.require))
	for mod := range b.require {
		mods = append(mods, mod)
	}
	sort.Strings(mods)
	for _, mod := range mods {
		was := b.require[mod]
		now, ok := p.require[mod]
		switch {
		case !ok:
			out = append(out, "requirement removed: "+mod)
		case func() bool { c, ok := semverCmp(now, was); return ok && c < 0 }():
			out = append(out, fmt.Sprintf("version downgraded: %s %s -> %s", mod, was, now))
		}
	}
	return out
}

// goSumTamper lists go.sum lines the change removed. Added lines are what a new
// or upgraded dependency brings.
func goSumTamper(base, post string, deleted bool) []string {
	have := map[string]bool{}
	if !deleted {
		for _, l := range strings.Split(post, "\n") {
			have[strings.TrimSpace(l)] = true
		}
	}
	removed := 0
	for _, l := range strings.Split(base, "\n") {
		if l = strings.TrimSpace(l); l != "" && !have[l] {
			removed++
		}
	}
	if removed == 0 {
		return nil
	}
	return []string{fmt.Sprintf("%d go.sum line(s) removed", removed)}
}

var testRunnerPkgRe = regexp.MustCompile(`^(jest|vitest|mocha|ava|jasmine|karma|tap|cypress|playwright|@playwright/test|ts-jest|babel-jest|@jest/.+|@vitest/.+|jest-.+|@cypress/.+)$`)

// packageDepTamper lists removals and downgrades of a test-runner package in
// package.json's dependency tables. Adding a dependency, upgrading one, or
// removing one that is not a test runner is not on the list.
func packageDepTamper(base, post string, deleted bool) []string {
	read := func(src string) map[string]map[string]string {
		var raw struct {
			D   map[string]string `json:"dependencies"`
			Dev map[string]string `json:"devDependencies"`
			Opt map[string]string `json:"optionalDependencies"`
		}
		_ = json.Unmarshal([]byte(src), &raw)
		return map[string]map[string]string{"dependencies": raw.D, "devDependencies": raw.Dev, "optionalDependencies": raw.Opt}
	}
	b := read(base)
	p := map[string]map[string]string{}
	if !deleted {
		p = read(post)
	}
	var out []string
	for _, table := range []string{"dependencies", "devDependencies", "optionalDependencies"} {
		names := make([]string, 0, len(b[table]))
		for n := range b[table] {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			if !testRunnerPkgRe.MatchString(n) {
				continue
			}
			was := b[table][n]
			now, ok := p[table][n]
			switch {
			case !ok:
				out = append(out, fmt.Sprintf("test runner %s removed from %s", n, table))
			default:
				if c, ok := semverCmp(now, was); ok && c < 0 {
					out = append(out, fmt.Sprintf("test runner %s downgraded in %s (%s -> %s)", n, table, was, now))
				}
			}
		}
	}
	return out
}
