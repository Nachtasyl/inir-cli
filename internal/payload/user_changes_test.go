package payload

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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
