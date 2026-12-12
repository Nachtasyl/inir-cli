package payload

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

func SetupAssetsCommand(ctx context.Context, args []string, out, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(out, "setup-assets-v1")
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	var err error
	switch {
	case len(args) == 2 && args[0] == "desktop":
		err = setupDesktopDefaults(ctx, args[1], stderr)
	case len(args) == 5 && args[0] == "templates":
		if InstallDirCommand(ctx, append(args[1:5:5], "--exclude=/templates.json", "--exclude=/config.toml"), out, stderr) != 0 {
			return 1
		}
		err = mergeTemplates(args[2], args[3], args[4])
	case len(args) == 3 && args[0] == "bundled":
		err = copyWalls(args[1], args[2], false, out)
	case len(args) == 3 && args[0] == "walls":
		var tmp string
		tmp, err = os.MkdirTemp("", "inir-walls-")
		if err == nil {
			defer os.RemoveAll(tmp)
			clone := exec.CommandContext(ctx, "git", "clone", "--depth", "1", "--progress", "--", args[1], tmp)
			clone.Stderr = stderr
			if err = clone.Run(); err == nil {
				err = copyWalls(tmp, args[2], true, out)
			}
		}
	case len(args) == 4 && args[0] == "yamis" && (args[3] == "install" || args[3] == "refresh"):
		dest := args[2]
		if st, e := os.Stat(filepath.Join(dest, ".git")); e == nil && st.IsDir() {
			err = exec.CommandContext(ctx, "git", "-C", dest, "pull", "--ff-only", "--quiet").Run()
		} else if args[3] == "install" {
			if _, e := os.Lstat(dest); !os.IsNotExist(e) {
				fmt.Fprintln(stderr, "Keeping existing icon theme:", dest)
				return 0
			}
			if err = os.MkdirAll(filepath.Dir(dest), 0755); err == nil {
				err = exec.CommandContext(ctx, "git", "clone", "--depth", "1", "--quiet", "--", args[1], dest).Run()
				if err == nil {
					_ = exec.CommandContext(ctx, "gtk-update-icon-cache", "-q", dest).Run()
				}
			}
		}
	default:
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "setup-assets:", err)
		return 1
	}
	return 0
}

func copyWalls(src, dest string, recursive bool, out io.Writer) error {
	if err := os.MkdirAll(dest, 0755); err != nil {
		return err
	}
	formats := []string{".jpg", ".jpeg", ".png", ".webp", ".avif"}
	var first string
	priority := len(formats)
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == src {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if !recursive || name == "thumbs" || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		rank := slices.Index(formats, filepath.Ext(name))
		if !d.Type().IsRegular() || strings.HasPrefix(name, ".") || strings.ContainsAny(name, "\r\n") || recursive && rank < 0 {
			return nil
		}
		dst := filepath.Join(dest, name)
		before, err := os.Lstat(dst)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if before != nil && !before.Mode().IsRegular() {
			return nil
		}
		if before == nil || before.Size() == 0 {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil || info.Size() == 0 {
				return err
			}
			err = publishInstallFile(dst, f, 0644, func() error {
				now, e := os.Lstat(dst)
				if before == nil && os.IsNotExist(e) || before != nil && e == nil && sameEntry(before, now) && now.Size() == 0 {
					return nil
				}
				return fmt.Errorf("wallpaper changed: %s", dst)
			})
			if err != nil {
				return err
			}
		}
		if recursive && rank < priority {
			first, priority = dst, rank
		}
		return nil
	})
	if err == nil && first != "" {
		fmt.Fprintln(out, first)
	}
	return err
}

func mergeTemplates(src, dest, ledger string) error {
	cfg := filepath.Join(dest, "config.toml")
	manifest := filepath.Join(dest, "templates.json")
	for _, path := range []string{dest, manifest} {
		actual, err := resolveMissing(path)
		if err != nil {
			return err
		}
		if strings.HasPrefix(actual, "/nix/store/") {
			return nil
		}
	}
	if _, err := os.Lstat(cfg); os.IsNotExist(err) {
		if err := installFile(filepath.Join(src, "config.toml"), cfg, ledger); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	defaults := filepath.Join(src, "templates.json")
	before, err := os.Stat(manifest)
	if os.IsNotExist(err) {
		data, err := os.ReadFile(cfg)
		if err != nil {
			return err
		}
		if regexp.MustCompile("(?m)^[[:space:]]*\\[templates\\.").Match(data) {
			return nil
		}
		return installFile(defaults, manifest, ledger)
	}
	if err != nil {
		return err
	}
	actual, err := filepath.EvalSymlinks(manifest)
	if err != nil {
		return err
	}
	type entry map[string]json.RawMessage
	read := func(path string) (entry, []entry, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, err
		}
		var obj entry
		if err = json.Unmarshal(data, &obj); err != nil || obj == nil {
			return nil, nil, fmt.Errorf("invalid template manifest: %s", path)
		}
		var items []entry
		if raw := obj["templates"]; raw != nil {
			err = json.Unmarshal(raw, &items)
		}
		return obj, items, err
	}
	obj, current, err := read(actual)
	if err != nil {
		return err
	}
	_, merged, err := read(defaults)
	if err != nil {
		return err
	}
	reserved := map[string]bool{}
	for _, base := range []string{"~/.config", filepath.Join(os.Getenv("HOME"), ".config"), filepath.Dir(dest)} {
		for _, gtk := range []string{"gtk-3.0", "gtk-4.0"} {
			reserved[filepath.Join(base, gtk, "gtk.css")] = true
		}
	}
	for i, items := range [][]entry{merged, current} {
		for _, item := range items {
			var output string
			if err := json.Unmarshal(item["output"], &output); err != nil {
				return fmt.Errorf("invalid template output: %w", err)
			}
			if i == 0 {
				reserved[output] = true
			} else if !reserved[output] {
				merged = append(merged, item)
			}
		}
	}
	obj["templates"], err = json.Marshal(merged)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if old, err := os.ReadFile(actual); err == nil && bytes.Equal(old, data) {
		return nil
	}
	return publishInstallFile(actual, bytes.NewReader(data), before.Mode().Perm(), func() error {
		now, err := os.Stat(manifest)
		if err != nil || !sameEntry(before, now) {
			return fmt.Errorf("templates changed during migration")
		}
		return nil
	})
}

