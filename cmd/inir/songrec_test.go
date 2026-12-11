package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSongRecNativeChild(t *testing.T) {
	if os.Getenv("INIR_SONGREC_TEST_CHILD") != "1" {
		return
	}
	os.Exit(runSongRec(os.Args[3:]))
}

func TestSongRecLastSampleAndSource(t *testing.T) {
	d := t.TempDir()
	t.Setenv("PATH", d+":/usr/bin:/bin")
	t.Setenv("TMPDIR", d)
	t.Setenv("INIR_SONGREC_TEST_CHILD", "1")
	stub := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(d, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	stub("pactl", `case "$*" in
get-default-sink) echo fixture;;
info) echo 'Default Source: fixture.mic';;
'list short sources') printf '1\tfixture.monitor\n2\tfixture.mic\n';;
esac`)
	for _, c := range []struct{ source, want string }{{"monitor", "fixture.monitor"}, {"input", "fixture.mic"}} {
		got, err := songrecSource(context.Background(), c.source)
		if err != nil || got != c.want {
			t.Fatalf("%s: %q %v", c.source, got, err)
		}
	}
	stub("ffmpeg", `for last do :; done
printf 'sample' > "$last"`)
	payload := `{"matches":[],"track":{"title":"fixture","subtitle":"test","url":"https://example.invalid","padding":"` + strings.Repeat("x", 300) + `"}}`
	stub("songrec", "printf '%s' '"+payload+"'")
	// Use a bounded input fixture instead of an unbounded raw PCM writer.
	stub("parec", `printf 'fixture'; exec sleep 20`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSongRecNativeChild$", "--", "-i", "1", "-t", "1", "-s", "monitor")
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != payload {
		t.Fatalf("final sample: %q %v", out, err)
	}
	if !songrecMatch([]byte(payload)) || songrecMatch([]byte("invalid")) {
		t.Fatal("invalid match contract")
	}
	if paths, _ := filepath.Glob(filepath.Join(d, "inir-songrec-*")); len(paths) != 0 {
		t.Fatalf("temporary recording leaked: %v", paths)
	}
}
