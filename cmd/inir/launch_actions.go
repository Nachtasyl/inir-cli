package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/snowarch/inir-cli/internal/session"
	"golang.org/x/sys/unix"
)

func applicationEnvironment(env session.Env, manager map[string]string) session.Env {
	for _, key := range []string{
		"QT_SCALE_FACTOR", "QT_SCALE_FACTOR_ROUNDING_POLICY", "QT_WAYLAND_FORCE_DPI",
		"QT_FONT_DPI", "QT_AUTO_SCREEN_SCALE_FACTOR", "QT_SCREEN_SCALE_FACTORS",
		"GDK_SCALE", "GDK_DPI_SCALE", "QSG_ATLAS_WIDTH", "QSG_ATLAS_HEIGHT", "QT_LOGGING_RULES",
		"QS_DISABLE_CRASH_HANDLER", "MALLOC_CONF", "mesa_glthread", "DRIRC_CONFIGDIR",
	} {
		if manager[key] != "" {
			env[key] = manager[key]
		} else {
			delete(env, key)
		}
	}
	for _, key := range strings.Fields(env["INIR_SHELL_GPU_POLICY_VARS"]) {
		if manager[key] != "" {
			env[key] = manager[key]
		} else {
			delete(env, key)
		}
	}
	env.Unset("INIR_SHELL_GPU_POLICY_VARS", "INIR_DISABLE_HOT_RELOAD", "INIR_CLI", "INIR_BASH_LAUNCHER")
	for _, key := range []string{
		"QT_QPA_PLATFORM", "QT_QPA_PLATFORMTHEME", "QT_STYLE_OVERRIDE", "ELECTRON_OZONE_PLATFORM_HINT",
		"XDG_RUNTIME_DIR", "XDG_SESSION_TYPE", "XDG_CURRENT_DESKTOP", "XDG_SESSION_DESKTOP",
		"DESKTOP_SESSION", "XCURSOR_THEME", "XCURSOR_SIZE", "LANG", "LC_ALL", "XDG_MENU_PREFIX",
		"GDK_BACKEND", "XAUTHORITY", "DBUS_SESSION_BUS_ADDRESS", "SSH_AUTH_SOCK", "_JAVA_AWT_WM_NONREPARENTING",
	} {
		if !env.Has(key) && manager[key] != "" {
			env[key] = manager[key]
		}
	}
	if p := manager["PATH"]; p != "" {
		merged := strings.Split(p, ":")
		seen := map[string]bool{}
		for _, dir := range merged {
			seen[dir] = true
		}
		for _, dir := range strings.Split(env["PATH"], ":") {
			if dir != "" && !seen[dir] {
				merged = append(merged, dir)
				seen[dir] = true
			}
		}
		env["PATH"] = strings.Join(merged, ":")
	}
	for _, key := range []string{
		"DISPLAY", "WAYLAND_DISPLAY", "NIRI_SOCKET", "UMBRIEL_SOCKET",
		"QT_PLUGIN_PATH", "QML2_IMPORT_PATH", "QML_IMPORT_PATH",
	} {
		if manager[key] != "" {
			env[key] = manager[key]
		}
	}
	if env["DISPLAY"] != "" && env["_JAVA_AWT_WM_NONREPARENTING"] == "" {
		env["_JAVA_AWT_WM_NONREPARENTING"] = "1"
	}
	return env
}

func execApplication(args []string, env []string) int {
	if len(args) == 0 || args[0] == "" {
		return 2
	}
	bin, err := exec.LookPath(args[0])
	if err == nil {
		err = syscall.Exec(bin, args, env)
	}
	fmt.Fprintln(os.Stderr, "inir launch:", err)
	return 127
}

func runExecAt(args []string) int {
	if len(args) < 2 {
		return 2
	}
	if args[0] != "" && os.Chdir(args[0]) == nil {
		if pwd, err := os.Getwd(); err == nil {
			_ = os.Setenv("PWD", pwd)
		}
	}
	return execApplication(args[1:], os.Environ())
}

