package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/executor"
	"github.com/devarispbrown/idea-harness/internal/workflow"
)

// Thresholds for the Docker disk warning. A run needs room for the check
// image's layers and every container's writable layer; below this a container
// start fails with "no space left on device".
const (
	dockerLowFreeBytes = 5 << 30
	dockerHighUsedPct  = 95
	dockerProbeTimeout = 8 * time.Second
)

// dockerRunner runs `docker <args>` and returns its combined output. It is a
// variable so tests answer for Docker without a daemon.
var dockerRunner = func(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	return string(out), err
}

const (
	diskImpact = "Check containers and agent containers cannot start when it is full."
	diskFix    = "Free space with `docker builder prune` or `docker image prune` (doctor never runs them)."
)

// doctorDocker runs two best-effort environment checks, both warnings that
// never fail doctor: the free space where Docker keeps images and containers,
// and whether the project's check image matches the daemon's architecture.
//
// It never pulls and never prunes. With Docker missing or not answering it
// says so once and stops.
func doctorDocker(cfg config.Config, cfgErr error, root string, stdout io.Writer) (unavailable bool) {
	ctx, cancel := context.WithTimeout(context.Background(), dockerProbeTimeout)
	defer cancel()

	info, err := dockerRunner(ctx, "info", "--format", "{{.Architecture}}")
	if err != nil {
		if dockerRequired(cfg, cfgErr) {
			fmt.Fprintln(stdout, errText("✗ docker")+" "+muted("unavailable — this project's executor or checks run in containers, so a run cannot start. Start Docker, then re-run doctor."))
		} else {
			fmt.Fprintln(stdout, warn("• docker")+" "+muted("unavailable — fine for planning-only work; a build/test check or coding agent run needs it"))
		}
		return true
	}
	defer doctorAgentToolchain(cfg, cfgErr, root, stdout)
	daemonArch := normalizeArch(info)

	image := ""
	if cfgErr == nil {
		image = cfg.Harness.Check.Image
		if image == "" {
			image, _ = workflow.DetectToolchainImage(root)
		}
	}
	present := image != "" && imageIsLocal(ctx, image)

	// Architecture: only for an image that is already pulled.
	imageMatches := false
	if present && daemonArch != "" {
		if out, err := dockerRunner(ctx, "image", "inspect", "--format", "{{.Os}}/{{.Architecture}}", image); err == nil {
			msg := archMismatch(image, strings.TrimSpace(out), daemonArch)
			if msg != "" {
				fmt.Fprintln(stdout, warn("• docker image: ")+msg)
			}
			imageMatches = msg == ""
		}
	}

	// Disk: a local image built for the daemon's architecture will do. Run
	// with --pull never and that platform, so the probe never pulls a layer
	// and never runs under emulation.
	if daemonArch == "" {
		return
	}
	probe := ""
	if imageMatches {
		probe = image
	} else if out, err := dockerRunner(ctx, "image", "ls", "--format", "{{.Repository}}:{{.Tag}}"); err == nil {
		tried := 0
		for _, l := range strings.Fields(out) {
			if strings.Contains(l, "<none>") {
				continue
			}
			if tried++; tried > 5 {
				break
			}
			if ins, err := dockerRunner(ctx, "image", "inspect", "--format", "{{.Os}}/{{.Architecture}}", l); err == nil &&
				archMismatch(l, strings.TrimSpace(ins), daemonArch) == "" {
				probe = l
				break
			}
		}
	}
	if probe == "" {
		return
	}
	out, err := dockerRunner(ctx, "run", "--rm", "--pull", "never", "--platform", "linux/"+daemonArch,
		"--network", "none", "--entrypoint", "df", probe, "-P", "/")
	if err != nil {
		if strings.Contains(strings.ToLower(out), "no space left on device") {
			fmt.Fprintln(stdout, warn("• docker disk: ")+"Docker has no space left on device. "+diskImpact+" "+diskFix)
		}
		return
	}
	free, usedPct, ok := parseDF(out)
	if !ok {
		return
	}
	if free < dockerLowFreeBytes || usedPct >= dockerHighUsedPct {
		lead := "only "
		if free >= dockerLowFreeBytes {
			lead = ""
		}
		fmt.Fprintln(stdout, warn("• docker disk: ")+fmt.Sprintf("%s%.1f GB free (%d%% used) where Docker keeps images and containers. ",
			lead, float64(free)/(1<<30), usedPct)+diskImpact+" "+diskFix)
	}
	return false
}

// imageIsLocal reports whether image is already pulled.
func imageIsLocal(ctx context.Context, image string) bool {
	_, err := dockerRunner(ctx, "image", "inspect", "--format", "{{.Id}}", image)
	return err == nil
}

