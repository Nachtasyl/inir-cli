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

func TestSyncPluginEntriesDesktopOverride(t *testing.T) {
	cases := []struct {
		name     string
		manifest string
	}{
		{"path and mimetype", `{"desktop":{"exec":"python3 \"$COMPONENT_DIR/scripts/open_with.py\" %F","mimetype":"video/mp4;video/webm"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			e := Env{"HOME": home, "XDG_DATA_HOME": filepath.Join(home, "data")}
			component := filepath.Join(home, "component")
			if err := os.MkdirAll(component, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(component, "icon.svg"), []byte("<svg/>"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(component, "plugin.json"), []byte(tc.manifest), 0600); err != nil {
				t.Fatal(err)
			}
			if err := SyncPluginEntries(e, []string{"test-app", "Test App", "Summary", component}); err != nil {
				t.Fatal(err)
			}
			body, err := os.ReadFile(filepath.Join(e["XDG_DATA_HOME"], "applications", "inir-plugin-test-app.desktop"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(body), "\nExec=python3 \""+component+"/scripts/open_with.py\" %F\n") {
				t.Fatalf("expanded Exec missing: %s", body)
			}
			if !strings.Contains(string(body), "\nMimeType=video/mp4;video/webm;\n") {
				t.Fatalf("MimeType missing trailing semicolon: %s", body)
			}
		})
	}
}

func TestSyncPluginEntriesDesktopFallback(t *testing.T) {
	cases := []struct {
		name     string
		manifest string
	}{
		{"missing", ""},
		{"invalid", "{"},
		{"without desktop", `{"name":"Test App"}`},
		{"empty desktop", `{"desktop":{}}`},
		{"empty exec", `{"desktop":{"exec":"   "}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			e := Env{"HOME": home, "XDG_DATA_HOME": filepath.Join(home, "data")}
			component := filepath.Join(home, "component")
			if err := os.MkdirAll(component, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(component, "icon.svg"), []byte("<svg/>"), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.manifest != "" {
				if err := os.WriteFile(filepath.Join(component, "plugin.json"), []byte(tc.manifest), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := SyncPluginEntries(e, []string{"test-app", "Test App", "Summary", component}); err != nil {
				t.Fatal(err)
			}
			body, err := os.ReadFile(filepath.Join(e["XDG_DATA_HOME"], "applications", "inir-plugin-test-app.desktop"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(body), "\nExec=inir test-app toggle\n") || strings.Contains(string(body), "\nMimeType=") {
				t.Fatalf("unexpected fallback entry: %s", body)
			}
		})
	}
}
