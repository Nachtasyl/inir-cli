package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/snowarch/inir-cli/internal/buildinfo"
	"github.com/snowarch/inir-cli/internal/doctor"
	"github.com/snowarch/inir-cli/internal/shell"
)

type versionFields interface {
	Field(...string) string
}

func versionField(v versionFields, names ...string) string {
	return v.Field(names...)
}

func runVersion(args []string) int {
	jsonOutput := false
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOutput = true
		case "-h", "--help":
			fmt.Fprintln(os.Stderr, "Usage: inir version [--json]")
			return 0
		default:
			fmt.Fprintf(os.Stderr, "Unknown option: %s\n", arg)
			return 1
		}
	}

	e := doctor.NewEnv()
	v := e.Version()
	runtimePath := e.RuntimeDir
	repo := e.RepoRoot
	installMode := v.InstallMode()
	updateStrategy := v.UpdateStrategy()
	if repo == "" {
		repo = versionField(v, "repoPath", "repo_path")
	}
	if runtimePath == "" {
		runtimePath = versionField(v, "runtime", "runtimeDir", "runtime_dir")
	}
	branch := ""
	if repo != "" {
		branch = gitValue(repo, "branch", "--show-current")
	}
	version := v.Field("version")
	if version == "" && e.SetupDir != "" {
		if data, err := os.ReadFile(filepath.Join(e.SetupDir, "VERSION")); err == nil {
			version = strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
		}
	}
	commit := v.Field("commit")
	source := v.Field("source")
	liveRepo := installMode == "repo-link" && repo != "" && isGitCheckout(repo)
	if liveRepo {
		if data, err := os.ReadFile(filepath.Join(repo, "VERSION")); err == nil {
			version = strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
		}
		commit = gitValue(repo, "rev-parse", "--short", "HEAD")
		source = "live checkout"
		if runtimePath == "" {
			runtimePath = repo
		}
	}
	if version == "" {
		version = "unknown"
	}
	if commit == "" {
		commit = "unknown"
	}

	if jsonOutput {
		if liveRepo {
			data := map[string]string{
				"version": version, "commit": commit, "installMode": "repo-link",
				"updateStrategy": "repo-setup", "runtime": runtimePath,
				"repoPath": repo, "branch": valueOr(branch, "unknown"),
			}
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			if err := enc.Encode(data); err != nil {
				fmt.Fprintln(os.Stderr, "inir version:", err)
				return 1
			}
			return 0
		}
		if path := versionRecordPath(e); path != "" {
			data, err := os.ReadFile(path)
			if err == nil && json.Valid(data) {
				_, _ = os.Stdout.Write(data)
				if len(data) == 0 || data[len(data)-1] != '\n' {
					fmt.Println()
				}
				return 0
			}
		}
		data := map[string]string{"version": version, "runtime": valueOr(runtimePath, e.SetupDir)}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(data); err != nil {
			fmt.Fprintln(os.Stderr, "inir version:", err)
			return 1
		}
		return 0
	}

	fmt.Printf("iNiR %s\n", version)
	fmt.Printf("commit: %s\n", commit)
	fmt.Printf("install mode: %s\n", installMode)
	fmt.Printf("update strategy: %s\n", updateStrategy)
	if source != "" {
		fmt.Printf("source: %s\n", source)
	}
	fmt.Printf("runtime: %s\n", valueOr(runtimePath, "(missing)"))
	if repo != "" {
		fmt.Printf("repo: %s\n", repo)
	}
	if branch != "" {
		fmt.Printf("branch: %s\n", branch)
		if branch != "main" && branch != "master" && branch != "prerelease" {
			fmt.Println("note: neither stable nor prerelease")
		}
	}
	printPartVersions(repo)
	return 0
}