// normalizeArch maps `docker info` architecture names (x86_64, aarch64) to
// the GOARCH names images report (amd64, arm64).
func normalizeArch(s string) string {
	switch a := strings.ToLower(strings.TrimSpace(s)); a {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	case "armv7l", "armv7", "armv6l", "armhf", "arm":
		return "arm"
	default:
		return a
	}
}

// archMismatch returns the warning text when inspected ("os/arch") differs
// from the daemon's architecture, else "".
func archMismatch(image, inspected, daemonArch string) string {
	_, arch, ok := strings.Cut(inspected, "/")
	arch = normalizeArch(arch)
	if !ok || arch == "" || arch == daemonArch {
		return ""
	}
	return fmt.Sprintf("%s is %s but Docker runs %s, so builds, tests and verify commands run under emulation and are much slower. "+
		"Fix: `docker pull --platform linux/%s %s`, or pin check.image to an image built for %s.",
		image, arch, daemonArch, daemonArch, image, daemonArch)
}

// parseDF reads `df -P /`: free bytes and the used percentage of the last
// line. POSIX output is in 1024-byte blocks.
func parseDF(out string) (free int64, usedPct int, ok bool) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 2 {
		return 0, 0, false
	}
	f := strings.Fields(lines[len(lines)-1])
	if len(f) < 5 {
		return 0, 0, false
	}
	avail, err := strconv.ParseInt(f[3], 10, 64)
	if err != nil {
		return 0, 0, false
	}
	pct, err := strconv.Atoi(strings.TrimSuffix(f[4], "%"))
	if err != nil {
		return 0, 0, false
	}
	return avail * 1024, pct, true
}

// doctorAgentToolchain warns when the project plainly needs a toolchain (a
// go.mod) and the coding agent's image, which is already pulled, has none.
//
// The pinned Hermes image carries no project toolchain, so an agent working on
// a Go module writes code it cannot compile or test, and the run burns its
// rounds on that. One `docker run … command -v go` against a local image,
// never pulling, answers it reliably. Go only: it is the one marker with a
// single unambiguous binary to look for. Warning only; it never fails doctor.
func doctorAgentToolchain(cfg config.Config, cfgErr error, root string, stdout io.Writer) {
	if cfgErr != nil {
		return
	}
	// Its own deadline: the caller's is shared with the disk probe, which may
	// already have spent it.
	ctx, cancel := context.WithTimeout(context.Background(), dockerProbeTimeout)
	defer cancel()
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return
	}
	kind := cfg.Harness.Executor.Kind
	image := cfg.Harness.Executor.Image
	switch kind {
	case config.ExecutorHermes, config.ExecutorOMP, config.ExecutorACP:
		if image == "" {
			image = executor.DefaultAgentImage(string(kind))
		}
	default:
		return // auto, internal, container, openhands: no agent image to inspect
	}
	if image == "" || !imageIsLocal(ctx, image) {
		return
	}
	_, err := dockerRunner(ctx, "run", "--rm", "--pull", "never", "--network", "none",
		"--entrypoint", "sh", image, "-c", "command -v go")
	if err == nil {
		return
	}
	// Only `command -v` itself saying no (exit 1) or the shell not finding it
	// (127) means "no go". A timeout, a missing sh, or Docker failing says
	// nothing about the toolchain.
	var ee *exec.ExitError
	if ctx.Err() != nil || !errors.As(err, &ee) || (ee.ExitCode() != 1 && ee.ExitCode() != 127) {
		fmt.Fprintln(stdout, muted("• agent toolchain: could not check whether "+image+" has `go`"))
		return
	}
	fmt.Fprintln(stdout, warn("• agent toolchain: ")+"this project has a go.mod, but the coding agent's image "+code(image)+
		" has no `go`, so the agent cannot compile or test its own code. Build an image with Go added and set executor.image to it; see docs/agents.md, \"Adding a toolchain to the agent image\".")
}

// dockerRequired reports whether this project's configuration needs Docker to
// run at all: a containerised coding agent (hermes, omp, acp, container), an
// autopilot run, or a configured check sandbox. With none of those -- planning
// only, the placeholder executor, `auto` which falls back with its own loud
// warning -- Docker being down is a warning, not a failure.
func dockerRequired(cfg config.Config, cfgErr error) bool {
	if cfgErr != nil {
		return false
	}
	h := cfg.Harness
	switch h.Executor.Kind {
	case config.ExecutorHermes, config.ExecutorOMP, config.ExecutorACP, config.ExecutorContainer:
		return true
	}
	return h.Autopilot.Enabled || h.Check.Image != "" || h.BuildCmd != "" || h.TestCmd != ""
}
