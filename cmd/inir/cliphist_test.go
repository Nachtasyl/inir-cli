package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClipHistoryDecodeCache(t *testing.T) {
	dir := t.TempDir()
	clip := filepath.Join(dir, "cliphist")
	accel := filepath.Join(dir, "accel")
	// Fake only the external program contracts; never inspect live history.
	if err := os.WriteFile(clip, []byte("#!/bin/sh\n[ \"$1\" = decode ] || exit 2\ncase \"$2\" in 42) printf 'some bytes';; 99) printf partial; exit 1;; '') cat;; *) exit 1;; esac\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(accel, []byte("#!/bin/sh\n[ \"$1 $2\" = 'clipboard-store --filter' ] || exit 2\ncat\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var got bytes.Buffer
	if err := clipHistoryDecode(ctx, clip, accel, "42\tpreview with ' quote", &got); err != nil || got.String() != "some bytes" {
		t.Fatalf("decode = %q, %v", got.String(), err)
	}
	got.Reset()
	if err := clipHistoryDecode(ctx, clip, accel, "raw entry", &got); err != nil || got.String() != "raw entry\n" {
		t.Fatalf("stdin decode = %q, %v", got.String(), err)
	}
	path := filepath.Join(dir, "cache", "with space.png")
	if err := clipHistoryFile(ctx, clip, accel, "42", path, false); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("cache permissions = %v, %v", st, err)
	}
	if err := clipHistoryFile(ctx, clip, accel, "99", path, true); err != nil {
		t.Fatalf("cached result was decoded again: %v", err)
	}
	if err := clipHistoryFile(ctx, clip, accel, "99", path, false); err == nil {
		t.Fatal("failed decode was accepted")
	}
	b, _ := os.ReadFile(path)
	if string(b) != "some bytes" {
		t.Fatalf("failed save replaced data: %q", b)
	}
	got.Reset()
	lim := &limitPreview{output: &got, left: 4}
	n, err := lim.Write([]byte("some bytes"))
	if n != 10 || err != nil || got.String() != "some" {
		t.Fatalf("preview = %d, %v, %q", n, err, got.String())
	}
	if _, err := lim.Write([]byte(strings.Repeat("x", 1024))); err != nil || got.String() != "some" {
		t.Fatalf("preview exceeded limit: %v, %q", err, got.String())
	}
}
