package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/snowarch/inir-cli/internal/shell"
)

var (
	logANSI    = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	logAddress = regexp.MustCompile(`0x[0-9a-fA-F]+`)
	logIssue   = regexp.MustCompile(`(?i)(WARN|ERROR|CRIT|FATAL|Binding loop|TypeError|ReferenceError|is not a type|unavailable|non-existent)`)
)

// runLogs reads the selected shell's Quickshell log without routing through the Bash launcher.
func runLogs(args []string) int {
	dir, pid, running := windowShell("")
	qs := ""
	if running {
		var ok bool
		qs, ok = shell.Exe(fmt.Sprint(pid))
		if !ok {
			fmt.Fprintln(os.Stderr, "Could not identify the running iNiR process")
			return 1
		}
	} else {
		var err error
		dir, err = sessionDir("", os.Getenv("INIR_RUNTIME_DIR"), shell.ConfigDirs())
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		data := os.Getenv("XDG_DATA_HOME")
		if data == "" {
			data = filepath.Join(os.Getenv("HOME"), ".local/share")
		}
		qs = shell.LaunchRuntime(data, func(name string) string {
			path, _ := exec.LookPath(name)
			return path
		})
		if qs == "" {
			fmt.Fprintln(os.Stderr, "qs not found")
			return 1
		}
	}

	argv := []string{"-p", dir, "log"}
	if len(args) > 0 && args[0] == "--full" {
		argv = append(argv, "--rules", "*=true")
		argv = append(argv, args[1:]...)
		return runTargetCommand(func() *exec.Cmd {
			cmd := exec.Command(qs, argv...)
			cmd.Env = shellIPCEnv()
			return cmd
		}, os.Stdin, os.Stdout, os.Stderr, 500*time.Millisecond)
	}
	if len(args) > 0 && args[0] == "--issues" {
		output, code := readQSLog(qs, argv)
		if code != 0 {
			return code
		}
		fmt.Print(filterLogIssues(output))
		return 0
	}

	lines := 50
	if len(args) > 0 {
		if args[0] != "-n" && args[0] != "--lines" || len(args) < 2 {
			fmt.Fprintln(os.Stderr, "Usage: inir logs [--issues|--full|[-n|--lines] COUNT]")
			return 1
		}
		parsed, err := strconv.Atoi(args[1])
		if err != nil || parsed < 0 {
			fmt.Fprintln(os.Stderr, "inir logs: line count must be a non-negative integer")
			return 1
		}
		lines = parsed
	}
	output, code := readQSLog(qs, argv)
	if code != 0 {
		return code
	}
	if lines == 0 {
		return 0
	}
	all := bytes.Split(bytes.TrimSuffix(output, []byte("\n")), []byte("\n"))
	if len(output) == 0 {
		return 0
	}
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	for _, line := range all {
		if len(line) > 0 {
			_, _ = os.Stdout.Write(line)
		}
		fmt.Println()
	}
	return 0
}

func readQSLog(qs string, argv []string) ([]byte, int) {
	for attempt := 0; ; attempt++ {
		cmd := exec.Command(qs, argv...)
		cmd.Env = shellIPCEnv()
		output, err := cmd.Output()
		if err == nil {
			return output, 0
		}
		if exit, ok := err.(*exec.ExitError); ok {
			message := strings.TrimSpace(string(exit.Stderr))
			if attempt == 0 && exit.ExitCode() == 255 && len(output) == 0 &&
				(message == "Target not found." || message == "Not ready to accept queries yet.") {
				time.Sleep(500 * time.Millisecond)
				continue
			}
			if len(exit.Stderr) > 0 {
				_, _ = os.Stderr.Write(exit.Stderr)
			}
			if exit.ExitCode() >= 0 {
				return output, exit.ExitCode()
			}
		}
		fmt.Fprintln(os.Stderr, "inir logs:", err)
		return output, 1
	}
}

func filterLogIssues(output []byte) string {
	counts := make(map[string]int)
	order := make([]string, 0)
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(logANSI.ReplaceAllString(scanner.Text(), ""))
		if !logIssue.MatchString(line) {
			continue
		}
		line = logAddress.ReplaceAllString(line, "0x_")
		if _, exists := counts[line]; !exists {
			order = append(order, line)
		}
		counts[line]++
	}
	if len(order) == 0 {
		return "No warnings or errors since the shell started.\n"
	}
	var result strings.Builder
	for _, line := range order {
		fmt.Fprintf(&result, "%5d  %s\n", counts[line], line)
	}
	return result.String()
}
