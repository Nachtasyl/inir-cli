package installer

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/snowarch/inir-cli/internal/session"
)

type uninstallPaths struct {
	home, config, profile, state, cache, data, bin, preinstall string
}

var preinstallConfigs = []string{
	"starship.toml", "fish/config.fish", "fish/auto-Niri.fish", "foot/foot.ini",
	"kitty/kitty.conf", "konsolerc", "chrome-flags.conf", "code-flags.conf", "mpv/mpv.conf",
}

var generatedConfigs = []string{"kitty/theme.conf", "kitty/current-theme.conf", "foot/inir-colors.ini", "foot/colors.ini"}
var uninstallProfiles = []string{".profile", ".bash_profile", ".bash_login", ".bashrc", ".zprofile", ".zshrc"}
var uninstallFish = []string{"fish/conf.d/inir-path.fish", "fish/conf.d/inir-env.fish"}

func (p uninstallPaths) validate() error {
	for _, path := range []string{p.home, p.config, p.profile, p.state, p.cache, p.data, p.bin, p.preinstall} {
		if !filepath.IsAbs(path) || filepath.Clean(path) == "/" || strings.ContainsAny(path, "\r\n\x00") {
			return fmt.Errorf("unsafe uninstall path: %q", path)
		}
	}
	rel, err := filepath.Rel(p.config, p.profile)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return fmt.Errorf("preferences directory must be below the config directory: %s", p.profile)
	}
	return nil
}

type uninstallBackupItem struct{ source, dest string }

func (p uninstallPaths) backupItems() []uninstallBackupItem {
	profileName := filepath.Base(p.profile)
	if profileName != "inir" && profileName != "illogical-impulse" {
		profileName = "user-preferences"
	}
	items := []uninstallBackupItem{
		{filepath.Join(p.config, "quickshell/inir"), "quickshell-inir"},
		{p.profile, profileName},
		{filepath.Join(p.config, "niri/config.kdl"), "config.kdl"},
		{filepath.Join(p.state, "quickshell/user"), "quickshell-state"},
		{filepath.Join(p.data, "inir"), "inir-data"},
		{filepath.Join(p.bin, "inir"), "owned/bin/inir"},
	}
	for _, name := range []string{"inir_super_overview_daemon.py", "sync-pixel-sddm.py", "inir-files"} {
		items = append(items, uninstallBackupItem{filepath.Join(p.home, ".local/bin", name), filepath.Join("owned/legacy-bin", name)})
	}
	for _, rel := range preinstallConfigs {
		for _, name := range []string{rel, rel + ".old"} {
			items = append(items, uninstallBackupItem{filepath.Join(p.config, name), filepath.Join("shared-configs", name)})
		}
	}
	for _, rel := range append(append([]string{}, generatedConfigs...), "niri/config.kdl", "matugen", "fuzzel", "Kvantum", "kdeglobals", "dolphinrc", "gtk-3.0/gtk.css", "gtk-4.0/gtk.css", "fontconfig/conf.d/90-inir-shell.conf", "fontconfig/conf.d/60-inir-void-font-aliases.conf") {
		items = append(items, uninstallBackupItem{filepath.Join(p.config, rel), filepath.Join("shared-configs", rel)})
	}
	for _, rel := range []string{"systemd/user/inir.service", "systemd/user/inir.service.d", "systemd/user/inir-super-overview.service", "service/inir", "service/inir-xembedsniproxy", "service/inir-super-overview", "environment.d/inir.conf"} {
		items = append(items, uninstallBackupItem{filepath.Join(p.config, rel), filepath.Join("owned/config", rel)})
	}
	for _, app := range []string{"vesktop", "Vesktop"} {
		for _, file := range []string{"system24.theme.css", "inir-tui.theme.css", "inir-midnight.theme.css", "ii-colors.css"} {
			rel := filepath.Join(app, "themes", file)
			items = append(items, uninstallBackupItem{filepath.Join(p.config, rel), filepath.Join("owned/config", rel)})
		}
	}
	for _, rel := range []string{"applications/inir.desktop", "applications/inir-settings.desktop", "applications/inir-files.desktop", "icons/hicolor/scalable/apps/inir.svg", "color-schemes/Darkly.colors", "color-schemes/iNiR-qtct.conf", "dbus-1/services/org.freedesktop.FileManager1.service", "dbus-1/services/inir-files.FileManager1.service"} {
		items = append(items, uninstallBackupItem{filepath.Join(p.data, rel), filepath.Join("owned/data", rel)})
	}
	for _, rel := range []string{"quickshell/.venv", "quickshell/themes"} {
		items = append(items, uninstallBackupItem{filepath.Join(p.state, rel), filepath.Join("shared-state", rel)})
	}
	for _, name := range uninstallProfiles {
		path := filepath.Join(p.home, name)
		items = append(items, uninstallBackupItem{path, filepath.Join("shell-integration", name)})
		if real, err := filepath.EvalSymlinks(path); err == nil && real != path {
			// The profile owner can edit the target of a user symlink. Save both.
			items = append(items, uninstallBackupItem{real, filepath.Join("shell-integration/targets", name)})
		}
	}
	for _, rel := range uninstallFish {
		items = append(items, uninstallBackupItem{filepath.Join(p.config, rel), filepath.Join("shell-integration", filepath.Base(rel))})
	}
	for _, item := range p.completions() {
		items = append(items, uninstallBackupItem{filepath.Join(item.root, item.rel), filepath.Join("shell-integration/completions", filepath.Base(item.rel))})
	}
	return items
}

