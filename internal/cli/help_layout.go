package cli

import (
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// The help screen is grouped by workflow phase. A group has a short id (used to
// look commands up) and a human title. Order here is the display order.

type helpGroup struct {
	id    string
	title string
}

var helpGroups = []helpGroup{
	{id: "start", title: "Start"},
	{id: "loop", title: "Run the loop"},
	{id: "look", title: "Look at things"},
	{id: "setup", title: "Set up"},
	{id: "other", title: "Steer, and everything else"},
}

// commandGroup maps a command's dispatch token to its help group. Subcommand
// documentation rows (which have no dispatch token) resolve through the first
// word of their usage, which is the parent's token. Commands that are not in
// default help (the deprecated aliases, the experimental features) still need
// no entry: they fall into the last group when an experimental flag lists
// them, and docs/cli.md files them by rowClass.
var commandGroup = map[string]string{
	"init": "start", "new": "start", "status": "start", "doctor": "start",

	"run": "loop", "watch": "loop", "inbox": "loop", "resolve": "loop",
	"approve": "loop", "reject": "loop", "verify": "loop", "revert": "loop",
	"release": "loop", "pr": "loop",

	"show": "look", "trace": "look", "gaps": "look",
	"objectives": "look", "objective": "look", "metrics": "look", "metric": "look",

	"setup": "setup", "config": "setup", "channel": "setup", "ui": "setup", "mcp": "setup",
	"capture": "setup", "remote": "setup",

	"steer": "other", "cancel": "other", "runs": "other",
	"version": "other", "help": "other",
}

// groupOf returns the help-group id for a command row. Unknown rows fall into
// the last group rather than being dropped.
func groupOf(c command) string {
	if len(c.names) > 0 {
		if g, ok := commandGroup[c.names[0]]; ok {
			return g
		}
	}
	if f := strings.Fields(c.usage); len(f) > 0 {
		if g, ok := commandGroup[f[0]]; ok {
			return g
		}
	}
	return "other"
}

// groupRows returns the rows `idea help` lists for a group, in registration
// order, for a project with the given experimental state.
func groupRows(id string, st config.ExperimentalState) []command {
	var rows []command
	for _, c := range commands() {
		if c.shownIn(st) && groupOf(c) == id {
			rows = append(rows, c)
		}
	}
	// The table is in registration order; help reads in loop order. A stable
	// sort keeps a command's documentation rows right behind it.
	sort.SliceStable(rows, func(i, j int) bool { return helpRank(rows[i]) < helpRank(rows[j]) })
	return rows
}

// quickstartStep is one line of the happy path shown at the top of `idea help`.
type quickstartStep struct {
	cmd  string
	note string
}

var quickstart = []quickstartStep{
	{cmd: "idea init", note: "create a project (autopilot on in a git repo)"},
	{cmd: `idea new "<your idea>" --autopilot`, note: "idea in, committed and verified code out"},
	{cmd: "idea watch", note: "follow it live (it needs you only at a hard stop)"},
	{cmd: "idea inbox", note: "what is waiting for you, each with its command"},
	{cmd: "idea release approve", note: "merge the finished branch (auto_merge does it for you)"},
}

// padRight pads s with spaces to the given display width. Padding is applied
// before color so ANSI codes never skew the column alignment.
func padRight(s string, w int) string {
	if n := lipgloss.Width(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

// maxUsageWidth is the cap on the command column: usages longer than this
// overflow into the summary column rather than forcing every row in the group
// absurdly wide.
const maxUsageWidth = 42

// groupColumnWidth returns the command-column width for a group's rows, capped
// at maxUsageWidth.
func groupColumnWidth(rows []command) int {
	width := 0
	for _, r := range rows {
		if n := lipgloss.Width(r.usage); n > width {
			width = n
		}
	}
	if width > maxUsageWidth {
		width = maxUsageWidth
	}
	return width
}

// quickstartWidth returns the width of the quickstart's command column.
func quickstartWidth() int {
	w := 0
	for _, s := range quickstart {
		if n := lipgloss.Width(s.cmd); n > w {
			w = n
		}
	}
	return w
}

// helpRow renders one command row. The usage is coloured and padded to the
// column width; when a usage is longer than the column, the summary drops to
// the next line, indented to the summary column so every summary still aligns.
func helpRow(r command, width int) string {
	if lipgloss.Width(r.usage) > width {
		return fmt.Sprintf("  %s\n%s%s\n", accent(r.usage), strings.Repeat(" ", width+3), r.summary)
	}
	return fmt.Sprintf("  %s %s\n", accent(padRight(r.usage, width)), r.summary)
}

// helpOrder is the order commands are listed in within a group: the core loop
// first (new, run or watch, inbox and resolve, release), the rest after.
var helpOrder = []string{
	"init", "new", "status", "doctor",
	"run", "watch", "inbox", "resolve", "approve", "reject", "verify", "revert", "release", "pr",
	"show", "trace", "gaps", "objectives", "objective", "metrics", "metric",
	"setup", "config", "channel", "ui", "mcp", "capture", "remote",
	"steer", "cancel", "runs", "version", "help",
}

func helpRank(c command) int {
	tok := primaryToken(c)
	for i, t := range helpOrder {
		if t == tok {
			return i
		}
	}
	return len(helpOrder)
}
