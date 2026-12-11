package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

const animeCoverMaxInput = 8 * 1024 * 1024

var animeCoverFilename = regexp.MustCompile(`^[0-9a-f]{64}\.png$`)

func animeCoverFormat(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > animeCoverMaxInput {
		return "", fmt.Errorf("cover exceeds input limits")
	}
	var header [12]byte
	n, _ := io.ReadFull(f, header[:])
	switch {
	case n >= 3 && string(header[:3]) == "\xff\xd8\xff":
		return "JPEG", nil
	case n >= 8 && string(header[:8]) == "\x89PNG\r\n\x1a\n":
		return "PNG", nil
	case n >= 12 && string(header[:4]) == "RIFF" && string(header[8:12]) == "WEBP":
		return "WEBP", nil
	default:
		return "", fmt.Errorf("unsupported cover format")
	}
}

func animeCoverImage(ctx context.Context, im string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	limits := []string{"--as=536870912", "--", im, "-limit", "memory", "96MiB", "-limit", "map", "0", "-limit", "disk", "0", "-limit", "width", "4096", "-limit", "height", "4096", "-limit", "thread", "1"}
	cmd := exec.CommandContext(ctx, "prlimit", append(limits, args...)...)
	cmd.Env = append(os.Environ(), "MAGICK_THREAD_LIMIT=1")
	return cmd.Output()
}

func pruneAnimeCovers(cache string, now time.Time) {
	entries, err := os.ReadDir(cache)
	if err != nil {
		return
	}
	type cached struct {
		path string
		mod  time.Time
	}
	var recent []cached
	for _, e := range entries {
		if !animeCoverFilename.MatchString(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		st, err := e.Info()
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		path := filepath.Join(cache, e.Name())
		if now.Sub(st.ModTime()) > 30*24*time.Hour {
			_ = os.Remove(path)
		} else {
			recent = append(recent, cached{path, st.ModTime()})
		}
	}
	sort.Slice(recent, func(i, j int) bool { return recent[i].mod.After(recent[j].mod) })
	for _, entry := range recent[min(256, len(recent)):] {
		_ = os.Remove(entry.path)
	}
}

func animeCover(ctx context.Context, rawURL, cache string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || cache == "" {
		return "", fmt.Errorf("expected HTTPS cover URL and cache directory")
	}
	if err := os.MkdirAll(cache, 0755); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(rawURL))
	out := filepath.Join(cache, hex.EncodeToString(sum[:])+".png")
	if st, err := os.Lstat(out); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
		now := time.Now()
		_ = os.Chtimes(out, now, now)
		return out, nil
	}
	im, err := exec.LookPath("magick")
	if err != nil {
		im, err = exec.LookPath("convert")
		if err != nil {
			return "", err
		}
	}
	dir, err := os.MkdirTemp(cache, ".cover-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	input, thumb := filepath.Join(dir, "input"), filepath.Join(dir, "thumb.png")
	fetch, cancel := context.WithTimeout(ctx, 13*time.Second)
	cmd := exec.CommandContext(fetch, "prlimit", "--fsize=8388608", "--", "curl", "-q", "-fsSL", "--proto", "=https", "--proto-redir", "=https", "--max-redirs", "3", "--connect-timeout", "4", "--max-time", "12", "--max-filesize", "8388608", "-o", input, "--", rawURL)
	err = cmd.Run()
	cancel()
	if err != nil {
		return "", fmt.Errorf("cover download failed: %w", err)
	}
	format, err := animeCoverFormat(input)
	if err != nil {
		return "", err
	}
	source := format + ":" + input + "[0]"
	dim, err := animeCoverImage(ctx, im, "-ping", source, "-format", "%w %h\n", "info:")
	var w, h int
	if err != nil {
		return "", fmt.Errorf("cover dimensions unavailable: %w", err)
	}
	if _, err = fmt.Fscan(strings.NewReader(string(dim)), &w, &h); err != nil ||
		w <= 0 || h <= 0 || w > 4096 || h > 4096 || w*h > 8000000 {
		return "", fmt.Errorf("cover dimensions exceed limits")
	}
	if _, err := animeCoverImage(ctx, im, source, "-auto-orient", "-thumbnail", "512x512>", "-strip", "PNG:"+thumb); err != nil {
		return "", fmt.Errorf("cover decoding failed: %w", err)
	}
	if st, err := os.Stat(thumb); err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return "", fmt.Errorf("cover thumbnail missing")
	}
	if err := os.Rename(thumb, out); err != nil {
		return "", err
	}
	pruneAnimeCovers(cache, time.Now())
	return out, nil
}

func runAnimeCover(args []string) int {
	if len(args) != 2 {
		return 2
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	path, err := animeCover(ctx, args[0], args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "inir anime cover:", err)
		return 1
	}
	fmt.Println(path)
	return 0
}
