package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func songrecSource(ctx context.Context, source string) (string, error) {
	var device string
	switch source {
	case "monitor":
		out, err := exec.CommandContext(ctx, "pactl", "get-default-sink").Output()
		if err != nil || strings.TrimSpace(string(out)) == "" {
			return "", fmt.Errorf("no default sink")
		}
		device = strings.TrimSpace(string(out)) + ".monitor"
	case "input":
		cmd := exec.CommandContext(ctx, "pactl", "info")
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		out, err := cmd.Output()
		if err != nil {
			return "", err
		}
		for _, line := range strings.Split(string(out), "\n") {
			if value, ok := strings.CutPrefix(line, "Default Source:"); ok {
				device = strings.TrimSpace(value)
				break
			}
		}
	default:
		return "", fmt.Errorf("invalid source type")
	}
	out, err := exec.CommandContext(ctx, "pactl", "list", "short", "sources").Output()
	if err == nil && device != "" {
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) > 1 && fields[1] == device {
				return device, nil
			}
		}
	}
	return "", fmt.Errorf("source unavailable")
}

func songrecMatch(data []byte) bool {
	var result struct {
		Matches []json.RawMessage `json:"matches"`
	}
	return len(data) > 300 && json.Unmarshal(data, &result) == nil && result.Matches != nil
}

func runSongRec(args []string) int {
	flags := flag.NewFlagSet("song recognition", flag.ContinueOnError)
	interval := flags.Int("i", 2, "sample interval")
	total := flags.Int("t", 30, "total duration")
	source := flags.String("s", "monitor", "source")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *interval <= 0 || *total <= 0 {
		return 1
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	for _, name := range []string{"songrec", "parec", "ffmpeg"} {
		if _, err := exec.LookPath(name); err != nil {
			return 1
		}
	}
	device, err := songrecSource(ctx, *source)
	if err != nil {
		fmt.Fprintln(os.Stderr, "inir song recognition:", err)
		return 1
	}
	dir, err := os.MkdirTemp("", "inir-songrec-")
	if err != nil {
		return 1
	}
	defer os.RemoveAll(dir)
	raw, mp3 := filepath.Join(dir, "recording.raw"), filepath.Join(dir, "recording.mp3")
	f, err := os.Create(raw)
	if err != nil {
		return 1
	}
	defer f.Close()
	captureCtx, stop := context.WithCancel(ctx)
	capture := exec.CommandContext(captureCtx, "parec", "--device="+device, "--format=s16le", "--rate=44100", "--channels=2")
	capture.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	capture.Stdout = f
	if err = capture.Start(); err != nil {
		stop()
		return 1
	}
	done := make(chan error, 1)
	go func() { done <- capture.Wait(); close(done) }()
	defer func() { stop(); <-done }()
	start := time.Now()
	deadline := start.Add(time.Duration(*total) * time.Second)
	for {
		delay := min(time.Duration(*interval)*time.Second, time.Until(deadline))
		if delay < 0 {
			return 0
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0
		case <-done:
			timer.Stop()
			return 1
		case <-timer.C:
		}
		// The final sample is useful even when interval equals total duration.
		convert := exec.CommandContext(ctx, "ffmpeg", "-f", "s16le", "-ar", "44100", "-ac", "2", "-i", raw, "-acodec", "libmp3lame", "-y", "-hide_banner", "-loglevel", "error", mp3)
		if convert.Run() == nil {
			data, _ := exec.CommandContext(ctx, "songrec", "recognize", "-j", mp3).Output()
			if songrecMatch(data) {
				_, _ = io.WriteString(os.Stdout, strings.TrimSpace(string(data))+"\n")
				return 0
			}
		}
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			return 0
		}
	}
}
