package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestTerminalExecutable(t *testing.T) {
	d := t.TempDir()
	t.Setenv("PATH", d)
	config := filepath.Join(d, "config.json")
	for _, name := range []string{"foot", "kitty"} {
		if err := os.WriteFile(filepath.Join(d, name), []byte("#!/bin/sh\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range []struct{ json, want string }{
		{`{"apps":{"terminal":"foot"}}`, "foot"},
		{`{"apps":{"terminal":"unavailable"}}`, "kitty"},
		{`{"terminal":"foot","apps":{"terminal":"kitty"}}`, "kitty"},
		{`broken`, "kitty"},
	} {
		if err := os.WriteFile(config, []byte(item.json), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := terminalExecutable(config)
		if err != nil || got != filepath.Join(d, item.want) {
			t.Fatalf("%s: %s %v", item.json, got, err)
		}
	}
}

func TestCaptureNiriWindow(t *testing.T) {
	d := t.TempDir()
	t.Setenv("PATH", d)
	p := filepath.Join(d, "niri")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nprintf '%s' '{\"id\":57,\"app_id\":\"Spotify\"}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	win, err := captureNiriWindow(os.Environ())
	if err != nil || win.ID != 57 || win.AppID != "Spotify" {
		t.Fatalf("%+v: %v", win, err)
	}
	if got := closeNiriArgs(win); !reflect.DeepEqual(got, []string{"msg", "action", "move-window-to-workspace", "--window-id", "57", "--focus", "false", "99"}) {
		t.Fatal(got)
	}
	win.AppID = "kitty"
	if got := closeNiriArgs(win); !reflect.DeepEqual(got, []string{"msg", "action", "close-window", "--id", "57"}) {
		t.Fatal(got)
	}
}
