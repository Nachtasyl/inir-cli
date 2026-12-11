package session

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var pluginDesktopID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func desktopValue(value string) string {
	return strings.NewReplacer("\\", "\\\\", "\r", " ", "\n", " ", "\t", " ").Replace(value)
}

// SyncPluginEntries publishes exactly the desktop entries of launchable Hub
// components. Only the managed inir-plugin-*.desktop namespace is retired.
func SyncPluginEntries(e Env, args []string) error {
	if len(args)%4 != 0 {
		return fmt.Errorf("expected plugin id, name, summary and path")
	}
	data, err := integrationPath(e, "XDG_DATA_HOME", ".local/share")
	if err != nil {
		return err
	}
	dir := filepath.Join(data, "applications")
	type pending struct {
		target integrationEntry
		body   []byte
	}
	keep := map[string]bool{}
	var entries []pending
	for i := 0; i < len(args); i += 4 {
		id, name, summary, path := args[i], args[i+1], args[i+2], args[i+3]
		if !pluginDesktopID.MatchString(id) || !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
			return fmt.Errorf("invalid plugin entry %q", id)
		}
		file := "inir-plugin-" + id + ".desktop"
		if keep[file] {
			return fmt.Errorf("duplicate plugin %q", id)
		}
		keep[file] = true
		icon := "applications-other"
		for _, candidate := range []string{"icon.svg", "icon.png"} {
			full := filepath.Join(path, candidate)
			if st, err := os.Stat(full); err == nil && st.Mode().IsRegular() {
				icon = full
				break
			}
		}
		body := fmt.Sprintf("[Desktop Entry]\nType=Application\nName=%s\nComment=%s\nIcon=%s\nExec=inir %s toggle\nCategories=Utility;\nTerminal=false\n", desktopValue(name), desktopValue(summary), desktopValue(icon), id)
		target, err := integrationSnapshot(filepath.Join(dir, file))
		if err != nil {
			return err
		}
		entries = append(entries, pending{target, []byte(body)})
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	for _, entry := range entries {
		if _, err := entry.target.publish(entry.body, "", 0644); err != nil {
			return err
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, file := range files {
		name := file.Name()
		if file.IsDir() || keep[name] || !strings.HasPrefix(name, "inir-plugin-") || !strings.HasSuffix(name, ".desktop") {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
