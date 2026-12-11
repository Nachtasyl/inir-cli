package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrivateFileAndShelf(t *testing.T) {
	d := t.TempDir()
	shelf := filepath.Join(d, "shelf")
	if err := prepareShelf(shelf, filepath.Join(d, "shots")); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(shelf, "state.json")
	if err := writePrivateFile(state, strings.NewReader("{\"kept\":[1]}")); err != nil {
		t.Fatal(err)
	}
	if err := prepareShelf(shelf, ""); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(state)
	if err != nil || string(b) != "{\"kept\":[1]}" {
		t.Fatalf("state reset: %s %v", b, err)
	}
	st, err := os.Stat(state)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("state mode: %v %v", st, err)
	}
	source := filepath.Join(d, "source")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "a b"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(shelf, "kept", "copied")
	if err := copyPrivateFile(context.Background(), source, target); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(filepath.Join(target, "a b"))
	if err != nil || string(b) != "fixture" {
		t.Fatalf("copy = %s %v", b, err)
	}
	if err := copyPrivateFile(context.Background(), source, target); err == nil {
		t.Fatal("existing target overwritten")
	}
	if err := copyPrivateFile(context.Background(), filepath.Join(d, "missing"), filepath.Join(shelf, "kept", "failed")); err == nil {
		t.Fatal("missing source accepted")
	}
	if _, err := os.Stat(filepath.Join(shelf, "kept", "failed")); !os.IsNotExist(err) {
		t.Fatalf("partial copy: %v", err)
	}
	shims := filepath.Join(d, "gowall", "shims")
	if err := prepareGowallShims(shims); err != nil {
		t.Fatal(err)
	}
	if err := prepareGowallShims(shims); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"kitty", "xdg-open"} {
		link, err := os.Readlink(filepath.Join(shims, name))
		if err != nil || filepath.Base(link) != "true" {
			t.Fatalf("shim %s = %s %v", name, link, err)
		}
	}
}
