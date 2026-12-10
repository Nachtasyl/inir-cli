package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRunLogsUsesNativeQSAndSelectedPayload(t *testing.T) {
	root := t.TempDir()
	payload := filepath.Join(root, "shell with spaces")
	if err := os.MkdirAll(payload, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(payload, "shell.qml"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(root, "data")
	qs := filepath.Join(data, "inir", "runtime", "current", "bin", "qs")
	if err := os.MkdirAll(filepath.Dir(qs), 0700); err != nil {
		t.Fatal(err)
	}
	argsFile := filepath.Join(root, "args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$ARGS_FILE\"\nprintf 'No warnings or errors since the shell started.\\n'\n"
	if err := os.WriteFile(qs, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(root, "run"))
	t.Setenv("INIR_RUNTIME_DIR", payload)
	t.Setenv("ARGS_FILE", argsFile)
	if code := runLogs([]string{"--full", "-n", "10"}); code != 0 {
		t.Fatalf("runLogs returned %d", code)
	}
	got, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-p", payload, "log", "--rules", "*=true", "-n", "10"}
	if lines := strings.Split(strings.TrimSpace(string(got)), "\n"); !reflect.DeepEqual(lines, want) {
		t.Fatalf("qs argv = %q, want %q", lines, want)
	}
}

func TestFilterLogIssuesDeduplicatesAndNormalizesAddresses(t *testing.T) {
	input := []byte("2026-12-10 WARN: DelegateModel::cancel: index out range 0x1234\n" +
		"2026-12-10 WARN: DelegateModel::cancel: index out range 0x5678\n" +
		"debug: normal line\n" +
		"ERROR: TypeError: missing target\n")
	want := "    2  2026-12-10 WARN: DelegateModel::cancel: index out range 0x_\n    1  ERROR: TypeError: missing target\n"
	if got := filterLogIssues(input); got != want {
		t.Fatalf("filtered issues = %q, want %q", got, want)
	}
	if got := filterLogIssues([]byte("clean log\n")); got != "No warnings or errors since the shell started.\n" {
		t.Fatalf("clean log = %q", got)
	}
}
