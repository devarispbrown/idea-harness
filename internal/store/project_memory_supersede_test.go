package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// TestReopenAndReresolveSupersedesMemory pins supersession: a reopened decision
// stops being authoritative, a re-resolve replaces it, and history keeps both.
func TestReopenAndReresolveSupersedesMemory(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ini := &domain.Initiative{Title: "t"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	d := &domain.Decision{InitiativeID: ini.ID, Question: "Expire links?"}
	if err := db.CreateDecision(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := db.ResolveDecision(ctx, d.ID, "never", HumanActor); err != nil {
		t.Fatal(err)
	}
	first, _ := db.ListProjectMemory(ctx, 10)
	if len(first) != 1 || first[0].SourceID != d.ID || first[0].InitiativeID != ini.ID || first[0].Actor != HumanActor {
		t.Fatalf("provenance not recorded: %+v", first)
	}

	if err := db.ReopenDecision(ctx, d.ID, HumanActor); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.ListProjectMemory(ctx, 10); len(got) != 0 {
		t.Fatalf("reopened decision must leave context, got %+v", got)
	}

	if err := db.ResolveDecision(ctx, d.ID, "30 days", HumanActor); err != nil {
		t.Fatal(err)
	}
	active, _ := db.ListProjectMemory(ctx, 10)
	if len(active) != 1 || !strings.Contains(active[0].Body, "30 days") || strings.Contains(active[0].Body, "never") {
		t.Fatalf("only the new answer may be active: %+v", active)
	}
	all, _ := db.ListProjectMemoryHistory(ctx, 10)
	if len(all) != 2 {
		t.Fatalf("history must keep both entries, got %d", len(all))
	}
	old := all[1]
	if old.InvalidatedAt == nil || old.SupersededBy != active[0].ID {
		t.Errorf("old entry not linked to its replacement: %+v", old)
	}
}

// TestMultipleCyclesChainSupersession guards the `superseded_by = ''` clause:
// resolve/reopen/resolve/reopen/resolve must chain e1 -> e2 -> e3, never
// re-pointing e1 at e3.
func TestMultipleCyclesChainSupersession(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ini := &domain.Initiative{Title: "t"}
	if err := db.CreateInitiative(ctx, ini); err != nil {
		t.Fatal(err)
	}
	d := &domain.Decision{InitiativeID: ini.ID, Question: "Expire links?"}
	if err := db.CreateDecision(ctx, d); err != nil {
		t.Fatal(err)
	}
	for i, ans := range []string{"never", "7 days", "30 days"} {
		if i > 0 {
			if err := db.ReopenDecision(ctx, d.ID, HumanActor); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.ResolveDecision(ctx, d.ID, ans, HumanActor); err != nil {
			t.Fatal(err)
		}
	}
	all, _ := db.ListProjectMemoryHistory(ctx, 10) // newest first
	if len(all) != 3 {
		t.Fatalf("want 3 entries, got %d", len(all))
	}
	e3, e2, e1 := all[0], all[1], all[2]
	if e1.SupersededBy != e2.ID || e2.SupersededBy != e3.ID || e3.SupersededBy != "" || e3.InvalidatedAt != nil {
		t.Errorf("bad chain: e1->%q e2->%q e3->%q (invalidated %v)", e1.SupersededBy, e2.SupersededBy, e3.SupersededBy, e3.InvalidatedAt)
	}
}

// openPre54 returns a database migrated only up to 53.
func openPre54(t *testing.T) *DB {
	t.Helper()
	dsn := "file:" + filepath.Join(t.TempDir(), "state.db") + "?_pragma=busy_timeout(5000)"
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	db := &DB{sql: sqlDB}
	if err := db.configure(); err != nil {
		t.Fatal(err)
	}
	if err := db.migrate(migrations[:53]); err != nil {
		t.Fatalf("apply migrations 1..53: %v", err)
	}
	return db
}

func (db *DB) seedLegacyDecision(t *testing.T, idv, ini, code, q, status, resolution string) {
	t.Helper()
	if _, err := db.sql.Exec(`INSERT INTO decisions (id, initiative_id, code, type, question, options_json, recommendation, status, resolution, resolved_by, provenance_json, superseded_by, created_at)
		VALUES (?, ?, ?, 'product', ?, '[]', '', ?, ?, 'human', '{}', '', 1)`, idv, ini, code, q, status, resolution); err != nil {
		t.Fatal(err)
	}
}

func (db *DB) seedLegacyMemory(t *testing.T, idv, body string, at int64) {
	t.Helper()
	if _, err := db.sql.Exec(`INSERT INTO project_memory (id, kind, body, created_at) VALUES (?, 'decision', ?, ?)`, idv, body, at); err != nil {
		t.Fatal(err)
	}
}

// TestMigration54BackfillsLegacyProjectMemory pins which pre-54 rows end up
// linked, invalidated, superseded or left alone.
func TestMigration54BackfillsLegacyProjectMemory(t *testing.T) {
	db := openPre54(t)
	// A: decided, one entry -> linked, valid.
	db.seedLegacyDecision(t, "dA", "i1", "DEC-1", "qa", "decided", "never")
	db.seedLegacyMemory(t, "mA", "DEC-1: qa → never", 10)
	// B: reopened -> its entry is invalidated.
	db.seedLegacyDecision(t, "dB", "i1", "DEC-2", "qb", "open", "")
	db.seedLegacyMemory(t, "mB", "DEC-2: qb → yes", 11)
	// C: re-resolved before the upgrade -> old entry superseded by the new.
	db.seedLegacyDecision(t, "dC", "i1", "DEC-3", "qc", "decided", "30 days")
	db.seedLegacyMemory(t, "mC1", "DEC-3: qc → never", 12)
	db.seedLegacyMemory(t, "mC2", "DEC-3: qc → 30 days", 13)
	// D: identical duplicates -> older superseded by the newest.
	db.seedLegacyDecision(t, "dD", "i1", "DEC-4", "qd", "decided", "x")
	db.seedLegacyMemory(t, "mD1", "DEC-4: qd → x", 14)
	db.seedLegacyMemory(t, "mD2", "DEC-4: qd → x", 15)
	// E: ambiguous (same code+question in two initiatives) -> untouched.
	db.seedLegacyDecision(t, "dE1", "i1", "DEC-5", "qe", "decided", "a")
	db.seedLegacyDecision(t, "dE2", "i2", "DEC-5", "qe", "open", "")
	db.seedLegacyMemory(t, "mE", "DEC-5: qe → a", 16)
	// F: matches no decision -> untouched.
	db.seedLegacyMemory(t, "mF", "free text", 17)

	if err := db.migrate(migrations); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	all, err := db.ListProjectMemoryHistory(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]domain.ProjectMemory{}
	for _, m := range all {
		got[m.ID] = m
	}
	type want struct {
		source     string
		valid      bool
		supersedBy string
	}
	for idv, w := range map[string]want{
		"mA": {"dA", true, ""}, "mB": {"dB", false, ""},
		"mC1": {"dC", false, "mC2"}, "mC2": {"dC", true, ""},
		"mD1": {"dD", false, "mD2"}, "mD2": {"dD", true, ""},
		"mE": {"", true, ""}, "mF": {"", true, ""},
	} {
		m := got[idv]
		if m.SourceID != w.source || (m.InvalidatedAt == nil) != w.valid || m.SupersededBy != w.supersedBy {
			t.Errorf("%s: source=%q valid=%v superseded_by=%q; want %+v", idv, m.SourceID, m.InvalidatedAt == nil, m.SupersededBy, w)
		}
	}
	if got["mA"].InitiativeID != "i1" {
		t.Errorf("initiative not backfilled: %+v", got["mA"])
	}
	active, _ := db.ListProjectMemory(context.Background(), 100)
	if len(active) != 5 { // mA mC2 mD2 mE mF
		t.Errorf("want 5 active entries, got %d", len(active))
	}
}

// TestLegacyRowSupersededAfterUpgrade is the reported scenario: resolve
// "never" before the upgrade, then reopen and re-resolve after it.
func TestLegacyRowSupersededAfterUpgrade(t *testing.T) {
	db := openPre54(t)
	ctx := context.Background()
	if _, err := db.sql.Exec(`INSERT INTO initiatives (id, title, description, status, created_at, updated_at) VALUES ('i1','t','','draft',1,1)`); err != nil {
		t.Skipf("cannot seed initiative on this schema: %v", err)
	}
	db.seedLegacyDecision(t, "d1", "i1", "DEC-1", "Expire links?", "decided", "never")
	db.seedLegacyMemory(t, "m1", "DEC-1: Expire links? → never", 10)
	if err := db.migrate(migrations); err != nil {
		t.Fatal(err)
	}
	if err := db.ReopenDecision(ctx, "d1", HumanActor); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.ListProjectMemory(ctx, 10); len(got) != 0 {
		t.Fatalf("reopened legacy decision must leave context: %+v", got)
	}
	if err := db.ResolveDecision(ctx, "d1", "30 days", HumanActor); err != nil {
		t.Fatal(err)
	}
	active, _ := db.ListProjectMemory(ctx, 10)
	if len(active) != 1 || strings.Contains(active[0].Body, "never") {
		t.Fatalf("only the new answer may be active: %+v", active)
	}
}
