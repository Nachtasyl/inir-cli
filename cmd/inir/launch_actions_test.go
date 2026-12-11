package main

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/snowarch/inir-cli/internal/session"
)

func TestApplicationEnvironment(t *testing.T) {
	env := session.NewEnv([]string{
		"PATH=/shell/bin:/usr/bin", "DISPLAY=:0", "WAYLAND_DISPLAY=wayland-0",
		"QT_SCALE_FACTOR=2", "MALLOC_CONF=narenas:2", "mesa_glthread=false",
		"INIR_CLI=/tmp/inir", "INIR_SHELL_GPU_POLICY_VARS=DRI_PRIME __GL_SYNC_TO_VBLANK",
		"DRI_PRIME=1", "__GL_SYNC_TO_VBLANK=1", "QT_QPA_PLATFORMTHEME=qt6ct",
	})
	got := applicationEnvironment(env, map[string]string{
		"PATH": "/manager/bin:/usr/bin", "DISPLAY": ":7", "WAYLAND_DISPLAY": "wayland-7",
		"NIRI_SOCKET": "/run/niri.sock", "mesa_glthread": "true", "DRI_PRIME": "0",
		"QT_QPA_PLATFORM": "wayland", "QT_QPA_PLATFORMTHEME": "kde", "QT_PLUGIN_PATH": "/manager/qt",
	})
	for _, key := range []string{"QT_SCALE_FACTOR", "MALLOC_CONF", "INIR_CLI", "INIR_SHELL_GPU_POLICY_VARS", "__GL_SYNC_TO_VBLANK"} {
		if got.Has(key) {
			t.Fatalf("%s leaked", key)
		}
	}
	for k, v := range map[string]string{
		"PATH": "/manager/bin:/usr/bin:/shell/bin", "DISPLAY": ":7", "WAYLAND_DISPLAY": "wayland-7",
		"NIRI_SOCKET": "/run/niri.sock", "mesa_glthread": "true", "DRI_PRIME": "0",
		"QT_QPA_PLATFORM": "wayland", "QT_QPA_PLATFORMTHEME": "qt6ct", "QT_PLUGIN_PATH": "/manager/qt",
		"_JAVA_AWT_WM_NONREPARENTING": "1",
	} {
		if got[k] != v {
			t.Errorf("%s: got %q want %q", k, got[k], v)
		}
	}
}
func TestPowerCommand(t *testing.T) {
	if got := powerCommand(true, []string{"reboot", "--firmware-setup"}); !reflect.DeepEqual(got, []string{"systemctl", "reboot", "--firmware-setup", "-i"}) {
		t.Fatal(got)
	}
	if got := powerCommand(false, []string{"suspend"}); !reflect.DeepEqual(got, []string{"loginctl", "--ignore-inhibitors", "suspend"}) {
		t.Fatal(got)
	}
	if powerCommand(true, []string{"start", "other.service"}) != nil {
		t.Fatal("non-power command accepted")
	}
}
func TestDirectoryDesktop(t *testing.T) {
	exists := func(p string) bool { return p == "/usr/share/applications/thunar.desktop" }
	for _, item := range []struct{ current, want string }{
		{"kitty-open.desktop", "thunar"}, {"", "thunar"}, {"org.gnome.Nautilus.desktop", "org.gnome.Nautilus"},
	} {
		if got := directoryDesktopID(item.current, exists); got != item.want {
			t.Fatalf("%s: %s", item.current, got)
		}
	}
}

func TestLaunchAppChild(t *testing.T) {
	if os.Getenv("INIR_TEST_LAUNCH_CHILD") != "1" {
		return
	}
	os.Exit(runLaunchApp(os.Args[3:]))
}

func TestNativeLaunchScope(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	run := filepath.Join(dir, "run")
	work := filepath.Join(dir, "work with spaces")
	for _, p := range []string{bin, filepath.Join(run, "systemd"), work} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	listener, err := net.Listen("unix", filepath.Join(run, "systemd/private"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("systemctl", `[ "$*" = "--user show-environment" ] || exit 1
printf '%s\n' PATH=/manager/bin DISPLAY=:7 QT_QPA_PLATFORM=wayland mesa_glthread=true`)
	write("systemd-run", `printf '%s\n' "$@" > "$SCOPE_LOG"
while [ "$1" != -- ]; do shift; done
shift
exec "$@"`)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("XDG_RUNTIME_DIR", run)
	t.Setenv("INIR_TEST_LAUNCH_CHILD", "1")
	t.Setenv("SCOPE_LOG", filepath.Join(dir, "scope"))
	t.Setenv("DISPLAY", ":0")
	t.Setenv("QT_SCALE_FACTOR", "2")
	t.Setenv("MALLOC_CONF", "narenas:2")
	t.Setenv("mesa_glthread", "false")
	t.Setenv("QT_QPA_PLATFORM", "wayland")
	cmd := exec.Command(os.Args[0], "-test.run=^TestLaunchAppChild$", "--", "Scope fixture", work, "/usr/bin/env")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("launch: %s %v", out, err)
	}
	env := session.NewEnv(strings.Split(string(out), "\n"))
	for _, key := range []string{"QT_SCALE_FACTOR", "MALLOC_CONF"} {
		if env.Has(key) {
			t.Fatalf("leaked %s", key)
		}
	}
	if env["DISPLAY"] != ":7" || env["mesa_glthread"] != "true" || env["PWD"] != work || !strings.HasPrefix(env["PATH"], "/manager/bin:") {
		t.Fatalf("wrong environment: %v", env)
	}
	scope, err := os.ReadFile(filepath.Join(dir, "scope"))
	if err != nil || !strings.Contains(string(scope), "--scope\n") || !strings.Contains(string(scope), "--description=Scope fixture\n") {
		t.Fatalf("scope %q: %v", scope, err)
	}
}
