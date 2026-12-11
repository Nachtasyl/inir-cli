package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/snowarch/inir-cli/internal/doctor"
)

func TestInfoShowsInstalledState(t *testing.T) {
	home := t.TempDir()
	config := filepath.Join(home, ".config")
	state := filepath.Join(home, ".local/state")
	runtime := filepath.Join(config, "quickshell/inir")
	conf := filepath.Join(config, "inir")
	for path, content := range map[string]string{
		filepath.Join(conf, "version.json"):                               `{"version":"3.2.0","commit":"abcdef0","installMode":"repo-copy"}`,
		filepath.Join(conf, "config.json"):                                `{"panelFamily":"iris"}`,
		filepath.Join(runtime, "shell.qml"):                               "edited",
		filepath.Join(runtime, ".inir-manifest"):                          fmt.Sprintf("shell.qml:%x\n", sha256.Sum256([]byte("original"))),
		filepath.Join(state, "quickshell/user/generated/theme-meta.json"): `{"source_path":"/wallpapers/test.png"}`,
		filepath.Join(state, "quickshell/user-mods/backup/metadata.json"): "{}",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	env := &doctor.Env{Home: home, ConfigHome: config, ConfDir: conf, StateHome: state, RuntimeDir: runtime, Getenv: func(string) string { return "" }}
	var out bytes.Buffer
	writeInfo(context.Background(), env, &out)
	for _, field := range []string{"3.2.0 (abcdef0)", "repo-copy", "iris", "test.png", "1 modified, 0 added", "1 backups", "0 snapshot(s) available", "User service file missing"} {
		if !strings.Contains(out.String(), field) {
			t.Errorf("missing %q in:\n%s", field, out.String())
		}
	}
}
