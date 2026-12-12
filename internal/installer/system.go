// Package installer is `inir install`: a wizard in front of setup's install
// pipeline. It asks everything up front, authenticates once, then runs setup
// quietly and shows its stages as they happen.
package installer

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/snowarch/inir-cli/internal/doctor"
	"github.com/snowarch/inir-cli/internal/session"
)

// System is what the wizard knows about the machine before asking anything.
type System struct {
	Name     string // PRETTY_NAME from os-release
	OS       string // setup's OS_GROUP_ID: arch, fedora, debian...
	Release  string // UBUNTU_CODENAME, else VERSION_CODENAME: resolute, trixie...
	FirstRun bool   // no iNiR install has finished here yet
	Configs  bool   // there are configs an install would overwrite (niri, fish, foot...)
	SDDM     bool   // the login screen can take the pixel theme
	Sudo     bool   // sudo works without asking right now
	Umbriel  bool   // Umbriel, the other compositor iNiR runs on, is installed
	Jay      bool
	Hyprland bool
	// Others are other shells installed here: they stay unless the person asks
	// to remove them; Replace are Quickshell builds setup swaps for the stable one.
	Others, Replace []string
}

// Other Quickshell shells setup finds on Arch (sdata/lib/conflicts.sh).
var otherShells = []string{
	"cachyos-niri-noctalia", "noctalia-shell", "noctalia-qs", "noctalia-qs-git",
	"dms-shell", "dms-shell-git", "caelestia-shell", "caelestia-shell-git", "bms-shell-bin",
}

// Detect reads the machine the way setup install will see it.
func Detect(confDir string) System {
	rel := osRelease()
	s := System{OS: doctor.DetectOS(), Name: rel["PRETTY_NAME"], Release: rel["UBUNTU_CODENAME"]}
	if s.Name == "" {
		s.Name = "Linux"
	}
	if s.Release == "" {
		s.Release = rel["VERSION_CODENAME"]
	}
	_, err := os.Stat(filepath.Join(confDir, "installed_true"))
	s.FirstRun = err != nil
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		cfg = filepath.Join(os.Getenv("HOME"), ".config")
	}
	for _, d := range []string{"niri", "fish", "foot", "kitty", "matugen", "fuzzel"} {
		if _, err := os.Stat(filepath.Join(cfg, d)); err == nil {
			s.Configs = true
			break
		}
	}
	_, err = exec.LookPath("sddm")
	s.SDDM = err == nil
	s.Sudo = exec.Command("sudo", "-n", "true").Run() == nil
	_, err = exec.LookPath("umbriel")
	s.Umbriel = err == nil
	_, err = exec.LookPath("jay")
	s.Jay = err == nil
	_, err = exec.LookPath("Hyprland")
	s.Hyprland = err == nil
	if s.OS == "arch" {
		s.Others = pacmanInstalled(otherShells...)
		s.Replace = pacmanInstalled("quickshell-git", "quickshell-bin")
	}
	return s
}

// umbrielInstallable is whether setup can install Umbriel itself here (compositor_install_umbriel_package: pacman
// with the AUR, dnf with Terra, Noctalia's APT repository for the releases it builds, AerynOS and Void by building it).
func umbrielInstallable(osID, release string) bool {
	switch osID {
	case "arch", "fedora", "aerynos", "void":
		return true
	case "debian", "ubuntu":
		return release == "trixie" || release == "resolute" || release == "stonking"
	}
	return false
}

// umbrielBuilt is where no repository packages Umbriel, so setup builds it (build_umbriel_source).
func umbrielBuilt(osID string) bool { return osID == "aerynos" || osID == "void" }

// osRelease is os-release's keys, unquoted.
func osRelease() map[string]string {
	keys := map[string]string{}
	f, err := os.Open("/etc/os-release")
	if err != nil {
		// AerynOS keeps /etc stateless: its os-release may live only in /usr/lib
		if f, err = os.Open("/usr/lib/os-release"); err != nil {
			return keys
		}
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			keys[k] = strings.Trim(v, `"'`)
		}
	}
	return keys
}

