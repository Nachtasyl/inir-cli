package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/snowarch/inir-cli/internal/ipc"
)

func TestLauncherDirExplicit(t *testing.T) {
	root := t.TempDir()
	payload := filepath.Join(root, "payload with spaces")
	if err := os.Mkdir(payload, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(payload, "shell.qml"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "installed")
	if err := os.Symlink(payload, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", root)
	t.Setenv("INIR_RUNTIME_DIR", link)
	if got, err := launcherDir(""); err != nil || got != payload {
		t.Fatalf("resolved %q: %v", got, err)
	}
	if _, err := launcherDir(filepath.Join(root, "missing")); err == nil {
		t.Fatal("invalid explicit directory fell back to the installed payload")
	}
}

func TestNamedIPCArgs(t *testing.T) {
	for _, test := range []struct {
		args []string
		dir  string
		call []string
		help bool
	}{
		{[]string{"wallpaper-selector", "-c", "/test path", "--", "open", "literal value"}, "/test path", []string{"wallpaper-selector", "open", "literal value"}, false},
		{[]string{"lock", "status"}, "", []string{"lock", "status"}, false},
		{[]string{"bar", "-c", "/test path", "--help"}, "/test path", []string{"bar"}, true},
		{[]string{"bar"}, "", []string{"bar"}, false},
	} {
		dir, call, help, ok := namedIPCArgs(test.args)
		if !ok || dir != test.dir || help != test.help || !reflect.DeepEqual(call, test.call) {
			t.Fatalf("%v: %q %v %v %v", test.args, dir, call, help, ok)
		}
	}
	for _, args := range [][]string{nil, {"bar", "-c"}, {"bar", "-c", ""}, {"bar", "--unknown"}} {
		if _, _, _, ok := namedIPCArgs(args); ok {
			t.Fatalf("accepted invalid arguments: %v", args)
		}
	}
}

func TestNativeIPCMessagesAndOptionalPanel(t *testing.T) {
	var out bytes.Buffer
	reg := &ipc.Registry{Targets: []ipc.Target{
		{Name: "wallpaperSelector", Description: "Wallpaper selector. Open the panel."},
		{Name: "lock", Description: "Lock the screen"},
	}}
	unknownTarget(&out, "wallpap", reg)
	if !strings.Contains(out.String(), "wallpaperSelector") || !strings.Contains(out.String(), "Did you mean?") || strings.Contains(out.String(), "Lock the screen") {
		t.Fatalf("unexpected suggestions: %q", out.String())
	}
	for _, function := range []string{"close", "hide", "deactivate", "dismiss"} {
		if ipcNeedsShell(function) {
			t.Fatalf("%s would start a stopped shell", function)
		}
	}
	if !ipcNeedsShell("toggle") || !ipcNeedsShell("open") {
		t.Fatal("opening actions cannot start shell")
	}
	config := filepath.Join(t.TempDir(), "config.json")
	if equalizerDisabled(config) {
		t.Fatal("missing config should use shell defaults")
	}
	for _, fixture := range []struct {
		json     string
		disabled bool
	}{
		{`{"enabledPanels":["iiEqualizer"]}`, false},
		{`{"enabledPanels":["iiAudio"]}`, true},
		{`{}`, true},
		{`invalid`, true},
	} {
		if err := os.WriteFile(config, []byte(fixture.json), 0600); err != nil {
			t.Fatal(err)
		}
		if equalizerDisabled(config) != fixture.disabled {
			t.Fatalf("unexpected panel state for %s", fixture.json)
		}
	}
}

func TestBrowserArgs(t *testing.T) {
	for _, tt := range []struct{ args, want []string }{
		{[]string{"-c", "/path with spaces", "--", "--new-window", "https://example.org/a b"}, []string{"--new-window", "https://example.org/a b"}},
		{[]string{"https://example.org", "--profile", "name"}, []string{"https://example.org", "--profile", "name"}},
		{nil, nil},
	} {
		got, help, ok := browserArgs(tt.args)
		if !ok || help || !reflect.DeepEqual(got, tt.want) {
			t.Fatalf("%v: %v %v", tt.args, got, ok)
		}
	}
	if _, _, ok := browserArgs([]string{"--config"}); ok {
		t.Fatal("missing config argument accepted")
	}
	if _, help, ok := browserArgs([]string{"-c", "/tmp", "--help"}); !ok || !help {
		t.Fatal("help after config flag must not launch the browser")
	}
}

func TestIPCArgs(t *testing.T) {
	for _, test := range []struct {
		args []string
		dir  string
		call []string
	}{
		{[]string{"bar", "toggle"}, "", []string{"bar", "toggle"}},
		{[]string{"-c", "/path with spaces", "--", "bar", "toggle", "literal argument"}, "/path with spaces", []string{"bar", "toggle", "literal argument"}},
		{[]string{"--config", "/other", "settings", "open"}, "/other", []string{"settings", "open"}},
	} {
		dir, call, ok := ipcArgs(test.args)
		if !ok || dir != test.dir || !reflect.DeepEqual(call, test.call) {
			t.Fatalf("%v: %q %v %v", test.args, dir, call, ok)
		}
	}
	for _, args := range [][]string{nil, {"-c"}, {"--help"}, {"bar"}, {"bar", "--help"}} {
		if _, _, ok := ipcArgs(args); ok {
			t.Fatalf("invalid call accepted: %v", args)
		}
	}
}

func TestIPCDispatchDoesNotReplayOperationFailures(t *testing.T) {
	for _, test := range []struct {
		name, script, stdout, stderr string
		code                         int
	}{
		{"operational failure", "printf 'changed\\n'; printf 'connection closed\\n' >&2; exit 47", "changed\n", "connection closed\n", 47},
		{"ambiguous delivery", "printf 'Could not reach instance abc: connection reset\\n' >&2; exit 255", "", "Could not reach instance abc: connection reset\n", 255},
		{"bad argument", "printf 'Unable to parse argument 1 as int.\\n' >&2; exit 255", "", "Unable to parse argument 1 as int.\n", 255},
		{"function absent", "printf 'Function not found.\\n' >&2; exit 255", "", "Function not found.\n", 255},
		{"partial output", "printf 'changed\\n'; printf 'Target not found.\\n' >&2; exit 255", "changed\n", "Target not found.\n", 255},
		{"nonprotocol status", "printf 'Target not found.\\n' >&2; exit 47", "", "Target not found.\n", 47},
		{"signal", "kill -TERM $$", "", "", 143},
		{"success", "printf 'result\\n'; printf 'notice\\n' >&2", "result\n", "notice\n", 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			var out, stderr bytes.Buffer
			code := runTargetCommand(func() *exec.Cmd {
				calls++
				return exec.Command("sh", "-c", test.script)
			}, nil, &out, &stderr, 0)
			if calls != 1 || code != test.code || out.String() != test.stdout || stderr.String() != test.stderr {
				t.Fatalf("calls=%d code=%d stdout=%q stderr=%q", calls, code, &out, &stderr)
			}
		})
	}
}

func TestIPCRetriesOnlyConfirmedReadiness(t *testing.T) {
	for _, message := range []string{"Target not found.", "Not ready to accept queries yet."} {
		calls := 0
		var out, stderr bytes.Buffer
		code := runTargetCommand(func() *exec.Cmd {
			calls++
			if calls == 1 {
				return exec.Command("sh", "-c", "printf '%s\\n' \"$1\" >&2; exit 255", "_", message)
			}
			return exec.Command("sh", "-c", "printf 'ready\\n'")
		}, nil, &out, &stderr, 0)
		if calls != 2 || code != 0 || out.String() != "ready\n" || stderr.Len() != 0 {
			t.Fatalf("%s: calls=%d code=%d out=%q stderr=%q", message, calls, code, &out, &stderr)
		}
	}
	var out, stderr bytes.Buffer
	code := runTargetCommand(func() *exec.Cmd { return exec.Command("/nonexistent-inir-test-qs") }, nil, &out, &stderr, 0)
	if code != 1 || !strings.Contains(stderr.String(), "inir ipc:") {
		t.Fatalf("missing executable: %d %q", code, &stderr)
	}
}
