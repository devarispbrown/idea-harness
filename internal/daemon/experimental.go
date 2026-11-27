package daemon

import (
	"net/http"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// experimentalView is GET /projects/{projectId}/experimental: which deferred
// features the web UI should list (milestone 10, §4.9). The features' own
// endpoints answer whatever this says; this only tells the UI what to show.
type experimentalView struct {
	// Flags are the experimental.* switches harness.yaml sets.
	Flags map[string]bool `json:"flags"`
	// InUse lists features that are on only because the project already uses
	// them (objectives exist, a Telegram channel is configured, a browser is
	// paired): they stay visible, and the UI suggests setting the flag.
	InUse []string `json:"in_use"`
	// Enabled is the answer the UI acts on: every flag, true when set or in use.
	Enabled map[string]bool `json:"enabled"`
}

func (s *Server) handleExperimental(w http.ResponseWriter, r *http.Request) {
	pr, err := s.project(r)
	if err != nil {
		s.writeErr(w, http.StatusNotFound, err)
		return
	}
	ctx := r.Context()
	detected := pr.cfg.Harness.InUse()

	// State a config cannot show. Each read is best effort: an error is "not
	// shown to be in use", never a reason to hide data, so a failing read must
	// not turn into a 500 for the whole UI.
	if has, err := pr.db.HasObjectives(ctx); err == nil && has {
		detected = append(detected, config.ExpOutcomes)
	}
	if has, err := pr.db.HasRemoteRuns(ctx); err == nil && has {
		detected = append(detected, config.ExpOpenHands)
	}
	if toks, err := s.rt.ListCaptureTokens(ctx, r.PathValue("projectId")); err == nil && len(toks) > 0 {
		detected = append(detected, config.ExpCapture)
	}
	if sessions, err := s.rt.global.ListUISessions(ctx); err == nil {
		now := time.Now()
		for _, sess := range sessions {
			if sess.RevokedAt == nil && sess.ExpiresAt.After(now) {
				detected = append(detected, config.ExpPairing)
				break
			}
		}
	}
	if len(s.rt.remote.AllowedHosts) > 0 || s.rt.remote.Listen != "" {
		detected = append(detected, config.ExpRemote)
	}

	st := config.NewExperimentalState(pr.cfg.Harness.Experimental, detected)
	view := experimentalView{Flags: map[string]bool{}, InUse: st.InUse, Enabled: map[string]bool{}}
	if view.InUse == nil {
		view.InUse = []string{}
	}
	for _, n := range config.ExperimentalNames() {
		view.Flags[n] = pr.cfg.Harness.Experimental.Flag(n)
		view.Enabled[n] = st.Enabled(n)
	}
	writeJSON(w, http.StatusOK, view)
}
