package doctor

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestSameDisplayTellsNestedSessionsApart(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	cmd.Env = append(os.Environ(), "WAYLAND_DISPLAY=wayland-1", "XDG_RUNTIME_DIR=/run/user/1000/inest.test")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	for i := 0; i < 50 && !sameDisplay(cmd.Process.Pid, "", "wayland-1"); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if sameDisplay(cmd.Process.Pid, "/run/user/1000", "wayland-1") {
		t.Fatal("a nested session's daemon counted as this session's")
	}
	if !sameDisplay(cmd.Process.Pid, "/run/user/1000/inest.test", "wayland-1") {
		t.Fatal("this session's own daemon was not recognised")
	}
}
