package daemon

import (
	"context"

	"github.com/devarispbrown/idea-harness/internal/domain"
	"github.com/devarispbrown/idea-harness/internal/model"
	"github.com/devarispbrown/idea-harness/internal/workflow"
)

// The in-process hooks `idea eval` (internal/eval) needs to drive this
// daemon headlessly. Go-only on purpose: none of this is an HTTP route, so
// the API surface -- and docs/openapi.yaml -- is exactly what a user's daemon
// serves. The eval drives every workflow step through that same HTTP API; it
// only reaches past it to inject a scripted provider and to read the two
// things the API does not report (token usage, and per-cycle review
// convergence telemetry).

// RegisterProvider adds a model provider, under name, to the registry of
// every project this runtime opens or reloads from now on. A project selects
// it the ordinary way, with `default_model: <name>/<model>` in harness.yaml.
//
// It exists for the eval's deterministic scenarios: a reviewer that keeps
// re-raising rephrased findings, or one that holds a genuine blocker, is a
// scripted model.Provider, and the only way it can sit behind the real
// daemon's real registry is to be registered into it. A name a project also
// configures is overridden, so it cannot be mistaken for a real provider.
func (r *Runtime) RegisterProvider(name string, p model.Provider) {
	r.extraMu.Lock()
	defer r.extraMu.Unlock()
	if r.extraProviders == nil {
		r.extraProviders = map[string]model.Provider{}
	}
	r.extraProviders[name] = p
}

func (r *Runtime) addExtraProviders(reg *model.Registry) {
	r.extraMu.Lock()
	defer r.extraMu.Unlock()
	for name, p := range r.extraProviders {
		reg.Add(name, p)
	}
}

// RunStats is an initiative's model usage, summed over every run manifest.
type RunStats struct {
	Calls        int     `json:"calls"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	CostUSD      float64 `json:"cost_usd"`
}

// InitiativeRunStats returns an initiative's summed model usage and its
// review convergence telemetry, oldest cycle first.
func (r *Runtime) InitiativeRunStats(ctx context.Context, projectID, initiativeID string) (RunStats, []domain.ReviewTelemetry, error) {
	pr, err := r.EnsureProject(ctx, projectID)
	if err != nil {
		return RunStats{}, nil, err
	}
	usage, calls, err := pr.db.SumRunUsage(ctx, initiativeID)
	if err != nil {
		return RunStats{}, nil, err
	}
	tel, err := pr.db.ListReviewTelemetry(ctx, initiativeID)
	if err != nil {
		return RunStats{}, nil, err
	}
	return RunStats{Calls: calls, InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens, CostUSD: usage.CostUSD}, tel, nil
}

// PlantedReview is what ReviewPlanted is asked to review: a requirement with
// its acceptance criteria, and a hand-built change set claiming to implement
// it.
type PlantedReview struct {
	Title       string
	Requirement string
	Criteria    []domain.AcceptanceCriterion
	Files       []workflow.PlantedFile
}

// PlantedReviewResult is the reviewer's findings on a PlantedReview and what
// the review cost.
type PlantedReviewResult struct {
	Findings []domain.Finding
	Stats    RunStats
}

// ReviewPlanted records a throwaway initiative, requirement and task and runs
// the change-set adversarial reviewer over in.Files as if a coding agent had
// produced them for that task (workflow.Engine.ReviewFileSet). It is the hook
// behind `idea eval`'s planted-defect suite and, like the rest of this file,
// is not reachable over HTTP.
func (r *Runtime) ReviewPlanted(ctx context.Context, projectID string, in PlantedReview) (PlantedReviewResult, error) {
	pr, err := r.EnsureProject(ctx, projectID)
	if err != nil {
		return PlantedReviewResult{}, err
	}
	ini := &domain.Initiative{Title: in.Title, Description: in.Requirement}
	if err := pr.db.CreateInitiative(ctx, ini); err != nil {
		return PlantedReviewResult{}, err
	}
	req := &domain.Requirement{
		InitiativeID: ini.ID, Statement: in.Requirement, Priority: domain.PriorityMust,
		Status: domain.RequirementApproved, AcceptanceCriteria: in.Criteria,
	}
	if err := pr.db.CreateRequirement(ctx, req); err != nil {
		return PlantedReviewResult{}, err
	}
	task := &domain.Task{InitiativeID: ini.ID, Title: in.Title, Statement: in.Requirement, Priority: domain.PriorityMust}
	if err := pr.db.CreateTask(ctx, task, req.ID, nil); err != nil {
		return PlantedReviewResult{}, err
	}
	_, findings, reviewErr := pr.engine.ReviewFileSet(ctx, ini.ID, task.ID, in.Files)
	// Usage is read even when the review failed: a truncated or invalid
	// attempt is still billed, and the eval's cost column must say so.
	var stats RunStats
	if usage, calls, err := pr.db.SumRunUsage(ctx, ini.ID); err == nil {
		stats = RunStats{Calls: calls, InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens, CostUSD: usage.CostUSD}
	}
	return PlantedReviewResult{Findings: findings, Stats: stats}, reviewErr
}
