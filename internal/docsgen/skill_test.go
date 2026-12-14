package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The `idea` Agent Skill (skills/idea) is read by agents that run its commands
// verbatim. docs-lint already checks every verb and reference in it (lintedDocs
// includes skills/); these tests check what lint does not: the skill's shape
// per the Agent Skills format, every flag it passes to a command, and that its
// exit-code table is the CLI's.

var (
	skillNameRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	flagRe      = regexp.MustCompile(`(?:^|\s)(--[a-z][a-z-]*)`)
	// exitRowRe matches `| 5 | `gate_unmet` | …` in docs/cli.md and the skill.
	exitRowRe = regexp.MustCompile("^\\|\\s*(\\d)\\s*\\|\\s*(?:`?([a-z_]+)`?|—)\\s*\\|")
)

func skillDirs(t *testing.T, root string) []string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(root, "skills", "*", "SKILL.md"))
	if err != nil || len(dirs) == 0 {
		t.Fatalf("no skills found under skills/: %v", err)
	}
	return dirs
}

// frontmatter returns the YAML header's top-level `key: value` pairs.
func frontmatter(t *testing.T, doc string) map[string]string {
	t.Helper()
	rest, ok := strings.CutPrefix(doc, "---\n")
	if !ok {
		t.Fatal("SKILL.md must start with YAML frontmatter (---)")
	}
	head, _, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		t.Fatal("SKILL.md frontmatter is never closed")
	}
	out := map[string]string{}
	for _, l := range strings.Split(head, "\n") {
		if k, v, ok := strings.Cut(l, ": "); ok && !strings.HasPrefix(l, " ") {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out
}

func TestSkillFollowsTheAgentSkillsFormat(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range skillDirs(t, root) {
		dir := filepath.Base(filepath.Dir(path))
		t.Run(dir, func(t *testing.T) {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			doc := string(b)
			fm := frontmatter(t, doc)
			if fm["name"] != dir {
				t.Errorf("name %q must equal the directory name %q", fm["name"], dir)
			}
			if len(fm["name"]) > 64 || !skillNameRe.MatchString(fm["name"]) {
				t.Errorf("name %q must be 1-64 chars of lowercase letters, digits and single hyphens", fm["name"])
			}
			d := fm["description"]
			if d == "" || len(d) > 1024 {
				t.Errorf("description must be 1-1024 chars, is %d", len(d))
			}
			// The description is what an agent matches a task against: it must say
			// what the skill does AND when to use it.
			if !strings.Contains(d, "Use when") {
				t.Errorf("description must say when to use the skill (\"Use when …\"): %q", d)
			}
			// Progressive disclosure: the body is loaded whole whenever the skill
			// triggers, so detail belongs in references/.
			if n := strings.Count(doc, "\n"); n > 150 {
				t.Errorf("SKILL.md is %d lines; keep it under 150 and move detail to references/", n)
			}
		})
	}
}

// flagsByVerb reads docs/cli.md's generated command tables: for each verb, the
// text of every row that starts with it (command column and Flags column), so a
// flag is accepted when the CLI documents it for that verb or one of its
// subcommands.
func flagsByVerb(t *testing.T, root string) map[string]string {
	t.Helper()
	lines, err := readLines(filepath.Join(root, "docs", "cli.md"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, l := range lines {
		if !strings.HasPrefix(l, "| `idea ") {
			continue
		}
		cmd := strings.TrimPrefix(l, "| `idea ")
		verb := strings.FieldsFunc(cmd, func(r rune) bool { return r == ' ' || r == '`' || r == '[' || r == '<' })[0]
		out[verb] += " " + l
	}
	return out
}

func TestSkillCommandsUseRealFlags(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	docs, err := lintedDocs(root)
	if err != nil {
		t.Fatal(err)
	}
	rows := flagsByVerb(t, root)
	checked := 0
	for _, rel := range docs {
		if !strings.HasPrefix(rel, "skills/") {
			continue
		}
		lines, err := readLines(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		inFence := false
		for i, raw := range lines {
			if fenceRe.MatchString(raw) {
				inFence = !inFence
				continue
			}
			var frags []string
			if inFence {
				frags = []string{raw}
			} else {
				for _, m := range inlineCodeRe.FindAllStringSubmatch(raw, -1) {
					frags = append(frags, m[1])
				}
			}
			for _, frag := range frags {
				// One command per ; or && or |, without a trailing # comment.
				frag, _, _ = strings.Cut(frag, " #")
				for _, cmd := range regexp.MustCompile(`\s*(?:;|&&|\|)\s*`).Split(frag, -1) {
					m := ideaCmdRe.FindStringSubmatch(cmd)
					if m == nil {
						continue
					}
					verb := m[1]
					row, known := rows[verb]
					if !known {
						// A verb with no row (global flags such as `idea --version`).
						continue
					}
					for _, f := range flagRe.FindAllStringSubmatch(cmd, -1) {
						checked++
						// Whole flag, not a prefix: `--pr` must not pass on `--prd`.
						if !regexp.MustCompile(`(?:^|[^A-Za-z-])` + regexp.QuoteMeta(f[1]) + `(?:[^A-Za-z-]|$)`).MatchString(row) {
							t.Errorf("%s:%d: `%s` passes %s, which docs/cli.md does not list for `idea %s`", rel, i+1, strings.TrimSpace(cmd), f[1], verb)
						}
					}
				}
			}
		}
	}
	if checked < 10 {
		t.Fatalf("checked only %d flag uses; the extraction is broken, not the skill", checked)
	}
}

func exitRows(t *testing.T, path string) []string {
	t.Helper()
	lines, err := readLines(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range lines {
		if m := exitRowRe.FindStringSubmatch(l); m != nil {
			out = append(out, m[1]+":"+m[2])
		}
	}
	sort.Strings(out)
	return out
}

func TestSkillExitCodesMatchTheCLI(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	want := exitRows(t, filepath.Join(root, "docs", "cli.md"))
	got := exitRows(t, filepath.Join(root, "skills", "idea", "references", "exit-codes.md"))
	if len(want) < 10 {
		t.Fatalf("parsed %d exit-code rows from docs/cli.md; the parser is broken", len(want))
	}
	// docs/cli.md writes the success row's kind as an em dash, the skill as
	// "success"; both parse to an empty kind or "success".
	norm := func(rows []string) string {
		s := strings.Join(rows, ",")
		return strings.ReplaceAll(s, "0:success", "0:")
	}
	if norm(got) != norm(want) {
		t.Errorf("skills/idea/references/exit-codes.md disagrees with the CLI's exit codes\n  skill: %v\n  cli:   %v", got, want)
	}
}
