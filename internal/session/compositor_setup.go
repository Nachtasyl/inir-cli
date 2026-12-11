package session

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func CompositorChoice(confDir string) string {
	data, err := os.ReadFile(filepath.Join(confDir, "compositor"))
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
	switch v {
	case "niri", "umbriel", "both", "jay", "hyprland":
		return v
	}
	return ""
}

func SetCompositorChoice(confDir, choice string) error {
	switch choice {
	case "niri", "umbriel", "both", "jay", "hyprland":
	default:
		return fmt.Errorf("invalid compositor choice %q", choice)
	}
	return publishCompositorPolicy(filepath.Join(confDir, "compositor"), []byte(choice+"\n"))
}

func publishCompositorPolicy(path string, data []byte) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("invalid compositor policy path: %s", path)
	}
	entry, err := integrationSnapshot(path)
	if err != nil {
		return err
	}
	if entry.info != nil && !entry.info.Mode().IsRegular() {
		return fmt.Errorf("preserving nonregular compositor policy: %s", path)
	}
	_, err = entry.publish(data, "", 0644)
	return err
}

func UmbrielWanted(confDir string) bool {
	choice := CompositorChoice(confDir)
	return choice != "niri" && choice != "jay" && choice != "hyprland"
}

func HyprlandWanted(confDir, configHome string) bool {
	if _, err := os.Lstat(filepath.Join(confDir, "hyprland-off")); !os.IsNotExist(err) {
		return false
	}
	state, err := compositorState("hyprland", filepath.Join(configHome, "hypr"))
	return err == nil && state != "foreign"
}

func SetHyprlandWanted(confDir string, wanted bool) error {
	path := filepath.Join(confDir, "hyprland-off")
	if !wanted {
		return publishCompositorPolicy(path, []byte("off\n"))
	}
	entry, err := integrationSnapshot(path)
	if err != nil {
		return err
	}
	if entry.info == nil {
		return nil
	}
	if !entry.info.Mode().IsRegular() {
		return fmt.Errorf("preserving nonregular compositor policy: %s", path)
	}
	if err := entry.unchanged(); err != nil {
		return err
	}
	return os.Remove(path)
}

func CompositorConfigState(kind, dest string) (string, error) { return compositorState(kind, dest) }

func CompositorVersion(e Env, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = e.List()
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func JayConfigPath(e Env) (string, error) {
	path := ""
	if _, err := exec.LookPath("jay"); err == nil {
		path, err = CompositorVersion(e, "jay", "config", "path")
		if err != nil {
			return "", err
		}
	} else {
		dir := e.Get("JAY_CONFIG_DIR")
		if dir == "" {
			dir = filepath.Join(e.home("XDG_CONFIG_HOME", ".config"), "jay")
		}
		path = filepath.Join(dir, "config.toml")
	}
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return "", fmt.Errorf("invalid Jay configuration path: %q", path)
	}
	return path, nil
}

func InstallJayConfig(src, dest string) (CompositorInstallResult, error) {
	result := CompositorInstallResult{}
	if !filepath.IsAbs(src) || !filepath.IsAbs(dest) {
		return result, fmt.Errorf("expected absolute Jay configuration paths")
	}
	asset, err := integrationAsset(src, "config.toml")
	if err != nil {
		return result, err
	}
	entry, err := integrationSnapshot(dest)
	if err != nil {
		return result, err
	}
	if entry.info != nil {
		result.State = "foreign"
		if entry.info.Mode().IsRegular() && bytes.Equal(asset.data, entry.data) {
			result.State = "current"
		}
		return result, nil
	}
	if _, err := entry.publish(asset.data, "", 0644); err != nil {
		return result, err
	}
	result.State = "installed"
	return result, nil
}

// CompositorPolicyCommand is the setup adapter for the same configuration
// owner used by explicit compositor commands and the login sequence.
func CompositorPolicyCommand(e Env, args []string, out, errOut io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(out, "compositor-policy-v1")
		return 0
	}
	var err error
	switch {
	case len(args) == 2 && args[0] == "choice" && filepath.IsAbs(args[1]):
		if choice := CompositorChoice(args[1]); choice != "" {
			fmt.Fprintln(out, choice)
		}
	case len(args) == 3 && args[0] == "choose":
		err = SetCompositorChoice(args[1], args[2])
	case len(args) == 3 && args[0] == "state" && filepath.IsAbs(args[2]):
		var state string
		state, err = CompositorConfigState(args[1], args[2])
		if err == nil {
			fmt.Fprintln(out, state)
		}
	case len(args) == 3 && args[0] == "hyprland-wanted" && filepath.IsAbs(args[1]) && filepath.IsAbs(args[2]):
		if !HyprlandWanted(args[1], args[2]) {
			return 1
		}
	case len(args) == 2 && args[0] == "hyprland-enable" && filepath.IsAbs(args[1]):
		err = SetHyprlandWanted(args[1], true)
	case len(args) == 1 && args[0] == "jay-path":
		var path string
		path, err = JayConfigPath(e)
		if err == nil {
			fmt.Fprintln(out, path)
		}
	case len(args) == 3 && args[0] == "install-jay":
		var result CompositorInstallResult
		result, err = InstallJayConfig(args[1], args[2])
		if err == nil {
			fmt.Fprintln(out, result.State)
		}
	default:
		fmt.Fprintln(errOut, "compositor-policy: invalid arguments")
		return 2
	}
	if err != nil {
		fmt.Fprintln(errOut, "compositor-policy:", err)
		return 1
	}
	return 0
}

// Only the named compositor's link is removed; no service stop, mask change,
// or unrelated wants directory is part of `compositor remove`.
func (s *Systemd) RemoveCompositorWants(userDir, unit string) error {
	if unit != "umbriel.service" && unit != "hyprland-session.target" {
		return fmt.Errorf("unsupported compositor unit %q", unit)
	}
	path := filepath.Join(userDir, unit+".wants", "inir.service")
	previous, err := os.Readlink(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("preserving non-link service wiring %s: %w", path, err)
	}
	if protectedUnitFile(path) || realpath(filepath.Dir(path)) != filepath.Join(realpath(userDir), unit+".wants") {
		return fmt.Errorf("protected service wiring: %s", path)
	}
	// On a non-systemd session there is no manager to reload, but an old
	// user's link may still be present from a previous installation.
	if !s.Usable() {
		if st, err := os.Stat(filepath.Join(s.runtimeDir, "systemd/private")); err == nil && st.Mode()&os.ModeSocket != 0 {
			return fmt.Errorf("systemd user manager is not responding")
		}
		if now, err := os.Readlink(path); err != nil || now != previous {
			return fmt.Errorf("service wiring changed: %s", path)
		}
		return os.Remove(path)
	}
	return s.applyWants([]wantsEdit{{path: path, previous: previous}})
}
