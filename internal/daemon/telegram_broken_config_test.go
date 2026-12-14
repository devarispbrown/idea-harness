package daemon

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// A capture refused over a broken harness.yaml must not consume the Telegram
// update: the offset stays put so the message is delivered again once the
// config loads.
func TestTelegramPollerKeepsUpdatesWhileConfigIsBroken(t *testing.T) {
	rt, _, _, projectID := newIntegrationServer(t, "", "", nil)
	pr, err := rt.EnsureProject(t.Context(), projectID)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(pr.rootPath, config.Dir, "harness.yaml")
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write := func(b []byte, at time.Time) {
		t.Helper()
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	p := &telegramPoller{rt: rt, project: projectID, log: rt.log}
	updates := []telegramUpdate{{UpdateID: 10}, {UpdateID: 11}}
	updates[0].Message.Text = "first idea"
	updates[1].Message.Text = "second idea"

	write(append(append([]byte{}, good...), []byte("\nbogus_key: 1\n")...), time.Now().Add(time.Hour))
	if !p.processUpdates(t.Context(), updates) {
		t.Fatal("a refused capture did not ask to retry later")
	}
	if p.offset != 0 {
		t.Fatalf("offset advanced to %d past an update that was refused", p.offset)
	}
	if inis, _ := pr.db.ListInitiatives(t.Context()); len(inis) != 0 {
		t.Fatalf("%d initiative(s) created while the config was broken", len(inis))
	}

	write(good, time.Now().Add(2*time.Hour))
	if p.processUpdates(t.Context(), updates) {
		t.Fatal("retry still refused after the fix")
	}
	if p.offset != 12 {
		t.Fatalf("offset = %d, want 12", p.offset)
	}
	if inis, _ := pr.db.ListInitiatives(t.Context()); len(inis) != 2 {
		t.Fatalf("%d initiatives after the retry, want 2", len(inis))
	}
}