// Copy with the same archive semantics as the update snapshot owner, without
// dereferencing symlinks or copying transient sockets/devices.
func backupUninstallItem(ctx context.Context, source, dest string, stderr io.Writer) error {
	info, err := os.Lstat(source)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() && !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("cannot back up special file %s", source)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	if info.IsDir() {
		if err := os.Mkdir(dest, 0700); err != nil {
			return err
		}
		source += "/"
		dest += "/"
	}
	cmd := exec.CommandContext(ctx, "rsync", "-a", "--no-devices", "--no-specials", "--", source, dest)
	cmd.Stdout, cmd.Stderr = stderr, stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("back up %s: %w", source, err)
	}
	return nil
}

func createUninstallBackup(ctx context.Context, p uninstallPaths, stderr io.Writer) (string, error) {
	if err := p.validate(); err != nil {
		return "", err
	}
	parent := filepath.Join(p.home, ".local/share")
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	backup, err := os.MkdirTemp(parent, ".inir-uninstall-backup-"+time.Now().Format("20060102-150405")+"-")
	if err != nil {
		return "", err
	}
	complete := false
	defer func() {
		if !complete {
			os.RemoveAll(backup)
		}
	}()
	for _, item := range p.backupItems() {
		if !filepath.IsLocal(item.dest) {
			return "", fmt.Errorf("unsafe backup destination: %s", item.dest)
		}
		// Reject overlapping sources, including a custom XDG directory which
		// would otherwise cause the backup to recursively copy itself.
		if real, err := filepath.EvalSymlinks(item.source); err == nil {
			actual, err := filepath.EvalSymlinks(backup)
			if err != nil {
				return "", err
			}
			if rel, err := filepath.Rel(real, actual); err == nil && filepath.IsLocal(rel) {
				return "", fmt.Errorf("backup overlaps source %s", item.source)
			}
		}
		if err := backupUninstallItem(ctx, item.source, filepath.Join(backup, item.dest), stderr); err != nil {
			return "", err
		}
	}
	dest := filepath.Join(parent, strings.TrimPrefix(filepath.Base(backup), "."))
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		return "", fmt.Errorf("uninstall backup destination already exists or is inaccessible: %s", dest)
	}
	if err := os.Rename(backup, dest); err != nil {
		return "", err
	}
	complete = true
	return dest, nil
}

// Inspect the leaf, never its symlink target. A directory or special file
// at an exact-file restore location is a conflict, not something to delete.
func uninstallFile(root *os.Root, rel string) (os.FileInfo, error) {
	info, err := root.Lstat(rel)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
		return nil, fmt.Errorf("preserving non-file at %s", filepath.Join(root.Name(), rel))
	}
	return info, nil
}

