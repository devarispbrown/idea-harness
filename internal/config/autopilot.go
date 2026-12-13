package config

import "fmt"

// Autopilot cap defaults (milestone 10, §4.4). A cap field left at zero in
// harness.yaml means "use this default"; a negative value is always an error.
const (
	// DefaultMaxRoundsPerTask is how many fix rounds one task gets before it
	// is parked.
	DefaultMaxRoundsPerTask = 3
	// DefaultMaxReleaseMinutes bounds the agent minutes of one release.
	DefaultMaxReleaseMinutes = 60
	// DefaultMaxParallelTasks is reserved for slice S7; only 1 is honoured, and
	// `idea config validate` / `idea doctor` warn about a larger value.
	DefaultMaxParallelTasks = 1
	// ReleaseRoundsPerTask and ReleaseRoundsCeiling size the release-wide
	// round cap when max_rounds_per_release is 0: 3 x tasks, at most 30.
	ReleaseRoundsPerTask = 3
	ReleaseRoundsCeiling = 30
	// InitDefaultInitiativeUSD is the measured-spend cap `idea init` writes
	// into a new project's budget section.
	InitDefaultInitiativeUSD = 20
)

// AutopilotConfig is harness.yaml's `autopilot` section. With Enabled false
// (the code default, and what every existing project keeps) the harness
// behaves exactly as it did before the section existed.
//
// Every gate is opt-in: with Enabled true and the three gates off, the idea
// goes in and committed, verified code comes out with no human action. The
// caps are the only brake, so a negative cap is refused.
type AutopilotConfig struct {
	Enabled bool `json:"enabled,omitempty" yaml:"enabled,omitempty"`
	// PRDGate, PlanGate and ReleaseGate bring back a human stop at the PRD,
	// at the plan, and at the finished release. All default to false.
	PRDGate     bool `json:"prd_gate,omitempty" yaml:"prd_gate,omitempty"`
	PlanGate    bool `json:"plan_gate,omitempty" yaml:"plan_gate,omitempty"`
	ReleaseGate bool `json:"release_gate,omitempty" yaml:"release_gate,omitempty"`
	// AutoMerge merges a finished release branch into the branch that was
	// checked out when the run started. A pointer so that an absent key means
	// true (the documented default) while an explicit false is kept.
	AutoMerge *bool `json:"auto_merge,omitempty" yaml:"auto_merge,omitempty"`
	// MaxRoundsPerTask is the fix rounds one task gets (0 = 3).
	MaxRoundsPerTask int `json:"max_rounds_per_task,omitempty" yaml:"max_rounds_per_task,omitempty"`
	// MaxRoundsPerRelease is the fix rounds for the whole release
	// (0 = 3 x tasks, at most 30).
	MaxRoundsPerRelease int `json:"max_rounds_per_release,omitempty" yaml:"max_rounds_per_release,omitempty"`
	// MaxReleaseMinutes is the agent-minute cap of one release (0 = 60).
	MaxReleaseMinutes int `json:"max_release_minutes,omitempty" yaml:"max_release_minutes,omitempty"`
	// MaxParallelTasks is reserved for slice S7 (0 = 1).
	MaxParallelTasks int `json:"max_parallel_tasks,omitempty" yaml:"max_parallel_tasks,omitempty"`
}

// IsZero lets yaml.v3's omitempty drop an untouched autopilot block, so an
// existing project's harness.yaml gains no new key when it is re-saved.
func (a AutopilotConfig) IsZero() bool {
	return !a.Enabled && !a.PRDGate && !a.PlanGate && !a.ReleaseGate && a.AutoMerge == nil &&
		a.MaxRoundsPerTask == 0 && a.MaxRoundsPerRelease == 0 && a.MaxReleaseMinutes == 0 && a.MaxParallelTasks == 0
}

// AutoMergeEnabled reports the effective auto_merge value (default true).
func (a AutopilotConfig) AutoMergeEnabled() bool { return a.AutoMerge == nil || *a.AutoMerge }

// RoundsPerTask is the effective per-task fix-round cap.
func (a AutopilotConfig) RoundsPerTask() int {
	if a.MaxRoundsPerTask > 0 {
		return a.MaxRoundsPerTask
	}
	return DefaultMaxRoundsPerTask
}

// RoundsPerRelease is the effective release-wide round cap for a release of
// the given number of tasks: the configured value, or 3 x tasks capped at 30.
func (a AutopilotConfig) RoundsPerRelease(tasks int) int {
	if a.MaxRoundsPerRelease > 0 {
		return a.MaxRoundsPerRelease
	}
	n := ReleaseRoundsPerTask * tasks
	if n < ReleaseRoundsPerTask {
		n = ReleaseRoundsPerTask
	}
	if n > ReleaseRoundsCeiling {
		n = ReleaseRoundsCeiling
	}
	return n
}

// ReleaseMinutes is the effective release minute cap.
func (a AutopilotConfig) ReleaseMinutes() int {
	if a.MaxReleaseMinutes > 0 {
		return a.MaxReleaseMinutes
	}
	return DefaultMaxReleaseMinutes
}

// ParallelTasks is the effective parallelism (reserved; always >= 1).
func (a AutopilotConfig) ParallelTasks() int {
	if a.MaxParallelTasks > 0 {
		return a.MaxParallelTasks
	}
	return DefaultMaxParallelTasks
}

// NewProjectAutopilot is the block `idea init` writes for a new project:
// autopilot on, with every cap spelled out so it is one edit to raise.
func NewProjectAutopilot() AutopilotConfig {
	t := true
	return AutopilotConfig{
		Enabled:           true,
		AutoMerge:         &t,
		MaxRoundsPerTask:  DefaultMaxRoundsPerTask,
		MaxReleaseMinutes: DefaultMaxReleaseMinutes,
		MaxParallelTasks:  DefaultMaxParallelTasks,
	}
}

// validate keeps the caps finite. A cap of 0 resolves to its default, so it
// is finite; the only way to ask for "no cap" is a negative number, and that
// is refused whether or not autopilot is enabled, so a file that would be
// unbounded the moment someone flips `enabled` does not load.
func (a AutopilotConfig) validate() error {
	for _, f := range []struct {
		name string
		v    int
	}{
		{"max_rounds_per_task", a.MaxRoundsPerTask},
		{"max_rounds_per_release", a.MaxRoundsPerRelease},
		{"max_release_minutes", a.MaxReleaseMinutes},
		{"max_parallel_tasks", a.MaxParallelTasks},
	} {
		if f.v < 0 {
			return fmt.Errorf("config: harness.autopilot.%s must be positive (0 uses the default); autopilot never runs without finite round and minute caps", f.name)
		}
	}
	return nil
}
