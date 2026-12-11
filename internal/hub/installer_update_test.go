package hub

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestChooseInstallerUpdates(t *testing.T) {
	item := func(id, kind string) Item {
		return Item{"id": id, "kind": kind, "compatible": true, "update": true}
	}
	held := item("held-panel", "component")
	held["reachReview"] = []string{"network"}
	offline := item("offline-panel", "component")
	offline["sourceOffline"] = true
	blocked := item("blocked-panel", "component")
	blocked["blocked"] = "dependency"
	conflict := item("conflict-panel", "component")
	conflict["conflict"] = true
	incompatible := item("incompatible-panel", "component")
	incompatible["compatible"] = false
	items := []Item{item("panel", "component"), item("colour", "theme"), held, offline, blocked, conflict, incompatible}
	all := chooseInstallerUpdates(items, false)
	if !all.code || !reflect.DeepEqual(all.ids, []string{"panel", "colour"}) || !reflect.DeepEqual(all.held, []string{"held-panel", "offline-panel"}) {
		t.Fatalf("all: %+v", all)
	}
	data := chooseInstallerUpdates(items, true)
	if data.code || !reflect.DeepEqual(data.ids, []string{"colour"}) {
		t.Fatalf("data: %+v", data)
	}
}

func TestInstallerUpdateCheckpoint(t *testing.T) {
	for _, mode := range []string{"verified", "rollback", "unconfirmed", "concurrent", "data-only", "wrong-baseline"} {
		t.Run(mode, func(t *testing.T) {
			e := transactionEnv(t)
			source := filepath.Join(t.TempDir(), "source")
			e.Sources = []string{source}
			const id = "fixture-panel"
			offer := func(version string) {
				t.Helper()
				data, hash := packageFixture(t, map[string]string{"plugin.json": `{"id":"` + id + `","kind":"component","version":"` + version + `"}`, "file": version})
				pkg := id + "-" + version + ".tar.gz"
				writeFixture(t, filepath.Join(source, pkg), string(data))
				b, err := json.Marshal(map[string]any{"schema": 1, "items": []Item{{"id": id, "kind": "component", "version": version, "provides": "modules/" + id, "package": pkg, "sha256": hash, "permissions": []string{}}}})
				if err != nil {
					t.Fatal(err)
				}
				writeFixture(t, filepath.Join(source, "index.json"), string(b))
			}
			offer("1.0.0")
			if _, err := e.Install([]string{id}); err != nil {
				t.Fatal(err)
			}
			registry := filepath.Join(e.State, "installed.json")
			before, err := os.ReadFile(registry)
			if err != nil {
				t.Fatal(err)
			}
			previous := filepath.Join(e.State, "last-good")
			if err := e.Checkpoint(previous); err != nil {
				t.Fatal(err)
			}
			offer("1.0.1")
			var log bytes.Buffer
			var concurrentRegistry string
			calls := 0
			restart := func() int {
				calls++
				switch mode {
				case "rollback":
					if calls == 1 {
						return 1
					}
				case "unconfirmed":
					return 2
				case "concurrent":
					// Simulate another publication after the update. Its registry
					// must not be overwritten by the first update's rollback.
					current, err := os.ReadFile(registry)
					if err != nil {
						t.Fatal(err)
					}
					concurrentRegistry = string(current) + "\n"
					writeFixture(t, registry, concurrentRegistry)
					return 1
				}
				return 0
			}
			baseline := ""
			if mode == "wrong-baseline" {
				baseline = "absent"
			}
			got, err := e.UpdateInstalled(mode == "data-only", baseline, restart, &log)
			staged, _ := filepath.Glob(filepath.Join(e.State, ".update-*", "hub"))
			version := "1.0.1"
			switch mode {
			case "verified":
				if err != nil || calls != 1 || got == "" || len(staged) != 0 {
					t.Fatalf("verified: %q %v calls=%d staged=%v", got, err, calls, staged)
				}
			case "rollback":
				if Code(err) != 24 || calls != 2 || len(staged) != 0 {
					t.Fatalf("rollback: %v calls=%d staged=%v", err, calls, staged)
				}
				version = "1.0.0"
				assertFixture(t, registry, string(before))
			case "unconfirmed":
				if err != nil || calls != 1 || got == "" || len(staged) != 1 {
					t.Fatalf("unconfirmed: %q %v calls=%d staged=%v", got, err, calls, staged)
				}
			case "concurrent":
				if Code(err) != 24 || calls != 1 || len(staged) != 1 {
					t.Fatalf("concurrent: %v calls=%d staged=%v", err, calls, staged)
				}
				assertFixture(t, registry, concurrentRegistry)
			case "data-only", "wrong-baseline":
				if (mode == "data-only" && err != nil) || (mode == "wrong-baseline" && Code(err) != ExitConflict) || calls != 0 || len(staged) != 0 {
					t.Fatalf("skipped: %q %v calls=%d staged=%v", got, err, calls, staged)
				}
				version = "1.0.0"
				assertFixture(t, registry, string(before))
			}
			assertFixture(t, filepath.Join(e.target("component", id), "file"), version)
			_, _, old, err := readCheckpoint(previous)
			if err != nil || !bytes.Equal(old, before) {
				t.Fatalf("lost previous checkpoint: %v", err)
			}
		})
	}
}
