package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMediaRuntimeProbe(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	t.Setenv("PATH", dir)
	stub := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if code := runMediaProbe([]string{"browser"}); code != 11 {
		t.Fatalf("browser probe %d", code)
	}
	stub(filepath.Join(dir, "wtype"), "exit 0")
	if code := runMediaProbe([]string{"browser"}); code != 1 {
		t.Fatalf("browser probe %d", code)
	}
	stub(filepath.Join(dir, "plasma-browser-integration-host"), "exit 0")
	if code := runMediaProbe([]string{"browser"}); code != 0 {
		t.Fatalf("browser probe %d", code)
	}
	stub(filepath.Join(dir, "mpv"), "exit 0")
	stub(filepath.Join(dir, "deno"), "exit 0")
	stub(filepath.Join(dir, "yt-dlp"), "printf 'old help'")
	if code := runMediaProbe([]string{"ytmusic"}); code != 1 {
		t.Fatalf("accepted incompatible yt-dlp: %d", code)
	}
	preferred := filepath.Join(dir, "data", "inir", "yt-dlp", "yt-dlp")
	stub(preferred, "printf '%s' --js-runtimes")
	if path, err := ytDlpExecutable(); err != nil || path != preferred {
		t.Fatalf("yt-dlp = %q, %v", path, err)
	}
	if code := runMediaProbe([]string{"ytmusic"}); code != 0 {
		t.Fatalf("compatible runtime %d", code)
	}
	if code := runMediaBrowserKey([]string{"1", "other", "niri"}); code != 2 {
		t.Fatal("unvalidated key")
	}
	if code := runMediaWithCookies([]string{"a", "b", "other"}); code != 2 {
		t.Fatal("unexpected program accepted")
	}
}
