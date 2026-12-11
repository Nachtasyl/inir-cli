package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/snowarch/inir-cli/internal/session"
	"golang.org/x/sys/unix"
)

func wallpaperExecutable(names ...string) string {
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}

func awwwExecutable(name string) string {
	return wallpaperExecutable(name, "/usr/bin/"+name, "/usr/local/bin/"+name)
}

func runWebWallpaperRunner() int {
	path := wallpaperExecutable("qml6", "qml", "/usr/lib/qt6/bin/qml", "/usr/lib64/qt6/bin/qml")
	if path == "" {
		fmt.Fprintln(os.Stderr, "qml6 was not found")
		return 1
	}
	fmt.Println(path)
	return 0
}

// Match both the display and the runtime directory: nested sessions may use
// the same display name, and neither their daemons nor hosts belong to us.
func wallpaperSessionMatches(want, other session.Env) bool {
	return want["WAYLAND_DISPLAY"] != "" && want["XDG_RUNTIME_DIR"] != "" &&
		want["WAYLAND_DISPLAY"] == other["WAYLAND_DISPLAY"] &&
		want["XDG_RUNTIME_DIR"] == other["XDG_RUNTIME_DIR"]
}

type wallpaperProcessMatch func(comm string, argv []string) bool

func awwwProcess(comm string, argv []string) bool {
	if len(argv) == 0 || (comm != "awww-daemon" && comm != ".awww-daemon") {
		return false
	}
	for _, arg := range argv[1:] {
		if strings.HasPrefix(arg, "-n") || strings.HasPrefix(arg, "--namespace") {
			return false
		}
	}
	return true
}

func webWallpaperProcess(host, screen string) wallpaperProcessMatch {
	return func(_ string, argv []string) bool {
		if len(argv) < 5 || argv[1] != host {
			return false
		}
		name := filepath.Base(argv[0])
		if name != "qml" && name != "qml6" && name != ".qml-wrapped" && name != ".qml6-wrapped" {
			return false
		}
		for i := 2; i+1 < len(argv); i++ {
			if argv[i] == "--screen" && argv[i+1] == screen {
				return true
			}
		}
		return false
	}
}

func wallpaperOwns(pid int, env session.Env, match wallpaperProcessMatch) bool {
	if pid <= 1 {
		return false
	}
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	st, err := os.Stat(dir)
	if err != nil {
		return false
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != uint32(os.Getuid()) {
		return false
	}
	comm, err := os.ReadFile(filepath.Join(dir, "comm"))
	if err != nil {
		return false
	}
	cmdline, err := os.ReadFile(filepath.Join(dir, "cmdline"))
	if err != nil || len(cmdline) == 0 ||
		!match(strings.TrimSpace(string(comm)), strings.Split(strings.TrimRight(string(cmdline), "\x00"), "\x00")) {
		return false
	}
	data, err := os.ReadFile(filepath.Join(dir, "environ"))
	return err == nil && wallpaperSessionMatches(env, session.NewEnv(strings.Split(string(data), "\x00")))
}

func wallpaperPIDs(env session.Env, match wallpaperProcessMatch) []int {
	var pids []int
	entries, _ := os.ReadDir("/proc")
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err == nil && wallpaperOwns(pid, env, match) {
			pids = append(pids, pid)
		}
	}
	sort.Ints(pids)
	return pids
}

func stopWallpaperProcesses(env session.Env, match wallpaperProcessMatch, graceful bool) {
	for _, pid := range wallpaperPIDs(env, match) {
		fd, err := unix.PidfdOpen(pid, 0)
		if err != nil {
			continue
		}
		if wallpaperOwns(pid, env, match) {
			if graceful {
				_ = unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0)
				poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
				if n, _ := unix.Poll(poll, 1000); n == 0 {
					_ = unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0)
				}
			} else {
				_ = unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0)
			}
		}
		_ = unix.Close(fd)
	}
}

func runWebWallpaperStop(args []string) int {
	if len(args) != 2 || args[0] == "" || args[1] == "" {
		return 2
	}
	stopWallpaperProcesses(session.NewEnv(os.Environ()), webWallpaperProcess(args[0], args[1]), true)
	return 0
}

