package workflow

import (
	"fmt"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/model"
)

// Classified provider errors decide retry by kind, not by words in the message:
// an out-of-credit answer is never retried even when it arrives as a 429, and a
// model-not-found hint mentions "unavailable" without being an outage.
func TestClassifiedProviderErrorsDecideRetryByKind(t *testing.T) {
	for _, c := range []struct {
		kind   model.ErrorKind
		status int
		want   bool
	}{
		{model.ErrKindBilling, 429, false},
		{model.ErrKindAuth, 401, false},
		{model.ErrKindNotFound, 404, false},
		{model.ErrKindRate, 429, true},
		{model.ErrKindOther, 503, true},
		{model.ErrKindOther, 400, false},
	} {
		err := fmt.Errorf("workflow: stage: %w", &model.ProviderError{Provider: "openai", Model: "m", Status: c.status, Kind: c.kind})
		if got := isTransientModelError(err); got != c.want {
			t.Errorf("kind %s status %d: transient = %v, want %v (%v)", c.kind, c.status, got, c.want, err)
		}
	}
}
