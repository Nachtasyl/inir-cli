package payload

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestUserChangesPreserveBeforeUpdate(t *testing.T) {
	ctx := context.Background()
	target, repo, backups := t.TempDir(), t.TempDir(), t.TempDir()
	put(t, target, "modules/changed.qml", "changed")
	put(t, target, "modules/new file.qml", "added")
	put(t, target, "modules/shipped.qml", "shipped")
	put(t, target, "docs/outside.qml", "not payload")
	put(t, target, "HubScan.qml", "generated")
	put(t, repo, "modules/shipped.qml", "shipped")
	hash := sha256.Sum256([]byte("before"))
	manifest := filepath.Join(target, ".ii-manifest")
	put(t, target, ".ii-manifest", fmt.Sprintf("# ii-manifest v2\nmodules/changed.qml:%x\n", hash))
	changed, err := installedModifications(ctx, target, ".ii-manifest", "")
	if err != nil || !reflect.DeepEqual(changed, []string{"modules/changed.qml"}) {
		t.Fatalf("changed: %v %v", changed, err)
	}
	added, err := InstalledAdditions(ctx, target, manifest, repo)
	if err != nil || !reflect.DeepEqual(added, []string{"modules/new file.qml"}) {
		t.Fatalf("added: %v %v", added, err)
	}
	backup, err := preserveUserChanges(ctx, target, backups, "abc1234", changed[0], added[0], 5)
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{
		"modules/changed.qml": "changed", "_additions/modules/new file.qml": "added",
	} {
		got, err := os.ReadFile(filepath.Join(backup, file))
		if err != nil || string(got) != want {
			t.Fatalf("%s: %s %v", file, got, err)
		}
	}
	data, err := os.ReadFile(filepath.Join(backup, "metadata.json"))
	var meta UserChangesMetadata
	if err != nil || json.Unmarshal(data, &meta) != nil || meta.Modified != 1 || meta.Added != 1 || meta.FromCommit != "abc1234" {
		t.Fatalf("metadata: %s, %v", data, err)
	}
}

func TestUserChangesFailsWithoutPartialBackup(t *testing.T) {
	ctx := context.Background()
	target, backups, outside := t.TempDir(), t.TempDir(), t.TempDir()
	put(t, target, "safe.qml", "keep")
	put(t, outside, "private.qml", "private")
	if err := os.Symlink(filepath.Join(outside, "private.qml"), filepath.Join(target, "linked.qml")); err != nil {
		t.Fatal(err)
	}
	for _, unsafe := range []string{"linked.qml", "missing.qml", "../private.qml", "safe.qml"} {
		if p, err := preserveUserChanges(ctx, target, backups, "unknown", "safe.qml\n"+unsafe, "", 5); err == nil {
			t.Fatalf("unsafe input %q published %s", unsafe, p)
		}
		files, err := os.ReadDir(backups)
		if err != nil || len(files) != 0 {
			t.Fatalf("partial backup: %v %v", files, err)
		}
	}
}

func TestRestorePreservedUserChanges(t *testing.T) {
	source, target := t.TempDir(), t.TempDir()
	put(t, source, "modules/changed.qml", "my edit")
	put(t, source, "_additions/modules/new.qml", "my addition")
	put(t, source, "metadata.json", "{}")
	put(t, target, "modules/changed.qml", "shipped")
	backup, err := os.OpenRoot(source)
	if err != nil {
		t.Fatal(err)
	}
	defer backup.Close()
	files, err := SavedUserChanges(backup)
	if err != nil || len(files) != 2 {
		t.Fatalf("files: %v %v", files, err)
	}
	for _, f := range files {
		if f.Path == "modules/changed.qml" {
			if err := RestoreUserChanges(backup, target, []SavedUserChange{f}, io.Discard); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(target, "modules/new.qml")); !os.IsNotExist(err) {
		t.Fatalf("unexpected addition: %v", err)
	}
	if err := RestoreUserChanges(backup, target, files, io.Discard); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"modules/changed.qml": "my edit", "modules/new.qml": "my addition"} {
		got, err := os.ReadFile(filepath.Join(target, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s: %s %v", name, got, err)
		}
	}
	outside := t.TempDir()
	put(t, outside, "private.qml", "untouched")
	if err := os.Symlink(outside, filepath.Join(target, "linked")); err != nil {
		t.Fatal(err)
	}
	put(t, source, "linked/private.qml", "unsafe")
	files, err = SavedUserChanges(backup)
	if err != nil {
		t.Fatal(err)
	}
	if err := RestoreUserChanges(backup, target, files, io.Discard); err == nil {
		t.Fatal("linked destination was accepted")
	}
	if got, _ := os.ReadFile(filepath.Join(outside, "private.qml")); string(got) != "untouched" {
		t.Fatal("external file changed")
	}
}

func TestLegacyRuntimePreserved(t *testing.T) {
	_, repo := fixture(t)
	dir, backups := t.TempDir(), t.TempDir()
	put(t, dir, "modules/common/Main.qml", "custom")
	put(t, dir, ".ii-manifest", "old")
	put(t, dir, "scripts/run.sh", "#!/bin/sh\ntrue\n")
	out := new(strings.Builder)
	if err := compareLegacy(t.Context(), dir, repo, out); err != nil || out.String() != "modules/common/Main.qml\n" {
		t.Fatal(err, out.String())
	}
	backup, err := preserveChanges(t.Context(), dir, backups, "", "", "", 5, true)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(backup, "legacy-runtime/modules/common/Main.qml")); err != nil || string(b) != "custom" {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(backup, "legacy-runtime/.ii-manifest")); !os.IsNotExist(err) {
		t.Fatal("manifest copied")
	}
}
