package textdiff

import (
	"strconv"
	"strings"
	"testing"
)

func TestAddedLines(t *testing.T) {
	got, ok := AddedLines("a\nb\nc\n", "a\nx\nb\nc\ny\n")
	if !ok {
		t.Fatal("a small diff should be within budget")
	}
	want := []Line{{2, "x"}, {5, "y"}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestAddedLinesUnchangedAndEmptyBase(t *testing.T) {
	if got, ok := AddedLines("a\nb\n", "a\r\nb\r\n"); !ok || len(got) != 0 {
		t.Fatalf("identical (CRLF-normalized) text adds nothing, got %+v ok=%v", got, ok)
	}
	got, ok := AddedLines("", "p\nq\n")
	if !ok || len(got) != 2 || got[0] != (Line{1, "p"}) || got[1] != (Line{2, "q"}) {
		t.Fatalf("an empty base makes every line added, got %+v", got)
	}
}

func TestAddedLinesOverBudget(t *testing.T) {
	var a, b strings.Builder
	for i := 0; i < 2100; i++ {
		a.WriteString("a" + strconv.Itoa(i) + "\n")
		b.WriteString("b" + strconv.Itoa(i) + "\n")
	}
	if _, ok := AddedLines(a.String(), b.String()); ok {
		t.Fatal("a 2100x2100 changed region exceeds MaxDiffCells and must report !ok")
	}
}

func TestUnifiedIdentical(t *testing.T) {
	if got := Unified("a\nb\n", "a\nb\n"); got != "  a\n  b" {
		t.Fatalf("identical diff = %q", got)
	}
}

func TestUnifiedAddAndRemove(t *testing.T) {
	got := Unified("a\nb\nc\n", "a\nc\nd\n")
	want := "  a\n- b\n  c\n+ d"
	if got != want {
		t.Fatalf("diff = %q, want %q", got, want)
	}
}

func TestUnifiedEmpty(t *testing.T) {
	if got := Unified("", "x\n"); got != "+ x" {
		t.Fatalf("empty->x diff = %q", got)
	}
	if got := Unified("x\n", ""); got != "- x" {
		t.Fatalf("x->empty diff = %q", got)
	}
}
