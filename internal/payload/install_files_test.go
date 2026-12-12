package payload

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallFilePreservesLinksAndLedger(t *testing.T) {
	root := t.TempDir()
	put(t, root, "source", "new configuration")
	put(t, root, "personal/target", "old configuration")
	src := filepath.Join(root, "source")
	target := filepath.Join(root, "config with spaces")
	ledger := filepath.Join(root, "installed_listfile")
	if err := os.Symlink("personal/target", target); err != nil {
		t.Fatal(err)
	}
	if err := installFile(src, target, ledger); err != nil {
		t.Fatal(err)
	}
	if link, err := os.Readlink(target); err != nil || link != "personal/target" {
		t.Fatalf("personal link changed: %q %v", link, err)
	}
	if data, _ := os.ReadFile(target); string(data) != "new configuration" {
		t.Fatalf("copy: %s", data)
	}
	if err := installFile(target, target, ledger); err != nil {
		t.Fatal(err)
	}
	if err := installFile(src, filepath.Join(root, "new/sub/file"), ledger); err != nil {
		t.Fatal(err)
	}
	if err := sortInstalledList(ledger, ledger); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(ledger); string(data) != target+"\n"+filepath.Join(root, "new/sub/file")+"\n" {
		t.Fatalf("ledger: %q", data)
	}
	if err := installFile(src, filepath.Join(root, "personal"), ledger); err == nil {
		t.Fatal("overwrote directory")
	}
}