func runStatus(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "Usage: inir status")
		return 1
	}
	e := doctor.NewEnv()
	v := e.Version()
	version := v.Field("version")
	commit := v.Field("commit")
	if e.RepoRoot != "" && v.InstallMode() == "repo-link" {
		if data, err := os.ReadFile(filepath.Join(e.RepoRoot, "VERSION")); err == nil {
			version = strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
		}
		if head := gitValue(e.RepoRoot, "rev-parse", "--short", "HEAD"); head != "" {
			commit = head
		}
	}
	if version == "" {
		version = "unknown"
	}
	fmt.Println("iNiR Status")
	fmt.Printf("Installed Version: %s\n", version)
	fmt.Printf("Installed Commit: %s\n", valueOr(commit, "unknown"))
	fmt.Printf("Install Mode: %s\n", v.InstallMode())
	fmt.Printf("Updates: %s\n", v.UpdateStrategy())
	fmt.Printf("Runtime Path: %s\n", valueOr(e.RuntimeDir, "(missing)"))
	if e.RepoRoot != "" {
		fmt.Printf("Repo Path: %s\n", e.RepoRoot)
		branch := gitValue(e.RepoRoot, "branch", "--show-current")
		if branch != "" {
			fmt.Printf("Branch: %s\n", branch)
			if upstream := gitValue(e.RepoRoot, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"); upstream != "" {
				fmt.Printf("Tracks: %s\n", upstream)
			}
		}
		if out, err := exec.Command("git", "-C", e.RepoRoot, "status", "--short").Output(); err == nil {
			state := "clean"
			if strings.TrimSpace(string(out)) != "" {
				state = "modified"
			}
			fmt.Printf("Local Changes: %s\n", state)
		}
	}
	if e.RuntimeDir != "" && shell.Running(e.RuntimeDir) {
		fmt.Println("Shell: running")
	} else if e.RuntimeDir != "" {
		fmt.Println("Shell: stopped")
	}
	if kernel, err := exec.Command("uname", "-srm").Output(); err == nil {
		fmt.Printf("Kernel: %s\n", strings.TrimSpace(string(kernel)))
	}
	fmt.Println("\nHealth Checks")
	report := doctor.Run(e, doctor.Options{Offline: true})
	for _, step := range report.Steps {
		fmt.Printf("[%s] %s\n", strings.ToUpper(string(step.Status)), step.Title)
		for _, line := range step.Lines {
			if line.Level == doctor.LevelPass {
				continue
			}
			fmt.Printf("  - %s\n", line.Text)
		}
	}
	fmt.Printf("\nHealth: %d passed, %d failed, %d fixable\n", report.Summary.Passed, report.Summary.Failed, report.Summary.Fixable)
	return 0
}

func versionRecordPath(e *doctor.Env) string {
	candidates := []string{}
	if e.RuntimeDir != "" {
		candidates = append(candidates, filepath.Join(e.RuntimeDir, "version.json"))
	}
	if e.ConfDir != "" {
		candidates = append(candidates, filepath.Join(e.ConfDir, "version.json"))
	}
	candidates = append(candidates,
		filepath.Join(e.ConfigHome, "quickshell", "inir", "version.json"),
		filepath.Join(e.Getenv("INIR_SYSTEM_RUNTIME_DIR_LOCAL"), "version.json"),
		filepath.Join(e.Getenv("INIR_SYSTEM_RUNTIME_DIR"), "version.json"),
	)
	for _, path := range candidates {
		if path == "version.json" || path == "" {
			continue
		}
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

func printPartVersions(repo string) {
	if repo == "" {
		return
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(os.Getenv("HOME"), ".local", "share")
	}
	var pins struct {
		CLI struct {
			Version string `json:"version"`
		} `json:"cli"`
		Parts map[string]struct {
			Version string `json:"version"`
		} `json:"parts"`
	}
	if raw, err := os.ReadFile(filepath.Join(repo, "sdata", "prebuilt.json")); err == nil {
		_ = json.Unmarshal(raw, &pins)
	}
	cliVersion := strings.TrimSpace(buildinfo.Version)
	if cliVersion == "" {
		cliVersion = "unknown"
	}
	partVersion("inir-cli", cliVersion, pins.CLI.Version)
	for _, part := range []struct{ id, link string }{{"qs-rs", "runtime/current"}, {"inir-accel", "accel/current"}, {"inir-files", "files/current"}} {
		current := ""
		if target, err := os.Readlink(filepath.Join(data, "inir", part.link)); err == nil {
			current = filepath.Base(target)
		}
		want := pins.Parts[part.id].Version
		if part.id == "qs-rs" && runtime.GOARCH != "amd64" {
			want = ""
			if current == "" {
				current = "Quickshell (no qs-rs build for this CPU)"
			}
		}
		if part.id == "inir-files" && want == "" && current == "" {
			continue
		}
		partVersion(part.id, current, want)
	}
}

func partVersion(name, current, pinned string) {
	if pinned != "" && current != pinned {
		fmt.Printf("%s: %s (this iNiR pins %s; run inir update)\n", name, valueOr(current, "not installed"), pinned)
		return
	}
	fmt.Printf("%s: %s\n", name, valueOr(current, "not installed"))
}

func gitValue(repo string, args ...string) string {
	if repo == "" {
		return ""
	}
	argv := append([]string{"-C", repo}, args...)
	out, err := exec.Command("git", argv...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func isGitCheckout(path string) bool {
	if path == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		return false
	}
	return true
}

func valueOr(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}
