package session

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/snowarch/inir-cli/internal/deps"
	"github.com/snowarch/inir-cli/internal/theme"
)

const sddmThemeName = "ii-pixel"
const sddmThemeConf = "[Theme]\nCurrent=ii-pixel\n"

type sddmSetup struct {
	ctx                      context.Context
	env                      Env
	in                       io.Reader
	out, stderr              io.Writer
	repo, dir, greeter, link string
}

func (s *sddmSetup) info(format string, args ...any) {
	fmt.Fprintf(s.out, "[sddm] "+format+"\n", args...)
}

func (s *sddmSetup) command(name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(s.ctx, name, args...)
	cmd.Env = s.env.List()
	return cmd
}

func (s *sddmSetup) run(name string, args ...string) error {
	cmd := s.command(name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = s.in, s.out, s.stderr
	return cmd.Run()
}

func (s *sddmSetup) output(name string, args ...string) string {
	data, err := s.command(name, args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (s *sddmSetup) elevate(name string, args ...string) error {
	if root != "" || os.Geteuid() == 0 {
		return s.run(name, args...)
	}
	if term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd()) {
		return s.run("sudo", append([]string{name}, args...)...)
	}
	if s.command("sudo", "-n", "true").Run() == nil {
		return s.run("sudo", append([]string{"-n", name}, args...)...)
	}
	if _, err := exec.LookPath("pkexec"); err == nil && (s.env["DISPLAY"] != "" || s.env["WAYLAND_DISPLAY"] != "") {
		return s.run("pkexec", append([]string{name}, args...)...)
	}
	return s.run("sudo", append([]string{name}, args...)...)
}

func (s *sddmSetup) directory(path string) error {
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		if err = os.MkdirAll(path, 0755); err == nil {
			return nil
		}
		if !os.IsPermission(err) {
			return err
		}
		if path != s.dir {
			return err
		}
		return s.elevate("install", "-d", "-m755", "-o", strconv.Itoa(os.Getuid()), "-g", strconv.Itoa(os.Getgid()), "--", path)
	}
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("not a theme directory: %s", path)
	}
	if path == s.dir && st.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return s.elevate("chown", "-hR", "-P", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--", path)
	}
	return nil
}

func (s *sddmSetup) copyFile(src, dest string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return s.writeUserFile(dest, data)
}

func (s *sddmSetup) writeUserFile(dest string, data []byte) error {
	if err := s.directory(filepath.Dir(dest)); err != nil {
		return err
	}
	entry, err := integrationSnapshot(dest)
	if err != nil {
		return err
	}
	if entry.info != nil && !entry.info.Mode().IsRegular() {
		return fmt.Errorf("not a regular theme file: %s", dest)
	}
	_, err = entry.publish(data, "", 0644)
	return err
}

func (s *sddmSetup) copyTree(src, dest string) error {
	return filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if entry.IsDir() {
			return s.directory(target)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("not a regular theme asset: %s", path)
		}
		return s.copyFile(path, target)
	})
}

