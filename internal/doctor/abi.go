package doctor

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func abiRepairPlan() (string, []string) {
	if lookPath("pacman") != "" {
		owned, _ := stdout(5*time.Second, "pacman", "-Qq", "quickshell")
		pkg := strings.TrimSpace(owned)
		if pkg == "quickshell-git" {
			return "rebuild quickshell-git from its AUR recipe", []string{"makepkg", "https://aur.archlinux.org/quickshell-git.git"}
		}
		if pkg != "" {
			plan := "rebuild quickshell from Arch's recipe"
			if pkg != "quickshell" {
				plan = "replace " + pkg + " with quickshell built from Arch's recipe (pacman asks first)"
			}
			return plan, []string{"makepkg", "https://gitlab.archlinux.org/archlinux/packaging/packages/quickshell.git"}
		}
	} else if _, code := stdout(5*time.Second, "xbps-query", "-p", "pkgver", "quickshell"); code == 0 {
		return "reinstall quickshell with xbps-install", []string{"sudo", "xbps-install", "-Sf", "quickshell"}
	} else if list, code := stdout(10*time.Second, "moss", "pkg", "list", "--installed"); code == 0 && regexp.MustCompile(`(?m)^\s*quickshell\s`).MatchString(list) {
		return "update the system with moss sync", []string{"sudo", "moss", "sync", "-u"}
	} else if list, code := stdout(10*time.Second, "rpm", "-qa"); code == 0 {
		match := regexp.MustCompile(`(?m)^(quickshell(-git)?)-[0-9]`).FindStringSubmatch(list)
		if len(match) > 0 {
			return "upgrade " + match[1] + " with dnf", []string{"sudo", "dnf", "upgrade", "--refresh", match[1]}
		}
	} else if isDir("/etc/nixos") || isSymlink("/run/current-system") {
		return "rebuild NixOS with updated packages", []string{"sudo", "nixos-rebuild", "switch", "--upgrade"}
	}
	return "", nil
}

func bumpRecipe(recipe, installed string) string {
	version, rel, ok := strings.Cut(installed, "-")
	if !ok || !strings.Contains("\n"+recipe+"\n", "\npkgver="+version+"\n") {
		return recipe
	}
	if !strings.Contains(rel, ".") {
		rel += ".0"
	}
	i := strings.LastIndexByte(rel, '.') + 1
	n, err := strconv.Atoi(rel[i:])
	if err != nil {
		return recipe
	}
	return regexp.MustCompile("(?m)^pkgrel=.*$").ReplaceAllLiteralString(recipe, "pkgrel="+rel[:i]+strconv.Itoa(n+1))
}

func rebuildArch(url string, yes bool, out io.Writer) error {
	if lookPath("git") == "" || lookPath("makepkg") == "" {
		return fmt.Errorf("install git and makepkg with sudo pacman -S --needed git base-devel")
	}
	dir, err := os.MkdirTemp("", "inir-quickshell-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	clone := exec.CommandContext(ctx, "git", "clone", "--quiet", "--depth", "1", url, dir)
	clone.Stderr = out
	if err := clone.Run(); err != nil {
		return err
	}
	path := filepath.Join(dir, "PKGBUILD")
	if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("missing package recipe")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	pkg := strings.TrimSuffix(filepath.Base(url), ".git")
	if info, status := stdout(5*time.Second, "pacman", "-Q", pkg); status == 0 {
		if fields := strings.Fields(info); len(fields) == 2 && fields[0] == pkg {
			if next := bumpRecipe(string(body), fields[1]); next != string(body) {
				if err := os.WriteFile(path, []byte(next), 0644); err != nil {
					return err
				}
			}
		}
	}
	flags := []string{"--syncdeps", "--install", "--rmdeps"}
	if yes {
		flags = append(flags, "--noconfirm")
	}
	cmd := exec.Command("makepkg", flags...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = dir, os.Stdin, out, out
	done := make(chan struct{})
	defer close(done)
	go func() {
		tick := time.NewTicker(50 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if _, code := stdout(5*time.Second, "sudo", "-n", "-v"); code != 0 {
					return
				}
			}
		}
	}()
	return cmd.Run()
}

func FixABI(e *Env, yes bool, out io.Writer) int {
	msg := ABIMismatch()
	if msg == "" {
		fmt.Fprintln(out, "iNiR: Quickshell matches the installed Qt, nothing to do.")
		return 0
	}
	fmt.Fprintln(out, "iNiR:", msg)
	plan, argv := abiRepairPlan()
	if len(argv) == 0 {
		fmt.Fprintln(out, "iNiR: no automatic rebuild for this Quickshell install. See https://quickshell.org/docs/master/guide/install-setup")
		return 1
	}
	fmt.Fprintf(out, "iNiR: the fix is to %s.\n", plan)
	terminal := isTerminal(os.Stdin) && isTerminal(os.Stdout)
	if !yes && terminal {
		fmt.Fprint(out, "Rebuild it now? [Y/n] ")
		answer, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil || strings.TrimSpace(answer) != "" && !strings.HasPrefix(strings.ToLower(answer), "y") {
			fmt.Fprintln(out, "iNiR: nothing was rebuilt.")
			return 1
		}
	}
	if _, code := stdout(5*time.Second, "sudo", "-n", "true"); code != 0 {
		if !terminal {
			fmt.Fprintln(out, "Run in a terminal: inir doctor --fix-abi")
			return 1
		}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "sudo", "-v")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, out
		if cmd.Run() != nil {
			return 1
		}
	}
	var err error
	if argv[0] == "makepkg" {
		err = rebuildArch(argv[1], yes || !terminal, out)
	} else {
		if (yes || !terminal) && argv[1] != "nixos-rebuild" {
			argv = append(argv, "-y")
		}
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, out
		err = cmd.Run()
	}
	if err != nil {
		fmt.Fprintln(out, "iNiR: the rebuild stopped:", err)
		return 1
	}
	_ = os.Remove(filepath.Join(e.CacheHome, "inir/abi-check"))
	if problem := ABIMismatch(); problem != "" {
		fmt.Fprintln(out, "iNiR: the rebuild finished but the mismatch persists:", problem)
		return 1
	}
	fmt.Fprintln(out, "iNiR: Quickshell is rebuilt for the installed Qt. Run 'inir restart' to use it.")
	return 0
}