// pacmanInstalled is the subset of names pacman has installed.
func pacmanInstalled(names ...string) []string {
	out, _ := exec.Command("pacman", append([]string{"-Qq"}, names...)...).Output()
	return strings.Fields(string(out))
}

var desktopConflicts = []struct{ name, role string }{
	{"mako", "Notification Daemon"}, {"swaync", "Notification Daemon"},
	{"waybar", "Status Bar"}, {"ironbar", "Status Bar"},
	{"eww", "Widget System"}, {"ags", "Shell System"},
	{"hyprpaper", "Wallpaper Daemon"}, {"swww", "Wallpaper Daemon"},
	{"mpvpaper", "Wallpaper Daemon"}, {"wpaperd", "Wallpaper Daemon"},
}

func conflictPackage(ctx context.Context, manager, pkg string) string {
	var cmd *exec.Cmd
	switch manager {
	case "pacman":
		cmd = exec.CommandContext(ctx, "pacman", "-Qi", pkg)
		cmd.Env = append(os.Environ(), "LC_ALL=C")
	case "xbps":
		cmd = exec.CommandContext(ctx, "xbps-query", "-p", "pkgver", pkg)
	case "rpm":
		cmd = exec.CommandContext(ctx, "rpm", "-q", pkg)
	case "dpkg":
		cmd = exec.CommandContext(ctx, "dpkg", "-s", pkg)
	default:
		if _, err := exec.LookPath(pkg); err == nil {
			return pkg
		}
		return ""
	}
	output, err := cmd.Output()
	if err != nil {
		return ""
	}
	if manager == "pacman" {
		for _, line := range strings.Split(string(output), "\n") {
			key, name, ok := strings.Cut(line, ":")
			if ok && strings.TrimSpace(key) == "Name" && strings.TrimSpace(name) != "" {
				return strings.TrimSpace(name)
			}
		}
	}
	if manager == "dpkg" && !strings.Contains(string(output), "Status: install ok installed") && !strings.Contains(string(output), "Status: hold ok installed") {
		return ""
	}
	return pkg
}

func ConflictCommand(ctx context.Context, args []string, out io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(out, "install-conflicts-v1")
		return 0
	}
	sd := session.NewSystemd(os.Getenv("XDG_RUNTIME_DIR"))
	if len(args) == 2 && args[0] == "disable" {
		for _, item := range desktopConflicts {
			if unit := item.name + ".service"; unit == args[1] {
				if sd.Control(90*time.Second, "disable", "--now", unit) != nil {
					return 1
				}
				return 0
			}
		}
		return 2
	}
	if len(args) != 0 {
		return 2
	}
	manager := ""
	for _, tool := range []string{"pacman", "xbps-query", "rpm", "dpkg"} {
		if _, err := exec.LookPath(tool); err == nil {
			manager = strings.TrimSuffix(tool, "-query")
			break
		}
	}
	fmt.Fprintln(out, "manager\t"+manager)
	for _, pkg := range otherShells {
		if conflictPackage(ctx, manager, pkg) != "" {
			fmt.Fprintln(out, "shell\t"+pkg)
		}
	}
	for _, item := range desktopConflicts {
		real := conflictPackage(ctx, manager, item.name)
		if real == "" {
			continue
		}
		role := item.role
		if real != item.name {
			role = "provides " + item.name + ", " + role
		}
		fmt.Fprintf(out, "conflict\t%s (%s)\n", real, role)
		unit := item.name + ".service"
		if sd.Usable() && (sd.Control(5*time.Second, "is-active", unit) == nil || sd.Control(5*time.Second, "is-enabled", unit) == nil) {
			fmt.Fprintln(out, "service\t"+unit)
		}
	}
	if ctx.Err() != nil {
		return 1
	}
	return 0
}
