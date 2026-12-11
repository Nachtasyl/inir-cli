package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/snowarch/inir-cli/internal/deps"
	"github.com/snowarch/inir-cli/internal/doctor"
	"github.com/snowarch/inir-cli/internal/session"
	"github.com/snowarch/inir-cli/internal/theme"
)

func compositorLabel(kind string) string {
	switch kind {
	case "niri":
		return "Niri"
	case "umbriel":
		return "Umbriel"
	case "hyprland":
		return "Hyprland"
	case "jay":
		return "Jay"
	default:
		return kind
	}
}

func runCompositor(args []string) int {
	action, kind := "status", ""
	if len(args) != 0 {
		action = args[0]
	}
	if len(args) == 2 {
		kind = args[1]
	}
	if len(args) > 2 || ((action == "status" || action == "sync") && kind != "") ||
		(action == "add" && kind != "niri" && kind != "umbriel" && kind != "hyprland" && kind != "jay") ||
		(action == "remove" && kind != "umbriel" && kind != "hyprland") {
		fmt.Fprintln(os.Stderr, "Usage: inir compositor [status|add <niri|umbriel|hyprland|jay>|remove <umbriel|hyprland>|sync]")
		return 2
	}
	e := doctor.NewEnv()
	sd := session.NewSystemd(e.RuntimeHome)
	env := session.Resolve(session.NewEnv(os.Environ()), sd)
	fail := func(err error) int { fmt.Fprintln(os.Stderr, "inir compositor:", err); return 1 }
	payload := e.RuntimeDir
	if payload == "" {
		payload = e.RepoRoot
	}
	if action == "add" || action == "sync" {
		var err error
		payload, err = launcherDir("")
		if err != nil {
			return fail(err)
		}
	}
	umbriel := filepath.Join(e.ConfigHome, "umbriel")
	hyprland := filepath.Join(e.ConfigHome, "hypr")
	state := func(kind, dest string) string {
		s, err := session.CompositorConfigState(kind, dest)
		if err != nil {
			return "unreadable (kept)"
		}
		return s
	}
	choice := session.CompositorChoice(e.ConfDir)
	switch action {
	case "status":
		running := session.Compositor(env)
		if running == "" {
			fmt.Println("Running now: none iNiR drives (start Niri, Umbriel, Hyprland or Jay)")
		} else {
			fmt.Println("Running now:", running)
			display := env.Get("WAYLAND_DISPLAY")
			if display == "" {
				display = "unknown"
			}
			fmt.Println("Session display:", display)
			if session.Probe(env) == nil {
				fmt.Println("Native compositor IPC: responding")
			} else {
				fmt.Println("Native compositor IPC: not responding")
			}
			if display := session.JayDisplay(env); display != "" {
				fmt.Println("Shell display:", display)
			}
		}
		if sd.Usable() {
			props := sd.Show("inir.service", "ActiveState", "MainPID")
			fmt.Println("iNiR service:", props["ActiveState"])
			fmt.Println("iNiR service PID:", props["MainPID"])
		}
		switch choice {
		case "niri":
			fmt.Println("Your pick: Niri alone; Umbriel is left as it is ('inir compositor add umbriel' changes it)")
		case "umbriel", "both":
			fmt.Println("Your pick: Niri and Umbriel")
		case "jay":
			fmt.Println("Your pick: Niri and Jay")
		case "hyprland":
			fmt.Println("Your pick: Niri and Hyprland")
		default:
			fmt.Println("Your pick: none yet; iNiR sets itself up on Umbriel the first time you log into it")
		}
		for _, c := range []struct{ kind, binary, unit string }{{"niri", "niri", "niri.service"}, {"umbriel", "umbriel", "umbriel.service"}, {"hyprland", "Hyprland", "hyprland-session.target"}} {
			status, wired := "not installed", "no"
			if _, err := exec.LookPath(c.binary); err == nil {
				if version, err := session.CompositorVersion(env, c.binary, "--version"); err == nil {
					line, _, _ := strings.Cut(version, "\n")
					line, _, _ = strings.Cut(line, " built from ")
					status = "installed, " + line
				} else {
					status = "installed but broken (reinstall the package)"
				}
			}
			if _, err := os.Lstat(filepath.Join(e.ServiceUnit().UserDir, c.unit+".wants", "inir.service")); err == nil {
				wired = "yes"
			}
			fmt.Printf("%-8s %s; starts iNiR: %s\n", compositorLabel(c.kind), status, wired)
		}
		if _, err := exec.LookPath("jay"); err == nil {
			version, _ := session.CompositorVersion(env, "jay", "version")
			path, _ := session.JayConfigPath(env)
			fmt.Printf("Jay: %s; config: %s\n", version, path)
		}
		switch state("umbriel", umbriel) {
		case "inir":
			fmt.Println("Umbriel config: iNiR's, in ~/.config/umbriel")
		case "old":
			fmt.Println("Umbriel config: the early iNiR-Umbriel port's, which today's Umbriel refuses: replaced at your next Umbriel login, or now with 'inir compositor add umbriel'")
		case "foreign":
			fmt.Printf("Umbriel config: your own (iNiR's is in %s/defaults/umbriel)\n", payload)
		case "none":
			if _, err := exec.LookPath("umbriel"); err == nil && session.UmbrielWanted(e.ConfDir) {
				fmt.Println("Umbriel config: none yet; iNiR's goes in at your first Umbriel login")
			}
		default:
			fmt.Println("Umbriel config: unreadable (kept)")
		}
		if _, err := exec.LookPath("Hyprland"); err == nil {
			if _, err := os.Lstat(filepath.Join(e.ConfDir, "hyprland-off")); err == nil {
				fmt.Println("Hyprland config: left as it is ('inir compositor add hyprland' changes it)")
			} else {
				switch state("hyprland", hyprland) {
				case "inir":
					fmt.Println("Hyprland config: iNiR's, in ~/.config/hypr")
				case "old":
					fmt.Println("Hyprland config: the one Hyprland generated: replaced at your next Hyprland login, or now with 'inir compositor add hyprland'")
				case "foreign":
					fmt.Println("Hyprland config: your own, kept; 'inir compositor add hyprland' moves it aside and puts iNiR's in")
				case "none":
					fmt.Println("Hyprland config: none yet; iNiR's goes in at your first Hyprland login")
				default:
					fmt.Println("Hyprland config: unreadable (kept)")
				}
			}
		}
	case "sync":
		synced := false
		for _, c := range []struct {
			kind, dest, ext string
			wanted          bool
		}{{"umbriel", umbriel, "toml", session.UmbrielWanted(e.ConfDir)}, {"hyprland", hyprland, "lua", session.HyprlandWanted(e.ConfDir, e.ConfigHome)}} {
			if !c.wanted || state(c.kind, c.dest) != "inir" {
				continue
			}
			_, old := os.Stat(filepath.Join(c.dest, "config.d/60-from-niri."+c.ext))
			if err := session.SyncCompositor(env, c.kind, payload, c.dest); err != nil {
				return fail(err)
			}
			if c.kind == "hyprland" && os.IsNotExist(old) && session.Compositor(env) == c.kind {
				if _, err := session.CompositorVersion(env, "hyprctl", "reload"); err != nil {
					return fail(err)
				}
			}
			fmt.Printf("Your Niri keys and keyboard layout are on %s (config.d/60-from-niri.%s); %s reloads it by itself.\n", compositorLabel(c.kind), c.ext, compositorLabel(c.kind))
			synced = true
		}
		if !synced {
			return fail(fmt.Errorf("Neither Umbriel nor Hyprland runs iNiR's config here: run 'inir compositor add umbriel' or 'inir compositor add hyprland' first"))
		}
	case "add":
		if code := deps.CompositorPackageCommand(context.Background(), []string{"install", payload, kind}, os.Stdin, os.Stdout, os.Stderr); code != 0 {
			return code
		}
		if kind == "jay" {
			path, err := session.JayConfigPath(env)
			if err != nil {
				return fail(err)
			}
			result, err := session.InstallJayConfig(filepath.Join(payload, "defaults/jay"), path)
			if err != nil {
				return fail(err)
			}
			switch result.State {
			case "installed":
				fmt.Println("Jay config installed in", path)
			case "current":
				fmt.Println("Jay config already current")
			case "foreign":
				fmt.Printf("Your Jay config is kept; see %s/defaults/jay/config.toml for iNiR's startup and shortcuts\n", payload)
			}
			return 0
		}
		if kind == "niri" {
			if choice == "umbriel" {
				if err := session.SetCompositorChoice(e.ConfDir, "both"); err != nil {
					return fail(err)
				}
			}
		} else {
			dest, ext := umbriel, "toml"
			if kind == "hyprland" {
				dest, ext = hyprland, "lua"
			}
			result, err := session.InstallCompositorConfig(kind, filepath.Join(payload, "defaults", kind), dest, kind == "hyprland")
			if err != nil {
				return fail(err)
			}
			if kind == "umbriel" {
				err = session.SetCompositorChoice(e.ConfDir, "both")
			} else {
				err = session.SetHyprlandWanted(e.ConfDir, true)
			}
			if err != nil {
				return fail(err)
			}
			switch result.State {
			case "installed":
				fmt.Printf("%s config installed in %s\n", compositorLabel(kind), dest)
			case "replaced":
				fmt.Printf("%s config replaced; the previous one is in %s\n", compositorLabel(kind), result.Backup)
			case "updated":
				fmt.Printf("%s config refreshed in %s\n", compositorLabel(kind), dest)
			case "current":
				fmt.Printf("%s config already current\n", compositorLabel(kind))
			case "foreign":
				fmt.Printf("Your own %s config is kept; see %s/defaults/%s\n", dest, payload, kind)
			}
			if len(result.Kept) != 0 {
				fmt.Println("Kept your changes in:", strings.Join(result.Kept, ", "))
			}
			if result.State != "foreign" {
				if kind == "hyprland" {
					if err := theme.Apply(payload, []string{"hyprland"}, os.Stdout, os.Stderr); err != nil {
						fmt.Fprintln(os.Stderr, "Hyprland colors:", err)
					}
				}
				if err := session.SyncCompositor(env, kind, payload, dest); err != nil {
					fmt.Fprintln(os.Stderr, "Niri config sync:", err)
				} else {
					fmt.Printf("Your Niri keys and keyboard layout are on %s too (config.d/60-from-niri.%s)\n", compositorLabel(kind), ext)
				}
				if kind == "hyprland" && session.Compositor(env) == kind {
					if _, err := session.CompositorVersion(env, "hyprctl", "reload"); err != nil {
						return fail(err)
					}
				}
			}
		}
		if sd.Usable() {
			path, err := e.SyncServiceUnit(sd)
			if err != nil {
				return fail(err)
			}
			if err := e.EnableService(sd, path); err != nil {
				return fail(err)
			}
		} else if st, err := os.Stat(filepath.Join(e.RuntimeHome, "systemd/private")); err == nil && st.Mode()&os.ModeSocket != 0 {
			return fail(fmt.Errorf("systemd user manager is not responding"))
		}
		if session.Compositor(env) != kind {
			fmt.Printf("Log out and pick %s at the login screen.\n", compositorLabel(kind))
		}
	case "remove":
		unit := "umbriel.service"
		if kind == "hyprland" {
			unit = "hyprland-session.target"
		}
		if err := sd.RemoveCompositorWants(e.ServiceUnit().UserDir, unit); err != nil {
			return fail(err)
		}
		var err error
		if kind == "umbriel" {
			err = session.SetCompositorChoice(e.ConfDir, "niri")
		} else {
			err = session.SetHyprlandWanted(e.ConfDir, false)
		}
		if err != nil {
			return fail(err)
		}
		fmt.Printf("iNiR no longer starts on %s or writes its config ('inir compositor add %s' brings it back).\n", compositorLabel(kind), kind)
		if kind == "umbriel" && state(kind, umbriel) == "inir" {
			fmt.Println("iNiR's Umbriel config is still in ~/.config/umbriel; delete it to get Umbriel's own back.")
		}
		if kind == "hyprland" && state(kind, hyprland) == "inir" {
			fmt.Println("iNiR's Hyprland config is still in ~/.config/hypr; an earlier one of yours is beside it as hyprland.lua.inir-old-*, if there was one.")
		}
	case "help", "-h", "--help":
		fmt.Println("Usage: inir compositor [status|add <niri|umbriel|hyprland|jay>|remove <umbriel|hyprland>|sync]")
	default:
		fmt.Fprintln(os.Stderr, "Usage: inir compositor [status|add <niri|umbriel|hyprland|jay>|remove <umbriel|hyprland>|sync]")
		return 2
	}
	return 0
}
