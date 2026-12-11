package deps

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/snowarch/inir-cli/internal/buildinfo"
)

const gsrRepository = "https://repo.dec05eba.com/gpu-screen-recorder"
const gsrMinimum = "5.13.8"

var gsrVersionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
var gsrVersionPrefix = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+`)
var gsrCommitRE = regexp.MustCompile(`^[a-f0-9]{40}$`)

func compatibleGSR(version string) bool {
	version = gsrVersionPrefix.FindString(strings.TrimSpace(version))
	return version != "" && !buildinfo.Newer(gsrMinimum, version)
}

type gsrRunner struct {
	run     func(name string, args ...string) error
	output  func(name string, args ...string) (string, error)
	install func(args ...string) error
}

// The source is compiled without root privileges, at the payload's verified
// upstream revision. The sole elevated steps install fixed binary names into
// the system bin directory and attach the upstream KMS capability there.
func buildGSR(r gsrRunner, temp, version, commit string) error {
	if !gsrVersionRE.MatchString(version) || !compatibleGSR(version) || !gsrCommitRE.MatchString(commit) {
		return fmt.Errorf("invalid GPU Screen Recorder version or commit")
	}
	src, build := filepath.Join(temp, "src"), filepath.Join(temp, "build")
	if err := r.run("git", "clone", "--depth", "1", "--branch", version, gsrRepository, src); err != nil {
		return err
	}
	actual, err := r.output("git", "-C", src, "rev-parse", "HEAD")
	if err != nil || strings.TrimSpace(actual) != commit {
		return fmt.Errorf("GPU Screen Recorder upstream revision does not match pin %s", commit)
	}
	if err := r.run("meson", "setup", build, src, "--prefix", "/usr/local", "--buildtype", "release", "-Dsystemd=false", "-Dcapabilities=false", "-Dnvidia_suspend_fix=false", "-Dffmpeg_static=false"); err != nil {
		return err
	}
	if err := r.run("meson", "compile", "-C", build); err != nil {
		return err
	}
	for _, name := range []string{"gpu-screen-recorder", "gsr-cli", "gsr-kms-server"} {
		info, err := os.Lstat(filepath.Join(build, name))
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return fmt.Errorf("missing or invalid GPU Screen Recorder build artifact: %s", name)
		}
	}
	actual, err = r.output(filepath.Join(build, "gpu-screen-recorder"), "--version")
	if err != nil || strings.TrimSpace(actual) != version {
		return fmt.Errorf("GPU Screen Recorder build version does not match pin %s", version)
	}
	for _, args := range [][]string{
		{"install", "-d", "-o", "root", "-g", "root", "-m0755", "/usr/local/bin"},
		{"install", "-o", "root", "-g", "root", "-m0755", filepath.Join(build, "gsr-kms-server"), "/usr/local/bin/gsr-kms-server"},
		{"setcap", "cap_sys_admin+ep", "/usr/local/bin/gsr-kms-server"},
		{"install", "-o", "root", "-g", "root", "-m0755", filepath.Join(build, "gsr-cli"), filepath.Join(build, "gpu-screen-recorder"), "/usr/local/bin/"},
	} {
		if err := r.install(args...); err != nil {
			return err
		}
	}
	actual, err = r.output("gpu-screen-recorder", "--version")
	if err != nil || !compatibleGSR(actual) {
		return fmt.Errorf("installed GPU Screen Recorder is unavailable or incompatible")
	}
	return nil
}

// GSRCommand is the capability boundary for the source fallback shared by
// Void, Fedora, Debian and AerynOS. Setup still chooses the distro packages.
func GSRCommand(ctx context.Context, args []string, in *os.File, out, errOut io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(out, "gsr-source-v1")
		return 0
	}
	if len(args) == 1 && args[0] == "check" {
		data, err := exec.CommandContext(ctx, "gpu-screen-recorder", "--version").Output()
		if err == nil && compatibleGSR(string(data)) {
			return 0
		}
		return 1
	}
	if len(args) != 3 || args[0] != "build" || !gsrVersionRE.MatchString(args[1]) || !gsrCommitRE.MatchString(args[2]) {
		fmt.Fprintln(errOut, "gsr-source: expected check or build VERSION COMMIT")
		return 2
	}
	if os.Getenv("SKIP_ALLDEPS") == "true" {
		fmt.Fprintln(errOut, "gsr-source: skipped with --skip-deps")
		return 1
	}
	temp, err := os.MkdirTemp("", "inir-gsr-build.")
	if err == nil {
		defer os.RemoveAll(temp)
		fmt.Fprintf(out, "Building GPU Screen Recorder %s from its pinned upstream revision\n", args[1])
		err = buildGSR(gsrRunner{
			run: func(name string, argv ...string) error {
				cmd := exec.CommandContext(ctx, name, argv...)
				cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, errOut
				return cmd.Run()
			},
			output: func(name string, argv ...string) (string, error) {
				cmd := exec.CommandContext(ctx, name, argv...)
				cmd.Stderr = errOut
				data, err := cmd.Output()
				return string(data), err
			},
			install: func(argv ...string) error {
				if code := runProviderPrivileged(ctx, "auto", argv, in, out, errOut); code != 0 {
					return fmt.Errorf("GPU Screen Recorder install step %s failed (exit %d)", argv[0], code)
				}
				return nil
			},
		}, temp, args[1], args[2])
	}
	if err != nil {
		fmt.Fprintln(errOut, "gsr-source:", err)
		return 1
	}
	return 0
}
