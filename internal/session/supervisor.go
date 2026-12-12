package session

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func SupervisorCommand(ctx context.Context, e Env, args []string, out, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(out, "setup-supervisor-v1")
		return 0
	}
	if len(args) != 3 || (args[0] != "systemd" && args[0] != "turnstile" && args[0] != "runsvdir") {
		return 2
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := syncSupervisor(ctx, e, args[0], args[1] == "void", args[2] == "true"); err != nil {
		fmt.Fprintln(stderr, "setup supervisor:", err)
		return 1
	}
	fmt.Fprintln(out, args[0])
	return 0
}

const runHeader = "#!/bin/sh\n# Managed by iNiR.\n"

func syncRun(ctx context.Context, dir, body string, restart bool) error {
	if st, err := os.Lstat(dir); err == nil && !st.IsDir() {
		return nil
	}
	entry, err := integrationSnapshot(filepath.Join(dir, "run"))
	if err != nil {
		return err
	}
	if entry.info != nil && !strings.HasPrefix(string(entry.data), runHeader) {
		return nil
	}
	r := Runit{Dir: dir}
	if body == "" {
		if entry.info == nil {
			return nil
		}
		if status, _ := r.Status(); strings.HasPrefix(status, "run:") {
			if _, err := r.commandContext(ctx, "down"); err != nil {
				return err
			}
		}
		if err := entry.unchanged(); err != nil {
			return err
		}
		if err := os.Remove(entry.path); err != nil {
			return err
		}
		_ = os.Remove(dir)
		return nil
	}
	changed, err := entry.publish([]byte(runHeader+body+"\n"), "", 0755)
	if err == nil && changed && restart && entry.info != nil {
		if status, _ := r.Status(); strings.HasPrefix(status, "run:") {
			_, err = r.commandContext(ctx, "restart")
		}
	}
	return err
}

func turnstileDBus(e Env, root string) error {
	examples := e["INIR_TURNSTILE_EXAMPLES"]
	if examples == "" {
		examples = "/usr/share/examples/turnstile"
	}
	for _, name := range []string{"run", "check"} {
		src, err := integrationAsset(examples, "dbus."+name)
		if err != nil {
			return err
		}
		dst, err := integrationSnapshot(filepath.Join(root, "dbus", name))
		if err != nil {
			return err
		}
		if dst.info == nil {
			if _, err := dst.publish(src.data, "", 0755); err != nil {
				return err
			}
		}
	}
	conf, err := integrationSnapshot(filepath.Join(root, "turnstile-ready/conf"))
	if err != nil || conf.link != "" {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(string(conf.data), "\n"), "\n")
	found := false
	for i, line := range lines {
		if !strings.HasPrefix(line, "core_services=") {
			continue
		}
		found = true
		if strings.Contains(" "+strings.Trim(strings.TrimPrefix(line, "core_services="), "\"")+" ", " dbus ") {
			return nil
		}
		if !strings.HasPrefix(line, "core_services=\"") || !strings.HasSuffix(line, "\"") {
			return fmt.Errorf("check core_services in %s", conf.path)
		}
		lines[i] = strings.TrimSuffix(line, "\"") + " dbus\""
	}
	if !found {
		if len(conf.data) == 0 {
			lines = nil
		}
		lines = append(lines, `core_services="dbus"`)
	}
	mode := os.FileMode(0644)
	if conf.info != nil {
		mode = conf.info.Mode()
	}
	_, err = conf.publish([]byte(strings.Join(lines, "\n")+"\n"), "", mode)
	return err
}

func syncSupervisor(ctx context.Context, e Env, kind string, void, toolkit bool) error {
	cfg, err := integrationPath(e, "XDG_CONFIG_HOME", ".config")
	if err != nil {
		return err
	}
	bin, err := integrationPath(e, "XDG_BIN_HOME", ".local/bin")
	if err != nil {
		return err
	}
	root := filepath.Join(cfg, "service")
	turn := kind == "turnstile"
	system := kind == "systemd"
	r := Runit{Dir: filepath.Join(root, "inir"), Launcher: filepath.Join(bin, "inir")}
	if executable(r.Launcher) {
		entry, err := integrationSnapshot(filepath.Join(r.Dir, "run"))
		if err != nil {
			return err
		}
		if entry.info == nil || r.ownedRun() == nil {
			if _, err := entry.publish([]byte(r.script(turn)), "", 0755); err != nil {
				return err
			}
		}
	}
	prefix := "exec "
	if turn {
		if err := turnstileDBus(e, root); err != nil {
			return err
		}
		prefix += `chpst -e "$TURNSTILE_ENV_DIR" `
	}
	for _, name := range []string{"pipewire", "wireplumber", "pipewire-pulse", "xembedsniproxy", "ydotoold"} {
		if name == "ydotoold" && !void {
			continue
		}
		path, _ := exec.LookPath(name)
		service, body := name, ""
		if !system && path != "" {
			body = prefix + shellQuote(path)
		}
		switch name {
		case "xembedsniproxy":
			service = "inir-xembedsniproxy"
			if body != "" {
				body = `[ -n "${DISPLAY:-}" ] || exec pause
xembed_bin="$(command -v xembedsniproxy 2>/dev/null || true)"
[ -n "$xembed_bin" ] || exec pause
exec env QT_NO_XDG_DESKTOP_PORTAL=1 QT_QPA_PLATFORM=xcb "$xembed_bin"`
				if turn {
					body = prefix + "sh -c '\n" + body + "\n'"
				}
			}
		case "ydotoold":
			service = "ydotool"
			if !toolkit {
				path = ""
				body = ""
			}
			version := ""
			if path != "" {
				data, _ := exec.CommandContext(ctx, path, "--version").Output()
				version = strings.Join(strings.Fields(string(data)), " ")
				if body != "" {
					body = "# Version: " + version + "\n" + body
				}
			}
			if err := syncInputUnit(cfg, system, path, version); err != nil {
				return err
			}
		}
		if err := syncRun(ctx, filepath.Join(root, service), body, name == "ydotoold"); err != nil {
			return err
		}
	}
	launcher := r.Launcher
	if !executable(launcher) {
		launcher = "inir"
	}
	return syncStartup(cfg, kind, launcher)
}

