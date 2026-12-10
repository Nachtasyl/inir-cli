package main

import "testing"

func TestRunWallpaperUsage(t *testing.T) {
	if code := runWallpaper(nil); code != 2 {
		t.Fatalf("missing args exit = %d, want 2", code)
	}
	if code := runWallpaper([]string{"random"}); code != 2 {
		t.Fatalf("missing provider exit = %d, want 2", code)
	}
	if code := runWallpaper([]string{"random", "unknown"}); code != 1 {
		t.Fatalf("unknown provider exit = %d, want 1", code)
	}
	if code := runWallpaper([]string{"--help"}); code != 0 {
		t.Fatalf("help exit = %d, want 0", code)
	}
}
