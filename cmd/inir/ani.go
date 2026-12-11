package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var aniANSI = regexp.MustCompile("\\x1b\\[[0-9;]*[A-Za-z]")
var aniEpisode = regexp.MustCompile(`[[:space:]]+[Ee]pisode[[:space:]]+([0-9]+(\.[0-9]+)?)[[:space:]]*$`)
var aniNonWord = regexp.MustCompile(`[^a-z0-9]+`)

func aniKey(title string) string {
	return strings.TrimSpace(aniNonWord.ReplaceAllString(strings.ToLower(title), " "))
}

func aniAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".ani-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func aniExitCode(err error) int {
	if err == nil {
		return 0
	}
	var e *exec.ExitError
	if errors.As(err, &e) && e.ExitCode() >= 0 {
		return e.ExitCode()
	}
	return 1
}

func aniLastMessage(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > 65536 {
		_, _ = f.Seek(-65536, io.SeekEnd)
	}
	data, _ := io.ReadAll(io.LimitReader(f, 65536))
	lines := strings.Split(strings.ReplaceAll(aniANSI.ReplaceAllString(string(data), ""), "\r", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			return lines[i]
		}
	}
	return ""
}

func runAni(args []string) int {
	if len(args) < 1 || args[0] == "" {
		return 2
	}
	run := args[0]
	bin := filepath.Join(run, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		return 2
	}
	exe, err := os.Executable()
	if err != nil {
		return 2
	}
	for _, name := range []string{"rofi", "inir-mpv"} {
		if err := os.Symlink(exe, filepath.Join(bin, name)); err != nil {
			return 2
		}
	}
	logPath := filepath.Join(run, "log")
	finish := func(code int) int {
		if err := aniAtomic(filepath.Join(run, "exit"), []byte(fmt.Sprintf("%d\n%s\n", code, aniLastMessage(logPath)))); err != nil {
			fmt.Fprintln(os.Stderr, "inir anime:", err)
			return 1
		}
		return code
	}
	log, err := os.Create(logPath)
	if err != nil {
		return finish(1)
	}
	defer log.Close()
	if err := aniAtomic(filepath.Join(run, "pid"), []byte(fmt.Sprintf("%d\n", os.Getpid()))); err != nil {
		return finish(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	cmd := exec.Command("ani-cli", args[1:]...)
	cmd.Env = append(os.Environ(),
		"PATH="+bin+":"+os.Getenv("PATH"),
		"ANI_CLI_MENU="+filepath.Join(bin, "rofi"),
		"ANI_CLI_PLAYER="+filepath.Join(bin, "inir-mpv"),
		"INIR_ANI_RUN="+run)
	cmd.Stderr = log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(log, err)
		return finish(1)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return finish(aniExitCode(err))
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
		}
		return finish(143)
	}
}

func aniPrompt(args []string) string {
	prompt, last := "", ""
	for i := 0; i < len(args); i++ {
		if args[i] == "-p" && i+1 < len(args) {
			i++
			prompt = args[i]
		} else if prompt == "" {
			last = args[i]
		}
	}
	if prompt == "" {
		return last
	}
	return prompt
}

func aniResumeChoice(lines []string, expected string) string {
	for _, line := range lines {
		id, title, ok := strings.Cut(line, " ")
		if ok && title != "" && aniKey(title) == aniKey(expected) {
			return id
		}
	}
	return ""
}

func runAniMenu(args []string) int {
	prompt := aniPrompt(args)
	list, err := io.ReadAll(io.LimitReader(os.Stdin, 4*1024*1024+1))
	if err != nil || len(list) > 4*1024*1024 {
		return 1
	}
	lines := strings.Split(strings.TrimRight(string(list), "\n"), "\n")
	run, expected := os.Getenv("INIR_ANI_RUN"), os.Getenv("INIR_ANI_EXPECT")
	if run == "" {
		if strings.HasPrefix(prompt, "Playing episode") {
			fmt.Println("quit")
		} else {
			fmt.Println(lines[0])
		}
		return 0
	}
	if expected != "" && prompt == "Select anime: " {
		if choice := aniResumeChoice(lines, expected); choice != "" {
			fmt.Println(choice)
			return 0
		}
		return 1
	}
	request, response := filepath.Join(run, "request.json"), filepath.Join(run, "response")
	_ = os.Remove(response)
	items := []string{}
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			items = append(items, line)
		}
	}
	data, err := json.Marshal(struct {
		ID     string   `json:"id"`
		Prompt string   `json:"prompt"`
		Items  []string `json:"items"`
	}{strconv.FormatInt(time.Now().UnixNano(), 10), prompt, items})
	if err != nil || aniAtomic(request, append(data, '\n')) != nil {
		return 1
	}
	defer os.Remove(request)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		if data, err := os.ReadFile(response); err == nil {
			_ = os.Remove(response)
			if answer := strings.TrimRight(string(data), "\n"); answer != "" {
				fmt.Println(answer)
				return 0
			}
			return 1
		}
		select {
		case <-ctx.Done():
			return 1
		case <-ticker.C:
		}
	}
}

