package daemon

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/executor"
	"github.com/devarispbrown/idea-harness/internal/workflow"
)

// imagePresenceCache answers "is this docker image present locally" without
// shelling out to `docker image inspect` on every poll. Both the GET
// /executors status and the Build page's run_blocked_reason (the executor-
// readiness half of C3) need this on every refresh, a few seconds apart --
// asking Docker that often adds real, measurable latency to a page that is
// otherwise a pure database read.
type imagePresenceCache struct {
	mu       sync.Mutex
	entries  map[string]imagePresenceEntry
	inflight map[string]chan struct{}
	ttl      time.Duration
	// probe is swapped in tests so nothing here depends on a real docker
	// daemon being present.
	probe func(ctx context.Context, image string) imageState
}

type imagePresenceEntry struct {
	state     imageState
	checkedAt time.Time
}

// imageState is what Docker says about an image. "Docker unavailable" is kept
// apart from "not pulled": the first blocks a run, the second does not (docker
// run pulls a missing image itself), and reporting one as the other told
// users to pull an image they already had.
type imageState int

const (
	imageAbsent imageState = iota
	imagePresent
	dockerUnavailable
	// imageUnknown: Docker answered with something unrecognised, or too
	// slowly. Neither blocks a run -- the run itself will say what is wrong
	// -- and it is cached only briefly.
	imageUnknown
)

// unknownTTL is how long an inconclusive answer is reused.
const unknownTTL = 5 * time.Second

func newImagePresenceCache() *imagePresenceCache {
	return &imagePresenceCache{
		entries:  map[string]imagePresenceEntry{},
		inflight: map[string]chan struct{}{},
		ttl:      30 * time.Second,
		probe:    dockerImageState,
	}
}

func (c *imagePresenceCache) state(image string) imageState {
	// nil-safe: a Runtime built by a raw struct literal in a test (rather than
	// NewRuntime) has no cache, and a status check on it should fail closed.
	if c == nil || image == "" {
		return imageAbsent
	}
	for {
		c.mu.Lock()
		if e, ok := c.entries[image]; ok && time.Since(e.checkedAt) < c.ttlFor(e.state) {
			c.mu.Unlock()
			return e.state
		}
		// One probe per image at a time; concurrent polls wait for it rather
		// than each starting their own docker process.
		if wait, busy := c.inflight[image]; busy {
			c.mu.Unlock()
			<-wait
			continue
		}
		done := make(chan struct{})
		c.inflight[image] = done
		c.mu.Unlock()

		// Not the request's context: a client that navigates away mid-probe
		// killed `docker image inspect`, and the failure was cached for 30 s
		// as "not pulled".
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		st := c.probe(ctx, image)
		cancel()

		c.mu.Lock()
		c.entries[image] = imagePresenceEntry{state: st, checkedAt: time.Now()}
		delete(c.inflight, image)
		c.mu.Unlock()
		close(done)
		return st
	}
}

func (c *imagePresenceCache) ttlFor(st imageState) time.Duration {
	if st == imageUnknown {
		return unknownTTL
	}
	return c.ttl
}

// dockerImageState asks `docker image inspect`, the same presence check
// executor.PullImage makes before deciding whether to pull -- but never pulls.
//
// Only answers that clearly mean "no Docker" count as unavailable. Everything
// else that is not "present" used to, so Podman's "image not known" and a
// Docker Desktop still starting (slower than the probe's timeout) both greyed
// out the Run button with "Docker is not running" for 30 s.
func dockerImageState(ctx context.Context, image string) imageState {
	out, err := exec.CommandContext(ctx, "docker", "image", "inspect", image).CombinedOutput()
	return classifyInspect(err, string(out), ctx.Err())
}

func classifyInspect(err error, out string, ctxErr error) imageState {
	if err == nil {
		return imagePresent
	}
	if ctxErr != nil {
		return imageUnknown
	}
	o := strings.ToLower(out)
	switch {
	case strings.Contains(o, "no such image"), strings.Contains(o, "image not known"):
		return imageAbsent
	case errors.Is(err, exec.ErrNotFound),
		strings.Contains(o, "cannot connect to the docker daemon"),
		strings.Contains(o, "is the docker daemon running"),
		strings.Contains(o, "error during connect"),
		strings.Contains(o, "cannot connect to podman"):
		return dockerUnavailable
	default:
		return imageUnknown
	}
}

