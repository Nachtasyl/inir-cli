package session

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRestartReadinessPerInvocation(t *testing.T) {
	now := time.Now()
	s := restartState{}
	check := func(at time.Time, id, journal string, want int) {
		t.Helper()
		if code, _ := s.observe(at, id, journal); code != want {
			t.Fatalf("%s: %d, want %d", journal, code, want)
		}
	}
	check(now, "one", "Configuration Loaded", restartUnconfirmed)
	check(now.Add(14*time.Second), "one", "Configuration Loaded", restartUnconfirmed)
	check(now.Add(15*time.Second), "one", "Configuration Loaded", restartLoaded)
	check(now.Add(16*time.Second), "two", "Configuration Loaded", restartUnconfirmed)
	check(now.Add(time.Minute), "two", "Configuration Loaded\n[Plugins] family iris loading", restartUnconfirmed)
	check(now.Add(time.Minute), "two", "\x1b[32m[Plugins] family iris loaded\x1b[0m", restartLoaded)
	check(now.Add(time.Minute), "two", "[Plugins] family iris loaded\n[Plugins] family waffle loading", restartUnconfirmed)
	check(now, "three", "[Plugins] family iris loaded\n[Plugins] family iris failed to load", restartFailed)
	check(now, "three", "[Plugins] family iris failed to load: fixture syntax error", restartFailed)
	check(now, "four", "Configuration Loaded\nFailed to load configuration\nsyntax error", restartFailed)
}

func TestUpdateRestartPolicyRespectsDisabledServices(t *testing.T) {
	for _, mode := range []string{"headless", "mask", "runit-down", "systemd-mask", "systemd-loaded", "unsupervised"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			e := Env{"HOME": dir, "XDG_RUNTIME_DIR": dir, "WAYLAND_DISPLAY": "fixture"}
			wantAllowed, wantSupervised := false, false
			switch mode {
			case "headless":
				delete(e, "WAYLAND_DISPLAY")
			case "mask":
				path := filepath.Join(dir, ".config/systemd/user/inir.service")
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("/dev/null", path); err != nil {
					t.Fatal(err)
				}
			case "runit-down":
				unitWrite(t, filepath.Join(dir, ".config/service/inir/down"), "")
			case "systemd-mask", "systemd-loaded":
				t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
				unitWrite(t, filepath.Join(dir, "systemd/private"), "")
				state := "masked"
				if mode == "systemd-loaded" {
					state = "loaded"
					wantAllowed, wantSupervised = true, true
				}
				unitWrite(t, filepath.Join(dir, "systemctl"), "#!/bin/sh\ncase \"$2\" in\nshow-environment) exit 0;;\nshow) echo LoadState="+state+";;\n*) exit 1;;\nesac\n")
				if err := os.Chmod(filepath.Join(dir, "systemctl"), 0755); err != nil {
					t.Fatal(err)
				}
			case "unsupervised":
				wantAllowed = true
			}
			if allowed, supervised := UpdateRestartPolicy(e); allowed != wantAllowed || supervised != wantSupervised {
				t.Fatalf("allowed=%t supervised=%t, want %t %t", allowed, supervised, wantAllowed, wantSupervised)
			}
		})
	}
}

func TestRestartVerificationUsesNewInvocation(t *testing.T) {
	for _, test := range []struct {
		mode string
		want int
	}{
		{"ready", restartLoaded},
		{"old-only", restartUnconfirmed},
		{"failed", restartFailed},
		{"not-active", restartUnconfirmed},
		{"changed", restartUnconfirmed},
		{"journal-error", restartUnconfirmed},
		{"unsafe-kill-mode", restartUnconfirmed},
		{"masked", restartUnconfirmed},
		{"restart-error", restartUnconfirmed},
	} {
		t.Run(test.mode, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
			t.Setenv("RESTART_STATE", dir)
			t.Setenv("RESTART_MODE", test.mode)
			unitWrite(t, filepath.Join(dir, "systemd/private"), "")
			unitWrite(t, filepath.Join(dir, "systemctl"), `#!/bin/sh
set -eu
case "$2" in
show-environment) exit 0;;
reset-failed) exit 0;;
restart)
  printf 'restart\n' >> "$RESTART_STATE/calls"
  [ "$RESTART_MODE" != restart-error ] || exit 1
  touch "$RESTART_STATE/restarted";;
show)
  id=11111111111111111111111111111111
  active=active; pid=100; kill=process; load=loaded
  [ "$RESTART_MODE" != unsafe-kill-mode ] || kill=control-group
  [ "$RESTART_MODE" != masked ] || load=masked
  if [ -e "$RESTART_STATE/restarted" ] && [ "$RESTART_MODE" != old-only ]; then
    id=22222222222222222222222222222222
    pid=200
    [ "$RESTART_MODE" != not-active ] || active=activating
    if [ "$RESTART_MODE" = changed ] && [ -e "$RESTART_STATE/journal-read" ]; then
      id=33333333333333333333333333333333
      active=activating
    fi
  fi
  printf 'InvocationID=%s\nActiveState=%s\nMainPID=%s\nKillMode=%s\nLoadState=%s\nResult=success\n' "$id" "$active" "$pid" "$kill" "$load";;
*) exit 87;;
esac
`)
			unitWrite(t, filepath.Join(dir, "journalctl"), `#!/bin/sh
set -eu
printf '%s\n' "$*" >> "$RESTART_STATE/journal-calls"
case "$*" in
*11111111111111111111111111111111*) echo 'Failed to load configuration'; exit 89;;
*22222222222222222222222222222222*|*33333333333333333333333333333333*) ;;
*) exit 88;;
esac
touch "$RESTART_STATE/journal-read"
case "$RESTART_MODE" in
failed) printf 'Failed to load configuration\nfixture syntax error\n';;
journal-error) exit 1;;
*) echo '[Plugins] family iris loaded';;
esac
`)
			for _, name := range []string{"systemctl", "journalctl"} {
				if err := os.Chmod(filepath.Join(dir, name), 0755); err != nil {
					t.Fatal(err)
				}
			}
			var output, stderr bytes.Buffer
			code := NewSystemd(dir).RestartAndVerify(context.Background(), 650*time.Millisecond, &output, &stderr)
			if code != test.want {
				t.Fatalf("status=%d want=%d: %s %s", code, test.want, output.String(), stderr.String())
			}
			calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
			if test.mode == "unsafe-kill-mode" || test.mode == "masked" {
				if len(calls) != 0 {
					t.Fatal("unsupported unit restarted")
				}
			} else if string(calls) != "restart\n" {
				t.Fatalf("restart was not exactly once: %q", calls)
			}
			journalCalls, _ := os.ReadFile(filepath.Join(dir, "journal-calls"))
			if strings.Contains(string(journalCalls), "11111111111111111111111111111111") {
				t.Fatal("queried journal of previous invocation")
			}
			if test.mode == "failed" && !strings.Contains(output.String(), "fixture syntax error") {
				t.Fatal("lost failure diagnostic")
			}
		})
	}
}
