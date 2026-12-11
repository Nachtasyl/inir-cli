package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestAniResume(t *testing.T) {
	lines := []string{"wrong Other anime", "right The Show: Season 2", "also The Show Season 3"}
	if got := aniResumeChoice(lines, "The SHOW - Season 2"); got != "right" {
		t.Fatalf("resume choice: %q", got)
	}
	if got := aniResumeChoice(lines, "Unknown"); got != "" {
		t.Fatalf("wrong fallback: %q", got)
	}
	if got := aniPrompt([]string{"-dmenu", "-p", "Select anime: ", "-multi-select"}); got != "Select anime: " {
		t.Fatalf("prompt: %q", got)
	}
	path := filepath.Join(t.TempDir(), "progress.json")
	data := []byte(`{"the show season 2":{"1":{"seconds":124.9,"duration":1000},"2":{"seconds":"950","duration":"1000"},"2.5":{"seconds":90,"duration":0}}}`)
	if err := aniAtomic(path, data); err != nil {
		t.Fatal(err)
	}
	for episode, want := range map[string]int64{"1": 124, "2": 0, "2.5": 90, "3": 0, "": 0} {
		if got := aniPosition(path, "The Show: Season 2", episode, .9); got != want {
			t.Errorf("%s: got %d want %d", episode, got, want)
		}
	}
}

func TestAniLastMessage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(path, []byte(fmt.Sprintf("start\r\x1b[31mNo matching episode\x1b[0m\n \n")), 0600); err != nil {
		t.Fatal(err)
	}
	if got := aniLastMessage(path); got != "No matching episode" {
		t.Fatalf("last message: %q", got)
	}
}