func aniPosition(path, title, episode string, finished float64) int64 {
	data, err := os.ReadFile(path)
	if err != nil || episode == "" {
		return 0
	}
	var entries map[string]map[string]map[string]json.RawMessage
	if json.Unmarshal(data, &entries) != nil {
		return 0
	}
	saved := entries[aniKey(title)][episode]
	number := func(v json.RawMessage) float64 {
		n, _ := strconv.ParseFloat(strings.Trim(string(v), "\""), 64)
		return n
	}
	seconds, duration := number(saved["seconds"]), number(saved["duration"])
	if seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds >= float64(math.MaxInt64) ||
		(duration > 0 && seconds/duration > finished) {
		return 0
	}
	return int64(seconds)
}

func runAniMpv(args []string) int {
	run := os.Getenv("INIR_ANI_RUN")
	mpv, err := exec.LookPath("mpv")
	if err != nil {
		return 127
	}
	if run == "" {
		return aniExitCode(syscall.Exec(mpv, append([]string{mpv}, args...), os.Environ()))
	}
	title := ""
	for _, arg := range args {
		if value, ok := strings.CutPrefix(arg, "--force-media-title="); ok {
			title = value
		}
	}
	base, episode := title, ""
	if match := aniEpisode.FindStringSubmatchIndex(title); match != nil {
		base, episode = title[:match[0]], title[match[2]:match[3]]
	}
	if expected := os.Getenv("INIR_ANI_EXPECT"); expected != "" && aniKey(expected) != aniKey(base) {
		_ = aniAtomic(filepath.Join(run, "reject"), []byte(expected+"\n"+base+"\n"))
		return 1
	}
	ratio := 0.9
	if value, err := strconv.ParseFloat(os.Getenv("INIR_ANI_FINISHED"), 64); err == nil && value >= 0 && value <= 1 {
		ratio = value
	}
	if start := aniPosition(os.Getenv("INIR_ANI_PROGRESS"), base, episode, ratio); start > 0 {
		args = append([]string{fmt.Sprintf("--start=%d", start)}, args...)
	}
	const mpris = "/usr/lib/mpv-mpris/mpris.so"
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		config = filepath.Join(os.Getenv("HOME"), ".config")
	}
	if _, err := os.Stat(mpris); err == nil {
		_, systemErr := os.Stat("/etc/mpv/scripts/mpris.so")
		_, userErr := os.Stat(filepath.Join(config, "mpv/scripts/mpris.so"))
		if os.IsNotExist(systemErr) && os.IsNotExist(userErr) {
			args = append([]string{"--script=" + mpris}, args...)
		}
	}
	socket := filepath.Join(run, "mpv.sock")
	_ = os.Remove(socket)
	defer os.Remove(socket)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cmd := exec.CommandContext(ctx, mpv, append([]string{"--input-ipc-server=" + socket}, args...)...)
	cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
	return aniExitCode(cmd.Run())
}

func runAniDetect() int {
	if _, err := exec.LookPath("ani-skip"); err == nil {
		fmt.Print("skip ")
	}
	for _, cli := range []string{"ani-cli", "jerry", "curd"} {
		if _, err := exec.LookPath(cli); err == nil {
			fmt.Print(cli)
			break
		}
	}
	return 0
}

func runAniFind(args []string) int {
	if len(args) != 1 {
		return 2
	}
	entries, err := os.ReadDir(args[0])
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		return 1
	}
	found := ""
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if _, err := strconv.ParseUint(e.Name(), 10, 64); err != nil || !e.IsDir() {
			continue
		}
		run := filepath.Join(args[0], e.Name())
		data, err := os.ReadFile(filepath.Join(run, "pid"))
		pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
		_, exitErr := os.Stat(filepath.Join(run, "exit"))
		alive := err == nil && parseErr == nil && pid > 0 && syscall.Kill(pid, 0) == nil && os.IsNotExist(exitErr)
		if alive && found == "" {
			found = run
		} else if !alive {
			// A just-created run may not have published its pid yet.
			if st, err := e.Info(); err == nil && time.Since(st.ModTime()) > 5*time.Second {
				_ = os.RemoveAll(run)
			}
		}
	}
	if found != "" {
		listening := "0"
		if conn, err := net.DialTimeout("unix", filepath.Join(found, "mpv.sock"), time.Second); err == nil {
			conn.Close()
			listening = "1"
		}
		fmt.Printf("%s\t%s", found, listening)
	}
	return 0
}
