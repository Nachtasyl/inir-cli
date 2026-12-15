package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
*)
	case "$4" in
	*/aliases/default)
		[ "${FIXTURE_DEFAULT_FAIL:-}" = 1 ] && exit 1
		printf 'b %s\n' "${FIXTURE_DEFAULT_LOCKED:-$FIXTURE_LOCKED}"
		;;
	*/collection/login)
		[ "${FIXTURE_LOGIN_FAIL:-}" = 1 ] && exit 1
		printf 'b %s\n' "$FIXTURE_LOCKED"
		;;
	*) printf 'b %s\n' "$FIXTURE_LOCKED";;
	esac
	;;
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
	t.Setenv("FIXTURE_DEFAULT_LOCKED", "false")
	t.Setenv("FIXTURE_LOGIN_FAIL", "1")
	if got := run(1, "__keyring-lookup"); got != "not found\n" {
		t.Fatalf("expected unlocked default alias without login collection: %q", got)
	}
	t.Setenv("FIXTURE_DEFAULT_LOCKED", "")
	t.Setenv("FIXTURE_LOGIN_FAIL", "")

	unlockLog := filepath.Join(d, "unlock-calls")
	t.Setenv("UNLOCK_LOG", unlockLog)
	stub("killall", `printf 'killall\n' >> "$UNLOCK_LOG"; exit 0`)
	stub("gnome-keyring-daemon", `printf 'daemon\n' >> "$UNLOCK_LOG"
[ -z "${UNLOCK_PASSWORD:-}" ] || exit 2
[ "$(cat)" = fixture-password ]`)
	t.Setenv("UNLOCK_PASSWORD", "fixture-password")
	run(0, "__keyring-unlock")
	if _, err := os.Stat(unlockLog); !os.IsNotExist(err) {
		t.Fatalf("unlock invoked without login.keyring on disk")
	}

	write(filepath.Join(d, "data", "keyrings", "login.keyring"), "", 0600)
	run(0, "__keyring-unlock")
	if got, _ := os.ReadFile(unlockLog); string(got) != "killall\ndaemon\n" {
		t.Fatalf("expected killall+daemon when login.keyring locked, got %q", got)
	}
	_ = os.Remove(unlockLog)
	t.Setenv("FIXTURE_LOCKED", "false")
	run(1, "__keyring-unlock")
	if _, err := os.Stat(unlockLog); !os.IsNotExist(err) {
		t.Fatalf("unlock invoked when login.keyring already unlocked")
	}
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

