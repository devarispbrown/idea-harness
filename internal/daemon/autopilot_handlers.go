package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/devarispbrown/idea-harness/internal/git"
	"github.com/devarispbrown/idea-harness/internal/workflow"
)

// The autopilot status, inbox and release endpoints (milestone 10, S4). The
// engine builds every answer; these handlers resolve the project and the
// initiative, map the engine's refusals to 409 and add the project prefix to
// the paths of an inbox item's actions.

// watchdogEvery is how often a running driver's initiative is checked for
// progress, and noProgressAfter how long it may sit unchanged before
// autopilot.no_progress is journaled. Variables so a test does not wait.
var (
	watchdogEvery   = time.Minute
	noProgressAfter = workflow.DefaultNoProgressAfter
)

// driverRunning reports whether a driver goroutine is alive for the initiative.
func (r *Runtime) driverRunning(initiativeID string) bool {
	r.driversMu.Lock()
	defer r.driversMu.Unlock()
	return r.drivers[initiativeID]
}

// watchProgress journals autopilot.no_progress when a running driver's
// initiative has had no state change for noProgressAfter. It runs for as long
// as the driver does.
func (r *Runtime) watchProgress(ctx context.Context, pr *projectRuntime, initiativeID string) {
	t := time.NewTicker(watchdogEvery)
	defer t.Stop()
	wd := pr.engine.NewWatchdog(initiativeID, time.Now())
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if fired, err := wd.Check(ctx, now, noProgressAfter); err != nil && ctx.Err() == nil {
				r.log.Warn("autopilot: the progress check failed", "initiative", initiativeID, "err", err)
			} else if fired {
				r.log.Warn("autopilot: no progress", "initiative", initiativeID, "after", noProgressAfter)
			}
		}
	}
}

// releaseErr turns the engine's and git's refusals into the 409 a client can
// act on; anything else is left as it is (a 500).
func releaseErr(err error) error {
	switch {
	case errors.Is(err, workflow.ErrAutopilotOff), errors.Is(err, workflow.ErrNoRelease),
		errors.Is(err, workflow.ErrNotResumable), errors.Is(err, workflow.ErrInitiativeBusy),
		errors.Is(err, git.ErrReleaseNotMerged), errors.Is(err, git.ErrGHNotFound), errors.Is(err, git.ErrNoRemote),
		errors.Is(err, workflow.ErrNoInitiativeBranch), errors.Is(err, workflow.ErrAlreadyMerged),
		errors.Is(err, workflow.ErrNothingToReview), errors.Is(err, workflow.ErrNothingToMerge), errors.Is(err, workflow.ErrRunNotFinished):
		return preconditionf("%s", err.Error())
	}
	return err
}

// drivenFor reports whether autopilot runs an initiative of this project.
func (pr *projectRuntime) drivenFor(initiativeID string) bool {
	return pr.engine.IsDriven(context.Background(), initiativeID)
}

// errDriverRunning is the 409 for a release action while a driver is working:
// the driver is about to merge or park, and a person's merge or discard would
// race it.
var errDriverRunning = preconditionf("autopilot is still working on this initiative; the release can be approved or discarded when it ends (idea watch follows it)")

func (s *Server) statusFor(ctx context.Context, pr *projectRuntime, initiativeID string) (*workflow.AutopilotStatus, error) {
	return pr.engine.AutopilotStatus(ctx, initiativeID, s.rt.driverRunning(initiativeID))
}

// handleAutopilotStatus is GET /initiatives/{id}/autopilot.
func (s *Server) handleAutopilotStatus(w http.ResponseWriter, r *http.Request) {
	pr, ini, err := s.initiative(r)
	if err != nil {
		s.writeErr(w, http.StatusNotFound, err)
		return
	}
	st, err := s.statusFor(r.Context(), pr, ini.ID)
	if err != nil {
		s.writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handleAutopilotResume is POST /initiatives/{id}/autopilot/resume. An optional
// body {"task": "TASK-2"} resumes that one parked task; without it, all of them.
func (s *Server) handleAutopilotResume(w http.ResponseWriter, r *http.Request) {
	pr, ini, err := s.initiative(r)
	if err != nil {
		s.writeErr(w, http.StatusNotFound, err)
		return
	}
	var body struct {
		Task string `json:"task"`
		// StartDriverOnly (re)starts the driver and unparks nothing: what
		// `idea run` and `idea watch` send. Only an explicit resolve unparks.
		StartDriverOnly bool `json:"start_driver_only"`
	}
	if raw, _ := io.ReadAll(io.LimitReader(r.Body, 4096)); len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid body")
			return
		}
	}
	switch {
	case body.StartDriverOnly && !pr.engine.AutopilotEnabled():
		s.writeErr(w, http.StatusInternalServerError, releaseErr(workflow.ErrAutopilotOff))
		return
	case body.StartDriverOnly:
	default:
		if err := pr.engine.ResumeAutopilot(r.Context(), ini.ID, body.Task); err != nil {
			s.writeErr(w, http.StatusInternalServerError, releaseErr(err))
			return
		}
	}
	s.rt.startAutopilot(pr, r.PathValue("projectId"), ini.ID)
	st, err := s.statusFor(r.Context(), pr, ini.ID)
	if err != nil {
		s.writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handleReleaseApprove is POST /initiatives/{id}/release/approve.
func (s *Server) handleReleaseApprove(w http.ResponseWriter, r *http.Request) {
	pr, ini, err := s.initiative(r)
	if err != nil {
		s.writeErr(w, http.StatusNotFound, err)
		return
	}
	var body struct {
		PR bool `json:"pr"`
	}
	if raw, _ := io.ReadAll(io.LimitReader(r.Body, 4096)); len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid body")
			return
		}
	}
	if s.rt.driverRunning(ini.ID) {
		s.writeErr(w, http.StatusConflict, errDriverRunning)
		return
	}
	out, err := pr.engine.ApproveRelease(r.Context(), ini.ID, body.PR)
	if err != nil {
		s.writeErr(w, http.StatusInternalServerError, releaseErr(err))
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handleReleaseDiscard is POST /initiatives/{id}/release/discard.
func (s *Server) handleReleaseDiscard(w http.ResponseWriter, r *http.Request) {
	pr, ini, err := s.initiative(r)
	if err != nil {
		s.writeErr(w, http.StatusNotFound, err)
		return
	}
	if s.rt.driverRunning(ini.ID) {
		s.writeErr(w, http.StatusConflict, errDriverRunning)
		return
	}
	if err := pr.engine.DiscardRelease(r.Context(), ini.ID); err != nil {
		s.writeErr(w, http.StatusInternalServerError, releaseErr(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleInbox is GET /inbox[?initiative=<id>].
func (s *Server) handleInbox(w http.ResponseWriter, r *http.Request) {
	pr, err := s.project(r)
	if err != nil {
		s.writeErr(w, http.StatusNotFound, err)
		return
	}
	iniID := r.URL.Query().Get("initiative")
	if iniID != "" {
		if _, err := pr.db.GetInitiative(r.Context(), iniID); err != nil {
			s.writeErr(w, http.StatusNotFound, err)
			return
		}
	}
	items, err := pr.engine.Inbox(r.Context(), iniID)
	if err != nil {
		s.writeErr(w, http.StatusInternalServerError, err)
		return
	}
	prefix := "/api/v1/projects/" + url.PathEscape(r.PathValue("projectId"))
	for i := range items {
		if items[i].Actions == nil {
			items[i].Actions = []workflow.InboxAction{}
		}
		for j := range items[i].Actions {
			items[i].Actions[j].Path = prefix + items[i].Actions[j].Path
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
