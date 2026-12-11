package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/snowarch/inir-cli/internal/session"
)

func hasExecutable(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func ytDlpExecutable() (string, error) {
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		data = filepath.Join(home, ".local", "share")
	}
	if path, err := exec.LookPath(filepath.Join(data, "inir", "yt-dlp", "yt-dlp")); err == nil {
		return path, nil
	}
	return exec.LookPath("yt-dlp")
}

func runMediaProbe(args []string) int {
	if len(args) != 1 {
		return 2
	}
	switch args[0] {
	case "browser":
		code := 0
		if !hasExecutable("plasma-browser-integration-host") {
			code++
		}
		if !hasExecutable("wtype") {
			code += 10
		}
		return code
	case "mpv-mpris":
		home, err := os.UserHomeDir()
		if err != nil {
			return 1
		}
		st, err := os.Stat("/usr/lib/mpv-mpris/mpris.so")
		if err != nil || !st.Mode().IsRegular() {
			return 1
		}
		for _, path := range []string{"/etc/mpv/scripts/mpris.so", filepath.Join(home, ".config/mpv/scripts/mpris.so")} {
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				return 1
			}
		}
		return 0
	case "ytmusic":
		var missing []string
		path, err := ytDlpExecutable()
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			out, queryErr := exec.CommandContext(ctx, path, "--help").Output()
			cancel()
			if queryErr != nil || !strings.Contains(string(out), "--js-runtimes") {
				err = fmt.Errorf("incompatible yt-dlp")
			}
		}
		if err != nil {
			missing = append(missing, "yt-dlp>=2025.11.12")
		}
		for _, bin := range []string{"mpv", "deno"} {
			if !hasExecutable(bin) {
				missing = append(missing, bin)
			}
		}
		if len(missing) > 0 {
			fmt.Fprintln(os.Stderr, strings.Join(missing, " "))
			return 1
		}
		fmt.Println(path)
		return 0
	case "browsers":
		home, err := os.UserHomeDir()
		if err != nil {
			return 1
		}
		for _, path := range []string{".mozilla/firefox", ".config/google-chrome", ".config/chromium", ".config/BraveSoftware", ".config/vivaldi", ".config/opera", ".config/microsoft-edge", ".zen", ".librewolf", ".floorp", ".waterfox"} {
			full := filepath.Join(home, path)
			if st, err := os.Stat(full); err == nil && st.IsDir() {
				fmt.Println(full)
			}
		}
		return 0
	}
	return 2
}

func runMediaBrowserKey(args []string) int {
	if len(args) != 3 || (args[1] != "p" && args[1] != "n") || (args[2] != "niri" && args[2] != "socket") {
		return 2
	}
	if _, err := strconv.ParseUint(args[0], 10, 64); err != nil {
		return 2
	}
	if !hasExecutable("wtype") {
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if args[2] == "niri" {
		if err := exec.CommandContext(ctx, "niri", "msg", "action", "focus-window", "--id", args[0]).Run(); err != nil {
			return 1
		}
	}
	time.Sleep(80 * time.Millisecond)
	err := exec.CommandContext(ctx, "wtype", "-M", "shift", "-k", args[1]).Run()
	time.Sleep(50 * time.Millisecond)
	if err != nil {
		return 1
	}
	return 0
}

// Copy the authenticated jar before handing the same supervised process to mpv.
func runMediaWithCookies(args []string) int {
	if len(args) < 3 || args[2] != "mpv" {
		return 2
	}
	if err := exec.Command("install", "-Dm600", "--", args[0], args[1]).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "inir media cookies:", err)
		return 1
	}
	path, err := exec.LookPath("mpv")
	if err == nil {
		err = syscall.Exec(path, args[2:], os.Environ())
	}
	fmt.Fprintln(os.Stderr, "inir media:", err)
	return 1
}

func runXembedProxy(args []string) int {
	if len(args) != 1 {
		return 2
	}
	path, err := exec.LookPath("xembedsniproxy")
	if err != nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	env := session.NewEnv(os.Environ())
	var cmd *exec.Cmd
	if session.NewSystemd(env.Get("XDG_RUNTIME_DIR")).Usable() {
		cmd = exec.CommandContext(ctx, "systemd-run", "--user", "--quiet", "--collect", "--unit=inir-xembedsniproxy", "--service-type=exec",
			"--property=BindsTo=inir.service", "--property=After=inir.service", "--property=Restart=on-failure", "--property=RestartSec=1s",
			"--setenv=QT_NO_XDG_DESKTOP_PORTAL=1", "--setenv=QT_QPA_PLATFORM=xcb", path)
	} else {
		cmd = exec.CommandContext(ctx, "sv", "up", args[0])
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return 1
	}
	return 0
}
