package cli

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// No test in this package may reach a real Docker daemon through doctor: the
// default answer is a reachable but empty Docker (it answers `info`, has no
// images), and a test that wants more -- or none -- swaps in dockerFake.
func init() {
	dockerRunner = func(_ context.Context, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "info" {
			return "x86_64\n", nil
		}
		return "", errors.New("docker: no such image")
	}
}

type dockerFake struct {
	arch    string            // docker info Architecture
	images  map[string]string // local image -> "os/arch"
	df      string            // df -P / output
	dfErr   error
	calls   []string
	noDaemo bool
}

func (f *dockerFake) install(t *testing.T) {
	t.Helper()
	old := dockerRunner
	t.Cleanup(func() { dockerRunner = old })
	dockerRunner = func(_ context.Context, args ...string) (string, error) {
		f.calls = append(f.calls, strings.Join(args, " "))
		if f.noDaemo {
			return "", errors.New("cannot connect to the docker daemon")
		}
		switch args[0] {
		case "info":
			return f.arch + "\n", nil
		case "image":
			if args[1] == "ls" {
				var b strings.Builder
				for img := range f.images {
					b.WriteString(img + "\n")
				}
				return b.String(), nil
			}
			plat, ok := f.images[args[len(args)-1]]
			if !ok {
				return "Error: No such image", errors.New("exit 1")
			}
			return plat + "\n", nil
		case "run":
			return f.df, f.dfErr
		}
		return "", errors.New("unexpected docker call")
	}
}

func dfOut(availGB, usedPct int) string {
	return "Filesystem 1024-blocks Used Available Capacity Mounted on\n" +
		"overlay 121634816 100000000 " + strconv.Itoa(availGB*1024*1024) + " " + strconv.Itoa(usedPct) + "% /\n"
}

func runDoctorDocker(t *testing.T, imageCfg string) string {
	t.Helper()
	var cfg config.Config
	cfg.Harness.Check.Image = imageCfg
	var out bytes.Buffer
	doctorDocker(cfg, nil, t.TempDir(), &out)
	return out.String()
}

func TestDoctorDockerLowDiskWarns(t *testing.T) {
	for name, df := range map[string]string{
		"under 5 GB free": dfOut(3, 80),
		"95% used":        dfOut(20, 95),
	} {
		t.Run(name, func(t *testing.T) {
			f := &dockerFake{arch: "aarch64", images: map[string]string{"golang:1.25": "linux/arm64"}, df: df}
			f.install(t)
			got := runDoctorDocker(t, "golang:1.25")
			for _, want := range []string{"docker disk", "cannot start", "docker builder prune", "docker image prune"} {
				if !strings.Contains(got, want) {
					t.Errorf("missing %q in:\n%s", want, got)
				}
			}
		})
	}
}

func TestDoctorDockerNoSpaceStartingTheProbeWarns(t *testing.T) {
	f := &dockerFake{arch: "aarch64", images: map[string]string{"golang:1.25": "linux/arm64"},
		df: "docker: Error response from daemon: no space left on device", dfErr: errors.New("exit 125")}
	f.install(t)
	if got := runDoctorDocker(t, "golang:1.25"); !strings.Contains(got, "no space left on device") {
		t.Errorf("want a disk warning, got:\n%s", got)
	}
}

func TestDoctorDockerEnoughDiskIsSilent(t *testing.T) {
	f := &dockerFake{arch: "aarch64", images: map[string]string{"golang:1.25": "linux/arm64"}, df: dfOut(40, 60)}
	f.install(t)
	if got := runDoctorDocker(t, "golang:1.25"); got != "" {
		t.Errorf("want no output, got:\n%s", got)
	}
}

func TestDoctorDockerArchMismatchWarns(t *testing.T) {
	f := &dockerFake{arch: "aarch64", images: map[string]string{"golang:1.25": "linux/amd64"}, df: dfOut(40, 60)}
	f.install(t)
	got := runDoctorDocker(t, "golang:1.25")
	for _, want := range []string{"golang:1.25 is amd64", "emulation", "docker pull --platform linux/arm64 golang:1.25", "check.image"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestDoctorDockerMatchingArchIsSilent(t *testing.T) {
	f := &dockerFake{arch: "x86_64", images: map[string]string{"golang:1.25": "linux/amd64"}, df: dfOut(40, 60)}
	f.install(t)
	if got := runDoctorDocker(t, "golang:1.25"); got != "" {
		t.Errorf("want no output, got:\n%s", got)
	}
}

func TestDoctorDockerImageNotPulledIsSilentAndNeverPulls(t *testing.T) {
	f := &dockerFake{arch: "aarch64", images: map[string]string{"other:1": "linux/amd64"}, df: dfOut(40, 60)}
	f.install(t)
	if got := runDoctorDocker(t, "golang:1.25"); got != "" {
		t.Errorf("want no output, got:\n%s", got)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "pull") || strings.Contains(c, "prune") {
			t.Errorf("doctor ran %q", c)
		}
	}
}

func TestDoctorDockerUnavailableSkips(t *testing.T) {
	f := &dockerFake{noDaemo: true}
	f.install(t)
	got := runDoctorDocker(t, "golang:1.25")
	if !strings.Contains(got, "docker") || !strings.Contains(got, "unavailable") || strings.Contains(got, "docker disk") {
		t.Errorf("want only the skip line, got:\n%s", got)
	}
	if len(f.calls) != 1 {
		t.Errorf("want one probe, got %v", f.calls)
	}
}

// The disk probe never pulls and never runs under emulation: it uses a local
// image built for the daemon's architecture, with --pull never and that
// platform. A foreign-architecture image is never the probe.
func TestDoctorDockerProbeNeverPullsAndMatchesArch(t *testing.T) {
	f := &dockerFake{arch: "aarch64", images: map[string]string{"amd:1": "linux/amd64", "arm:1": "linux/arm64"}, df: dfOut(2, 98)}
	f.install(t)
	got := runDoctorDocker(t, "golang:1.25") // not pulled: fall back to a local image
	if !strings.Contains(got, "docker disk") {
		t.Fatalf("want the low-disk warning, got:\n%s", got)
	}
	var run string
	for _, c := range f.calls {
		if strings.HasPrefix(c, "run ") {
			run = c
		}
	}
	for _, want := range []string{"--pull never", "--platform linux/arm64", " arm:1 "} {
		if !strings.Contains(run, want) {
			t.Fatalf("probe %q lacks %q", run, want)
		}
	}
	// Only foreign-architecture images: no probe at all.
	f = &dockerFake{arch: "aarch64", images: map[string]string{"amd:1": "linux/amd64"}, df: dfOut(2, 98)}
	f.install(t)
	if got := runDoctorDocker(t, "golang:1.25"); got != "" {
		t.Fatalf("probed with a foreign-architecture image:\n%s", got)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "run ") {
			t.Fatalf("ran %q", c)
		}
	}
}

func TestNormalizeArch32BitARM(t *testing.T) {
	if normalizeArch("armv7l") != "arm" || archMismatch("x", "linux/arm", normalizeArch("armv7l")) != "" {
		t.Fatal("armv7l daemon with an arm image must not warn")
	}
}
