package workflow

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/fsdiff"
)

// PlantedFile is one file of a hand-built change set (see ReviewFileSet).
type PlantedFile struct {
	Path string
	// Content is the file's post-image. Ignored when Delete is set.
	Content string
	// Delete removes the file instead of writing it.
	Delete bool
	// Modify marks an existing file being changed rather than a new one. It
	// only sets the change kind; the reviewer is shown the post-image either
	// way.
	Modify bool
	// Base is the file's content before the change, for a modified or deleted
	// file; it sets the change's BaseDigest as a real patch does.
	Base string
}

// ReviewFileSet runs the change-set adversarial reviewer -- the same function
// Execute calls (runChangeSetAdversarialReview), with the same prompt, the
// same redaction of the rendered diff, the same acceptance_verify input and
// the same in-diff classification -- over a change set built from files
// instead of from a coding agent. It exists for `idea eval`'s planted-defect
// suite: measuring whether the reviewer catches a known defect needs the
// reviewer, not an executor, to be the thing under test.
//
// The change set row is never persisted: its patch is written to the content
// store (so the review can load it), and the review's model run is recorded
// against initiativeID, so run usage shows its tokens and cost. taskID may be
// empty. When it names a task that implements a requirement, the reviewer is
// shown that requirement's criteria that carry a verify command, exactly as in
// a real run -- and only those: the reviewer is not shown the requirement's
// statement or its manual criteria, here or in Execute.
// TestReviewFileSetPromptMatchesExecute pins that the prompt is the one a real
// change set gets.
func (e *Engine) ReviewFileSet(ctx context.Context, initiativeID, taskID string, files []PlantedFile) (string, []domain.Finding, error) {
	if e.contentBlobs() == nil {
		return "", nil, fmt.Errorf("workflow: no content store to hold the change set's patch")
	}
	patch := fsdiff.Patch{}
	for _, f := range files {
		fc := domain.FileChange{Path: f.Path, Mode: "0644"}
		if (f.Delete || f.Modify) && f.Base != "" {
			base, err := e.contentBlobs().Put([]byte(f.Base))
			if err != nil {
				return "", nil, err
			}
			fc.BaseDigest = base
		}
		if f.Delete {
			fc.ChangeType = domain.FileDeleted
		} else {
			digest, err := e.contentBlobs().Put([]byte(f.Content))
			if err != nil {
				return "", nil, err
			}
			fc.Digest = digest
			fc.ChangeType = domain.FileAdded
			if f.Modify {
				fc.ChangeType = domain.FileModified
			}
		}
		patch.Files = append(patch.Files, fc)
	}
	data, err := json.Marshal(patch)
	if err != nil {
		return "", nil, err
	}
	patchDigest, err := e.contentBlobs().Put(data)
	if err != nil {
		return "", nil, err
	}
	cs := &domain.ChangeSet{ID: "eval-planted", HumanID: "CHG-eval", InitiativeID: initiativeID, TaskID: taskID, PatchDigest: patchDigest}
	runID, findings, _, err := e.runChangeSetAdversarialReview(ctx, cs)
	return runID, findings, err
}