func setupDesktopDefaults(ctx context.Context, config string, stderr io.Writer) error {
	if err := syncIconTheme(config); err != nil {
		return err
	}
	if _, err := exec.LookPath("xdg-mime"); err != nil {
		return nil
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(os.Getenv("HOME"), ".local/share")
	}
	dirs := os.Getenv("XDG_DATA_DIRS")
	if dirs == "" {
		dirs = "/usr/local/share:/usr/share"
	}
	roots := filepath.SplitList(data + ":" + dirs + ":/usr/share")
	editors := regexp.MustCompile("kate|gedit|code|vim|emacs|nano|sublime|atom|notepad|helix|zed|org[.]gnome[.]TextEditor")
	for _, group := range []struct{ apps, types string }{
		{"org.gnome.TextEditor org.gnome.gedit org.kde.kate code vim", "text/plain text/x-shellscript application/x-shellscript text/x-python text/x-script.python"},
		{"org.gnome.Nautilus thunar pcmanfm org.kde.dolphin", "inode/directory"},
		{"org.gnome.Loupe org.gnome.eog org.kde.gwenview feh", "image/png image/jpeg image/gif image/webp image/bmp"},
		{"org.gnome.Evince org.kde.okular zathura", "application/pdf"},
		{"firefox chromium google-chrome brave-browser", "x-scheme-handler/http x-scheme-handler/https text/html"},
	} {
		for _, app := range strings.Fields(group.apps) {
			desktop := app + ".desktop"
			if !slices.ContainsFunc(roots, func(root string) bool {
				st, err := os.Stat(filepath.Join(root, "applications", desktop))
				return filepath.IsAbs(root) && err == nil && st.Mode().IsRegular()
			}) {
				continue
			}
			for _, mime := range strings.Fields(group.types) {
				value, err := exec.CommandContext(ctx, "xdg-mime", "query", "default", mime).Output()
				current := strings.TrimSpace(string(value))
				if err != nil || current != "" && (!strings.HasPrefix(mime, "text/") || editors.MatchString(current)) {
					continue
				}
				if err := exec.CommandContext(ctx, "xdg-mime", "default", desktop, mime).Run(); err != nil {
					fmt.Fprintln(stderr, "Cannot set default for", mime, err)
				}
			}
			break
		}
	}
	return ctx.Err()
}

func syncIconTheme(config string) error {
	gtk, err := os.ReadFile(filepath.Join(config, "gtk-3.0/settings.ini"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	match := regexp.MustCompile("(?m)^[ \\t]*gtk-icon-theme-name[ \\t]*=(.*)$").FindSubmatch(gtk)
	if len(match) == 0 {
		return nil
	}
	theme := strings.Trim(strings.TrimSpace(string(match[1])), "\\\"'")
	if theme == "" {
		return nil
	}
	return setThemeKey(filepath.Join(config, "kdeglobals"), "[Icons]", "Theme", theme)
}

func setThemeKey(path, header, setting, theme string) error {
	path, err := resolveMissing(path)
	if err != nil {
		return err
	}
	if strings.HasPrefix(path, "/nix/store/") {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	section, key := -1, -1
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			if section >= 0 {
				break
			}
			if line == header {
				section = i
			}
		} else if k, _, ok := strings.Cut(line, "="); ok && section >= 0 && strings.TrimSpace(k) == setting {
			key = i
			break
		}
	}
	if section < 0 {
		section = len(lines)
		lines = append(lines, header)
	}
	if key < 0 {
		key = section + 1
		lines = slices.Insert(lines, key, "")
	}
	lines[key] = setting + "=" + theme
	next := strings.Join(lines, "\n") + "\n"
	if next == string(data) {
		return nil
	}
	mode := os.FileMode(0644)
	if st, e := os.Stat(path); e == nil {
		mode = st.Mode().Perm()
	}
	return publishInstallFile(path, strings.NewReader(next), mode, nil)
}
