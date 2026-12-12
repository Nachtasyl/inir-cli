package payload

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

func SetupConfigCommand(ctx context.Context, args []string, out, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(out, "setup-config-v1")
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var err error
	switch {
	case len(args) == 3 && args[0] == "compare":
		err = compareLegacy(ctx, args[1], args[2], out)
	case len(args) == 3 && args[0] == "legacy-runtime":
		var backup string
		backup, err = preserveChanges(ctx, args[1], args[2], "", "", "", 5, true)
		if err == nil {
			fmt.Fprintln(out, backup)
		}
	case len(args) == 2 && args[0] == "bindings":
		err = patchNiri(args[1], false, false, true, false, []string{"70-binds.kdl"})
	case len(args) == 5 && args[0] == "prepare":
		err = prepareUserState(ctx, args[1], args[2], args[3], args[4], stderr)
	case len(args) == 8 && args[0] == "niri":
		var tree *Tree
		tree, err = Open(args[1])
		if err == nil {
			defer tree.Close()
			err = tree.setupNiri(ctx, args[2], args[3], args[4] == "true", args[5] == "true", args[6] == "true", args[7] == "cachyos", stderr)
		}
	case len(args) == 4 && args[0] == "vesktop", len(args) == 11 && args[0] == "install":
		var tree *Tree
		tree, err = Open(args[1])
		if err == nil {
			defer tree.Close()
			if args[0] == "vesktop" {
				err = tree.setupVesktop(ctx, args[2], args[3], stderr)
			} else {
				err = tree.setupConfig(ctx, args[2], args[3], args[4], args[5], args[6], args[7] == "true", args[8] == "true", args[9] == "true", args[10], stderr)
			}
		}
	case len(args) == 3 && args[0] == "wallpaper":
		err = setupPreference(args[1], "background", "wallpaperPath", args[2])
	case len(args) == 3 && args[0] == "finish":
		err = finishConfig(args[1], args[2])
	default:
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "setup-config:", err)
		return 1
	}
	return 0
}

