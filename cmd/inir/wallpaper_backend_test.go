package main

import (
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/snowarch/inir-cli/internal/session"
)

func TestWallpaperProcessOwnership(t *testing.T) {
	env := session.Env{"WAYLAND_DISPLAY": "wayland-1", "XDG_RUNTIME_DIR": "/run/user/1000"}
	for _, tc := range []struct {
		other session.Env
		ok    bool
	}{
		{env, true},
		{session.Env{"WAYLAND_DISPLAY": "wayland-1", "XDG_RUNTIME_DIR": "/tmp/nest"}, false},
		{session.Env{"WAYLAND_DISPLAY": "wayland-2", "XDG_RUNTIME_DIR": "/run/user/1000"}, false},
		{session.Env{}, false},
	} {
		if got := wallpaperSessionMatches(env, tc.other); got != tc.ok {
			t.Errorf("match %v: got %v", tc.other, got)
		}
	}
	if wallpaperSessionMatches(session.Env{}, session.Env{}) {
		t.Fatal("missing session identifiers must not match")
	}
	for _, argv := range [][]string{
		{"awww-daemon", "--namespace", "other"},
		{"awww-daemon", "-nother"},
		{"awww-daemon", "--namespace=other"},
	} {
		if awwwProcess("awww-daemon", argv) {
			t.Errorf("matched namespaced daemon: %v", argv)
		}
	}
	if !awwwProcess("awww-daemon", []string{"/usr/bin/awww-daemon", "--no-cache"}) ||
		awwwProcess("awww", []string{"awww", "query"}) {
		t.Fatal("incorrect daemon recognition")
	}
	host := "/config/inir/modules/shared/background/WebWallpaperHost.qml"
	match := webWallpaperProcess(host, "DP-1")
	if !match("qml", []string{"/usr/bin/qml6", host, "--", "--screen", "DP-1", "/wall.html"}) ||
		match("qml", []string{"/usr/bin/qml6", host, "--", "--screen", "DP-2", "/wall.html"}) ||
		match("qml", []string{"/usr/bin/qml6", host + ".backup", "--", "--screen", "DP-1", "/wall.html"}) ||
		match("inir", []string{"inir", host, "--", "--screen", "DP-1", "/wall.html"}) {
		t.Fatal("web wallpaper must match the exact host and output")
	}
}

func TestAwwwJobsKeepArguments(t *testing.T) {
	jobs, flags, ok := parseAwwwJobs([]string{"DP-1,DP-2", "/pictures/a b.png", "HDMI-A-1", "/pictures/c.png", "--", "--transition-type", "fade"})
	wantJobs := []awwwJob{{"DP-1,DP-2", "/pictures/a b.png"}, {"HDMI-A-1", "/pictures/c.png"}}
	if !ok || !reflect.DeepEqual(jobs, wantJobs) || !reflect.DeepEqual(flags, []string{"--transition-type", "fade"}) {
		t.Fatalf("jobs=%v flags=%v ok=%v", jobs, flags, ok)
	}
	if jobs, _, ok := parseAwwwJobs([]string{"--", "--resize", "crop"}); !ok || len(jobs) != 0 {
		t.Fatal("query-only reconciliation must remain valid")
	}
	for _, invalid := range [][]string{{"DP-1"}, {"DP-1", "image"}, {"DP-1", "", "--"}} {
		if _, _, ok := parseAwwwJobs(invalid); ok {
			t.Errorf("accepted invalid arguments: %v", invalid)
		}
	}
}

func TestAwwwSystemdReceivesNestedSession(t *testing.T) {
	dir := t.TempDir()
	run := filepath.Join(dir, "run")
	if err := os.MkdirAll(filepath.Join(run, "systemd"), 0700); err != nil {
		t.Fatal(err)
	}
	socket, err := net.Listen("unix", filepath.Join(run, "systemd/private"))
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	log := filepath.Join(dir, "manager.args")
	manager := filepath.Join(dir, "systemd-run")
	client := filepath.Join(dir, "awww")
	for path, script := range map[string]string{
		manager: "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$AW_TEST_LOG\"\n",
		client:  "#!/bin/sh\nexit 0\n",
	} {
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	env := session.NewEnv(os.Environ())
	env["AW_TEST_LOG"] = log
	env["WAYLAND_DISPLAY"] = "wayland-nest"
	env["XDG_RUNTIME_DIR"] = run
	startAwww(env, client, "/not/a/real/daemon")
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{
		"--user", "--collect", "--setenv=WAYLAND_DISPLAY=wayland-nest",
		"--setenv=XDG_RUNTIME_DIR=" + run, "--no-cache",
	} {
		if !strings.Contains(string(data), arg+"\n") {
			t.Errorf("missing systemd argument %q: %s", arg, data)
		}
	}
}
