package session

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sddmFixture(t *testing.T, distro string) (Env, string, string) {
	t.Helper()
	root = t.TempDir()
	t.Cleanup(func() { root = "" })
	e, repo := integrationFixture(t)
	bin := t.TempDir()
	e["PATH"] = bin + ":" + os.Getenv("PATH")
	t.Setenv("PATH", e["PATH"])
	trace := filepath.Join(e["HOME"], "commands")
	e["TRACE"] = trace
	e["SYMBOLS"] = filepath.Join(repo, "symbols.ttf")
	integrationPut(t, e["SYMBOLS"], "symbols", 0644)
	integrationPut(t, root+"/etc/os-release", "ID="+distro+"\n", 0644)
	for name, script := range map[string]string{
		"sddm":             "exit 0",
		"niri":             "exit 0",
		"fc-match":         "printf '%s' \"$SYMBOLS\"",
		"fc-query":         "printf 'Material Symbols Rounded'",
		"inir-accel":       "printf 'accel %s\\n' \"$*\" >> \"$TRACE\"",
		"systemd-tmpfiles": "printf 'tmpfiles %s\\n' \"$*\" >> \"$TRACE\"",
		"systemctl":        "printf 'systemctl %s\\n' \"$*\" >> \"$TRACE\"\ncase \"$*\" in\n'is-enabled gdm.service') exit 0;;\n'is-enabled '*) exit 1;;\n'enable --force sddm.service') exit \"${FAIL_ENABLE:-0}\";;\nesac",
	} {
		integrationPut(t, filepath.Join(bin, name), "#!/bin/sh\n"+script+"\n", 0755)
	}
	t.Setenv("INIR_ACCEL", filepath.Join(bin, "inir-accel"))
	for name, contents := range map[string]string{
		"dots/sddm/pixel/Main.qml":                "main",
		"dots/sddm/pixel/fluent/power.svg":        "icon",
		"dots/sddm/niri-greeter.kdl":              "greeter",
		"modules/common/widgets/shapes/Shape.qml": "shape",
		"assets/fonts/rubik/Rubik-Regular.ttf":    "rubik",
		"assets/fonts/inter/Inter-Regular.ttf":    "inter",
		"assets/images/default_wallpaper.png":     "default wallpaper",
	} {
		integrationPut(t, filepath.Join(repo, name), contents, 0644)
	}
	return e, repo, trace
}

