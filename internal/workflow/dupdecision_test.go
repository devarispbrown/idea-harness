package workflow

import (
	"context"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/domain"
)

type dupFixture struct {
	ini *domain.Initiative
	eng *Engine
}

func dupDecisionEngine(t *testing.T, prds ...string) *dupFixture {
	t.Helper()
	fp := scriptedProvider()
	for _, p := range prds {
		fp.EnqueueResponse("prd", p)
	}
	eng, db := newTestEngine(t, fp, config.HarnessConfig{Network: config.NetworkDisabled, Review: config.ReviewConfig{MaxCycles: 3}})
	ini := &domain.Initiative{Title: "x", Description: "reverse a string"}
	if err := db.CreateInitiative(context.Background(), ini); err != nil {
		t.Fatal(err)
	}
	return &dupFixture{ini: ini, eng: eng}
}

const dupQ = "How should Reverse materialize and reverse the input's Unicode code points?"

// A PRD that lists the same question twice (modulo case, spacing, and
// trailing punctuation) yields one decision, and every requirement that cites
// it links to that one decision.
func TestPRDDuplicateQuestionsCollapseToOneDecision(t *testing.T) {
	prd := `{"summary":"PRD","requirements":[` +
		`{"statement":"Reverse by code point","priority":"must","acceptance_criteria":[{"metric":"m","target":">= 1","condition":"c"}],"decision":"` + dupQ + `"},` +
		`{"statement":"Reverse empty input","priority":"must","acceptance_criteria":[{"metric":"m","target":">= 1","condition":"c"}],"decision":"how should reverse   materialize and reverse the input's unicode code points"}],` +
		`"decisions":[{"question":"` + dupQ + `","options":["a","b"],"recommendation":"a"},` +
		`{"question":"how should Reverse materialize and reverse the input's Unicode code points ?!","options":["a","b"],"recommendation":"a"}],` +
		`"open_questions":[],"risks":[]}`
	f := dupDecisionEngine(t, prd)
	eng := f.eng
	ctx := context.Background()
	if _, err := eng.Run(ctx, f.ini.ID, f.ini.Description); err != nil {
		t.Fatal(err)
	}
	decs, err := eng.db.ListDecisions(ctx, f.ini.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(decs) != 1 {
		t.Fatalf("want 1 decision, got %d: %+v", len(decs), decs)
	}
	reqs, _ := eng.db.ListRequirements(ctx, f.ini.ID)
	if len(reqs) != 2 {
		t.Fatalf("want 2 requirements, got %d", len(reqs))
	}
	for _, r := range reqs {
		edges, err := eng.db.ListGraphEdgesFrom(ctx, f.ini.ID, "requirement", r.ID)
		if err != nil {
			t.Fatal(err)
		}
		ok := false
		for _, e := range edges {
			if e.EdgeType == domain.EdgeDerivedFrom && e.ToID == decs[0].ID {
				ok = true
			}
		}
		if !ok {
			t.Fatalf("requirement %s not linked to the decision: %+v", r.Code, edges)
		}
	}
}

// Questions that differ in meaning stay separate.
func TestPRDDistinctQuestionsStayApart(t *testing.T) {
	prd := `{"summary":"PRD","requirements":[{"statement":"s","priority":"must","acceptance_criteria":[{"metric":"m","target":">= 1","condition":"c"}]}],` +
		`"decisions":[{"question":"Reverse by code point?","options":["a","b"],"recommendation":"a"},` +
		`{"question":"Reverse by grapheme cluster?","options":["a","b"],"recommendation":"a"}],"open_questions":[],"risks":[]}`
	f := dupDecisionEngine(t, prd)
	if _, err := f.eng.Run(context.Background(), f.ini.ID, f.ini.Description); err != nil {
		t.Fatal(err)
	}
	decs, _ := f.eng.db.ListDecisions(context.Background(), f.ini.ID)
	if len(decs) != 2 {
		t.Fatalf("want 2 decisions, got %d", len(decs))
	}
}

// A decided decision stays decided when a later stage repeats its question,
// including under another decision type when the re-ask cites it ([Source:
// DEC-1]): no new open decision appears.
func TestRepeatedDecidedQuestionIsNotReopened(t *testing.T) {
	f := dupDecisionEngine(t)
	eng := f.eng
	ctx := context.Background()
	first := &domain.Decision{InitiativeID: f.ini.ID, Type: domain.DecisionProduct, Question: dupQ, Options: []string{"a", "b"}, Recommendation: "a"}
	id, err := eng.createDecisionIfNew(ctx, f.ini.ID, first)
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.db.ResolveDecision(ctx, id, "a", "human"); err != nil {
		t.Fatal(err)
	}
	for _, typ := range []domain.DecisionType{domain.DecisionProduct, domain.DecisionArchitecture} {
		again := &domain.Decision{InitiativeID: f.ini.ID, Type: typ, Question: "[Source: DEC-1] " + dupQ + " ", Options: []string{"x", "y"}, Recommendation: "x"}
		got, err := eng.createDecisionIfNew(ctx, f.ini.ID, again)
		if err != nil {
			t.Fatal(err)
		}
		if got != id {
			t.Fatalf("type %s: want reuse of %s, got %s", typ, id, got)
		}
		// Under another type the re-ask must cite its source to be the same
		// decision (identical words alone keep product and architecture apart).
		if err := eng.createDesignDecision(ctx, f.ini.ID, RoleProductDesigner, typ, "[Source: DEC-1] "+dupQ, []string{"x", "y"}, "x", nil); err != nil {
			t.Fatal(err)
		}
	}
	decs, _ := eng.db.ListDecisions(ctx, f.ini.ID)
	if len(decs) != 1 || decs[0].Status == domain.DecisionOpen {
		t.Fatalf("want one resolved decision, got %+v", decs)
	}
}

// Run 7: the architecture stage and the design stage asked the same question
// (DEC-1 architecture, DEC-2 design). Those two technical stages share one
// decision; other types with the same words stay apart
// (TestCreateDecisionIfNewRequiresSameType).
func TestArchitectureAndDesignShareOneDecision(t *testing.T) {
	f := dupDecisionEngine(t)
	ctx := context.Background()
	q := "How should Reverse materialize and reverse the input's Unicode code points?"
	if err := f.eng.createDesignDecision(ctx, f.ini.ID, RoleProductDesigner, domain.DecisionArchitecture, q, []string{"[]rune", "utf8 decode"}, "[]rune", nil); err != nil {
		t.Fatal(err)
	}
	if err := f.eng.createDesignDecision(ctx, f.ini.ID, RoleProductDesigner, domain.DecisionDesign, q, []string{"[]rune", "utf8 decode"}, "[]rune", nil); err != nil {
		t.Fatal(err)
	}
	if decs, _ := f.eng.db.ListDecisions(ctx, f.ini.ID); len(decs) != 1 {
		t.Fatalf("want one decision, got %d: %+v", len(decs), decs)
	}
	if !sameDecisionScope(domain.DecisionArchitecture, domain.DecisionDesign) || sameDecisionScope(domain.DecisionProduct, domain.DecisionOperations) {
		t.Fatal("sameDecisionScope")
	}
}

func TestNormalizeJudgmentKeepsContentMarks(t *testing.T) {
	if normalizeJudgment("Churn to 5%") == normalizeJudgment("churn to 5") {
		t.Fatal("a trailing % is content")
	}
	if normalizeJudgment("Use a []rune?  ") != normalizeJudgment("use a []rune") {
		t.Fatal("a trailing ? and spaces are not content")
	}
}

// Run 8b: the architecture and design stages asked the same thing in slightly
// different words (DEC-2, DEC-3) with the same options; the fuzzy match covers
// the architecture/design pair too.
func TestArchitectureAndDesignNearDuplicatesMerge(t *testing.T) {
	f := dupDecisionEngine(t)
	ctx := context.Background()
	opts := []string{"Use a fixed reference time of 2025-01-15", "Use time.Now"}
	if err := f.eng.createDesignDecision(ctx, f.ini.ID, RoleProductDesigner, domain.DecisionArchitecture,
		"What reference time should the demo CLI use so that the fixed overdue output is reproducible?", opts, opts[0], nil); err != nil {
		t.Fatal(err)
	}
	if err := f.eng.createDesignDecision(ctx, f.ini.ID, RoleProductDesigner, domain.DecisionDesign,
		"What reference time should the fixed demo CLI use so that its output is reproducible?", opts, opts[0], nil); err != nil {
		t.Fatal(err)
	}
	if decs, _ := f.eng.db.ListDecisions(ctx, f.ini.ID); len(decs) != 1 {
		t.Fatalf("want one decision, got %d", len(decs))
	}
}

// Run 9: the second ask of a question added a trailing remark and a one-word
// rewording; it is the same question and is not listed twice. A different
// question that happens to share a remark stays separate.
func TestQuestionWithTrailingRemarkIsNotAskedTwice(t *testing.T) {
	f := dupDecisionEngine(t)
	ctx := context.Background()
	asks := []string{
		"Does AddWithPriority need to integrate with any existing Add(title string) method (e.g., should Add now call AddWithPriority(title, 0) internally), or should it remain fully independent?",
		"Does AddWithPriority need to integrate with any existing Add(title string) method (e.g., should Add call AddWithPriority(title, 0) internally), or should it remain fully independent? No source for the existing Add method was available to decide this.",
		"Should the 'next' CLI mode exit non-zero when there is nothing to do? No source for the existing Add method was available to decide this.",
	}
	for _, q := range asks {
		if err := f.eng.createQuestionIfNew(ctx, f.ini.ID, q); err != nil {
			t.Fatal(err)
		}
	}
	qs, _ := f.eng.db.ListQuestions(ctx, f.ini.ID)
	if len(qs) != 2 {
		t.Fatalf("want 2 questions, got %d: %+v", len(qs), qs)
	}
	if !sameQuestionStem(asks[0], asks[1]) || sameQuestionStem(asks[0], asks[2]) || sameQuestionStem("Use X?", "Use Y?") {
		t.Fatal("sameQuestionStem")
	}
	// Generic stems never merge on their own (review): the remarks are the question.
	for _, pair := range [][2]string{
		{"Which database? For analytics.", "Which database? For the CLI cache."},
		{"Why?", "Why? Export fails on empty lists."},
	} {
		if sameQuestionStem(pair[0], pair[1]) {
			t.Fatalf("merged %q and %q", pair[0], pair[1])
		}
	}
	if got := questionStem("Should /items?page=2 return the second page of results? It returns the first."); got != "Should /items?page=2 return the second page of results?" {
		t.Fatalf("URL ? cut the stem: %q", got)
	}
}
