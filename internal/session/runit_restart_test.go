package session

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunitRestartVerification(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want int
	}{
		{"ready", restartLoaded},
		{"old-only", restartUnconfirmed},
		{"failed", restartFailed},
		{"not-indexed", restartUnconfirmed},
		{"changed", restartUnconfirmed},
		{"down", restartUnconfirmed},
		{"rollback-stopped", restartLoaded},
		{"disabled", restartUnconfirmed},
		{"modified", restartUnconfirmed},
		{"restart-error", restartUnconfirmed},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			r := runitFixture(t)
			d := t.TempDir()
			t.Setenv("PATH", d+":"+os.Getenv("PATH"))
			t.Setenv("RESTART_STATE", d)
			t.Setenv("RESTART_MODE", tc.mode)
			unitWrite(t, filepath.Join(d, "sv"), `#!/bin/sh
set -eu
case "$3" in
status)
  pid=100
  if [ "$RESTART_MODE" = down ] || { [ "$RESTART_MODE" = rollback-stopped ] && [ ! -e "$RESTART_STATE/restarted" ]; }; then echo "down: service: 1s"; exit 0; fi
  if [ -e "$RESTART_STATE/restarted" ] && [ "$RESTART_MODE" != old-only ]; then
    pid=200
    if [ "$RESTART_MODE" = changed ] && [ -e "$RESTART_STATE/log-read" ]; then
      echo "finish: service: (pid 300) 1s"; exit 0
    fi
  fi
  echo "run: service: (pid $pid) 1s";;
restart|start)
  echo "$3" >> "$RESTART_STATE/calls"
  [ "$RESTART_MODE" != restart-error ] || exit 1
  touch "$RESTART_STATE/restarted";;
*) exit 87;;
esac
`)
			if err := os.Chmod(filepath.Join(d, "sv"), 0755); err != nil {
				t.Fatal(err)
			}
			switch tc.mode {
			case "disabled":
				unitWrite(t, filepath.Join(r.Dir, "down"), "")
			case "modified":
				unitWrite(t, filepath.Join(r.Dir, "run"), "#!/bin/sh\nexec custom\n")
			}
			var output, stderr bytes.Buffer
			readLog := func(_ context.Context, _ Env, pid int) (string, error) {
				if pid != 200 {
					t.Fatalf("read log for wrong PID: %d", pid)
				}
				unitWrite(t, filepath.Join(d, "log-read"), "")
				switch tc.mode {
				case "not-indexed":
					return "", fmt.Errorf("instance not indexed")
				case "failed":
					return "[Plugins] family iris failed to load: fixture syntax error", nil
				default:
					return "[Plugins] family iris loaded", nil
				}
			}
			code := r.restartAndVerify(context.Background(), 700*time.Millisecond, Env{}, readLog, tc.mode == "rollback-stopped", &output, &stderr)
			if code != tc.want {
				t.Fatalf("status=%d want=%d: %s %s", code, tc.want, output.String(), stderr.String())
			}
			calls, _ := os.ReadFile(filepath.Join(d, "calls"))
			switch tc.mode {
			case "down", "disabled", "modified":
				if len(calls) != 0 {
					t.Fatal("unsupported service restarted")
				}
			case "rollback-stopped":
				if string(calls) != "start\n" {
					t.Fatalf("rollback did not start exactly once: %q", calls)
				}
			default:
				if string(calls) != "restart\n" {
					t.Fatalf("restart not exactly once: %q", calls)
				}
			}
			if tc.mode == "failed" && !strings.Contains(output.String(), "fixture syntax error") {
				t.Fatal("lost failure diagnostic")
			}
		})
	}
}
