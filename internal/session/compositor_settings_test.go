package session

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompositorSettingsFiles(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "binds [personal]")
	defaults := filepath.Join(root, "defaults.toml")
	if err := os.WriteFile(defaults, []byte("# shipped\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	run := func(args ...string) {
		t.Helper()
		out.Reset()
		if err := CompositorSettings(args, &out, &stderr); err != nil {
			t.Fatalf("%v: %v", args[0], err)
		}
	}
	read := func(path, want string) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil || string(b) != want {
			t.Fatalf("%s: got %q, %v; want %q", path, b, err, want)
		}
	}
	body := "# personal \"quote\" $literal `value`\n"
	run("rin-binds-write", dir, body, defaults)
	own := filepath.Join(dir, "95-settings.toml")
	shipped := filepath.Join(dir, "70-inir.toml")
	read(shipped, "# shipped\n")
	read(own, body)
	if err := os.Chmod(own, 0600); err != nil {
		t.Fatal(err)
	}
	run("rin-binds-write", dir, body+"# second\n", defaults)
	read(own, body+"# second\n")
	if info, err := os.Stat(own); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("permissions changed: %v %v", info, err)
	}
	run("rin-binds-read", dir)
	if got, want := out.String(), "\n#@@inir-file "+shipped+"\n# shipped\n\n#@@inir-file "+own+"\n"+body+"# second\n"; got != want {
		t.Fatalf("framing: got %q; want %q", got, want)
	}
	missing := filepath.Join(dir, "missing.toml")
	run("files", missing, own)
	if !strings.HasPrefix(out.String(), "\n#@@inir-file "+missing+"\n\n#@@inir-file "+own+"\n") {
		t.Fatalf("missing file framing: %q", out.String())
	}
	rules := filepath.Join(root, "rules")
	run("rin-rules-write", rules, body)
	read(filepath.Join(rules, "90-settings.toml"), body)
}

func TestCompositorSettingsUmbrielLink(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	original := "# personal\n[include.optional]\nfiles = [\n  \"config.d/90-user-extra.toml\" # keep comment\n]\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(original, "\" # keep comment\n", "\", # keep comment\n  \"config.d/95-settings.toml\",\n", 1)
	var out, stderr bytes.Buffer
	for i := 0; i < 2; i++ {
		if err := CompositorSettings([]string{"umbriel-link", path}, &out, &stderr); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("link: %q, %v; want %q", got, err, want)
		}
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("permissions changed: %v %v", info, err)
	}
	custom := "[include]\nfiles = [\"personal.toml\"]\n"
	if err := os.WriteFile(path, []byte(custom), 0600); err != nil {
		t.Fatal(err)
	}
	if err := CompositorSettings([]string{"umbriel-link", path}, &out, &stderr); err == nil {
		t.Fatal("overwrote custom include table")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != custom {
		t.Fatalf("custom config changed: %q, %v", got, err)
	}
	link := filepath.Join(filepath.Dir(path), "linked.toml")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := CompositorSettings([]string{"umbriel-link", link}, &out, &stderr); err == nil {
		t.Fatal("accepted symlink")
	}
}
