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
