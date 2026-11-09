package workflow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/blob"
	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/store"
)

const parseTestBase = "package p\n\nimport \"testing\"\n\nfunc TestParse(t *testing.T) {\n\tif Parse(\"x\") != 1 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n"

// executedChangeSet runs one task through the internal executor and returns
// its review_required change set.
func executedChangeSet(t *testing.T, eng *Engine, db *store.DB, iniID string) domain.ChangeSet {
	t.Helper()
	ctx := context.Background()
	task := &domain.Task{InitiativeID: iniID, Title: "Fix parse", Statement: "x", Priority: domain.PriorityMust}
	if err := db.CreateTask(ctx, task, "", nil); err != nil {
		t.Fatal(err)
	}
	cs, err := eng.Execute(ctx, iniID)
	if err != nil {
		t.Fatal(err)
	}
	if cs.Status != domain.ChangeSetReviewRequired {
		t.Fatalf("want review_required, got %q", cs.Status)
	}
	return cs
}

// seedBase writes a base file into the workspace and returns its FileChange
// with the post-image written to postDir.
func seedBase(t *testing.T, eng *Engine, postDir, rel, base, post string) domain.FileChange {
	t.Helper()
	for root, content := range map[string]string{eng.workspaceRoot: base, postDir: post} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return domain.FileChange{Path: rel, Digest: blob.Digest([]byte(post)), BaseDigest: blob.Digest([]byte(base)), ChangeType: domain.FileModified}
}

func postReader(dir string) func(domain.FileChange) (string, bool) {
	return func(fc domain.FileChange) (string, bool) {
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(fc.Path)))
		if err != nil {
			return "", false
		}
		return string(b), true
	}
}

func (e *Engine) testRawBase(fc domain.FileChange) (string, bool) {
	b, ok := e.rawBaseContent(fc)
	return string(b), ok
}

