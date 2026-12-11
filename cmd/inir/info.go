package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/snowarch/inir-cli/internal/deps"
	"github.com/snowarch/inir-cli/internal/doctor"
	"github.com/snowarch/inir-cli/internal/installer"
	"github.com/snowarch/inir-cli/internal/payload"
	"github.com/snowarch/inir-cli/internal/session"
	"github.com/snowarch/inir-cli/internal/shell"
	"github.com/snowarch/inir-cli/internal/updatecheck"
)

func runInfo(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "Usage: inir info")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	writeInfo(ctx, doctor.NewEnv(), os.Stdout)
	return 0
}

func writeInfo(ctx context.Context, e *doctor.Env, out io.Writer) {
	v := e.Version()
	mode := v.InstallMode()
	version, commit := v.Field("version"), v.Field("commit")
	if mode == "repo-link" && isGitCheckout(e.RepoRoot) {
		if data, err := os.ReadFile(filepath.Join(e.RepoRoot, "VERSION")); err == nil {
			version = strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
		}
		commit = valueOr(gitValue(e.RepoRoot, "rev-parse", "--short", "HEAD"), commit)
	}
	dist, _ := deps.DetectDistribution("/")
	kernel, _ := exec.CommandContext(ctx, "uname", "-r").Output()
	desktop := session.Env{}
	for _, key := range []string{"XDG_CURRENT_DESKTOP", "NIRI_SOCKET", "UMBRIEL_SOCKET", "HYPRLAND_INSTANCE_SIGNATURE"} {
		desktop[key] = e.Getenv(key)
	}
	compositor := session.Compositor(desktop)
	if compositor == "" && e.Getenv("SWAYSOCK") != "" {
		compositor = "Sway"
	}
	generated := filepath.Join(e.StateHome, "quickshell", "user", "generated")
	config := filepath.Join(e.ConfDir, "config.json")
	family := "unknown"
	if data, err := os.ReadFile(config); err == nil {
		var cfg struct {
			Family string `json:"panelFamily"`
		}
		if json.Unmarshal(data, &cfg) == nil {
			family = valueOr(cfg.Family, "ii")
		}
	}
	wallpaper := "none"
	if data, err := os.ReadFile(filepath.Join(generated, "theme-meta.json")); err == nil {
		var theme struct {
			Wallpaper string `json:"wallpaper"`
			Source    string `json:"source_path"`
		}
		if json.Unmarshal(data, &theme) == nil {
			wallpaper = filepath.Base(valueOr(theme.Wallpaper, valueOr(theme.Source, "none")))
		}
	}
	remote := "unavailable"
	if v.UpdateStrategy() == "package-manager" {
		remote = "package-managed"
	} else if isGitCheckout(e.RepoRoot) {
		var buf bytes.Buffer
		var result struct {
			Relation string `json:"repoRelation"`
		}
		if updatecheck.Command(ctx, []string{e.RepoRoot}, &buf, io.Discard) == 0 && json.Unmarshal(buf.Bytes(), &result) == nil {
			remote = valueOr(map[string]string{"current": "up to date", "behind": "update available", "ahead": "ahead of remote", "diverged": "diverged"}[result.Relation], "unknown")
		} else {
			remote = "offline or missing remote"
		}
	}
	runtimeState := "unknown"
	switch mode {
	case "package-managed":
		runtimeState = "externally managed"
	case "repo-link":
		if status, err := exec.CommandContext(ctx, "git", "-C", e.RepoRoot, "status", "--porcelain").Output(); err == nil {
			n := len(strings.FieldsFunc(string(status), func(r rune) bool { return r == '\n' }))
			runtimeState = "clean"
			if n > 0 {
				runtimeState = fmt.Sprintf("%d local repo change(s)", n)
			}
		}
	case "repo-copy":
		if e.RuntimeDir == "" {
			runtimeState = "runtime missing"
			break
		}
		manifest := filepath.Join(e.RuntimeDir, ".inir-manifest")
		if _, err := os.Stat(manifest); err == nil {
			mods, err := payload.InstalledModifications(ctx, e.RuntimeDir, e.RepoRoot)
			adds, addErr := payload.InstalledAdditions(ctx, e.RuntimeDir, manifest, e.RepoRoot)
			if err == nil && addErr == nil {
				runtimeState = "clean"
				if len(mods)+len(adds) > 0 {
					runtimeState = fmt.Sprintf("%d modified, %d added", len(mods), len(adds))
				}
			}
		}
	}
	launcher, _ := exec.LookPath("inir")
	backupCount := 0
	if entries, err := os.ReadDir(filepath.Join(e.StateHome, "quickshell", "user-mods")); err == nil {
		for _, entry := range entries {
			if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
				backupCount++
			}
		}
	}
	fmt.Fprintln(out, "iNiR System Information")
	for _, row := range [][2]string{
		{"Distro", valueOr(dist.Name, "unknown")}, {"Kernel", valueOr(strings.TrimSpace(string(kernel)), "unknown")},
		{"Session", valueOr(e.Getenv("XDG_SESSION_TYPE"), "unknown")},
		{"Compositor", valueOr(compositor, valueOr(e.Getenv("XDG_CURRENT_DESKTOP"), "Not detected"))},
		{"Shell", filepath.Base(valueOr(e.Getenv("SHELL"), "unknown"))},
		{"Version", valueOr(version, "unknown") + " (" + valueOr(commit, "unknown") + ")"}, {"Mode", mode},
		{"Updates", v.UpdateStrategy()}, {"Family", family}, {"Wallpaper", wallpaper},
		{"Config", config}, {"State", generated}, {"Runtime", valueOr(e.RuntimeDir, "(missing)")},
		{"Repo", e.RepoRoot}, {"Launcher", valueOr(launcher, "(not found in PATH)")}, {"Remote", remote},
		{"Runtime State", runtimeState}, {"Preserved Mods", fmt.Sprintf("%d backups", backupCount)},
	} {
		fmt.Fprintf(out, "%-16s %s\n", row[0]+":", row[1])
	}
	fmt.Fprintln(out, "\nQuick Health")
	if e.RuntimeDir == "" {
		fmt.Fprintln(out, "Runtime payload missing")
	} else if shell.Running(e.RuntimeDir) {
		fmt.Fprintln(out, "Shell is running")
	} else {
		fmt.Fprintln(out, "Shell is not running")
	}
	var snapshots bytes.Buffer
	if installer.SnapshotCommand(ctx, []string{"list", filepath.Join(e.StateHome, "quickshell", "snapshots")}, &snapshots, io.Discard) == 0 {
		fmt.Fprintf(out, "%d snapshot(s) available\n", strings.Count(snapshots.String(), "\n"))
	} else {
		fmt.Fprintln(out, "Snapshot list unavailable")
	}
	if st, err := os.Stat(e.ServiceUnit().Path()); err == nil && st.Mode().IsRegular() {
		fmt.Fprintln(out, "User service file present")
	} else {
		fmt.Fprintln(out, "User service file missing")
	}
}