func (s *sddmSetup) writeSystemFile(path string, data []byte) error {
	entry, err := integrationSnapshot(path)
	if err != nil {
		return err
	}
	if entry.info != nil {
		if !entry.info.Mode().IsRegular() {
			return fmt.Errorf("not a regular configuration file: %s", path)
		}
		if bytes.Equal(entry.data, data) {
			return nil
		}
	}
	if root != "" || os.Geteuid() == 0 {
		_, err := entry.publish(data, "", 0644)
		return err
	}
	f, err := os.CreateTemp("", "inir-sddm-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	stage := filepath.Join(filepath.Dir(path), "."+filepath.Base(f.Name()))
	if err := s.elevate("install", "-Dm644", "--", f.Name(), stage); err != nil {
		_ = s.elevate("rm", "-f", "--", stage)
		return err
	}
	if err := s.elevate("mv", "-T", "--", stage, path); err != nil {
		_ = s.elevate("rm", "-f", "--", stage)
		return err
	}
	return nil
}

func sddmCurrent(path string) string {
	data, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok && strings.TrimSpace(key) == "Current" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (s *sddmSetup) currentTheme() string {
	var current string
	for _, dir := range []string{"/usr/lib/sddm/sddm.conf.d", "/etc/sddm.conf.d"} {
		paths, _ := filepath.Glob(root + dir + "/*.conf")
		for _, path := range paths {
			if name := sddmCurrent(path); name != "" {
				current = name
			}
		}
	}
	if name := sddmCurrent(root + "/etc/sddm.conf"); name != "" {
		current = name
	}
	return current
}

func (s *sddmSetup) applyTheme(mode string) error {
	path := root + "/etc/sddm.conf.d/99-inir-theme.conf"
	legacy := root + "/etc/sddm.conf.d/inir-theme.conf"
	current := s.currentTheme()
	apply := mode == "yes" || (mode == "ask" && (current == "" || current == sddmThemeName))
	if mode == "ask" && !apply {
		fmt.Fprintf(s.out, "[sddm] Current theme: %s. Apply %s? [y/N] ", current, sddmThemeName)
		answer, _ := bufio.NewReader(s.in).ReadString('\n')
		answer = strings.ToLower(strings.TrimSpace(answer))
		apply = answer == "y" || answer == "yes"
	}
	if apply || sddmCurrent(path) == sddmThemeName || (current == sddmThemeName && sddmCurrent(legacy) == sddmThemeName) {
		if err := s.writeSystemFile(path, []byte(sddmThemeConf)); err != nil {
			return err
		}
		if sddmCurrent(legacy) == sddmThemeName {
			if err := s.elevate("rm", "-f", "--", legacy); err != nil {
				return err
			}
		}
	} else {
		s.info("Installed %s; keeping the current SDDM theme", sddmThemeName)
	}
	return nil
}

func (s *sddmSetup) applyGreeter(mode string) error {
	path := root + "/etc/sddm.conf.d/98-inir-greeter.conf"
	switch mode {
	case "niri":
		bin, err := exec.LookPath("niri")
		data, readErr := os.ReadFile(filepath.Join(s.repo, "dots/sddm/niri-greeter.kdl"))
		if err != nil || readErr != nil {
			s.info("Niri or its greeter config is missing; keeping the login screen")
			return nil
		}
		if err := s.writeSystemFile(root+s.greeter, data); err != nil {
			return err
		}
		conf := fmt.Sprintf("[General]\nDisplayServer=wayland\n\n[Wayland]\nCompositorCommand=%s -c %s\n", bin, s.greeter)
		return s.writeSystemFile(path, []byte(conf))
	case "x11":
		if _, err := os.Lstat(path); err == nil {
			return s.elevate("rm", "-f", "--", path)
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (s *sddmSetup) installFiles() error {
	if err := s.copyTree(filepath.Join(s.repo, "dots/sddm/pixel"), s.dir); err != nil {
		return err
	}
	if err := s.copyTree(filepath.Join(s.repo, "modules/common/widgets/shapes"), filepath.Join(s.dir, "shapes")); err != nil {
		return err
	}
	for _, name := range []string{"assets", "fonts"} {
		if err := s.directory(filepath.Join(s.dir, name)); err != nil {
			return err
		}
	}
	if s.link != "" {
		conf := root + "/etc/tmpfiles.d/inir-sddm.conf"
		if err := s.writeSystemFile(conf, []byte("L+ "+s.link+" - - - - "+strings.TrimPrefix(s.dir, root)+"\n")); err != nil {
			return err
		}
		if target, _ := os.Readlink(root + s.link); target != strings.TrimPrefix(s.dir, root) {
			if err := s.elevate("systemd-tmpfiles", "--create", conf); err != nil {
				s.info("Could not link %s; it will be linked at next boot", s.link)
			}
		}
	}
	fonts := filepath.Join(s.repo, "assets/fonts")
	paths, _ := filepath.Glob(filepath.Join(fonts, "rubik/Rubik-*.ttf"))
	for _, weight := range []string{"Regular", "Medium", "SemiBold", "Bold"} {
		paths = append(paths, filepath.Join(fonts, "inter", "Inter-"+weight+".ttf"))
	}
	for _, src := range paths {
		if isFile(src) {
			if err := s.copyFile(src, filepath.Join(s.dir, "fonts", filepath.Base(src))); err != nil {
				return err
			}
		}
	}
	symbols := s.output("fc-match", "-f", "%{file}", "Material Symbols Rounded:style=Regular")
	if isFile(symbols) && strings.Contains(s.output("fc-query", "-f", "%{family}", symbols), "Material Symbols Rounded") {
		if err := s.copyFile(symbols, filepath.Join(s.dir, "fonts/MaterialSymbolsRounded.ttf")); err != nil {
			return err
		}
	} else {
		s.info("Material Symbols Rounded is not installed; login icons will be missing")
	}
	background := filepath.Join(s.dir, "assets/background.png")
	if _, err := os.Lstat(background); os.IsNotExist(err) {
		if src := filepath.Join(s.repo, "assets/images/default_wallpaper.png"); isFile(src) {
			return s.copyFile(src, background)
		}
		data, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGMQkVYAAACWAFAcPXLAAAAAAElFTkSuQmCC")
		return s.writeUserFile(background, data)
	} else {
		return err
	}
}

func (s *sddmSetup) enableService(enable bool) error {
	if enable && isDir(root+"/run/systemd/system") {
		if _, err := exec.LookPath("systemctl"); err == nil && s.command("systemctl", "is-enabled", "sddm.service").Run() != nil {
			if err := s.elevate("systemctl", "enable", "--force", "sddm.service"); err != nil {
				return err
			}
			for _, dm := range []string{"gdm", "lightdm", "lxdm", "greetd", "plasmalogin"} {
				unit := dm + ".service"
				if s.command("systemctl", "is-enabled", unit).Run() == nil {
					if err := s.elevate("systemctl", "disable", unit); err != nil {
						return err
					}
				}
			}
		}
	} else if isDir(root+"/etc/sv/sddm") && s.command("xbps-query", "-p", "pkgver", "sddm").Run() == nil {
		if info, err := os.Lstat(root + "/var/service/sddm"); err == nil && info.Mode()&os.ModeSymlink != 0 {
			s.info("SDDM runit service is already enabled")
		} else {
			s.info("Void uses runit; setup offers SDDM activation. Manual fallback: sudo ln -s /etc/sv/sddm /var/service/")
		}
	}
	return nil
}

func (s *sddmSetup) install(apply, enable, greeter string) error {
	if err := s.installFiles(); err != nil {
		return err
	}
	if err := s.applyTheme(apply); err != nil {
		return err
	}
	if err := s.applyGreeter(greeter); err != nil {
		return err
	}
	if s.env["INIR_SHELL"] == "" {
		s.env["INIR_SHELL"] = s.repo
	}
	if err := s.run(theme.AccelPath(), "sddm-sync"); err != nil {
		s.info("Color sync skipped (run after first wallpaper generation)")
	}
	if err := os.Remove(filepath.Join(s.env["HOME"], ".local/bin/sync-pixel-sddm.py")); err != nil && !os.IsNotExist(err) {
		return err
	}
	if data, err := os.ReadFile(filepath.Join(s.env.home("XDG_CONFIG_HOME", ".config"), "matugen/config.toml")); err == nil && regexp.MustCompile(`post_hook\s*=\s*'.*sudo.*sync-pixel-sddm\.py`).Match(data) {
		s.info("Remove the legacy sudo SDDM theming hook from your matugen config")
	}
	if err := s.enableService(enable == "yes"); err != nil {
		return err
	}
	s.info("%s installed and configured. Test with: sddm-greeter-qt6 --test-mode --theme %s", sddmThemeName, s.dir)
	return nil
}

func SDDMThemeCommand(ctx context.Context, e Env, args []string, in io.Reader, out, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(out, "sddm-theme-v1")
		return 0
	}
	if len(args) != 4 || !filepath.IsAbs(args[0]) || !slices.Contains([]string{"ask", "yes", "no"}, args[1]) || !slices.Contains([]string{"yes", "no"}, args[2]) || !slices.Contains([]string{"niri", "x11", "keep"}, args[3]) {
		fmt.Fprintln(stderr, "usage: inir cli sddm-theme REPO ask|yes|no yes|no niri|x11|keep")
		return 2
	}
	if root == "" && os.Geteuid() == 0 {
		fmt.Fprintln(stderr, "Run SDDM theme setup as your own user; it elevates system writes when required.")
		return 1
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	s := sddmSetup{ctx: ctx, env: e, in: in, out: out, stderr: stderr, repo: args[0], dir: root + "/usr/share/sddm/themes/ii-pixel", greeter: "/usr/share/inir/sddm/niri-greeter.kdl"}
	systemRoot := root
	if systemRoot == "" {
		systemRoot = "/"
	}
	distro, err := deps.DetectDistribution(systemRoot)
	if err != nil {
		fmt.Fprintln(stderr, "sddm:", err)
		return 1
	}
	if _, err := exec.LookPath("sddm"); err != nil {
		switch distro.Group {
		case "void":
			s.info("SDDM not installed. Install with: sudo xbps-install -S sddm xorg-minimal qt6-declarative qt6-qt5compat")
		case "aerynos":
			s.info("SDDM not installed. Install with: sudo moss pkg add sddm qt6-declarative qt6-5compat")
		case "arch":
			s.info("SDDM not installed. Install with: sudo pacman -S sddm qt6-declarative qt6-5compat")
		default:
			s.info("SDDM not installed. Install SDDM and Qt 6 declarative/compatibility packages.")
		}
		return 0
	}
	if distro.ID == "aerynos" {
		s.link = "/usr/share/sddm/themes/ii-pixel"
		s.dir = root + "/var/lib/inir/sddm/ii-pixel"
		s.greeter = "/var/lib/inir/sddm/niri-greeter.kdl"
	}
	if err := s.install(args[1], args[2], args[3]); err != nil {
		fmt.Fprintln(stderr, "sddm:", err)
		return 1
	}
	return 0
}
