package session

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func SuperCommand(ctx context.Context, e Env, args []string, out, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(out, "setup-super-v1")
		return 0
	}
	if len(args) != 3 || (args[0] != "enable" && args[0] != "disable") || (args[1] != "systemd" && args[1] != "turnstile" && args[1] != "runsvdir") {
		return 2
	}
	if err := syncSuper(ctx, e, args[0] == "enable", args[1], args[2], stderr); err != nil {
		fmt.Fprintln(stderr, "Super-tap:", err)
		return 1
	}
	return 0
}

func syncSuper(ctx context.Context, e Env, enable bool, supervisor, root string, stderr io.Writer) error {
	config, err := integrationPath(e, "XDG_CONFIG_HOME", ".config")
	if err != nil {
		return err
	}
	data, err := integrationPath(e, "XDG_DATA_HOME", ".local/share")
	if err != nil {
		return err
	}
	accel := filepath.Join(data, "inir/accel/current/inir-accel")
	if enable && !executable(accel) {
		fmt.Fprintln(stderr, "inir-accel is missing, Super-tap daemon skipped")
		return nil
	}
	const name = "inir-super-overview"
	systemd := supervisor == "systemd"
	user := filepath.Join(config, "systemd/user")
	dir := filepath.Join(config, "service", name)
	run := filepath.Join(dir, "run")
	if st, err := os.Lstat(dir); err == nil && !st.IsDir() {
		return fmt.Errorf("protected service directory: %s", dir)
	}
	managed := func(path string) (bool, error) {
		st, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if !st.Mode().IsRegular() {
			return false, nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return false, err
		}
		s := string(b)
		if path == run {
			return strings.HasPrefix(s, "#!/bin/sh\n# Managed by iNiR.\n"), nil
		}
		return strings.Contains(s, "Description=Super key tap -> Quickshell") && (strings.Contains(s, " super-overview-daemon") || strings.Contains(s, "_super_overview_daemon.py")), nil
	}
	r := Runit{Dir: dir}
	ok, err := managed(run)
	if err != nil {
		return err
	}
	if !ok && enable && !systemd {
		return fmt.Errorf("unmanaged service: %s", run)
	}
	if ok && (!enable || systemd) {
		if _, err := os.Lstat(run); err == nil {
			if status, _ := r.Status(); strings.HasPrefix(status, "run:") {
				if _, err := r.commandContext(ctx, "down"); err != nil {
					return err
				}
			}
			if err := os.Remove(run); err != nil {
				return err
			}
			_ = os.Remove(dir)
		}
	}
	for _, unit := range []string{name + ".service", "ii-super-overview.service"} {
		if enable && unit != name+".service" {
			continue
		}
		path := filepath.Join(user, unit)
		ok, err := managed(path)
		if err != nil {
			return err
		}
		if !ok {
			if enable && systemd {
				return fmt.Errorf("unmanaged service: %s", path)
			}
			continue
		}
		if enable && systemd {
			b, err := os.ReadFile(filepath.Join(root, "scripts/systemd", unit))
			if err != nil {
				return err
			}
			exe, err := serviceExec(accel)
			if err != nil {
				return err
			}
			if !strings.Contains(string(b), "'@INIR_ACCEL@'") {
				return fmt.Errorf("invalid Super-tap template")
			}
			if err := writeUnitFile(path, []byte(strings.ReplaceAll(string(b), "'@INIR_ACCEL@'", exe)), ""); err != nil {
				return err
			}
			if _, err := systemctl(15*time.Second, "--user", "daemon-reload"); err != nil {
				return err
			}
			if _, err := systemctl(30*time.Second, "--user", "enable", unit, "--now"); err != nil {
				return err
			}
		} else {
			if _, err := os.Stat(path); err == nil {
				if systemd {
					if _, err := systemctl(30*time.Second, "--user", "disable", "--now", unit); err != nil {
						return err
					}
				}
				if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
			link := filepath.Join(user, "default.target.wants", unit)
			if dst, err := os.Readlink(link); err == nil && (dst == path || dst == "../"+unit) {
				if err := os.Remove(link); err != nil {
					return err
				}
			}
		}
	}
	if enable && !systemd {
		cmd := shellQuote(accel)
		if supervisor == "turnstile" {
			cmd = "chpst -e \"$TURNSTILE_ENV_DIR\" " + cmd
		}
		if err := writeUnitFile(run, []byte("#!/bin/sh\n# Managed by iNiR.\nexec "+cmd+" super-overview-daemon\n"), ""); err != nil {
			return err
		}
		if err := os.Chmod(run, 0755); err != nil {
			return err
		}
		if status, _ := r.Status(); strings.HasPrefix(status, "run:") {
			if _, err := r.commandContext(ctx, "restart"); err != nil {
				return err
			}
		}
	}
	for _, prefix := range []string{"inir", "ii"} {
		if enable && prefix == "ii" {
			continue
		}
		path := filepath.Join(e["HOME"], ".local/bin", prefix+"_super_overview_daemon.py")
		if filepath.IsAbs(path) {
			if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() {
				if err := os.Remove(path); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
