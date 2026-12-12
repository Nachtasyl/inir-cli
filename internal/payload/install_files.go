package payload

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// installFile copies one shipped configuration and records its installed path.
// Keep dotfile-manager links, and do not write into the read-only Nix store.
func installFile(source, target, ledger string) error {
	target, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	if strings.ContainsAny(target, "\r\n") {
		return fmt.Errorf("invalid installed path: %q", target)
	}
	actual := target
	before, err := os.Stat(target)
	if err == nil {
		actual, err = filepath.EvalSymlinks(target)
		if err != nil {
			return err
		}
		if strings.HasPrefix(actual, "/nix/store/") {
			return nil
		}
		if !before.Mode().IsRegular() {
			return fmt.Errorf("not a regular configuration file: %s", target)
		}
	} else if !os.IsNotExist(err) {
		return err
	} else if _, err := os.Lstat(target); !os.IsNotExist(err) {
		return fmt.Errorf("cannot install through unresolved link: %s", target)
	}
	in, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("not a regular source file: %s", source)
	}
	if before == nil || !os.SameFile(info, before) {
		if err := os.MkdirAll(filepath.Dir(actual), 0755); err != nil {
			return err
		}
		mode := info.Mode().Perm() | 0200
		if before != nil {
			mode = before.Mode().Perm() | 0200
		}
		if err := publishInstallFile(actual, in, mode, func() error {
			current, err := os.Stat(target)
			if before == nil && os.IsNotExist(err) {
				return nil
			}
			if err != nil || before == nil || !sameEntry(before, current) {
				return fmt.Errorf("configuration changed while copying: %s", target)
			}
			resolved, err := filepath.EvalSymlinks(target)
			if err != nil || resolved != actual {
				return fmt.Errorf("configuration link changed while copying: %s", target)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(ledger), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(ledger, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, target)
	return errors.Join(err, f.Close())
}

func publishInstallFile(target string, input io.Reader, mode os.FileMode, check func() error) error {
	f, err := os.CreateTemp(filepath.Dir(target), ".inir-install-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, input)
	if err := errors.Join(err, f.Chmod(mode), f.Sync(), f.Close()); err != nil {
		return err
	}
	if check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	return os.Rename(f.Name(), target)
}

// backupClashes preserves the exact top-level names shared by the defaults and
// existing config trees, including entire directories and symbolic links.
func backupClashes(ctx context.Context, defaults, target, backup string, out, stderr io.Writer) error {
	entries, err := os.ReadDir(defaults)
	if err != nil {
		return err
	}
	var names []string
	for _, entry := range entries {
		if _, err := os.Lstat(filepath.Join(target, entry.Name())); err == nil {
			names = append(names, entry.Name())
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	if len(names) == 0 {
		return nil
	}
	if err := os.MkdirAll(backup, 0755); err != nil {
		return err
	}
	// NUL-delimited names avoid whitespace splitting or rsync glob expansion.
	cmd := exec.CommandContext(ctx, "rsync", "-avr", "--progress", "--from0", "--files-from=-", "--", filepath.Clean(target)+"/", filepath.Clean(backup)+"/")
	cmd.Stdin = strings.NewReader(strings.Join(names, "\x00") + "\x00")
	cmd.Stdout, cmd.Stderr = out, stderr
	return cmd.Run()
}

func sortInstalledList(source, target string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	slices.Sort(lines)
	lines = slices.Compact(lines)
	result := strings.Join(lines, "\n")
	if len(data) > 0 {
		result += "\n"
	}
	return publishInstallFile(target, strings.NewReader(result), 0600, nil)
}

func InstallFilesCommand(ctx context.Context, args []string, out, stderr io.Writer) int {
	var err error
	switch {
	case len(args) == 1 && args[0] == "--probe":
		fmt.Fprintln(out, "install-files-v1")
		return 0
	case len(args) == 4 && args[0] == "copy":
		err = installFile(args[1], args[2], args[3])
	case len(args) == 4 && args[0] == "backup-clashes":
		err = backupClashes(ctx, args[1], args[2], args[3], out, stderr)
	case len(args) == 3 && args[0] == "sort-list":
		err = sortInstalledList(args[1], args[2])
	default:
		fmt.Fprintln(stderr, "install-files: expected copy SOURCE TARGET LEDGER, backup-clashes DEFAULTS TARGET BACKUP, or sort-list SOURCE TARGET")
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "install-files:", err)
		return 1
	}
	return 0
}

func InstallDirCommand(ctx context.Context, args []string, out, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(out, "install-dir-v1")
		return 0
	}
	if len(args) < 4 {
		return 2
	}
	for _, arg := range args[4:] {
		if arg != "--delete" && arg != "--exclude=/templates.json" && arg != "--exclude=/config.toml" {
			return 2
		}
	}
	tree, err := Open(args[0])
	if err == nil {
		defer tree.Close()
		err = tree.installDir(ctx, args[1], args[2], args[3], args[4:], stderr)
	}
	if err != nil {
		fmt.Fprintln(stderr, "install-dir:", err)
		return 1
	}
	return 0
}

func (t *Tree) installDir(ctx context.Context, source, target, ledger string, options []string, stderr io.Writer) error {
	src, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	src, err = filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(t.name, src)
	if err != nil || !relative(rel) {
		return fmt.Errorf("invalid install source: %s", source)
	}
	if target == "" || strings.ContainsAny(target, "\r\n") {
		return fmt.Errorf("invalid install destination")
	}
	dest, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	real, err := resolveMissing(dest)
	if err != nil {
		return err
	}
	if strings.HasPrefix(real, "/nix/store/") {
		return nil
	}
	if real == "/" || beneath(real, t.name) || beneath(t.name, real) {
		return fmt.Errorf("install destination overlaps checkout: %s", target)
	}
	top, _, _ := strings.Cut(rel, "/")
	if !slices.Contains(t.dirs, top) || t.rules.excludes(rel, false) {
		return fmt.Errorf("unshipped install source: %s", source)
	}
	subtree := *t
	subtree.dirs = []string{top}
	entries, err := subtree.scan(ctx, nil)
	if err != nil {
		return err
	}
	args, err := t.syncArgs(real, false)
	if err != nil {
		return err
	}
	filters, err := t.Filters(rel)
	if err != nil {
		return err
	}
	args = append(args, filters...)
	args = append(args, options...)
	args = append(args, "--out-format=%i %n", "--", src+"/", real+"/")
	if err = subtree.verify(ctx, entries, nil); err != nil {
		return err
	}
	if err = os.MkdirAll(real, 0755); err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(ledger), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(ledger, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	cmd := exec.CommandContext(ctx, "rsync", args...)
	cmd.Stderr = stderr
	b, runErr := cmd.Output()
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, ">") {
			continue
		}
		_, name, ok := strings.Cut(line, " ")
		if !ok || !filepath.IsLocal(name) {
			return fmt.Errorf("invalid rsync result: %s", line)
		}
		if _, err = fmt.Fprintln(f, filepath.Join(dest, name)); err != nil {
			return err
		}
	}
	return runErr
}
