package workflow

import "testing"

// A round with no result that is followed by another is discounted only when
// the daemon restarted (apEvPaused) in between. A task whose every attempt
// fails some other way (timeout, model error) still reaches its round cap.
func TestApFoldRoundDiscount(t *testing.T) {
	round := apEntry{Type: apEvRound, Rec: apRecord{Task: "TASK-1", TaskID: "t1"}}
	paused := apEntry{Type: apEvPaused}

	noRestart := apFold([]apEntry{round, round, round})
	if got := noRestart.Tasks["t1"].Rounds; got != 3 || noRestart.TotalRounds != 3 {
		t.Fatalf("timeouts with no restart: rounds = %d, total = %d, want 3 and 3", got, noRestart.TotalRounds)
	}

	restart := apFold([]apEntry{round, paused, round})
	if got := restart.Tasks["t1"].Rounds; got != 1 || restart.TotalRounds != 1 {
		t.Fatalf("restart-interrupted: rounds = %d, total = %d, want 1 and 1", got, restart.TotalRounds)
	}

	// Two failed attempts, then a restart, then a third: only the one the
	// restart cut off is discounted.
	mixed := apFold([]apEntry{round, round, paused, round})
	if got := mixed.Tasks["t1"].Rounds; got != 2 {
		t.Fatalf("mixed: rounds = %d, want 2", got)
	}

	// A result closes the round: a restart after it discounts nothing.
	result := apEntry{Type: apEvResult, Rec: apRecord{TaskID: "t1", Outcome: apOutcomeFix}}
	closed := apFold([]apEntry{round, result, paused, round})
	if got := closed.Tasks["t1"].Rounds; got != 2 {
		t.Fatalf("closed round: rounds = %d, want 2", got)
	}
}
