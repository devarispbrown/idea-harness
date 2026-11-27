package daemon

import (
	"context"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/domain"
)

// A daemon that listens beyond loopback has remote access in use, even with no
// allowed host named; a past OpenHands run means OpenHands is in use.
func TestExperimentalInUseFromListenAndRemoteRuns(t *testing.T) {
	rt, ts, token, projectID := newIntegrationServer(t, "", "", nil)
	if got := getExperimentalBody(t, ts.URL, token, projectID); got.Enabled["remote"] || got.Enabled["openhands"] {
		t.Fatalf("fresh project: %+v", got)
	}

	rt.remote.Listen = "100.101.1.2:8787"
	got := getExperimentalBody(t, ts.URL, token, projectID)
	if !got.Enabled["remote"] || got.Flags["remote"] {
		t.Errorf("a Listen address is remote in use, without the flag: %+v", got)
	}

	pr, err := rt.EnsureProject(context.Background(), projectID)
	if err != nil {
		t.Fatal(err)
	}
	ini := &domain.Initiative{Title: "x", Description: "x"}
	if err := pr.db.CreateInitiative(context.Background(), ini); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pr.db.CreateRemoteRun(context.Background(), domain.RemoteRun{Executor: "openhands", IdempotencyKey: "k1",
		InitiativeID: ini.ID, TaskID: "t1", Attempt: 1, ServerURL: "http://x"}); err != nil {
		t.Fatal(err)
	}
	got = getExperimentalBody(t, ts.URL, token, projectID)
	if !got.Enabled["openhands"] {
		t.Errorf("a past remote run is OpenHands in use: %+v", got)
	}
	if got.Enabled["outcomes"] {
		t.Errorf("outcomes must stay off: %+v", got)
	}
}