func copyPreinstallFile(source, target *os.Root, rel string) (bool, error) {
	if source == nil {
		return false, nil
	}
	info, err := uninstallFile(source, rel)
	if err != nil || info == nil {
		return false, err
	}
	if _, err := uninstallFile(target, rel); err != nil {
		return false, err
	}
	parent := filepath.Dir(rel)
	if err := target.MkdirAll(parent, 0755); err != nil {
		return false, err
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return false, err
	}
	temp := filepath.Join(parent, fmt.Sprintf(".inir-restore-%x", nonce))
	if info.Mode()&os.ModeSymlink != 0 {
		link, err := source.Readlink(rel)
		if err != nil {
			return false, err
		}
		if err := target.Symlink(link, temp); err != nil {
			return false, err
		}
	} else {
		in, err := source.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return false, err
		}
		defer in.Close()
		opened, err := in.Stat()
		if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
			return false, fmt.Errorf("preinstall backup changed: %s", rel)
		}
		out, err := target.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return false, err
		}
		defer target.Remove(temp)
		_, copyErr := io.Copy(out, in)
		if err := errors.Join(copyErr, out.Chmod(info.Mode().Perm()), out.Sync(), out.Close()); err != nil {
			return false, err
		}
		after, err := in.Stat()
		if err != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
			return false, fmt.Errorf("preinstall backup changed while copying: %s", rel)
		}
	}
	defer target.Remove(temp)
	if err := target.Rename(temp, rel); err != nil {
		return false, err
	}
	return true, nil
}

func containsUninstallMarker(root *os.Root, rel, marker string) (bool, error) {
	info, err := uninstallFile(root, rel)
	if err != nil || info == nil || !info.Mode().IsRegular() {
		return false, err
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 16*1024*1024+1))
	if err != nil {
		return false, err
	}
	return len(data) <= 16*1024*1024 && bytes.Contains(data, []byte(marker)), nil
}