// executorReadiness is the GET /executors "status" field (C3): whether the
// coding-agent image is present, whether its key is set, and the one sentence
// a client shows instead of guessing when a run cannot start.
type executorReadiness struct {
	Image        string `json:"image"`
	ImagePresent bool   `json:"image_present"`
	// ImageState says why ImagePresent is false: "absent", "unknown" (Docker
	// answered slowly or unexpectedly) or "docker_unavailable"; "present"
	// otherwise. Empty for executors with no image.
	ImageState string `json:"image_state,omitempty"`
	KeyEnv     string `json:"key_env"`
	KeySet     bool   `json:"key_set"`
	// Problem is empty when a run can start. It is only ever computed for
	// hermes/omp; internal/container are always ready.
	Problem string `json:"problem,omitempty"`
	// Note is information that does not block a run, such as an image the
	// first run will download.
	Note string `json:"note,omitempty"`
	// LastSmoke is the project's newest smoke test, for the selected
	// executor only.
	LastSmoke *smokeResult `json:"last_smoke,omitempty"`
}

// executorStatus computes executorReadiness for one executor kind. selected
// says whether kind is the project's configured executor: only then do the
// configured image and model apply; any other row describes that kind's
// defaults.
//
// The provider is resolved exactly as Execute resolves it
// (workflow.ImplementerProvider), so the Build page's "can this run" never
// disagrees with what Execute then does.
func (r *Runtime) executorStatus(pr *projectRuntime, kind string, selected bool) executorReadiness {
	// An unset kind (auto) is judged as whatever it resolves to right now:
	// hermes when it would run hermes, ready-as-placeholder otherwise -- the
	// fallback is a warning (executorResolution), not a reason to block.
	if kind == string(config.ExecutorAuto) {
		res := r.executorResolution(context.Background(), pr)
		if res.Resolved != string(config.ExecutorHermes) {
			return executorReadiness{ImagePresent: true, KeySet: true}
		}
		kind = res.Resolved
	}
	if kind == string(config.ExecutorOpenHands) {
		return r.openHandsStatus(pr, selected)
	}
	if kind != string(config.ExecutorHermes) && kind != string(config.ExecutorOMP) && kind != string(config.ExecutorACP) {
		return executorReadiness{ImagePresent: true, KeySet: true}
	}
	image := ""
	if selected {
		image = pr.cfg.Harness.Executor.Image
	}
	if image == "" {
		image = executor.DefaultAgentImage(kind)
	}
	st := executorReadiness{Image: image}
	modelHint := workflow.ImplementerModelSpec(pr.cfg.Harness, pr.registry)
	switch {
	case image == "" && kind == string(config.ExecutorACP):
		st.Problem = fmt.Sprintf("acp has no default image; run: idea setup executor --kind acp --image <image> --acp-command <argv> --model %s --yes", modelHint)
	case kind == string(config.ExecutorACP) && selected && len(pr.cfg.Harness.Executor.ACP.Command) == 0:
		st.Problem = fmt.Sprintf("acp needs executor.acp.command (the agent's argv inside %s); run: idea setup executor --kind acp --image %s --acp-command <argv> --yes", image, image)
	case image == "":
		st.Problem = fmt.Sprintf("%s has no default image; run: idea setup executor --kind %s --image <image> --model %s --yes",
			kind, kind, modelHint)
	default:
		ims := r.images.state(image)
		st.ImageState = map[imageState]string{imagePresent: "present", imageAbsent: "absent",
			imageUnknown: "unknown", dockerUnavailable: "docker_unavailable"}[ims]
		switch ims {
		case imagePresent:
			st.ImagePresent = true
		case dockerUnavailable:
			st.Problem = "Docker is not running or not installed; the coding agent runs in a Docker container. Start Docker and try again."
		case imageUnknown:
			st.Note = "Could not check the image just now (Docker answered slowly or unexpectedly); the run will report any problem."
		case imageAbsent:
			st.Note = fmt.Sprintf("Image %s is not pulled yet; the first run downloads it, which can take several minutes. "+
				"To pull it now: idea setup executor --kind %s --model %s --yes", image, kind, modelHint)
		}
	}

	provider, err := workflow.ImplementerProvider(pr.cfg.Harness, pr.registry)
	if err != nil {
		if st.Problem == "" {
			st.Problem = strings.TrimPrefix(err.Error(), "executor: ")
		}
		return st
	}
	st.KeyEnv = provider.KeyEnv
	st.KeySet = provider.KeyEnv == "" || lookupEnv(provider.KeyEnv, pr.dotEnv) != ""
	if st.Problem == "" && !st.KeySet {
		st.Problem = fmt.Sprintf(
			"%s is not set in the daemon's environment or the project's .env; set it, then restart the daemon with idea daemon stop (the next command starts it again).",
			provider.KeyEnv)
	}
	// Known-incompatible / untested model, same table `idea executors setup`
	// and Execute's preflight check (docs/agents.md, "Known executor/model
	// compatibility"): a known-bad pairing blocks the Build page's run button
	// exactly as it would block `idea run`; an untested one is a Note, same
	// severity as "image not pulled yet" -- informational, not blocking.
	if st.Problem == "" && modelHint != "" {
		if compat := executor.CheckCompat(kind, modelHint, pr.cfg.Harness.Executor.ACP.Command); compat.Message != "" {
			if compat.Blocked {
				st.Problem = compat.Message
			} else if st.Note == "" {
				st.Note = compat.Message
			}
		}
	}
	return st
}