func TestLoginKeyringExists(t *testing.T) {
	home := t.TempDir()
	xdg := filepath.Join(home, "custom-data")
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", xdg)

	if loginKeyringExists() {
		t.Fatal("expected false when XDG_DATA_HOME login.keyring is missing")
	}

	xdgFile := filepath.Join(xdg, "keyrings", "login.keyring")
	if err := os.MkdirAll(filepath.Dir(xdgFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(xdgFile, []byte("keyring"), 0600); err != nil {
		t.Fatal(err)
	}
	if !loginKeyringExists() {
		t.Fatal("expected true when XDG_DATA_HOME login.keyring exists")
	}

	// Fallback to $HOME/.local/share when XDG_DATA_HOME is unset.
	t.Setenv("XDG_DATA_HOME", "")
	if loginKeyringExists() {
		t.Fatal("expected false when HOME fallback login.keyring is missing")
	}
	homeFile := filepath.Join(home, ".local", "share", "keyrings", "login.keyring")
	if err := os.MkdirAll(filepath.Dir(homeFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(homeFile, []byte("keyring"), 0600); err != nil {
		t.Fatal(err)
	}
	if !loginKeyringExists() {
		t.Fatal("expected true when HOME fallback login.keyring exists")
	}

	// Directories at the keyring path must not count as a keyring file.
	if err := os.Remove(homeFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(homeFile, 0700); err != nil {
		t.Fatal(err)
	}
	if loginKeyringExists() {
		t.Fatal("expected false when login.keyring path is a directory")
	}
}

func TestKeyringDefaultUnlocked(t *testing.T) {
	boom := errors.New("no object")
	cases := []struct {
		name string
		ans  map[string]struct {
			val string
			err error
		}
		want bool
	}{
		{
			name: "default alias unlocked without login collection",
			ans: map[string]struct {
				val string
				err error
			}{
				defaultKeyringObjectPath: {val: "b false"},
				loginKeyringObjectPath:   {err: boom},
			},
			want: true,
		},
		{
			name: "default alias locked does not fall back to login",
			ans: map[string]struct {
				val string
				err error
			}{
				defaultKeyringObjectPath: {val: "b true"},
				loginKeyringObjectPath:   {val: "b false"},
			},
			want: false,
		},
		{
			name: "default alias error falls back to unlocked login",
			ans: map[string]struct {
				val string
				err error
			}{
				defaultKeyringObjectPath: {err: boom},
				loginKeyringObjectPath:   {val: "b false"},
			},
			want: true,
		},
		{
			name: "default alias error falls back to locked login",
			ans: map[string]struct {
				val string
				err error
			}{
				defaultKeyringObjectPath: {err: boom},
				loginKeyringObjectPath:   {val: "b true"},
			},
			want: false,
		},
		{
			name: "both collections missing",
			ans: map[string]struct {
				val string
				err error
			}{
				defaultKeyringObjectPath: {err: boom},
				loginKeyringObjectPath:   {err: boom},
			},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k := keyringActions{
				collectionProp: func(objectPath string) (string, error) {
					r := tc.ans[objectPath]
					return r.val, r.err
				},
			}
			if got := k.defaultUnlocked(); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestKeyringUnlockBehavior(t *testing.T) {
	t.Run("missing login.keyring is a no-op", func(t *testing.T) {
		t.Setenv("UNLOCK_PASSWORD", "secret")
		var called []string
		k := keyringActions{
			loginExists: func() bool { return false },
			collectionProp: func(path string) (string, error) {
				called = append(called, "prop:"+path)
				return "b true", nil
			},
			readPassword: func() ([]byte, bool) {
				called = append(called, "readPassword")
				return []byte("secret"), true
			},
			unlockDaemon: func(string, []string, []byte) error {
				called = append(called, "unlockDaemon")
				return nil
			},
		}
		if code := k.unlock(); code != 0 {
			t.Fatalf("exit %d, want 0", code)
		}
		if len(called) != 0 {
			t.Fatalf("unexpected calls when login.keyring missing: %v", called)
		}
	})

	t.Run("existing unlocked login.keyring skips daemon restart", func(t *testing.T) {
		var queried []string
		unlockCalled := false
		k := keyringActions{
			loginExists: func() bool { return true },
			collectionProp: func(path string) (string, error) {
				queried = append(queried, path)
				return "b false", nil
			},
			readPassword: func() ([]byte, bool) {
				t.Fatal("readPassword should not run when already unlocked")
				return nil, false
			},
			unlockDaemon: func(string, []string, []byte) error {
				unlockCalled = true
				return nil
			},
		}
		if code := k.unlock(); code != 1 {
			t.Fatalf("exit %d, want 1", code)
		}
		if !slices.Equal(queried, []string{loginKeyringObjectPath}) {
			t.Fatalf("queried %v, want [%s]", queried, loginKeyringObjectPath)
		}
		if unlockCalled {
			t.Fatal("unlockDaemon should not run when already unlocked")
		}
	})

	t.Run("existing locked login.keyring unlocks and scrubs env", func(t *testing.T) {
		t.Setenv("UNLOCK_PASSWORD", "secret")
		var gotUser string
		var gotEnv []string
		var gotPass string
		k := keyringActions{
			loginExists: func() bool { return true },
			collectionProp: func(path string) (string, error) {
				if path != loginKeyringObjectPath {
					t.Fatalf("unexpected collection query %s", path)
				}
				return "b true", nil
			},
			readPassword: func() ([]byte, bool) {
				return []byte("secret"), true
			},
			unlockDaemon: func(username string, env []string, password []byte) error {
				gotUser = username
				gotEnv = env
				gotPass = string(password)
				return nil
			},
		}
		if code := k.unlock(); code != 0 {
			t.Fatalf("exit %d, want 0", code)
		}
		if gotUser == "" || gotPass != "secret" {
			t.Fatalf("unexpected unlock args user=%q pass=%q", gotUser, gotPass)
		}
		for _, kv := range gotEnv {
			if strings.HasPrefix(kv, "UNLOCK_PASSWORD=") {
				t.Fatalf("UNLOCK_PASSWORD leaked into daemon env: %q", kv)
			}
		}
	})
}
