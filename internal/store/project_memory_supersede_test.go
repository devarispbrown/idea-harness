package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// TestMigration54KeepsLegacyProjectMemoryValid applies migrations up to 53,
// writes a project_memory row the old way, upgrades, and checks the row is
// still valid and listed, with empty provenance.
func TestMigration54KeepsLegacyProjectMemoryValid(t *testing.T) {
	dsn := "file:" + filepath.Join(t.TempDir(), "state.db") + "?_pragma=busy_timeout(5000)"
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	db := &DB{sql: sqlDB}
	if err := db.configure(); err != nil {
		t.Fatal(err)
	}
	if err := db.migrate(migrations[:53]); err != nil {
		t.Fatalf("apply migrations 1..53: %v", err)
	}
	if _, err := db.sql.Exec(`INSERT INTO project_memory (id, kind, body, created_at) VALUES ('m1','decision','DEC-1: q → a',?)`,
		time.Now().UTC().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := db.migrate(migrations); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	got, err := db.ListProjectMemory(context.Background(), 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("legacy row must stay listed: %v %+v", err, got)
	}
	if got[0].InvalidatedAt != nil || got[0].SupersededBy != "" || got[0].SourceID != "" || got[0].SourceKind != "decision" {
		t.Errorf("unexpected defaults: %+v", got[0])
	}
}
