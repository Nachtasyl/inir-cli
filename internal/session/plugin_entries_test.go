package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncPluginEntries(t *testing.T) {
	home := t.TempDir()
	e := Env{"HOME": home, "XDG_DATA_HOME": filepath.Join(home, "data with spaces")}
	icon := filepath.Join(home, "plugin", "icon.svg")
	if err := os.MkdirAll(filepath.Dir(icon), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(icon, []byte("<svg/>"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"test-app", "Test \\ name", "summary\nExec=bad", filepath.Dir(icon)}
	if err := SyncPluginEntries(e, args); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(e["XDG_DATA_HOME"], "applications", "inir-plugin-test-app.desktop")
	body, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(body), "\nExec=inir test-app toggle\n") || strings.Contains(string(body), "\nExec=bad") || !strings.Contains(string(body), "Icon="+icon+"\n") {
		t.Fatalf("%s %v", body, err)
	}
	first, _ := os.Stat(file)
	if err := SyncPluginEntries(e, args); err != nil {
		t.Fatal(err)
	}
	second, _ := os.Stat(file)
	if !os.SameFile(first, second) {
		t.Fatal("identical entry rewritten")
	}
	foreign := filepath.Join(filepath.Dir(file), "personal.desktop")
	if err := os.WriteFile(foreign, []byte("personal"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SyncPluginEntries(e, []string{"../bad", "x", "y", home}); err == nil {
		t.Fatal("invalid id")
	}
	if err := SyncPluginEntries(e, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("stale managed entry retained")
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Fatal("unmanaged entry removed")
	}
}
