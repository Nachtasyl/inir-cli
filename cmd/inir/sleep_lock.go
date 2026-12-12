package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/snowarch/inir-cli/internal/shell"
)

// sleepLock holds swayidle's before-sleep command until the session is protected: logind suspends when it returns.
// The shell's IPC answers at once, but WlSessionLock is secure only after the compositor acknowledged a lock surface
// on every output. The whole handshake stays inside logind's 5 s inhibitor.
type sleepLock struct {
	call     func(function string) (string, error)
	fallback func() bool // locks with swaylock; false when it is missing or fails
	start    func()      // starts a stopped shell
	sleep    func(time.Duration)
}

func (l sleepLock) secure(polls int) bool {
	for range polls {
		l.sleep(50 * time.Millisecond)
		if state, err := l.call("status"); err == nil && state == "secure" {
			return true
		}
	}
	return false
}

func (l sleepLock) run(out, errOut io.Writer) int {
	state, err := l.call("prepareSleep")
	if err != nil {
		// No shell, or a lid closed before the lock loaded (after its first frame).
		if l.fallback() {
			fmt.Fprintln(out, "fallback")
			return 0
		}
		l.start()
		for i := 0; i < 20 && err != nil; i++ {
			l.sleep(100 * time.Millisecond)
			state, err = l.call("prepareSleep")
		}
		if err != nil {
			fmt.Fprintln(errOut, "Lock IPC was unavailable before sleep and no fallback could secure the session")
			return 1
		}
	}
	if state == "secure" || state == "external" {
		fmt.Fprintln(out, state)
		return 0
	}
	if l.secure(20) {
		fmt.Fprintln(out, "secure")
		return 0
	}
	// The shell cannot secure it: release its lock before swaylock asks for the same protocol object.
	_, _ = l.call("deactivate")
	for range 10 {
		if state, _ = l.call("status"); state == "unlocked" {
			break
		}
		l.sleep(50 * time.Millisecond)
	}
	if state == "unlocked" && l.fallback() {
		fmt.Fprintln(out, "fallback")
		return 0
	}
	_, _ = l.call("prepareSleep")
	if l.secure(40) {
		fmt.Fprintln(out, "secure")
		return 0
	}
	fmt.Fprintln(errOut, "Lock did not become secure before sleep")
	return 1
}

// runPrepareSleep is `inir lock prepareSleep`.
func runPrepareSleep(config string) int {
	env := shellIPCEnv()
	var qs string
	var pid int
	return sleepLock{
		call: func(function string) (string, error) {
			if qs == "" {
				_, live, ok := windowShell(config)
				if !ok {
					return "", fmt.Errorf("no running shell")
				}
				if qs, ok = shell.Exe(fmt.Sprint(live)); !ok {
					return "", fmt.Errorf("no shell executable")
				}
				pid = live
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, qs, "ipc", "--pid", fmt.Sprint(pid), "call", "lock", function)
			cmd.Env = env
			out, err := cmd.Output()
			if err != nil {
				qs = ""
			}
			return strings.TrimSpace(string(out)), err
		},
		fallback: func() bool {
			cmd := exec.Command("swaylock", "-f", "-c", "1a1a2e")
			cmd.Env = env
			return cmd.Run() == nil
		},
		start: func() {
			if _, _, live := windowShell(config); live {
				return
			}
			if dir, err := launcherDir(config); err == nil {
				runLifecycleOptions("start", lifecycleOptions{dir: dir, quiet: true})
			}
		},
		sleep: time.Sleep,
	}.run(os.Stdout, os.Stderr)
}