func syncInputUnit(cfg string, system bool, path, version string) error {
	const unit = "ydotool.service"
	dir := filepath.Join(cfg, "systemd/user")
	dst, err := integrationSnapshot(filepath.Join(dir, unit))
	if err != nil {
		return err
	}
	if dst.info != nil && !strings.HasPrefix(string(dst.data), "# Managed by iNiR.\n") {
		return nil
	}
	if !system || path == "" {
		if dst.info == nil {
			return nil
		}
		if system {
			if _, err := systemctl(30*time.Second, "--user", "disable", "--now", unit); err != nil {
				return err
			}
		}
		if err := dst.unchanged(); err != nil {
			return err
		}
		link := filepath.Join(dir, "default.target.wants", unit)
		if target, _ := os.Readlink(link); target == dst.path || target == "../"+unit {
			if err := os.Remove(link); err != nil {
				return err
			}
		}
		return os.Remove(dst.path)
	}
	exe, err := serviceExec(path)
	if err != nil {
		return err
	}
	data := "# Managed by iNiR.\n# Version: " + version + "\n[Unit]\nDescription=ydotool input daemon\n\n[Service]\nExecStart=" + exe + "\nRestart=always\n\n[Install]\nWantedBy=default.target\n"
	changed, err := dst.publish([]byte(data), "", 0644)
	if err != nil {
		return err
	}
	if _, err = systemctl(15*time.Second, "--user", "daemon-reload"); err != nil {
		return err
	}
	if _, err = systemctl(30*time.Second, "--user", "enable", "--now", unit); err != nil {
		return err
	}
	if changed && dst.info != nil {
		_, err = systemctl(30*time.Second, "--user", "restart", unit)
	}
	return err
}

func syncStartup(cfg, kind, launcher string) error {
	path := filepath.Join(cfg, "niri/config.d/50-startup.kdl")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		path = filepath.Join(cfg, "niri/config.kdl")
	}
	entry, skip, check, err := profileSnapshot(path)
	if err != nil || skip || entry.info == nil {
		return err
	}
	const legacy = `spawn-at-startup "bash" "-c" "systemctl --user import-environment XDG_MENU_PREFIX && kbuildsycoca6"`
	const note = "// Do not add a compositor startup entry here or you'll get two shells."
	const header = `// Export XDG_MENU_PREFIX into the systemd user session and rebuild the
// sycoca database so KDE/Qt apps see the correct .desktop entries.`
	text := string(entry.data)
	for _, name := range []string{"systemd-environment", "turnstile-environment", "runsvdir-fallback"} {
		block := regexp.MustCompile(`(?ms)^[ \t]*// BEGIN inir-` + name + `\n.*?^[ \t]*// END inir-` + name + `[ \t]*\n?`)
		text = block.ReplaceAllString(text, "")
	}
	text = strings.ReplaceAll(text, header+"\n"+legacy+"\n", "")
	old := regexp.MustCompile(`(?m)^[ \t]*// iNiR is managed by the (user systemd service \(inir\.service\)|(?:runit|turnstile) user service \(service/inir\))\.\n[ \t]*` + regexp.QuoteMeta(note) + `\n?`)
	text = old.ReplaceAllString(text, "")
	var kept []string
	for _, line := range strings.Split(text, "\n") {
		s := strings.TrimSpace(line)
		if s == legacy || (strings.HasPrefix(s, "spawn-sh-at-startup") && strings.Contains(s, "runsvdir") && strings.Contains(s, "service")) {
			continue
		}
		kept = append(kept, line)
	}
	handoff := `spawn-at-startup ` + configQuote(launcher) + ` "__session-handoff" ` + configQuote(kind)
	label, name, body := "user systemd service (inir.service)", "systemd-environment", header+"\n"+handoff
	if kind != "systemd" {
		label, name = "turnstile user service (service/inir)", "turnstile-environment"
		if kind == "runsvdir" {
			label, name = "runit user service (service/inir)", "runsvdir-fallback"
		}
		body = handoff
	}
	text = strings.TrimRight(strings.Join(kept, "\n"), " \t\r\n") + "\n\n// iNiR is managed by the " + label + ".\n" + note + "\n\n// BEGIN inir-" + name + "\n" + body + "\n// END inir-" + name + "\n"
	if err := check(); err != nil {
		return err
	}
	_, err = entry.publish([]byte(text), "", entry.info.Mode())
	return err
}