type awwwJob struct {
	outputs string
	file    string
}

func parseAwwwJobs(args []string) ([]awwwJob, []string, bool) {
	var jobs []awwwJob
	for len(args) > 0 {
		if args[0] == "--" {
			return jobs, args[1:], true
		}
		if len(args) < 2 || args[0] == "" || args[1] == "" {
			break
		}
		jobs = append(jobs, awwwJob{args[0], args[1]})
		args = args[2:]
	}
	return nil, nil, false
}

func awwwCall(env session.Env, duration time.Duration, bin string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), duration)
	defer cancel()
	var out, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env.List()
	cmd.Stdout, cmd.Stderr = &out, &stderr
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	err := cmd.Run()
	return out.String(), stderr.String(), err
}

func startAwww(env session.Env, client, daemon string) {
	run := env["XDG_RUNTIME_DIR"]
	socket, err := os.Stat(filepath.Join(run, "systemd/private"))
	started := false
	if err == nil && socket.Mode()&os.ModeSocket != 0 {
		if systemd := wallpaperExecutable("systemd-run"); systemd != "" {
			_, _, err = awwwCall(env, 3*time.Second, systemd,
				"--user", "--quiet", "--collect", "--property=Description=iNiR wallpaper daemon",
				"--setenv=WAYLAND_DISPLAY="+env["WAYLAND_DISPLAY"], "--setenv=XDG_RUNTIME_DIR="+run,
				"--", daemon, "--no-cache")
			started = err == nil
		}
	}
	if !started {
		cmd := exec.Command(daemon, "--no-cache")
		cmd.Env = env.List()
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if cmd.Start() == nil {
			_ = cmd.Process.Release()
		}
	}
	for i := 0; i < 15; i++ {
		if _, _, err := awwwCall(env, 2*time.Second, client, "query"); err == nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// Keep the existing QML reconciler's per-output result and awww query protocol.
func runAwwwBackend(args []string) int {
	if len(args) == 0 {
		return 2
	}
	client, daemon := awwwExecutable("awww"), awwwExecutable("awww-daemon")
	if args[0] == "probe" {
		if client != "" {
			fmt.Println("awww")
		}
		if daemon != "" {
			fmt.Println("awww-daemon")
		}
		return 0
	}
	env := session.NewEnv(os.Environ())
	env["LC_ALL"] = "C"
	if !wallpaperSessionMatches(env, env) || client == "" || daemon == "" {
		return 1
	}
	if args[0] == "stop" && len(args) == 1 {
		_, _, _ = awwwCall(env, 2*time.Second, client, "kill")
		time.Sleep(200 * time.Millisecond)
		stopWallpaperProcesses(env, awwwProcess, false)
		return 0
	}
	if args[0] != "paint" || len(args) < 3 {
		return 2
	}
	limit, err := strconv.ParseInt(args[1], 10, 32)
	jobs, flags, ok := parseAwwwJobs(args[2:])
	if err != nil || limit <= 0 || !ok {
		return 2
	}
	if _, _, err := awwwCall(env, 2*time.Second, client, "query"); err != nil {
		stopWallpaperProcesses(env, awwwProcess, false)
		startAwww(env, client, daemon)
	}
	for _, job := range jobs {
		argv := append([]string{"img", "--outputs", job.outputs}, flags...)
		argv = append(argv, "--", job.file)
		_, stderr, err := awwwCall(env, time.Duration(limit)*time.Second, client, argv...)
		if err != nil {
			fmt.Printf("fail %s %s\n", job.outputs, strings.ReplaceAll(strings.TrimSpace(stderr), "\n", " "))
			continue
		}
		file := job.file
		if canonical, err := filepath.EvalSymlinks(file); err == nil {
			if absolute, err := filepath.Abs(canonical); err == nil {
				file = absolute
			}
		}
		fmt.Printf("ok %s %s\n", job.outputs, file)
	}
	if pids := wallpaperPIDs(env, awwwProcess); len(pids) != 0 {
		fmt.Printf("pid %d\n", pids[0])
	}
	if out, _, err := awwwCall(env, 2*time.Second, client, "query"); err == nil {
		fmt.Print(out)
	}
	return 0
}
