package deps

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const umbrielGuide = "https://docs.noctalia.dev/umbriel/installation/"

var hyprVersion = regexp.MustCompile(`Hyprland\s+(\d+)\.(\d+)`)

type compositorProvider struct {
	ctx     context.Context
	sys     System
	has     func(string) bool
	elevate func(...string) error
	out     io.Writer
}

func (p compositorProvider) queryOK(name string, args ...string) bool {
	_, code := p.sys.Query(name, args...)
	return code == 0
}

func (p compositorProvider) available(kind string) bool {
	switch kind {
	case "hyprland":
		out, code := p.sys.Query("Hyprland", "--version")
		m := hyprVersion.FindStringSubmatch(out)
		if code != 0 || len(m) != 3 {
			return false
		}
		major, err1 := strconv.Atoi(m[1])
		minor, err2 := strconv.Atoi(m[2])
		return err1 == nil && err2 == nil && (major > 0 || minor >= 55)
	case "jay":
		return p.queryOK("jay", "version")
	case "umbriel", "niri":
		return p.queryOK(kind, "--version")
	}
	return false
}

func noctaliaSuite(codename string, unstable bool) (string, []string, error) {
	if unstable {
		codename = "sid"
	}
	switch codename {
	case "trixie", "resolute":
		return codename, []string{"-t", codename + "-backports"}, nil
	case "sid":
		return "unstable", nil, nil
	case "stonking":
		return codename, nil, nil
	default:
		return "", nil, fmt.Errorf("Noctalia's APT repository has no Umbriel for %q; see %s", codename, umbrielGuide)
	}
}