func runParentBound(args []string) int {
	if len(args) < 2 {
		return 2
	}
	parent, err := strconv.Atoi(args[0])
	if err != nil || parent <= 1 {
		return 2
	}
	// The signal is set on the calling Linux thread; exec must run on it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(syscall.SIGTERM), 0, 0, 0); err != nil {
		fmt.Fprintln(os.Stderr, "inir parent bound:", err)
		return 1
	}
	if os.Getppid() != parent {
		return 1
	}
	return execApplication(args[1:], os.Environ())
}

func runLaunchApp(args []string) int {
	if len(args) < 3 {
		return 2
	}
	desc, dir, command := args[0], args[1], args[2:]
	env := session.NewEnv(os.Environ())
	run := env["XDG_RUNTIME_DIR"]
	if run == "" {
		run = fmt.Sprintf("/run/user/%d", os.Getuid())
	}
	manager := session.NewSystemd(run)
	env = applicationEnvironment(env, manager.Environment())
	// LookPath must resolve programs against the application PATH, not the shell's.
	if env.Has("PATH") {
		_ = os.Setenv("PATH", env["PATH"])
	}
	if dir != "" && os.Chdir(dir) == nil {
		if pwd, err := os.Getwd(); err == nil {
			env["PWD"] = pwd
		}
	}
	if path, err := exec.LookPath("systemd-run"); err == nil && manager.Usable() {
		argv := []string{path, "--user", "--quiet", "--collect", "--same-dir", "--scope"}
		if desc != "" {
			argv = append(argv, "--description="+desc)
		}
		argv = append(argv, "--")
		command = append(argv, command...)
	}
	return execApplication(command, env.List())
}

func directoryDesktopID(current string, isFile func(string) bool) string {
	current = strings.TrimSpace(current)
	lower := strings.ToLower(current)
	terminal := false
	for _, prefix := range []string{"kitty-open", "foot", "alacritty", "konsole", "xterm", "wezterm"} {
		terminal = terminal || strings.HasPrefix(lower, prefix)
	}
	if current != "" && !terminal && !strings.Contains(lower, "terminal") {
		return strings.TrimSuffix(current, ".desktop")
	}
	for _, candidate := range []string{"org.gnome.Nautilus", "org.kde.dolphin", "thunar", "nemo", "pcmanfm-qt"} {
		if isFile(filepath.Join("/usr/share/applications", candidate+".desktop")) {
			return candidate
		}
	}
	return ""
}

func runOpenDirectory(args []string) int {
	if len(args) != 1 || args[0] == "" {
		return 2
	}
	out, _ := exec.Command("xdg-mime", "query", "default", "inode/directory").Output()
	id := directoryDesktopID(string(out), func(path string) bool {
		st, err := os.Stat(path)
		return err == nil && st.Mode().IsRegular()
	})
	if id != "" {
		if _, err := exec.LookPath("gtk-launch"); err == nil {
			return execApplication([]string{"gtk-launch", id, args[0]}, os.Environ())
		}
	}
	return execApplication([]string{"xdg-open", args[0]}, os.Environ())
}

func powerCommand(systemd bool, args []string) []string {
	if len(args) < 1 || len(args) > 2 {
		return nil
	}
	switch args[0] {
	case "poweroff", "reboot", "suspend", "hibernate":
	default:
		return nil
	}
	if len(args) == 2 && (args[0] != "reboot" || args[1] != "--firmware-setup") {
		return nil
	}
	if systemd {
		return append(append([]string{"systemctl"}, args...), "-i")
	}
	return append([]string{"loginctl", "--ignore-inhibitors"}, args...)
}

func runPowerAction(args []string) int {
	st, err := os.Stat("/run/systemd/system")
	cmd := powerCommand(err == nil && st.IsDir(), args)
	return execApplication(cmd, os.Environ())
}
