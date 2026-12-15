package context

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

func bigInputs() []Input {
	return []Input{
		{Selector: "immutable_policy", Content: strings.Repeat("P", 2000)},
		{Selector: "role_contract", Content: strings.Repeat("R", 2000)},
		{Selector: "task", Content: "THE-TASK"},
		{Selector: "requirements", Content: strings.Repeat("q", 3000)},
		{Selector: "source_files", Content: strings.Repeat("s", 20000)},
		{Selector: "context_docs", Content: strings.Repeat("d", 20000)},
		{Selector: "prior_findings", Content: strings.Repeat("f", 5000)},
	}
}

// Under budget the prompt is exactly what an unbudgeted compile produced: the
// budget only ever acts on an oversize prompt.
func TestUnderBudgetIsByteIdentical(t *testing.T) {
	in := bigInputs()
	want := CompileBudget(in, 1<<30)
	got := Compile(in)
	if got.System != want.System {
		t.Fatal("default budget changed a normal-sized prompt")
	}
	for _, e := range got.Entries {
		if e.Transformation != "none" {
			t.Fatalf("entry %q cut under budget: %q", e.Selector, e.Transformation)
		}
	}
	if got.Over != 0 || len(got.Cuts()) != 0 {
		t.Fatalf("unexpected cuts/over: %d %d", len(got.Cuts()), got.Over)
	}
}

func TestOverBudgetCutsLowestPriorityFirstAndMarks(t *testing.T) {
	in := bigInputs()
	full := len(CompileBudget(in, 1<<30).System)
	budget := int64(full - 6000)
	b := CompileBudget(in, budget)
	if int64(len(b.System)) > budget || b.Over != 0 {
		t.Fatalf("prompt %d over budget %d (over=%d)", len(b.System), budget, b.Over)
	}
	cuts := b.Cuts()
	if len(cuts) == 0 {
		t.Fatal("expected a cut")
	}
	// The newest/lowest-priority material goes first: untrusted selectors
	// priority 12 (context_docs) and 11 (prior_findings) before source_files.
	for _, e := range b.Entries {
		switch e.Selector {
		case "immutable_policy", "role_contract", "task", "requirements":
			if e.Transformation != "none" {
				t.Fatalf("%s must not be cut: %q", e.Selector, e.Transformation)
			}
		case "source_files":
			if e.Transformation != "none" {
				t.Fatalf("source_files (priority 9) cut before lower-value sections: %q", e.Transformation)
			}
		}
	}
	if !strings.Contains(b.System, "[context budget:") {
		t.Fatal("a cut must leave a visible marker in the prompt")
	}
	for _, e := range cuts {
		if !strings.HasPrefix(e.Transformation, "truncated:orig=") && !strings.HasPrefix(e.Transformation, "omitted:orig=") {
			t.Fatalf("bad transformation %q", e.Transformation)
		}
		if e.Size >= 20000 {
			t.Fatalf("kept size %d not smaller than original", e.Size)
		}
	}
}

// Protected material and the untrusted-data frame survive any budget.
func TestProtectedAndFrameSurviveTinyBudget(t *testing.T) {
	b := CompileBudget(bigInputs(), 1)
	for _, want := range []string{strings.Repeat("P", 2000), strings.Repeat("R", 2000), "THE-TASK"} {
		if !strings.Contains(b.System, want) {
			t.Fatalf("protected content lost under a tiny budget")
		}
	}
	if b.Over <= 0 {
		t.Fatal("protected sections alone exceed the budget; Over should say so")
	}
	if strings.Count(b.System, "BEGIN UNTRUSTED DATA") != strings.Count(b.System, "END UNTRUSTED DATA") {
		t.Fatal("untrusted frame left unclosed")
	}
	for _, e := range b.Entries {
		if e.Selector == "context_docs" && !strings.HasPrefix(e.Transformation, "omitted:orig=20000") {
			t.Fatalf("context_docs should be dropped whole, got %q", e.Transformation)
		}
	}
}

func TestBudgetIsDeterministicAndRuneSafe(t *testing.T) {
	in := []Input{
		{Selector: "immutable_policy", Content: "POLICY"},
		{Selector: "context_docs", Content: strings.Repeat("日本語のテキスト", 3000)},
	}
	a := CompileBudget(in, 10000)
	b := CompileBudget(in, 10000)
	if a.System != b.System {
		t.Fatal("not deterministic")
	}
	if !utf8.ValidString(a.System) {
		t.Fatal("cut split a multi-byte rune")
	}
	if len(a.System) > 10000 {
		t.Fatalf("over budget: %d", len(a.System))
	}
}

// A cut entry is recorded the way persisted context entries are read.
func TestCutEntryRecordsOriginalAndKept(t *testing.T) {
	in := []Input{
		{Selector: "immutable_policy", Content: "POLICY"},
		{Selector: "context_docs", Content: strings.Repeat("x", 10000)},
	}
	b := CompileBudget(in, 4000)
	var e domain.ContextEntry
	for _, x := range b.Entries {
		if x.Selector == "context_docs" {
			e = x
		}
	}
	if e.Transformation != "truncated:orig=10000" || e.Size < 256 || e.Size > 4000 {
		t.Fatalf("entry = %+v", e)
	}
	if !strings.Contains(b.System, "omitted") {
		t.Fatal("marker missing")
	}
}

// The all-time findings list is cut before this cycle's labelled findings,
// which the reviser must answer.
func TestAllTimeFindingsCutBeforeReviewFindings(t *testing.T) {
	b := CompileBudget([]Input{
		{Selector: "immutable_policy", Content: strings.Repeat("P", 2000)},
		{Selector: "task", Content: "T"},
		{Selector: "requirements", Content: strings.Repeat("q", 3000)},
		{Selector: "findings", Content: strings.Repeat("a", 2500)},
		{Selector: "review_findings", Content: strings.Repeat("r", 2000)},
	}, 8192)
	got := map[string]string{}
	for _, e := range b.Entries {
		got[e.Selector] = e.Transformation
	}
	if got["review_findings"] != "none" || got["findings"] == "none" {
		t.Fatalf("want findings cut and review_findings intact, got %v", got)
	}
}

// A task big enough to be cut is still never cut (its trust is human_approved,
// so only the selector list protects it).
func TestLargeTaskIsNeverCut(t *testing.T) {
	task := strings.Repeat("t", 5000)
	b := CompileBudget([]Input{
		{Selector: "task", Content: task},
		{Selector: "context_docs", Content: strings.Repeat("d", 5000)},
	}, 1)
	for _, e := range b.Entries {
		if e.Selector == "task" && e.Transformation != "none" {
			t.Fatalf("task cut: %q", e.Transformation)
		}
	}
	if !strings.Contains(b.System, task) {
		t.Fatal("task content lost")
	}
}

// Sweep budgets over mixed 2- and 3-byte runes: no cut may split a rune.
func TestCutNeverSplitsRunesAcrossBudgets(t *testing.T) {
	in := []Input{
		{Selector: "immutable_policy", Content: "POLICY"},
		{Selector: "context_docs", Content: strings.Repeat("é日", 4000)},
	}
	for budget := int64(1500); budget < 4000; budget += 7 {
		b := CompileBudget(in, budget)
		if !utf8.ValidString(b.System) {
			t.Fatalf("budget %d split a rune", budget)
		}
	}
}