func (p compositorProvider) installAPT(d Distribution) error {
	policy, _ := p.sys.Query("apt-cache", "policy")
	suite, target, err := noctaliaSuite(d.Codename, strings.Contains(policy, " a=unstable,"))
	if err != nil {
		return err
	}
	temp, err := os.MkdirTemp("", "inir-noctalia-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	const keyring = "/usr/share/keyrings/nickh-archive-keyring.gpg"
	if _, err := os.Stat(keyring); os.IsNotExist(err) {
		deb := filepath.Join(temp, "keyring.deb")
		if err := p.sys.Run("curl", "-fsSL", "--max-time", "60", "-o", deb, "https://pkg.noctalia.dev/deb/nickh-archive-keyring.deb"); err != nil {
			return err
		}
		if err := p.elevate("dpkg", "-i", deb); err != nil {
			return err
		}
	}
	if _, err := os.Stat(keyring); err != nil {
		return fmt.Errorf("could not add Noctalia's APT key: %w", err)
	}
	name := "noctalia-" + suite + ".sources"
	dest := filepath.Join("/etc/apt/sources.list.d", name)
	if _, err := os.Stat(dest); os.IsNotExist(err) {
		file := filepath.Join(temp, name)
		if err := p.sys.Run("curl", "-fsSL", "--max-time", "60", "-o", file, "https://pkg.noctalia.dev/deb/"+name); err != nil {
			return err
		}
		if err := p.elevate("install", "-Dm644", "--", file, dest); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := p.elevate("apt-get", "update", "-qq"); err != nil {
		return err
	}
	return p.elevate(append(append([]string{"apt-get", "install", "-y"}, target...), "umbriel", "xdg-desktop-portal-umbriel")...)
}

func (p compositorProvider) install(payload, kind string, d Distribution) error {
	if p.available(kind) {
		return nil
	}
	if os.Getenv("SKIP_ALLDEPS") == "true" {
		return fmt.Errorf("compositor install skipped with --skip-deps")
	}
	var err error
	switch kind {
	case "niri":
		return fmt.Errorf("Niri is not installed: './setup install' installs it with iNiR")
	case "hyprland":
		if d.Group != "arch" || !p.queryOK("pacman", "-Si", "hyprland") {
			return fmt.Errorf("install Hyprland 0.55 or newer from your distribution, then run: inir compositor add hyprland")
		}
		err = p.elevate("pacman", "-S", "--needed", "--noconfirm", "hyprland")
	case "jay":
		if d.Group != "arch" {
			return fmt.Errorf("install Jay from your distribution or https://github.com/mahkoh/jay, then run: inir compositor add jay")
		}
		if p.queryOK("pacman", "-Si", "jay") {
			err = p.elevate("pacman", "-S", "--needed", "--noconfirm", "jay")
		} else {
			err = fmt.Errorf("install Jay from your distribution or AUR (paru/yay)")
			for _, helper := range []string{"paru", "yay"} {
				if p.has(helper) {
					err = p.sys.Run(helper, "-S", "--needed", "--noconfirm", "jay")
					break
				}
			}
		}
	case "umbriel":
		switch d.Group {
		case "arch":
			if p.queryOK("pacman", "-Si", "umbriel") {
				args := []string{"pacman", "-S", "--needed", "umbriel"}
				if p.queryOK("pacman", "-Si", "xdg-desktop-portal-umbriel") {
					args = append(args, "xdg-desktop-portal-umbriel")
				}
				err = p.elevate(args...)
			} else {
				err = fmt.Errorf("Umbriel is in the AUR (umbriel-git); install paru or yay, or see %s", umbrielGuide)
				for _, helper := range []string{"paru", "yay"} {
					if p.has(helper) {
						err = p.sys.Run(helper, "-S", "--needed", "umbriel-git")
						break
					}
				}
			}
		case "fedora":
			if d.Immutable {
				return fmt.Errorf("install Umbriel using your immutable system's package mechanism: %s", umbrielGuide)
			}
			repos, code := p.sys.Query("dnf", "repolist")
			if code != 0 || !strings.Contains(strings.ToLower(repos), "terra") {
				fmt.Fprintln(p.out, "Umbriel comes from Terra, Fyra Labs' repository: adding it")
				if err := p.elevate("dnf", "install", "-y", "--repofrompath", "terra,https://repos.fyralabs.com/terra$releasever", "--setopt=terra.gpgkey=https://repos.fyralabs.com/terra$releasever/key.asc", "terra-release"); err != nil {
					return err
				}
			}
			err = p.elevate("dnf", "install", "-y", "umbriel-nightly")
		case "debian", "ubuntu":
			err = p.installAPT(d)
		case "void", "aerynos":
			return p.buildUmbriel(payload, d.Group)
		default:
			return fmt.Errorf("install Umbriel the way its guide says for your distribution: %s", umbrielGuide)
		}
	default:
		return fmt.Errorf("unsupported compositor %q", kind)
	}
	if err != nil {
		return err
	}
	if !p.available(kind) {
		return fmt.Errorf("%s is still unavailable or incompatible after installation", kind)
	}
	return nil
}

func CompositorPackageCommand(ctx context.Context, args []string, in *os.File, out, errOut io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(out, "compositor-package-v1")
		return 0
	}
	if len(args) < 2 || !filepath.IsAbs(args[1]) {
		fmt.Fprintln(errOut, "compositor-package: install PAYLOAD KIND | source-umbriel PAYLOAD | umbriel-current PAYLOAD")
		return 2
	}
	sys := RealSystem()
	p := compositorProvider{ctx: ctx, sys: sys, out: out, has: func(name string) bool { _, err := exec.LookPath(name); return err == nil }, elevate: func(argv ...string) error {
		if code := runProviderPrivileged(ctx, "auto", argv, in, out, errOut); code != 0 {
			return fmt.Errorf("%s failed (exit %d)", argv[0], code)
		}
		return nil
	}}
	p.sys.Run = func(name string, argv ...string) error {
		cmd := exec.CommandContext(ctx, name, argv...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, errOut
		return cmd.Run()
	}
	var err error
	switch {
	case args[0] == "umbriel-current" && len(args) == 2:
		pins, pinErr := LoadUmbrielPins(args[1])
		if pinErr != nil {
			err = pinErr
			break
		}
		dataHome := os.Getenv("XDG_DATA_HOME")
		if dataHome == "" {
			dataHome = filepath.Join(os.Getenv("HOME"), ".local/share")
		}
		if UmbrielBuildCurrent(sys, umbrielPrefix, dataHome, pins) {
			return 0
		}
		return 1
	case args[0] == "source-umbriel" && len(args) == 2, args[0] == "install" && len(args) == 3:
		d, detectErr := DetectDistribution("/")
		if detectErr != nil {
			err = detectErr
			break
		}
		if args[0] == "source-umbriel" {
			err = p.buildUmbriel(args[1], d.Group)
		} else {
			err = p.install(args[1], args[2], d)
		}
	default:
		return 2
	}
	if err != nil {
		fmt.Fprintln(errOut, "compositor-package:", err)
		return 1
	}
	return 0
}
