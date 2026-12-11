package main

import (
	"bufio"
	"fmt"
	"github.com/snowarch/inir-cli/internal/deps"
	"os"
	"os/exec"
	"regexp"
)

func runCatalogQuery(args []string) int {
	if len(args) == 0 {
		return 2
	}
	var err error
	switch args[0] {
	case "detect":
		if len(args) != 1 {
			return 2
		}
		fmt.Println(deps.CatalogManager(hasExecutable))
		if hasExecutable("flatpak") {
			fmt.Println("flatpak")
		} else {
			fmt.Println("noflatpak")
		}
		fmt.Println(deps.CatalogAUR(hasExecutable))
	case "installed":
		if len(args) != 3 || (args[2] != "flatpak" && args[2] != "noflatpak") {
			return 2
		}
		err = deps.CatalogInstalled(deps.RealSystem(), args[1], args[2] == "flatpak", os.Stdout)
	case "search", "search-installed":
		if len(args) != 2 {
			return 2
		}
		err = deps.CatalogSearch(deps.RealSystem(), hasExecutable, args[0] == "search-installed", args[1], os.Stdout)
	default:
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "inir catalog:", err)
		return 1
	}
	return 0
}

var catalogPackage = regexp.MustCompile(`^[A-Za-z0-9@._+][A-Za-z0-9@._+-]*$`)

// Fixed package-manager actions, not a general-purpose command interpreter.
// The user's terminal remains attached for sudo and manager confirmation.
func catalogAction(action, manager, pkg string, has func(string) bool) ([]string, error) {
	if action == "install" || action == "remove" {
		if !catalogPackage.MatchString(pkg) {
			return nil, fmt.Errorf("invalid package name")
		}
	} else if pkg != "" {
		return nil, fmt.Errorf("unexpected package name")
	}
	if manager == "auto" || manager == "auto-aur" {
		preferAUR := manager == "auto-aur"
		manager = deps.CatalogManager(has)
		if manager == "pacman" && (preferAUR || action == "update") {
			if helper := deps.CatalogAUR(has); helper != "noaur" {
				manager = helper
			}
		}
		// PackageSearch supports Arch, XBPS and moss; the catalogue explicitly
		// chooses apt and dnf when available.
		if manager == "apt" || manager == "dnf" {
			return nil, fmt.Errorf("unsupported automatic package action")
		}
	}
	var argv []string
	switch action {
	case "install":
		switch manager {
		case "pacman":
			argv = []string{"sudo", "pacman", "-S", "--", pkg}
		case "yay", "paru":
			argv = []string{manager, "-S", "--", pkg}
		case "xbps":
			argv = []string{"sudo", "xbps-install", "-S", "--", pkg}
		case "apt", "dnf":
			argv = []string{"sudo", manager, "install", "--", pkg}
		case "moss":
			argv = []string{"sudo", "moss", "pkg", "add", "--", pkg}
		case "flatpak":
			argv = []string{"flatpak", "install", "-y", "--", pkg}
		}
	case "remove":
		switch manager {
		case "pacman":
			argv = []string{"sudo", "pacman", "-Rns", "--", pkg}
		case "xbps":
			argv = []string{"sudo", "xbps-remove", "-R", "--", pkg}
		case "apt", "dnf":
			argv = []string{"sudo", manager, "remove", "--", pkg}
		case "moss":
			argv = []string{"sudo", "moss", "pkg", "remove", "--", pkg}
		case "flatpak":
			argv = []string{"flatpak", "uninstall", "-y", "--", pkg}
		}
	case "update":
		switch manager {
		case "pacman":
			argv = []string{"sudo", "pacman", "-Syu"}
		case "yay", "paru":
			argv = []string{manager}
		case "xbps":
			argv = []string{"sudo", "xbps-install", "-Su"}
		case "moss":
			argv = []string{"sudo", "moss", "sync", "-u"}
		}
	case "clean":
		switch manager {
		case "pacman":
			if !has("paccache") {
				return nil, fmt.Errorf("paccache is unavailable; install pacman-contrib")
			}
			argv = []string{"sudo", "paccache", "-rk1"}
		case "xbps":
			argv = []string{"sudo", "xbps-remove", "-O"}
		case "moss":
			argv = []string{"sudo", "moss", "cache", "prune"}
		}
	}
	if len(argv) == 0 {
		return nil, fmt.Errorf("no supported package manager found")
	}
	return argv, nil
}

func runCatalogTerminal(args []string) int {
	if len(args) != 2 && len(args) != 3 {
		return 2
	}
	pkg := ""
	if len(args) == 3 {
		pkg = args[2]
	}
	argv, err := catalogAction(args[0], args[1], pkg, hasExecutable)
	code := 0
	if err == nil {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		err = cmd.Run()
	}
	if err != nil {
		code = 1
		if e, ok := err.(*exec.ExitError); ok {
			code = e.ExitCode()
		} else {
			fmt.Fprintln(os.Stderr, "inir packages:", err)
		}
	}
	fmt.Fprint(os.Stdout, "\nPress Enter to close...")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	return code
}