func TestNativeSDDMThemeInstallAndRefresh(t *testing.T) {
	e, repo, trace := sddmFixture(t, "arch")
	var out, stderr bytes.Buffer
	if rc := SDDMThemeCommand(context.Background(), e, []string{"--probe"}, strings.NewReader(""), &out, &stderr); rc != 0 || out.String() != "sddm-theme-v1\n" {
		t.Fatalf("probe: %d %q", rc, out.String())
	}
	if err := os.MkdirAll(root+"/run/systemd/system", 0755); err != nil {
		t.Fatal(err)
	}
	legacy := root + "/etc/sddm.conf.d/inir-theme.conf"
	integrationPut(t, legacy, sddmThemeConf, 0644)
	foreign := root + "/etc/sddm.conf.d/20-personal.conf"
	integrationPut(t, foreign, "[General]\nInputMethod=personal\n", 0644)
	run := func(apply, enable, greeter, answer string) {
		t.Helper()
		out.Reset()
		stderr.Reset()
		if rc := SDDMThemeCommand(context.Background(), e, []string{repo, apply, enable, greeter}, strings.NewReader(answer), &out, &stderr); rc != 0 {
			t.Fatalf("install %d: %s %s", rc, out.String(), stderr.String())
		}
	}
	run("no", "no", "niri", "")
	themeDir := root + "/usr/share/sddm/themes/ii-pixel"
	for name, want := range map[string]string{
		"Main.qml": "main", "fluent/power.svg": "icon", "shapes/Shape.qml": "shape",
		"fonts/Rubik-Regular.ttf": "rubik", "fonts/Inter-Regular.ttf": "inter",
		"fonts/MaterialSymbolsRounded.ttf": "symbols", "assets/background.png": "default wallpaper",
	} {
		if got := integrationRead(t, filepath.Join(themeDir, name)); got != want {
			t.Fatalf("%s: %q", name, got)
		}
	}
	conf := root + "/etc/sddm.conf.d/99-inir-theme.conf"
	if integrationRead(t, conf) != sddmThemeConf || isFile(legacy) {
		t.Fatal("legacy theme selection was not migrated")
	}
	greeter := root + "/etc/sddm.conf.d/98-inir-greeter.conf"
	if !strings.Contains(integrationRead(t, greeter), "DisplayServer=wayland\n") || integrationRead(t, root+"/usr/share/inir/sddm/niri-greeter.kdl") != "greeter" {
		t.Fatal("missing Niri greeter configuration")
	}
	main := filepath.Join(themeDir, "Main.qml")
	before, _ := os.Stat(main)
	integrationPut(t, filepath.Join(themeDir, "assets/background.png"), "personal wallpaper", 0644)
	run("no", "no", "keep", "")
	after, _ := os.Stat(main)
	if !os.SameFile(before, after) || integrationRead(t, filepath.Join(themeDir, "assets/background.png")) != "personal wallpaper" {
		t.Fatal("refresh replaced an unchanged file or personal wallpaper")
	}
	integrationPut(t, conf, "[Theme]\nCurrent=breeze\n", 0644)
	integrationPut(t, legacy, "[Theme]\nCurrent=personal\n", 0644)
	run("ask", "no", "x11", "n\n")
	if sddmCurrent(conf) != "breeze" || sddmCurrent(legacy) != "personal" || isFile(greeter) || integrationRead(t, foreign) != "[General]\nInputMethod=personal\n" {
		t.Fatal("refresh changed foreign theme or display-manager policy")
	}
	if log := integrationRead(t, trace); strings.Contains(log, "systemctl") || strings.Count(log, "accel sddm-sync") != 3 {
		t.Fatalf("unexpected commands: %s", log)
	}
}

func TestNativeSDDMEnableAndFailureOrdering(t *testing.T) {
	e, repo, trace := sddmFixture(t, "arch")
	if err := os.MkdirAll(root+"/run/systemd/system", 0755); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	e["FAIL_ENABLE"] = "1"
	args := []string{repo, "yes", "yes", "keep"}
	if rc := SDDMThemeCommand(context.Background(), e, args, strings.NewReader(""), &out, &stderr); rc == 0 {
		t.Fatal("reported successful service activation after failure")
	}
	if log := integrationRead(t, trace); strings.Contains(log, "systemctl disable") {
		t.Fatalf("disabled existing login service after failure: %s", log)
	}
	e["FAIL_ENABLE"] = "0"
	if rc := SDDMThemeCommand(context.Background(), e, args, strings.NewReader(""), &out, &stderr); rc != 0 {
		t.Fatalf("activate %d: %s", rc, stderr.String())
	}
	log := integrationRead(t, trace)
	if !strings.Contains(log, "systemctl enable --force sddm.service\nsystemctl is-enabled gdm.service\nsystemctl disable gdm.service\n") {
		t.Fatalf("activation order: %s", log)
	}
}

func TestNativeSDDMPersistentTheme(t *testing.T) {
	e, repo, trace := sddmFixture(t, "aerynos")
	var out, stderr bytes.Buffer
	if rc := SDDMThemeCommand(context.Background(), e, []string{repo, "yes", "no", "niri"}, strings.NewReader(""), &out, &stderr); rc != 0 {
		t.Fatalf("install %d: %s", rc, stderr.String())
	}
	if integrationRead(t, root+"/var/lib/inir/sddm/ii-pixel/Main.qml") != "main" || integrationRead(t, root+"/var/lib/inir/sddm/niri-greeter.kdl") != "greeter" {
		t.Fatal("theme or greeter is not persistent")
	}
	conf := root + "/etc/tmpfiles.d/inir-sddm.conf"
	if integrationRead(t, conf) != "L+ /usr/share/sddm/themes/ii-pixel - - - - /var/lib/inir/sddm/ii-pixel\n" || !strings.Contains(integrationRead(t, trace), "tmpfiles --create "+conf) {
		t.Fatal("persistent theme link is missing")
	}
}
