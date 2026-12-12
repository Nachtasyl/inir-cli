package deps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func turnstileConfig(data string) string {
	key := regexp.MustCompile(`(?m)^[ \t]*manage_rundir[ \t]*=.*$`)
	if key.MatchString(data) {
		return key.ReplaceAllString(data, "manage_rundir = no")
	}
	return strings.TrimRight(data, "\n") + "\nmanage_rundir = no\n"
}

func serviceLink(src, dst string, root func(...string) error) error {
	if st, err := os.Stat(src); err != nil {
		return err
	} else if other, err := os.Stat(dst); err == nil && os.SameFile(st, other) {
		return nil
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		return fmt.Errorf("preserving existing %s", dst)
	}
	return root("ln", "-sT", src, dst)
}

func SetupServicesCommand(ctx context.Context, args []string, in *os.File, out, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(out, "setup-services-v1")
		return 0
	}
	if len(args) < 1 {
		return 2
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	root := func(argv ...string) error {
		if code := runProviderPrivileged(ctx, "auto", argv, in, stderr, stderr); code != 0 {
			return fmt.Errorf("%s failed (exit %d)", argv[0], code)
		}
		return nil
	}
	install := func(path, body string) error {
		if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() {
			return fmt.Errorf("protected file: %s", path)
		}
		if b, err := os.ReadFile(path); err == nil && string(b) == body {
			return nil
		}
		f, err := os.CreateTemp("", "inir-service-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, err = f.WriteString(body)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		return root("install", "-Dm644", f.Name(), path)
	}
	warn := func(err error) {
		if err != nil {
			fmt.Fprintln(stderr, "service setup:", err)
		}
	}
	has := func(cmd string) bool { _, err := exec.LookPath(cmd); return err == nil }
	ctl := func(argv ...string) bool { return exec.CommandContext(ctx, "systemctl", argv...).Run() == nil }
	var err error
	switch args[0] {
	case "void-network":
		err = switchNetwork("/etc/sv/NetworkManager", "/var/service", args[1:], root)
	case "void-sddm":
		for _, dm := range []string{"gdm", "lightdm", "lxdm", "greetd", "xdm", "plasmalogin"} {
			if _, e := os.Lstat("/var/service/" + dm); !os.IsNotExist(e) {
				fmt.Fprintln(stderr, "Keeping existing login service:", dm)
				return 0
			}
		}
		err = serviceLink("/etc/sv/sddm", "/var/service/sddm", root)
	case "void-session", "bluetoothd", "power-profiles-daemon":
		names := args
		if len(args) != 1 {
			return 2
		}
		if args[0] == "void-session" {
			names = []string{"dbus", "elogind", "polkitd", "turnstiled"}
		}
		for _, name := range names {
			if err = serviceLink("/etc/sv/"+name, "/var/service/"+name, root); err != nil {
				break
			}
		}
		if err == nil && args[0] == "void-session" {
			if st, e := os.Stat("/etc/runit/core-services"); e == nil && st.IsDir() {
				warn(install("/etc/runit/core-services/90-inir-elogind.sh", `# iNiR: the mounts elogind's runit service makes, done before any service can start elogind through D-Bus
mkdir -p /sys/fs/cgroup/elogind
mountpoint -q /sys/fs/cgroup/elogind || mount -t cgroup -o none,name=elogind cgroup /sys/fs/cgroup/elogind
for _inir_d in /run/systemd /run/user; do
  mountpoint -q "$_inir_d" || { mkdir -p "$_inir_d" && mount -t tmpfs -o nosuid,nodev,noexec,mode=0755 none "$_inir_d"; }
done
unset _inir_d
`))
			}
		}
	case "turnstile":
		const path = "/etc/turnstile/turnstiled.conf"
		var data []byte
		data, err = os.ReadFile(path)
		if err == nil {
			err = install(path, turnstileConfig(string(data)))
		}
	case "uinput":
		err = install("/etc/modules-load.d/inir-ydotool.conf", "uinput\n")
		if err == nil {
			err = install("/etc/udev/rules.d/80-inir-ydotool.rules", `KERNEL=="uinput", GROUP="input", MODE="0660", OPTIONS+="static_node=uinput"`+"\n")
		}
		for _, cmd := range [][]string{{"udevadm", "control", "--reload-rules"}, {"modprobe", "uinput"}, {"udevadm", "trigger", "--name-match=uinput"}, {"udevadm", "settle"}} {
			if err != nil {
				break
			}
			err = root(cmd...)
		}
		if err == nil {
			b, e := exec.CommandContext(ctx, "stat", "-c", "%G:%a", "/dev/uinput").Output()
			if e != nil || strings.TrimSpace(string(b)) != "input:660" {
				err = fmt.Errorf("check /dev/uinput permissions with inir doctor")
			}
		}
	case "systemd":
		if len(args) != 2 || (args[1] != "true" && args[1] != "false") {
			return 2
		}
		const module = "/etc/modules-load.d/i2c-dev.conf"
		b, e := os.ReadFile(module)
		if e != nil && !os.IsNotExist(e) {
			warn(e)
			return 1
		}
		if !strings.Contains("\n"+string(b)+"\n", "\ni2c-dev\n") {
			if len(b) > 0 && b[len(b)-1] != 10 {
				b = append(b, 10)
			}
			if err = install(module, string(b)+"i2c-dev\n"); err != nil {
				warn(err)
				return 1
			}
		}
		const user = "/usr/lib/systemd/user/ydotool.service"
		if _, e := os.Stat(user); os.IsNotExist(e) {
			for _, src := range []string{"/usr/lib/systemd/system/ydotool.service", "/lib/systemd/system/ydotool.service"} {
				if _, e := os.Stat(src); e == nil {
					if e = root("mkdir", "-p", filepath.Dir(user)); e == nil {
						e = serviceLink(src, user, root)
					}
					warn(e)
					break
				}
			}
		}
		if _, e := os.Stat(user); e == nil {
			if args[1] == "true" && (!ctl("--user", "daemon-reload") || !ctl("--user", "enable", "ydotool", "--now")) {
				fmt.Fprintln(stderr, "Could not enable ydotool service")
			}
		} else if has("ydotool") {
			fmt.Fprintln(stderr, "ydotool installed but no systemd service found")
		}
		if has("bluetoothctl") && !ctl("is-enabled", "--quiet", "bluetooth") {
			warn(root("systemctl", "enable", "bluetooth", "--now"))
		}
	case "sddm":
		if len(args) != 2 || !has("sddm") {
			return 2
		}
		const link = "/etc/systemd/system/display-manager.service"
		target, e := filepath.EvalSymlinks(link)
		if e != nil {
			if _, e = os.Lstat(link); !os.IsNotExist(e) {
				fmt.Fprintln(stderr, "preserving display-manager.service")
				return 1
			}
		} else if filepath.Base(target) != args[1] {
			return 1
		}
		if target == "" && args[1] != "" {
			return 1
		}
		if args[1] != "" && args[1] != "sddm.service" {
			err = root("systemctl", "enable", "--force", "sddm.service")
		} else {
			err = root("systemctl", "enable", "sddm.service")
		}
	default:
		return 2
	}
	warn(err)
	if err != nil {
		return 1
	}
	return 0
}

func switchNetwork(source, dir string, approved []string, root func(...string) error) (err error) {
	dst := filepath.Join(dir, "NetworkManager")
	st, err := os.Stat(source)
	if err != nil {
		return err
	}
	if active, e := os.Lstat(dst); e == nil {
		other, e := os.Stat(dst)
		if e != nil || active.Mode()&os.ModeSymlink == 0 || !os.SameFile(st, other) {
			return fmt.Errorf("preserving existing %s", dst)
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	var removed []string
	defer func() {
		if err == nil {
			return
		}
		for i, path := range removed {
			if restore := root("ln", "-sT", "--", approved[2*i+1], path); restore != nil {
				err = errors.Join(err, fmt.Errorf("restore %s: %w", path, restore))
			}
		}
	}()
	for _, name := range []string{"dhcpcd", "wpa_supplicant", "wicd"} {
		path := filepath.Join(dir, name)
		target, e := os.Readlink(path)
		if os.IsNotExist(e) {
			continue
		}
		i := len(removed) * 2
		if e != nil || len(approved) < i+2 || path != approved[i] || target != approved[i+1] {
			return fmt.Errorf("network services changed, preserving %s", path)
		}
		if err = root("unlink", path); err != nil {
			return err
		}
		removed = append(removed, path)
	}
	if len(removed)*2 != len(approved) {
		return fmt.Errorf("network services changed, retry setup")
	}
	return serviceLink(source, dst, root)
}
