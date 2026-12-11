package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/huh/v2"
	"github.com/charmbracelet/x/term"
	"github.com/snowarch/inir-cli/internal/doctor"
	"github.com/snowarch/inir-cli/internal/payload"
)

func userChangesMenu() error {
	e := doctor.NewEnv()
	dir := filepath.Join(e.StateHome, "quickshell", "user-mods")
	root, err := os.OpenRoot(dir)
	if os.IsNotExist(err) {
		fmt.Println("No preserved modifications found.")
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var backups []os.FileInfo
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			if info, err := entry.Info(); err == nil {
				backups = append(backups, info)
			}
		}
	}
	if len(backups) == 0 {
		fmt.Println("No preserved modifications found.")
		return nil
	}
	slices.SortFunc(backups, func(a, b os.FileInfo) int {
		if n := b.ModTime().Compare(a.ModTime()); n != 0 {
			return n
		}
		return strings.Compare(b.Name(), a.Name())
	})
	options := make([]huh.Option[string], 0, len(backups)+1)
	fmt.Println("Your Preserved Modifications")
	for _, backup := range backups {
		name := backup.Name()
		label := name
		var meta payload.UserChangesMetadata
		if info, err := root.Lstat(filepath.Join(name, "metadata.json")); err == nil && info.Mode().IsRegular() && info.Size() < 1024*1024 {
			if data, err := root.ReadFile(filepath.Join(name, "metadata.json")); err == nil && json.Unmarshal(data, &meta) == nil {
				label = fmt.Sprintf("%s (%d modified, %d added)", name, meta.Modified, meta.Added)
			}
		}
		options = append(options, huh.NewOption(label, name))
		fmt.Println(label)
	}
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		return nil
	}
	options = append(options, huh.NewOption("Back", ""))
	var selected string
	if err := configForm(huh.NewSelect[string]().Title("Select a backup to view/restore:").Options(options...).Value(&selected)); err != nil || selected == "" {
		return err
	}
	i := slices.IndexFunc(backups, func(info os.FileInfo) bool { return info.Name() == selected })
	if i < 0 {
		return errors.New("unknown backup")
	}
	info, err := root.Lstat(selected)
	if err != nil || !info.IsDir() || !os.SameFile(backups[i], info) {
		return errors.New("backup changed while selecting it")
	}
	backup, err := root.OpenRoot(selected)
	if err != nil {
		return err
	}
	defer backup.Close()
	files, err := payload.SavedUserChanges(backup)
	if err != nil {
		return err
	}
	fmt.Println("Contents of", selected)
	fileOptions := make([]huh.Option[int], 0, len(files)+1)
	for i, file := range files {
		kind := "modified"
		if file.Added {
			kind = "added"
		}
		label := fmt.Sprintf("[%s] %s", kind, file.Path)
		fmt.Println(label)
		fileOptions = append(fileOptions, huh.NewOption(label, i))
	}
	if len(files) == 0 {
		fmt.Println("(no files found)")
	}
	var action string
	if err := configForm(huh.NewSelect[string]().Title("What would you like to do?").Options(
		huh.NewOption("Restore All", "all"), huh.NewOption("Restore Single File", "single"),
		huh.NewOption("Open in File Manager", "open"), huh.NewOption("Delete This Backup", "delete"),
		huh.NewOption("Back", "")).Value(&action)); err != nil {
		return err
	}
	switch action {
	case "all", "single":
		if len(files) == 0 {
			return errors.New("no files to restore")
		}
		if e.RuntimeDir == "" {
			return errors.New("installed runtime is missing")
		}
		if e.Version().UpdateStrategy() == "package-manager" {
			return errors.New("cannot overwrite a package-managed runtime")
		}
		if action == "single" {
			choice := -1
			fileOptions = append(fileOptions, huh.NewOption("Cancel", -1))
			if err := configForm(huh.NewSelect[int]().Title("Select file to restore:").Options(fileOptions...).Value(&choice)); err != nil || choice < 0 {
				return err
			}
			files = files[choice : choice+1]
		}
		confirmed := false
		if err := configForm(huh.NewConfirm().Title("Restore preserved files?").Description("Existing files will be overwritten.").Value(&confirmed)); err != nil || !confirmed {
			return err
		}
		if err := payload.RestoreUserChanges(backup, e.RuntimeDir, files, os.Stdout); err != nil {
			return err
		}
		fmt.Printf("Restored %d file(s). Restart the shell to apply changes: inir restart\n", len(files))
	case "open":
		path := filepath.Join(dir, selected)
		if _, err := exec.LookPath("xdg-open"); err != nil {
			fmt.Println("Path:", path)
			return nil
		}
		cmd := exec.Command("xdg-open", path)
		if err := cmd.Start(); err != nil {
			return err
		}
		return cmd.Process.Release()
	case "delete":
		confirmed := false
		if err := configForm(huh.NewConfirm().Title("Delete this backup permanently?").Value(&confirmed)); err != nil || !confirmed {
			return err
		}
		now, err := root.Lstat(selected)
		if err != nil || !now.IsDir() || !os.SameFile(info, now) {
			return errors.New("backup changed while selecting it")
		}
		return root.RemoveAll(selected)
	}
	return nil
}

func runMyChanges(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "Usage: inir my-changes")
		return 2
	}
	if err := userChangesMenu(); err != nil && !errors.Is(err, huh.ErrUserAborted) {
		fmt.Fprintln(os.Stderr, "inir my-changes:", err)
		return 1
	}
	return 0
}