func setupPreference(path, group, key, value string) error {
	path, err := resolveMissing(path)
	if err != nil {
		return err
	}
	if strings.HasPrefix(path, "/nix/store/") {
		return nil
	}
	before, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	type object map[string]json.RawMessage
	var config object
	if err := json.Unmarshal(data, &config); err != nil || config == nil {
		return fmt.Errorf("invalid settings: %s", path)
	}
	settings := object{}
	if raw := config[group]; raw != nil && string(raw) != "null" {
		if err := json.Unmarshal(raw, &settings); err != nil {
			return err
		}
	}
	mode := before.Mode().Perm()
	if group == "hotspot" {
		if v := string(settings[key]); v != "" && v != "null" && v != `""` {
			return nil
		}
		var token [6]byte
		if _, err := rand.Read(token[:]); err != nil {
			return err
		}
		value = hex.EncodeToString(token[:])
		mode &= 0600
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if bytes.Equal(encoded, settings[key]) {
		return nil
	}
	settings[key] = encoded
	config[group], err = json.Marshal(settings)
	if err != nil {
		return err
	}
	data, err = json.MarshalIndent(config, "", "    ")
	if err != nil {
		return err
	}
	return publishInstallFile(path, bytes.NewReader(append(data, '\n')), mode, func() error {
		now, err := os.Stat(path)
		if err != nil || !sameEntry(before, now) {
			return fmt.Errorf("settings changed during setup")
		}
		return nil
	})
}

func finishConfig(marker, ledger string) error {
	if err := os.MkdirAll(filepath.Dir(marker), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err == nil {
		if err := f.Close(); err != nil {
			return err
		}
	} else if !os.IsExist(err) {
		return err
	}
	if st, err := os.Lstat(marker); err != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("invalid first run marker")
	}
	f, err = os.OpenFile(ledger, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, marker)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return sortInstalledList(ledger, ledger)
}

func (t *Tree) setupVesktop(ctx context.Context, config, ledger string, stderr io.Writer) error {
	source := filepath.Join(t.name, "dots/.config/vesktop/themes")
	if _, err := os.Stat(source); os.IsNotExist(err) {
		return nil
	}
	for _, name := range []string{"vesktop", "Vesktop"} {
		dir := filepath.Join(config, name, "themes")
		if err := t.installDir(ctx, source, dir, ledger, nil, stderr); err != nil {
			return err
		}
		real, err := resolveMissing(dir)
		if err != nil {
			return err
		}
		if strings.HasPrefix(real, "/nix/store/") {
			continue
		}
		for _, old := range strings.Fields("midnight-ii.theme.css dms-midnight.theme.css system24-ii.theme.css system24-palette.css ii-palette.css ii-system24.theme.css") {
			path := filepath.Join(real, old)
			if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() {
				if err := os.Remove(path); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (t *Tree) setupConfig(ctx context.Context, config, ledger, data, state, core string, fresh, reset, fish bool, colloid string, stderr io.Writer) error {
	file := func(rel, target string, backup bool) error {
		src := filepath.Join(t.name, rel)
		if _, err := os.Stat(src); os.IsNotExist(err) {
			return nil
		}
		if _, err := os.Lstat(target); err == nil && backup {
			real, err := resolveMissing(target)
			if err != nil {
				return err
			}
			if !fresh || strings.HasPrefix(real, "/nix/store/") {
				return nil
			}
			old := target + ".old"
			for n := 1; ; n++ {
				if _, err := os.Lstat(old); os.IsNotExist(err) {
					break
				} else if err != nil {
					return err
				}
				old = fmt.Sprintf("%s.old.%d", target, n)
			}
			if err := os.Rename(target, old); err != nil {
				return err
			}
			if err := installFile(src, target, ledger); err != nil {
				return errors.Join(err, os.Rename(old, target))
			}
			return nil
		}
		return installFile(src, target, ledger)
	}
	has := func(cmd string) bool { _, err := exec.LookPath(cmd); return err == nil }
	if err := file("defaults/starship/starship.toml", filepath.Join(config, "starship.toml"), true); err != nil {
		return err
	}
	names := strings.Fields("fish/config.fish fish/auto-Niri.fish foot/foot.ini kitty/kitty.conf chrome-flags.conf code-flags.conf mpv/mpv.conf")
	if has("konsole") {
		names = append(names, "konsolerc")
		if err := file("dots/.local/share/konsole/Profile 1.profile", filepath.Join(data, "konsole/Profile 1.profile"), false); err != nil {
			return err
		}
	}
	for _, name := range names {
		if err := file("dots/.config/"+name, filepath.Join(config, name), true); err != nil {
			return err
		}
	}
	if fish {
		bin, err := exec.LookPath("fish")
		if err == nil {
			cmd := exec.CommandContext(ctx, "chsh", "-s", bin)
			cmd.Stdin, cmd.Stderr = os.Stdin, stderr
			err = cmd.Run()
		}
		if err != nil {
			fmt.Fprintln(stderr, "Cannot set fish as login shell:", err)
		}
	}
	alacritty, err := resolveMissing(filepath.Join(config, "alacritty/alacritty.toml"))
	if err != nil {
		return err
	}
	if st, e := os.Stat(alacritty); e == nil && !strings.HasPrefix(alacritty, "/nix/store/") {
		b, err := os.ReadFile(alacritty)
		if err != nil {
			return err
		}
		updated := regexp.MustCompile(`(?m)^live_config_reload[ \t]*=.*\n?`).ReplaceAll(b, nil)
		if !bytes.Equal(b, updated) {
			if err := publishInstallFile(alacritty, bytes.NewReader(updated), st.Mode().Perm(), nil); err != nil {
				return err
			}
		}
	}
	darkly := filepath.Join(config, "darklyrc")
	if _, err := os.Stat(darkly); os.IsNotExist(err) {
		if err := file("dots/.config/darklyrc", darkly, false); err != nil {
			return err
		}
	} else if err := setThemeKey(darkly, "[Style]", "ViewDrawFocusIndicator", "false"); err != nil {
		return err
	}
	for _, gtk := range []string{"gtk-3.0", "gtk-4.0"} {
		dir := filepath.Join(config, gtk)
		if _, err := os.Stat(filepath.Join(dir, "settings.ini")); fresh || os.IsNotExist(err) {
			if err := t.installDir(ctx, filepath.Join(t.name, "defaults", gtk), dir, ledger, nil, stderr); err != nil {
				return err
			}
		}
	}
	kde := filepath.Join(config, "kdeglobals")
	if _, err := os.Stat(kde); fresh || os.IsNotExist(err) {
		if err := file("defaults/kde/kdeglobals", kde, false); err != nil {
			return err
		}
	}
	if has("dolphin") {
		for _, name := range []string{"dolphinrc", "kservicemenurc"} {
			if err := file("defaults/kde/"+name, filepath.Join(config, name), false); err != nil {
				return err
			}
		}
		if fresh || reset {
			if err := file("defaults/kde/dolphinstaterc", filepath.Join(state, "dolphinstaterc"), false); err != nil {
				return err
			}
		}
	}
	for _, name := range []string{"kdeglobals.new", "dolphinrc.new"} {
		path := filepath.Join(config, name)
		if st, e := os.Lstat(path); e == nil && st.Mode().IsRegular() {
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}
	kv := filepath.Join(config, "Kvantum")
	if err := t.installDir(ctx, filepath.Join(t.name, "dots/.config/Kvantum"), kv, ledger, nil, stderr); err != nil {
		return err
	}
	if colloid != "" {
		cmd := exec.CommandContext(ctx, "cp", "-r", "--no-preserve=mode", "--", colloid+"/.", filepath.Join(kv, "Colloid"))
		cmd.Stderr = stderr
		if err := cmd.Run(); err != nil {
			return err
		}
	}
	adw := filepath.Join(kv, "MaterialAdw")
	if err := os.MkdirAll(adw, 0755); err != nil {
		return err
	}
	src := filepath.Join(kv, "Colloid/ColloidDark.kvconfig")
	if _, e := os.Stat(src); e == nil {
		if err := installFile(src, filepath.Join(adw, "MaterialAdw.kvconfig"), ledger); err != nil {
			return err
		}
	}
	if err := t.setupVesktop(ctx, config, ledger, stderr); err != nil {
		return err
	}
	legacy := filepath.Join(config, "fontconfig/fonts.conf")
	if body, e := os.ReadFile(legacy); e == nil && strings.Join(strings.Fields(string(body)), "") == `<?xmlversion="1.0"?><!DOCTYPEfontconfigSYSTEM"urn:fontconfig:fonts.dtd"><fontconfig><matchtarget="font"><editname="rgba"mode="assign"><const>none</const></edit></match></fontconfig>` {
		if err := os.Remove(legacy); err != nil {
			return err
		}
	}
	if err := file("dots/.config/fontconfig/conf.d/90-inir-shell.conf", filepath.Join(config, "fontconfig/conf.d/90-inir-shell.conf"), false); err != nil {
		return err
	}
	target := filepath.Join(core, "config.json")
	if err := file("defaults/config.json", target, true); err != nil {
		return err
	}
	return setupPreference(target, "hotspot", "password", "")
}

func prepareUserState(ctx context.Context, core, marker, state, cache string, stderr io.Writer) error {
	user := filepath.Join(state, "quickshell/user")
	missing := func(path string) bool { _, err := os.Lstat(path); return os.IsNotExist(err) }
	if missing(marker) && missing(filepath.Join(core, "config.json")) {
		data := filepath.Join(os.Getenv("HOME"), ".local/share")
		entries, err := os.ReadDir(data)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		for _, entry := range slices.Backward(entries) {
			if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "inir-uninstall-backup-") {
				continue
			}
			backup := filepath.Join(data, entry.Name())
			src := filepath.Join(backup, filepath.Base(core))
			if missing(filepath.Join(src, "config.json")) {
				break
			}
			for _, pair := range [][2]string{{src, core}, {filepath.Join(backup, "quickshell-state"), user}} {
				if pair[1] == user && (!missing(user) || missing(pair[0])) {
					continue
				}
				if err := os.MkdirAll(pair[1], 0700); err != nil {
					return err
				}
				cmd := exec.CommandContext(ctx, "cp", "-a", "--", pair[0]+"/.", pair[1]+"/")
				cmd.Stderr = stderr
				if err := cmd.Run(); err != nil {
					return err
				}
			}
			break
		}
	}
	for _, dir := range []string{filepath.Join(user, "generated/wallpaper"), filepath.Join(user, "generated/terminal"), filepath.Join(cache, "quickshell")} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	for _, name := range []string{"gamemode_active", "notepad.txt", "todo.json", "notifications.json"} {
		dst := filepath.Join(user, name)
		if !missing(dst) {
			continue
		}
		content := ""
		if strings.HasSuffix(name, ".json") {
			content = "[]\n"
		}
		old := filepath.Join(cache, "quickshell/notifications", name)
		if name == "notifications.json" && !missing(old) {
			cmd := exec.CommandContext(ctx, "mv", "-nT", "--", old, dst)
			cmd.Stderr = stderr
			if err := cmd.Run(); err != nil {
				return err
			}
			_ = os.Remove(filepath.Dir(old))
			continue
		}
		f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.WriteString(content)
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return nil
}

func (t *Tree) setupNiri(ctx context.Context, dir, ledger string, fresh, kde, launcher, cachy bool, stderr io.Writer) error {
	main := filepath.Join(dir, "config.kdl")
	binds := filepath.Join(dir, "config.d/70-binds.kdl")
	b, _ := os.ReadFile(binds)
	if _, err := os.Stat(main); os.IsNotExist(err) || fresh && !bytes.Contains(b, []byte(`spawn "inir"`)) {
		if err := t.installDir(ctx, filepath.Join(t.name, "defaults/niri"), dir, ledger, []string{"--delete"}, stderr); err != nil {
			return err
		}
	}
	return patchNiri(dir, fresh, kde, launcher, cachy, []string{"40-environment.kdl", "50-startup.kdl", "70-binds.kdl"})
}

func patchNiri(dir string, fresh, kde, launcher, cachy bool, parts []string) error {
	main := filepath.Join(dir, "config.kdl")
	for _, part := range parts {
		path := filepath.Join(dir, "config.d", part)
		if _, err := os.Stat(path); os.IsNotExist(err) {
			path = main
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		if strings.HasPrefix(real, "/nix/store/") {
			continue
		}
		st, err := os.Stat(real)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(real)
		if err != nil {
			return err
		}
		text := string(data)
		switch part {
		case "40-environment.kdl":
			old, next := "kde", "qt6ct"
			if kde {
				old, next = next, old
			}
			text = strings.ReplaceAll(text, `QT_QPA_PLATFORMTHEME "`+old+`"`, `QT_QPA_PLATFORMTHEME "`+next+`"`)
		case "50-startup.kdl":
			if _, e := exec.LookPath("niri-focused-booster"); fresh && cachy && e == nil && !strings.Contains(text, "niri-focused-booster") {
				text += "\n" + `spawn-sh-at-startup "command -v niri-focused-booster >/dev/null 2>&1 && [ -r /sys/fs/cgroup/dmem.capacity ] && exec niri-focused-booster"` + "\n"
			}
		case "70-binds.kdl":
			if !launcher {
				continue
			}
			for _, cmd := range []string{"launch-terminal", "close-window"} {
				text = strings.ReplaceAll(text, `spawn "bash" "-lc" "exec \"$(inir path)/scripts/`+cmd+`.sh\""`, `spawn "inir" "`+strings.TrimPrefix(cmd, "launch-")+`"`)
			}
			text = regexp.MustCompile(`spawn "[^"\n]*/inir" "`).ReplaceAllString(text, `spawn "inir" "`)
		}
		if text != string(data) {
			if err := publishInstallFile(real, strings.NewReader(text), st.Mode().Perm(), func() error {
				now, e := os.Stat(path)
				if e != nil || !sameEntry(st, now) {
					return fmt.Errorf("Niri configuration changed during setup")
				}
				return nil
			}); err != nil {
				return err
			}
		}
	}
	return nil
}
