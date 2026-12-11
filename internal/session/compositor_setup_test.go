package session

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCompositorPolicy(t *testing.T) {
	root := t.TempDir()
	conf := filepath.Join(root, "inir")
	config := filepath.Join(root, "config")
	if !UmbrielWanted(conf) || !HyprlandWanted(conf, config) {
		t.Fatal("default policy")
	}
	if err := SetCompositorChoice(conf, "niri"); err != nil || UmbrielWanted(conf) {
		t.Fatalf("Niri policy: %v", err)
	}
	if err := SetCompositorChoice(conf, "both"); err != nil || !UmbrielWanted(conf) {
		t.Fatalf("both policy: %v", err)
	}
	if err := SetCompositorChoice(conf, "invalid"); err == nil || CompositorChoice(conf) != "both" {
		t.Fatal("invalid policy accepted")
	}
	if err := SetHyprlandWanted(conf, false); err != nil || HyprlandWanted(conf, config) {
		t.Fatalf("disable: %v", err)
	}
	if err := SetHyprlandWanted(conf, true); err != nil || !HyprlandWanted(conf, config) {
		t.Fatalf("enable: %v", err)
	}
	integrationPut(t, filepath.Join(config, "hypr/hyprland.lua"), "personal config", 0644)
	if HyprlandWanted(conf, config) {
		t.Fatal("would overwrite personal config")
	}
	choice := filepath.Join(conf, "compositor")
	personal := filepath.Join(root, "personal")
	integrationPut(t, personal, "my data", 0600)
	if err := os.Remove(choice); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(personal, choice); err != nil {
		t.Fatal(err)
	}
	if err := SetCompositorChoice(conf, "niri"); err == nil || integrationRead(t, personal) != "my data" {
		t.Fatal("changed personal target")
	}
}

func TestInstallJayConfig(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "jay/config.toml")
	integrationPut(t, filepath.Join(src, "config.toml"), "managed Jay config", 0644)
	for _, want := range []string{"installed", "current", "foreign"} {
		if want == "foreign" {
			integrationPut(t, dst, "personal Jay config", 0600)
		}
		got, err := InstallJayConfig(src, dst)
		if err != nil || got.State != want {
			t.Fatalf("%s: %+v %v", want, got, err)
		}
	}
	if integrationRead(t, dst) != "personal Jay config" {
		t.Fatal("overwrote personal config")
	}
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(src, "config.toml"), dst); err != nil {
		t.Fatal(err)
	}
	if got, err := InstallJayConfig(src, dst); err != nil || got.State != "foreign" {
		t.Fatalf("link: %+v %v", got, err)
	}
}

func TestRemoveCompositorWants(t *testing.T) {
	root := t.TempDir()
	user := filepath.Join(root, "systemd/user")
	sd := NewSystemd(filepath.Join(root, "run"))
	link := func(unit string) string { return filepath.Join(user, unit+".wants/inir.service") }
	for _, unit := range []string{"niri.service", "umbriel.service", "hyprland-session.target"} {
		path := link(unit)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../inir.service", path); err != nil {
			t.Fatal(err)
		}
	}
	if err := sd.RemoveCompositorWants(user, "umbriel.service"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link("umbriel.service")); !os.IsNotExist(err) {
		t.Fatal("link not removed")
	}
	for _, unit := range []string{"niri.service", "hyprland-session.target"} {
		if _, err := os.Readlink(link(unit)); err != nil {
			t.Fatal(err)
		}
	}
	if err := sd.RemoveCompositorWants(user, "niri.service"); err == nil {
		t.Fatal("removed Niri")
	}
	integrationPut(t, link("umbriel.service"), "personal", 0644)
	if err := sd.RemoveCompositorWants(user, "umbriel.service"); err == nil || integrationRead(t, link("umbriel.service")) != "personal" {
		t.Fatal("removed nonlink")
	}
}
