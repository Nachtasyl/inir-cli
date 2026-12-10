package session

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/snowarch/inir-cli/internal/shell"
)

// runit has no invocation journal. The runtime's locked instance index and
// supervised PID identify the new shell's own log, not another login or nest.
func runitInstanceLog(ctx context.Context, e Env, pid int) (string, error) {
	environment, err := shell.Environ(pid)
	if err != nil {
		return "", err
	}
	instanceEnv := NewEnv(environment)
	if runtimeDirOf(instanceEnv) != runtimeDirOf(e) {
		return "", fmt.Errorf("supervised shell belongs to another runtime directory")
	}
	owned := false
	for _, dir := range shell.ConfigDirsFrom(instanceEnv.Get) {
		if real, ok := shell.Installed(dir); ok && slices.Contains(shell.Instances(filepath.Join(real, "shell.qml")), pid) {
			owned = true
			break
		}
	}
	if !owned {
		return "", fmt.Errorf("supervised shell instance is not indexed yet")
	}
	exe, ok := shell.Exe(strconv.Itoa(pid))
	if !ok {
		return "", fmt.Errorf("supervised process is not Quickshell")
	}
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(wait, exe, "log", "--pid", strconv.Itoa(pid), "--rules", "*=true")
	cmd.Env = environment
	log, err := cmd.Output()
	return string(log), err
}

func (r Runit) restartAndVerify(ctx context.Context, timeout time.Duration, e Env,
	readLog func(context.Context, Env, int) (string, error), allowStopped bool, output, stderr io.Writer) int {
	if r.Installed() != nil || r.ownedRun() != nil {
		return restartUnconfirmed
	}
	// Never enable a service that the user deliberately disabled.
	if _, err := os.Lstat(filepath.Join(r.Dir, "down")); !os.IsNotExist(err) {
		return restartUnconfirmed
	}
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	status, err := r.commandContext(wait, "status")
	old, stateErr := runitStatusPID(status)
	if err != nil || stateErr != nil || (old == 0 && !allowStopped) {
		return restartUnconfirmed
	}
	action := "restart"
	if old == 0 {
		action = "start"
	}
	if _, err := r.commandContext(wait, action); err != nil {
		fmt.Fprintln(stderr, "restart-verify:", err)
		return restartUnconfirmed
	}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	state := restartState{}
	for {
		status, err := r.commandContext(wait, "status")
		pid, stateErr := runitStatusPID(status)
		if err == nil && stateErr == nil && pid > 0 && pid != old {
			if log, err := readLog(wait, e, pid); err == nil {
				code, detail := state.observe(time.Now(), strconv.Itoa(pid), log)
				// The log must still belong to the process supervised now.
				// A crash/restart during the read must not certify readiness.
				if code != restartUnconfirmed {
					current, err := r.commandContext(wait, "status")
					currentPID, stateErr := runitStatusPID(current)
					if err == nil && stateErr == nil && currentPID == pid {
						if code == restartFailed {
							fmt.Fprintln(output, detail)
						}
						return code
					}
				}
			}
		}
		select {
		case <-wait.Done():
			return restartUnconfirmed
		case <-ticker.C:
		}
	}
}
