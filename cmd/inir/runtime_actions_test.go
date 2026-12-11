package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Run the same entry points as main in a subprocess, so exec and stdout
// contracts are tested without launching the user's programs or keyring.
func TestRuntimeActionChild(t *testing.T) {
	if os.Getenv("INIR_TEST_RUNTIME_CHILD") != "1" {
		return
	}
	args := os.Args[3:]
	switch args[0] {
	case "__set-avatar":
		os.Exit(runSetAvatar(args[1:]))
	case "__keyring-lookup":
		os.Exit(runKeyringLookup())
	case "__keyring-unlock":
		os.Exit(runKeyringUnlock())
	case "__record-voice":
		os.Exit(runVoiceRecord(args[1:]))
	case "__yt-dlp":
		os.Exit(runYtDlp(args[1:]))
	case "__launch-privileged-gui":
		os.Exit(runPrivilegedGUI(args[1:]))
	}
	os.Exit(99)
}

func TestNativeRuntimeActions(t *testing.T) {
	d := t.TempDir()
	bin := filepath.Join(d, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("INIR_TEST_RUNTIME_CHILD", "1")
	t.Setenv("HOME", d)
	t.Setenv("USER", "fixture")
	t.Setenv("XDG_CACHE_HOME", filepath.Join(d, "cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(d, "data"))
	t.Setenv("TMPDIR", d)
	t.Setenv("CALLS", filepath.Join(d, "calls"))
	write := func(path, data string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	stub := func(name, body string) {
		t.Helper()
		write(filepath.Join(bin, name), "#!/bin/sh\n"+body+"\n", 0700)
	}
	run := func(want int, args ...string) string {
		t.Helper()
		cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestRuntimeActionChild$", "--"}, args...)...)
		out, err := cmd.Output()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if code != want {
			t.Fatalf("%v: exit %d, expected %d: %s", args, code, want, out)
		}
		return string(out)
	}
	stub("busctl", `case "$6" in
FindUserByName) printf 'o "/org/freedesktop/Accounts/User1000"\n';;
SetIconFile) printf '%s' "$8" > "$CALLS";;
*) printf 'b %s\n' "$FIXTURE_LOCKED";;
esac`)
	avatar := filepath.Join(d, "avatar with spaces.png")
	write(avatar, "fixture", 0600)
	if got := run(0, "__set-avatar", "--check", avatar); got != "/org/freedesktop/Accounts/User1000\n" {
		t.Fatal(got)
	}
	run(0, "__set-avatar", avatar)
	if got, _ := os.ReadFile(os.Getenv("CALLS")); string(got) != avatar {
		t.Fatalf("avatar argument changed: %q", got)
	}
	stub("magick", `for last do :; done
printf 'converted png' > "$last"`)
	webp := filepath.Join(d, "avatar.webp")
	write(webp, "fixture", 0600)
	run(0, "__set-avatar", webp)
	if got, _ := os.ReadFile(os.Getenv("CALLS")); string(got) != filepath.Join(d, "cache", "inir", "avatar.png") {
		t.Fatalf("converted avatar path: %q", got)
	}
	stub("secret-tool", `printf '%s' "$FIXTURE_SECRET"`)
	t.Setenv("FIXTURE_SECRET", "{}")
	if got := run(0, "__keyring-lookup"); got != "{}\n" {
		t.Fatal("lookup protocol changed")
	}
	t.Setenv("FIXTURE_SECRET", "")
	t.Setenv("FIXTURE_LOCKED", "false")
	if got := run(1, "__keyring-lookup"); got != "not found\n" {
		t.Fatal(got)
	}
	t.Setenv("FIXTURE_LOCKED", "true")
	if got := run(2, "__keyring-lookup"); got != "locked\n" {
		t.Fatal(got)
	}
	stub("killall", "exit 0")
	stub("gnome-keyring-daemon", `[ -z "${UNLOCK_PASSWORD:-}" ] || exit 2
[ "$(cat)" = fixture-password ]`)
	t.Setenv("UNLOCK_PASSWORD", "fixture-password")
	run(0, "__keyring-unlock")
	t.Setenv("FIXTURE_LOCKED", "false")
	run(1, "__keyring-unlock")
	stub("pw-record", `for last do :; done
printf 'fixture recording' > "$last"`)
	path := strings.TrimSpace(run(0, "__record-voice", "1"))
	if got, _ := os.ReadFile(path); string(got) != "fixture recording" {
		t.Fatal("voice output missing")
	}
	stub("pw-record", "exit 1")
	run(1, "__record-voice", "1")
	stub("yt-dlp", "printf 'system:%s' \"$1\"")
	if got := run(0, "__yt-dlp", "with spaces"); got != "system:with spaces" {
		t.Fatal(got)
	}
	write(filepath.Join(d, "data", "inir", "yt-dlp", "yt-dlp"), "#!/bin/sh\nprintf 'managed:%s' \"$1\"\n", 0700)
	if got := run(0, "__yt-dlp", "with spaces"); got != "managed:with spaces" {
		t.Fatal(got)
	}
	stub("pkexec", `printf '%s\n' "$@"`)
	stub("fixture-gui", "exit 0")
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	run(1, "__launch-privileged-gui", "fixture-gui")
	t.Setenv("WAYLAND_DISPLAY", "fixture-display")
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(d, "run"))
	got := run(0, "__launch-privileged-gui", "fixture-gui", "argument with spaces")
	if !strings.Contains(got, "WAYLAND_DISPLAY=fixture-display\n") ||
		!strings.HasSuffix(got, filepath.Join(bin, "fixture-gui")+"\nargument with spaces\n") {
		t.Fatal(got)
	}
}