// openHandsStatus is executorStatus for kind openhands. There is no image and
// no Docker; what blocks a run is a missing or unsafe server URL, or a
// provider key that is to be sent and is set nowhere. KeyEnv/KeySet describe
// the server's session key. Reachability is not probed here -- this answers
// on every Build page poll -- `idea doctor` and `idea executors setup` do.
func (r *Runtime) openHandsStatus(pr *projectRuntime, selected bool) executorReadiness {
	oh := pr.cfg.Harness.Executor.OpenHands
	st := executorReadiness{ImagePresent: true, KeyEnv: oh.EffectiveAPIKeyEnv()}
	st.KeySet = lookupEnv(st.KeyEnv, pr.dotEnv) != ""
	if !selected {
		return st
	}
	switch {
	case oh.URL == "":
		st.Problem = "openhands needs executor.openhands.url, the Agent Server to run on; run: idea setup executor --kind openhands --url <agent-server-url> --yes"
		return st
	case config.ValidateOpenHandsURL(oh.URL) != nil:
		st.Problem = config.ValidateOpenHandsURL(oh.URL).Error()
		return st
	case oh.EffectiveAgent() == "acp" && len(oh.ACPCommand) == 0:
		st.Problem = "openhands agent acp needs executor.openhands.acp_command, the ACP agent's argv on the server"
		return st
	}
	if !st.KeySet {
		st.Note = fmt.Sprintf("%s (the Agent Server's session key) is not set; that only works against a server started without one", st.KeyEnv)
	}
	if !oh.WithholdProviderKey {
		if provider, err := workflow.ImplementerProvider(pr.cfg.Harness, pr.registry); err != nil {
			st.Problem = strings.TrimPrefix(err.Error(), "executor: ")
		} else if provider.KeyEnv != "" && lookupEnv(provider.KeyEnv, pr.dotEnv) == "" {
			st.Problem = fmt.Sprintf("%s is not set in the daemon's environment or the project's .env, and openhands sends it to the Agent Server; "+
				"set it and restart the daemon with idea daemon stop, or set executor.openhands.withhold_provider_key: true if the server has its own.", provider.KeyEnv)
		}
	}
	if modelHint := workflow.ImplementerModelSpec(pr.cfg.Harness, pr.registry); st.Problem == "" && modelHint != "" {
		if compat := executor.CheckModelCompat(string(config.ExecutorOpenHands), modelHint); compat.Message != "" {
			if compat.Blocked {
				st.Problem = compat.Message
			} else if st.Note == "" {
				st.Note = compat.Message
			}
		}
	}
	return st
}

// executorResolution is which executor a run of this project would use right
// now, and why -- the same answer Execute reaches (workflow.ResolveExecutor),
// with the daemon's own key lookup.
func (r *Runtime) executorResolution(ctx context.Context, pr *projectRuntime) workflow.ExecutorResolution {
	dotEnv := pr.dotEnv
	return workflow.ResolveExecutor(ctx, pr.cfg.Harness, pr.registry, func(name string) string { return lookupEnv(name, dotEnv) })
}
