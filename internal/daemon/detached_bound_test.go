package daemon

import (
	"testing"
	"time"
)

// The bound on work a request starts and detaches (the review at approval)
// follows the model's locality: a local model needs the 30 minutes its own
// client allows, a hosted one keeps 5.
func TestDetachedContextBoundFollowsModelLocality(t *testing.T) {
	r := &Runtime{}
	for _, tc := range []struct {
		local bool
		want  time.Duration
	}{{false, 5 * time.Minute}, {true, 30 * time.Minute}} {
		ctx, cancel := r.detachedContext(tc.local)
		dl, ok := ctx.Deadline()
		cancel()
		if !ok {
			t.Fatalf("local=%v: no deadline", tc.local)
		}
		if got := time.Until(dl); got > tc.want || got < tc.want-time.Minute {
			t.Errorf("local=%v: bound = %s, want about %s", tc.local, got, tc.want)
		}
	}
}
