package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAnimeCoverCache(t *testing.T) {
	cache := t.TempDir()
	now := time.Now()
	for i := 0; i < 260; i++ {
		path := filepath.Join(cache, fmt.Sprintf("%064x.png", i))
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		stamp := now.Add(-time.Duration(i) * time.Minute)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(cache, "keep.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(cache, fmt.Sprintf("%064x.png", 999))
	if err := os.WriteFile(old, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	stamp := now.Add(-31 * 24 * time.Hour)
	if err := os.Chtimes(old, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(cache, fmt.Sprintf("%064x.png", 1000))
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	pruneAnimeCovers(cache, now)
	entries, err := os.ReadDir(cache)
	if err != nil || len(entries) != 258 {
		t.Fatalf("cache: %d files, %v", len(entries), err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("expired thumbnail retained")
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatal("unowned symlink removed")
	}
	if _, err := animeCover(context.Background(), "http://example.invalid/cover", cache); err == nil {
		t.Fatal("HTTP accepted")
	}
}