// TestExecuteRemovedGoTestBlocksApproval drives a real Execute: the
// workspace holds a Go test, and the agent's post-image of that file no
// longer has it. The change set reaches review_required with one open high
// `suppression` finding, a plain approve is refused, and --accept-findings
// signs it off as a human accepted_risk.
func TestExecuteRemovedGoTestBlocksApproval(t *testing.T) {
	eng, db, iniID := newExecuteFixture(t)
	if err := os.MkdirAll(filepath.Join(eng.workspaceRoot, "p"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(eng.workspaceRoot, "p", "parse_test.go"), []byte(parseTestBase), 0o644); err != nil {
		t.Fatal(err)
	}
	// The internal executor overwrites the file with a placeholder: TestParse
	// is gone from every post-image.
	eng.testExtraFiles = []string{"p/parse_test.go"}
	cs := executedChangeSet(t, eng, db, iniID)
	ctx := context.Background()

	got := findingsOfCategory(t, db, cs.ID, "suppression")
	if len(got) != 1 {
		t.Fatalf("want one suppression finding, got %+v", got)
	}
	f := got[0]
	if f.Code != "" || f.Advisory || f.Severity != domain.SeverityHigh {
		t.Fatalf("a removed Go test should block with no deny code: %+v", f)
	}
	if !strings.Contains(f.Evidence, "p/parse_test.go: test_removed (TestParse)") || !strings.Contains(f.Recommendation, "--accept-findings") {
		t.Fatalf("evidence/recommendation: %+v", f)
	}

	err := eng.ReviewChangeSet(ctx, iniID, cs.ID, "approved")
	if err == nil || !strings.Contains(err.Error(), "review_open_blocking") {
		t.Fatalf("a plain approve must be denied with review_open_blocking, got %v", err)
	}
	if err := eng.ReviewChangeSetAccepting(ctx, iniID, cs.ID, "approved"); err != nil {
		t.Fatalf("--accept-findings should sign the suppression finding off: %v", err)
	}
	after := findingsOfCategory(t, db, cs.ID, "suppression")[0]
	if after.Disposition != domain.DispositionAcceptedRisk || after.DispositionActor != store.HumanActor {
		t.Fatalf("the sign-off should be a human accepted_risk: %+v", after)
	}
}

// TestSuppressionAddedSkipComparesRawBase: an added t.Skip is one blocking
// finding naming path:line. The base holds a credential-shaped string; the
// comparison uses the raw base, so that line is not reported as changed, and
// nothing in the finding carries the value.
func TestSuppressionAddedSkipComparesRawBase(t *testing.T) {
	eng, db, iniID := newExecuteFixture(t)
	cs := executedChangeSet(t, eng, db, iniID)
	secret := "ghp_" + strings.Repeat("A1b2C3d4", 5)
	base := strings.Replace(parseTestBase, "func TestParse", "var token = \""+secret+"\" //nolint\n\nfunc TestParse", 1)
	post := strings.Replace(base, "\tif Parse", "\tt.Skip(\"flaky\")\n\tif Parse", 1)
	postDir := t.TempDir()
	fc := seedBase(t, eng, postDir, "p/parse_test.go", base, post)
	if err := eng.recordSuppressionFindings(context.Background(), &cs, []domain.FileChange{fc}, postReader(postDir), eng.testRawBase); err != nil {
		t.Fatal(err)
	}
	got := findingsOfCategory(t, db, cs.ID, "suppression")
	if len(got) != 1 || got[0].Advisory || got[0].Severity != domain.SeverityHigh {
		t.Fatalf("want one blocking suppression finding (the pre-existing //nolint is not added), got %+v", got)
	}
	f := got[0]
	if !strings.Contains(f.Evidence, "p/parse_test.go:8: test_skip (.Skip(): t.Skip(\"flaky\")") {
		t.Fatalf("evidence should name path:line and the added line, got %q", f.Evidence)
	}
	for _, s := range []string{f.Finding, f.Evidence, f.Recommendation} {
		if strings.Contains(s, secret) || strings.Contains(s, "token") {
			t.Fatalf("the unchanged credential line leaked into the finding: %q", s)
		}
	}
}

// TestSuppressionEvidenceRedactsBeforeTruncating (review P2): a credential
// that crosses the 200-rune cut must be masked whole, not cut first and left
// as an unmatched prefix.
func TestSuppressionEvidenceRedactsBeforeTruncating(t *testing.T) {
	eng, db, iniID := newExecuteFixture(t)
	cs := executedChangeSet(t, eng, db, iniID)
	secret := "ghp_" + strings.Repeat("Zq9Wx8Vy", 5)
	skipLine := "\tt.Skip(\"" + strings.Repeat("x", 184) + " " + secret + "\")"
	post := strings.Replace(parseTestBase, "\tif Parse", skipLine+"\n\tif Parse", 1)
	postDir := t.TempDir()
	fc := seedBase(t, eng, postDir, "p/parse_test.go", parseTestBase, post)
	if err := eng.recordSuppressionFindings(context.Background(), &cs, []domain.FileChange{fc}, postReader(postDir), eng.testRawBase); err != nil {
		t.Fatal(err)
	}
	got := findingsOfCategory(t, db, cs.ID, "suppression")
	if len(got) != 1 {
		t.Fatalf("want one finding, got %+v", got)
	}
	if strings.Contains(got[0].Evidence, "ghp_Z") || strings.Contains(got[0].Evidence, "Zq9W") {
		t.Fatalf("a token crossing the truncation point leaked its prefix: %q", got[0].Evidence)
	}
}

// TestSuppressionLintOnlyIsAdvisoryAndApprovable: a change set that only
// adds //nolint and @ts-expect-error gets one medium advisory finding and a
// plain approve passes.
func TestSuppressionLintOnlyIsAdvisoryAndApprovable(t *testing.T) {
	eng, db, iniID := newExecuteFixture(t)
	cs := executedChangeSet(t, eng, db, iniID)
	postDir := t.TempDir()
	files := []domain.FileChange{
		seedBase(t, eng, postDir, "main.go", "package main\n\nfunc main() { f() }\n", "package main\n\nfunc main() { f() } //nolint:errcheck\n"),
		seedBase(t, eng, postDir, "web/a.ts", "const x: number = f()\n", "// @ts-expect-error\nconst x: number = f()\n"),
		seedBase(t, eng, postDir, "web/a.test.ts", "it('a', () => {})\nit('b', () => {})\n", "it('a', () => {})\n"),
	}
	ctx := context.Background()
	if err := eng.recordSuppressionFindings(ctx, &cs, files, postReader(postDir), eng.testRawBase); err != nil {
		t.Fatal(err)
	}
	got := findingsOfCategory(t, db, cs.ID, "suppression")
	if len(got) != 1 || !got[0].Advisory || got[0].Severity != domain.SeverityMedium {
		t.Fatalf("want one medium advisory suppression finding, got %+v", got)
	}
	for _, want := range []string{"lint_suppress", "type_suppress", "test_removed"} {
		if !strings.Contains(got[0].Evidence, want) {
			t.Errorf("advisory evidence should list %s: %q", want, got[0].Evidence)
		}
	}
	if err := eng.ReviewChangeSet(ctx, iniID, cs.ID, "approved"); err != nil {
		t.Fatalf("advisory suppressions must not block a plain approve: %v", err)
	}
}

// TestSuppressionBaseReadFailureIsUnknownNotBlocking: the workspace file no
// longer matches its BaseDigest (edited after the run), so its base cannot be
// read exactly. The file is reported as not checked -- an advisory -- and its
// t.Skip is NOT reported as added.
func TestSuppressionBaseReadFailureIsUnknownNotBlocking(t *testing.T) {
	eng, db, iniID := newExecuteFixture(t)
	cs := executedChangeSet(t, eng, db, iniID)
	postDir := t.TempDir()
	post := strings.Replace(parseTestBase, "\tif Parse", "\tt.Skip(\"slow\")\n\tif Parse", 1)
	fc := seedBase(t, eng, postDir, "p/parse_test.go", post, post) // base already had the skip...
	if err := os.WriteFile(filepath.Join(eng.workspaceRoot, "p", "parse_test.go"), []byte("edited by the user\n"), 0o644); err != nil {
		t.Fatal(err) // ...but the workspace changed, so it can no longer be read exactly
	}
	ctx := context.Background()
	if err := eng.recordSuppressionFindings(ctx, &cs, []domain.FileChange{fc}, postReader(postDir), eng.testRawBase); err != nil {
		t.Fatal(err)
	}
	got := findingsOfCategory(t, db, cs.ID, "suppression")
	// The skip is listed, advisory and labelled as possibly pre-existing.
	if len(got) != 1 || !got[0].Advisory || !strings.Contains(got[0].Evidence, "not checked") || !strings.Contains(got[0].Evidence, "may predate") {
		t.Fatalf("want one advisory 'not checked' finding, got %+v", got)
	}
	if err := eng.ReviewChangeSet(ctx, iniID, cs.ID, "approved"); err != nil {
		t.Fatalf("an unknown base must not block: %v", err)
	}
}

// TestSuppressionDeletedGoTestFileBlocks: deleting a Go test file blocks;
// the evidence names the removed test.
func TestSuppressionDeletedGoTestFileBlocks(t *testing.T) {
	eng, db, iniID := newExecuteFixture(t)
	cs := executedChangeSet(t, eng, db, iniID)
	fc := seedBase(t, eng, t.TempDir(), "p/parse_test.go", parseTestBase, "")
	fc.Digest, fc.ChangeType = "", domain.FileDeleted
	if err := eng.recordSuppressionFindings(context.Background(), &cs, []domain.FileChange{fc}, postReader(t.TempDir()), eng.testRawBase); err != nil {
		t.Fatal(err)
	}
	got := findingsOfCategory(t, db, cs.ID, "suppression")
	if len(got) != 1 || got[0].Advisory || !strings.Contains(got[0].Evidence, "test_removed (TestParse)") {
		t.Fatalf("want one blocking finding naming TestParse, got %+v", got)
	}
}
