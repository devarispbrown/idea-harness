package daemon

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/model"
)

type partialLister struct {
	*model.FakeProvider
	calls *atomic.Int32
}

func (c partialLister) ListModels(context.Context) ([]string, error) {
	c.calls.Add(1)
	return []string{"m1", "embed"}, model.ErrPartialList
}

// A list whose capability filtering was cut short is shown but not remembered.
func TestPartialModelListIsNotCached(t *testing.T) {
	var calls atomic.Int32
	reg := model.NewRegistry("p")
	reg.Add("p", partialLister{model.NewFakeProvider(), &calls})
	for range 3 {
		models, _ := listModelsCached(t.Context(), reg, "p")
		if len(models) != 2 {
			t.Fatalf("models = %v, want the partial list", models)
		}
	}
	if n := calls.Load(); n != 3 {
		t.Errorf("a partial list was cached: provider asked %d times for 3 requests, want 3", n)
	}
}