func restorePreinstallConfigs(p uninstallPaths, out io.Writer) error {
	config, err := os.OpenRoot(p.config)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer config.Close()
	backup, err := os.OpenRoot(filepath.Join(p.preinstall, ".config"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if backup != nil {
		defer backup.Close()
	}
	for _, rel := range preinstallConfigs {
		old, err := uninstallFile(config, rel+".old")
		if err != nil {
			return err
		}
		if old != nil {
			if _, err := uninstallFile(config, rel); err != nil {
				return err
			}
			if err := config.Rename(rel+".old", rel); err != nil {
				return err
			}
			fmt.Fprintln(out, "Restored:", rel)
		} else if restored, err := copyPreinstallFile(backup, config, rel); err != nil {
			return err
		} else if restored {
			fmt.Fprintln(out, "Restored from install backup:", rel)
		}
	}
	const generatedMarker = "Auto-generated by ii wallpaper theming system"
	for _, rel := range []string{"kitty/theme.conf", "foot/inir-colors.ini", "foot/colors.ini"} {
		generated, err := containsUninstallMarker(config, rel, generatedMarker)
		if err != nil {
			return err
		}
		if !generated {
			continue
		}
		if restored, err := copyPreinstallFile(backup, config, rel); err != nil {
			return err
		} else if !restored {
			if err := config.Remove(rel); err != nil {
				return err
			}
		}
		if rel == "kitty/theme.conf" {
			const name = "kitty/current-theme.conf"
			info, err := uninstallFile(config, name)
			if err != nil {
				return err
			}
			owned := false
			if info != nil && info.Mode()&os.ModeSymlink != 0 {
				link, err := config.Readlink(name)
				if err != nil {
					return err
				}
				owned = link == "theme.conf"
			}
			if info == nil || owned {
				if restored, err := copyPreinstallFile(backup, config, name); err != nil {
					return err
				} else if !restored && owned {
					if err := config.Remove(name); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

type uninstallRelative struct{ root, rel string }

func (p uninstallPaths) completions() []uninstallRelative {
	return []uninstallRelative{{p.data, "bash-completion/completions/inir"}, {p.data, "zsh/site-functions/_inir"}, {p.config, "fish/completions/inir.fish"}}
}

func removeShellIntegration(p uninstallPaths, out io.Writer) error {
	for _, name := range uninstallProfiles {
		path := filepath.Join(p.home, name)
		if info, err := os.Stat(path); os.IsNotExist(err) || (err == nil && !info.Mode().IsRegular()) {
			continue
		} else if err != nil {
			return err
		}
		if _, err := session.SyncRCBlock("remove", "", path, nil); err != nil {
			return err
		}
	}
	for _, item := range append([]uninstallRelative{{p.config, uninstallFish[0]}, {p.config, uninstallFish[1]}}, p.completions()...) {
		root, err := os.OpenRoot(item.root)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		err = func() error {
			defer root.Close()
			info, err := uninstallFile(root, item.rel)
			if err != nil || info == nil {
				return err
			}
			owned := strings.HasPrefix(item.rel, "fish/conf.d/")
			if !owned && info.Mode()&os.ModeSymlink != 0 {
				link, err := root.Readlink(item.rel)
				if err != nil {
					return err
				}
				owned = strings.Contains(link, "/inir/") || strings.HasSuffix(link, "/bin/inir")
			} else if !owned {
				owned, err = containsUninstallMarker(root, item.rel, "answered by the inir binary on every Tab")
				if err != nil {
					return err
				}
			}
			if owned {
				return root.Remove(item.rel)
			}
			return nil
		}()
		if err != nil {
			return err
		}
	}
	fmt.Fprintln(out, "Removed iNiR shell profile integration")
	return nil
}

func stopUninstallServices(ctx context.Context, p uninstallPaths) error {
	for _, name := range []string{"inir", "inir-xembedsniproxy", "inir-super-overview", "ydotool"} {
		dir := filepath.Join(p.config, "service", name)
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			continue
		}
		if name == "ydotool" {
			run, err := os.ReadFile(filepath.Join(dir, "run"))
			if err != nil || !bytes.Contains(append([]byte{'\n'}, run...), []byte("\n# Managed by iNiR.")) {
				continue
			}
		}
		if _, err := exec.LookPath("sv"); err == nil {
			if err := exec.CommandContext(ctx, "sv", "down", dir).Run(); err != nil {
				return fmt.Errorf("stop %s: %w", dir, err)
			}
		}
	}
	sd := session.NewSystemd(os.Getenv("XDG_RUNTIME_DIR"))
	if sd.Usable() {
		if _, err := sd.DisableService(filepath.Join(p.config, "systemd/user")); err != nil {
			return err
		}
		const overview = "inir-super-overview.service"
		if sd.Control(5*time.Second, "is-active", overview) == nil {
			if err := sd.Control(90*time.Second, "disable", "--now", overview); err != nil {
				return err
			}
		}
		_ = sd.Control(5*time.Second, "reset-failed", "inir.service", overview)
	}
	_ = exec.CommandContext(ctx, "qs", "-p", filepath.Join(p.config, "quickshell/inir"), "kill").Run()
	return ctx.Err()
}

func removeUninstallPath(base, rel string, tree bool) error {
	root, err := os.OpenRoot(base)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	for parent := filepath.Dir(rel); parent != "."; parent = filepath.Dir(parent) {
		info, err := root.Lstat(parent)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("unsafe uninstall parent: %s", filepath.Join(base, parent))
		}
	}
	if tree {
		return root.RemoveAll(rel)
	}
	if info, err := uninstallFile(root, rel); err != nil || info == nil {
		return err
	}
	return root.Remove(rel)
}

func (p uninstallPaths) removeShared(path string) error {
	for _, item := range p.backupItems() {
		if item.source != path {
			continue
		}
		switch filepath.Dir(item.dest) {
		case "shared-state/quickshell":
			return removeUninstallPath(p.state, filepath.Join("quickshell", filepath.Base(path)), true)
		case "owned/data/color-schemes":
			return removeUninstallPath(p.data, strings.TrimPrefix(item.dest, "owned/data/"), false)
		}
		if strings.HasPrefix(item.dest, "shared-configs/") {
			rel := strings.TrimPrefix(item.dest, "shared-configs/")
			switch rel {
			case "matugen", "fuzzel", "Kvantum":
				return removeUninstallPath(p.config, rel, true)
			case "niri/config.kdl", "kdeglobals", "dolphinrc", "gtk-3.0/gtk.css", "gtk-4.0/gtk.css", "fontconfig/conf.d/90-inir-shell.conf", "fontconfig/conf.d/60-inir-void-font-aliases.conf":
				return removeUninstallPath(p.config, rel, false)
			}
		}
	}
	return fmt.Errorf("unknown shared path: %s", path)
}

func (p uninstallPaths) removeExclusive() error {
	profile, err := filepath.Rel(p.config, p.profile)
	if err != nil || (profile != "inir" && profile != "illogical-impulse") {
		return fmt.Errorf("preserving unexpected profile %s", p.profile)
	}
	for _, item := range p.backupItems() {
		var base, rel string
		switch {
		case strings.HasPrefix(item.dest, "owned/config/"):
			base, rel = p.config, strings.TrimPrefix(item.dest, "owned/config/")
			if rel == "systemd/user/inir.service.d" {
				continue
			}
		case strings.HasPrefix(item.dest, "owned/data/"):
			base, rel = p.data, strings.TrimPrefix(item.dest, "owned/data/")
			if strings.HasPrefix(rel, "color-schemes/") {
				continue
			}
			if strings.HasPrefix(rel, "dbus-1/") {
				content, err := os.ReadFile(item.source)
				if err != nil {
					continue
				}
				owned := false
				for _, line := range strings.Split(string(content), "\n") {
					if strings.HasPrefix(line, "Exec=") && strings.Contains(line, "inir-files") {
						owned = true
					}
				}
				if !owned {
					continue
				}
			}
		case strings.HasPrefix(item.dest, "owned/legacy-bin/"):
			base, rel = p.home, filepath.Join(".local/bin", filepath.Base(item.source))
			if filepath.Base(rel) == "inir-files" {
				link, err := os.Readlink(item.source)
				if err != nil || !strings.HasSuffix(link, "/files/current/bin/inir-files") {
					continue
				}
			}
		default:
			continue
		}
		if err := removeUninstallPath(base, rel, strings.HasPrefix(rel, "service/")); err != nil {
			return err
		}
	}
	icons := filepath.Join(p.data, "icons")
	entries, err := os.ReadDir(icons)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		dir := filepath.Join(icons, entry.Name())
		marker, err := os.Lstat(filepath.Join(dir, ".inir-polarity"))
		if err != nil || !marker.Mode().IsRegular() {
			continue
		}
		if _, err := os.Lstat(filepath.Join(dir, "index.theme")); os.IsNotExist(err) {
			if err := removeUninstallPath(p.data, filepath.Join("icons", entry.Name()), true); err != nil {
				return err
			}
		}
	}
	for _, item := range []struct{ base, rel string }{
		{p.config, "quickshell/inir"}, {p.config, profile}, {p.state, "quickshell/user"},
		{p.cache, "quickshell/inir"}, {p.bin, "inir"}, {p.data, "inir"},
	} {
		if err := removeUninstallPath(item.base, item.rel, item.base != p.bin || item.rel != "inir"); err != nil {
			return err
		}
	}
	legacy := filepath.Join(p.config, "illogical-impulse")
	if _, err := os.Readlink(legacy); err == nil {
		if _, err := os.Stat(legacy); os.IsNotExist(err) {
			return os.Remove(legacy)
		}
	}
	return nil
}

func UninstallFilesCommand(ctx context.Context, args []string, out, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(out, "uninstall-files-v1")
		return 0
	}
	if len(args) != 9 && !(len(args) == 10 && args[0] == "shared") {
		fmt.Fprintln(stderr, "uninstall-files: expected backup|restore|shell-integration|stop|remove|shared HOME CONFIG PROFILE STATE CACHE DATA BIN PREINSTALL")
		return 2
	}
	p := uninstallPaths{args[1], args[2], args[3], args[4], args[5], args[6], args[7], args[8]}
	err := p.validate()
	if err == nil {
		switch args[0] {
		case "stop":
			err = stopUninstallServices(ctx, p)
		case "remove":
			err = p.removeExclusive()
		case "shared":
			if len(args) != 10 {
				return 2
			}
			err = p.removeShared(args[9])
		case "backup":
			var backup string
			backup, err = createUninstallBackup(ctx, p, stderr)
			if err == nil {
				fmt.Fprintln(out, backup)
			}
		case "restore":
			err = restorePreinstallConfigs(p, out)
		case "shell-integration":
			err = removeShellIntegration(p, out)
		default:
			fmt.Fprintln(stderr, "uninstall-files: unknown operation")
			return 2
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "uninstall-files:", err)
		return 1
	}
	return 0
}
