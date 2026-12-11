package session

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/snowarch/inir-cli/internal/ipc"
)

func TestBindOwnBlockAndValidation(t *testing.T) {
	d := t.TempDir()
	e := NewEnv(os.Environ())
	e["HOME"] = d
	e["XDG_CONFIG_HOME"] = filepath.Join(d, "config")
	e["XDG_CURRENT_DESKTOP"] = "niri"
	dir := filepath.Join(e["XDG_CONFIG_HOME"], "niri")
	if err := os.MkdirAll(filepath.Join(dir, "config.d"), 0755); err != nil {
		t.Fatal(err)
	}
	main := "binds {\n    Mod+Shift+O { spawn \"old\"; }\n}\ninclude \"config.d/90-user-extra.kdl\"\n"
	if err := os.WriteFile(filepath.Join(dir, "config.kdl"), []byte(main), 0644); err != nil {
		t.Fatal(err)
	}
	personal := filepath.Join(dir, "config.d", "90-user-extra.kdl")
	original := "// my personal configuration\n"
	if err := os.WriteFile(personal, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(d, "bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(bin, "niri")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	e["PATH"] = os.Getenv("PATH")
	var out, stderr bytes.Buffer
	run := func(args ...string) int {
		out.Reset()
		stderr.Reset()
		return BindCommand(e, nil, "iris", args, &out, &stderr)
	}
	if code := run("Shift+Mod+O", "terminal", "two words"); code != 0 || !strings.Contains(out.String(), "already does something") {
		t.Fatalf("preview: %d, %s, %s", code, &out, &stderr)
	}
	if data, _ := os.ReadFile(personal); string(data) != original {
		t.Fatal("preview wrote configuration")
	}
	if code := run("--add", "Shift+Mod+O", "terminal", "two words"); code != 0 {
		t.Fatalf("add: %s", &stderr)
	}
	if code := run("--add", "Mod+Shift+O", "browser"); code != 0 {
		t.Fatalf("replace: %s", &stderr)
	}
	if code := run("--list"); code != 0 || strings.Contains(out.String(), "two words") || !strings.Contains(out.String(), "browser") {
		t.Fatalf("list: %s / %s", &out, &stderr)
	}
	before, _ := os.ReadFile(personal)
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho rejected >&2\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if code := run("--add", "Mod+F9", "restart"); code == 0 {
		t.Fatal("accepted rejected change")
	}
	if data, _ := os.ReadFile(personal); !bytes.Equal(data, before) {
		t.Fatal("failed validation did not restore exact bytes")
	}
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if code := run("--remove", "shift+mod+o"); code != 0 {
		t.Fatalf("remove: %s", &stderr)
	}
	data, _ := os.ReadFile(personal)
	if strings.TrimSpace(string(data)) != strings.TrimSpace(original) {
		t.Fatalf("personal file after removal: %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "config.kdl")); string(data) != main {
		t.Fatal("default bindings changed")
	}
}

func TestBindRegistryAndQuoting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ipc.json")
	if err := os.WriteFile(path, []byte(`{"schema":1,"targets":[{"name":"audio","functions":[{"name":"volumeUp"},{"name":"set","args":["amount"],"values":["1"]}]}],"aliases":{"volume":"audio"}}`), 0644); err != nil {
		t.Fatal(err)
	}
	reg, err := ipc.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"unknown", "toggle"}, {"audio", "set"}, {"audio", "volumeUp", "extra"}} {
		if err := checkBindCall(reg, args, io.Discard); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	if err := checkBindCall(reg, []string{"volume", "set", "1"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	line, err := bindLine("XF86AudioRaiseVolume", []string{"audio", "volumeUp"})
	if err != nil || strings.Contains(line, "repeat=false") {
		t.Fatalf("repeating bind: %s, %v", line, err)
	}
	line, err = bindLine("Mod+O", []string{"terminal", `a "quoted" \path`})
	if err != nil || !strings.Contains(line, `"a \"quoted\" \\path"`) {
		t.Fatalf("quoted bind: %s, %v", line, err)
	}
	if _, _, err := bindBlock(bindBegin + "\nnever remove this"); err == nil {
		t.Fatal("accepted an incomplete block")
	}
}