func TestBackupClashesExactNames(t *testing.T) {
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("rsync unavailable")
	}
	root := t.TempDir()
	defaults, config, backup := filepath.Join(root, "defaults"), filepath.Join(root, "config"), filepath.Join(root, "backup")
	for _, name := range []string{"space dir/file", "[literal].ini", "linked", "new"} {
		put(t, defaults, name, "default")
	}
	for _, name := range []string{"space dir/extra", "[literal].ini", "unrelated"} {
		put(t, config, name, "personal")
	}
	if err := os.Symlink("unrelated", filepath.Join(config, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := backupClashes(context.Background(), defaults, config, backup, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"space dir/extra", "[literal].ini"} {
		if data, _ := os.ReadFile(filepath.Join(backup, name)); string(data) != "personal" {
			t.Fatalf("backup missing %s", name)
		}
	}
	if link, _ := os.Readlink(filepath.Join(backup, "linked")); link != "unrelated" {
		t.Fatalf("backup link = %q", link)
	}
	for _, name := range []string{"unrelated", "new"} {
		if _, err := os.Lstat(filepath.Join(backup, name)); !os.IsNotExist(err) {
			t.Fatalf("unexpected backup %s: %v", name, err)
		}
	}
}

func TestInstallFilesFailureDoesNotRecord(t *testing.T) {
	root := t.TempDir()
	ledger := filepath.Join(root, "ledger")
	put(t, root, "target", "personal")
	if err := installFile(filepath.Join(root, "missing"), filepath.Join(root, "target"), ledger); err == nil {
		t.Fatal("accepted missing source")
	}
	if data, _ := os.ReadFile(filepath.Join(root, "target")); strings.TrimSpace(string(data)) != "personal" {
		t.Fatal("original was overwritten")
	}
	if _, err := os.Stat(ledger); !os.IsNotExist(err) {
		t.Fatal("failed installation was recorded")
	}
}

func TestInstallDir(t *testing.T) {
	tree, root := fixture(t)
	dst := filepath.Join(t.TempDir(), "config with spaces")
	ledger := filepath.Join(t.TempDir(), "list")
	put(t, dst, "obsolete", "old")
	put(t, root, "scripts/config.toml", "defaults")
	if err := os.Symlink("/nix/store/missing", filepath.Join(dst, "managed")); err != nil {
		t.Fatal(err)
	}
	run := func() error {
		return tree.installDir(t.Context(), filepath.Join(root, "scripts"), dst, ledger, []string{"--delete", "--exclude=/config.toml"}, io.Discard)
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"obsolete", "source-only.sh", "config.toml"} {
		if _, err := os.Stat(filepath.Join(dst, name)); !os.IsNotExist(err) {
			t.Fatal(name)
		}
	}
	if _, err := os.Readlink(filepath.Join(dst, "managed")); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(ledger); err != nil || string(b) != filepath.Join(dst, "run.sh")+"\n" {
		t.Fatalf("%s %v", b, err)
	}
	if err := os.Symlink("/etc", filepath.Join(root, "scripts", "outside")); err != nil {
		t.Fatal(err)
	}
	if run() == nil {
		t.Fatal("escaping source link accepted")
	}
}

func TestSetupAssetsPreserveUserFiles(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
	put(t, src, "templates.json", `{"templates":[{"output":"builtin"}]}`)
	put(t, dst, "config.toml", "[templates.custom]")
	ledger := filepath.Join(root, "installed")
	if err := mergeTemplates(src, dst, ledger); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "templates.json")); !os.IsNotExist(err) {
		t.Fatal("legacy settings shadowed")
	}
	put(t, dst, "templates.json", `{"meta":123,"templates":[{"output":"builtin"},{"output":"custom"},{"output":"~/.config/gtk-4.0/gtk.css"}]}`)
	for range 2 {
		if err := mergeTemplates(src, dst, ledger); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join(dst, "templates.json"))
	if err != nil || !strings.Contains(string(b), "custom") || !strings.Contains(string(b), "123") || strings.Contains(string(b), "gtk.css") || strings.Count(string(b), "builtin") != 1 {
		t.Fatal(string(b), err)
	}
	put(t, src, "thumbs/a.webp", "thumb")
	put(t, src, "b.webp", "full")
	put(t, src, "c.jpg", "image")
	put(t, dst, "c.jpg", "mine")
	var first strings.Builder
	if err := copyWalls(src, dst, true, &first); err != nil {
		t.Fatal(err)
	}
	if first.String() != filepath.Join(dst, "c.jpg")+"\n" {
		t.Fatal(first.String())
	}
	if _, err := os.Stat(filepath.Join(dst, "a.webp")); !os.IsNotExist(err) {
		t.Fatal("thumbnail installed")
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "c.jpg")); string(b) != "mine" {
		t.Fatal("wallpaper overwritten")
	}
	put(t, dst, "gtk-3.0/settings.ini", "gtk-icon-theme-name=F&/oo")
	put(t, dst, "kdeglobals", "[Other]\nTheme=keep\n[Icons]\nTheme=old\n")
	if err := syncIconTheme(dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "kdeglobals")); string(b) != "[Other]\nTheme=keep\n[Icons]\nTheme=F&/oo\n" {
		t.Fatal(string(b))
	}
}

func TestPrepareUserStateAndPreferences(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	core, cache, state := filepath.Join(root, "config/inir"), filepath.Join(root, "cache"), filepath.Join(root, "state")
	marker := filepath.Join(core, "installed_true")
	put(t, root, ".local/share/inir-uninstall-backup-01/inir/config.json", `{"hotspot":{"password":"kept"}}`)
	put(t, root, ".local/share/inir-uninstall-backup-01/quickshell-state/todo.json", "tasks")
	put(t, cache, "quickshell/notifications/notifications.json", "notifications")
	for range 2 {
		if err := prepareUserState(t.Context(), core, marker, state, cache, io.Discard); err != nil {
			t.Fatal(err)
		}
		if err := setupPreference(filepath.Join(core, "config.json"), "hotspot", "password", ""); err != nil {
			t.Fatal(err)
		}
		if err := finishConfig(marker, filepath.Join(core, "installed_listfile")); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{"config/inir/config.json": `{"hotspot":{"password":"kept"}}`, "state/quickshell/user/todo.json": "tasks", "state/quickshell/user/notifications.json": "notifications", "config/inir/installed_listfile": marker + "\n"} {
		if b, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(b) != want {
			t.Fatal(name, string(b), err)
		}
	}
}
