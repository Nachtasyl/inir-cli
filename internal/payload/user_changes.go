package payload

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func userManifest(target, manifest string) (string, error) {
	name := filepath.Base(manifest)
	if (name != ".inir-manifest" && name != ".ii-manifest") || manifest != filepath.Join(target, name) {
		return "", errors.New("expected installed manifest")
	}
	return name, nil
}

func InstalledAdditions(ctx context.Context, target, manifest, repo string) ([]string, error) {
	name, err := userManifest(target, manifest)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(target)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, info, err := readManifest(root, name)
	if err != nil || info == nil {
		return nil, err
	}
	tracked := map[string]bool{}
	dirs := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		p, _, _ := strings.Cut(line, ":")
		if !relative(p) || tracked[p] {
			return nil, fmt.Errorf("invalid installed manifest entry: %q", p)
		}
		tracked[p] = true
		if dir, _, ok := strings.Cut(p, "/"); ok {
			dirs[dir] = true
		}
	}
	var additions []string
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		if d.IsDir() {
			dir, _, _ := strings.Cut(p, "/")
			if !dirs[dir] || strings.HasPrefix(dir, ".") {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !codeFile(p) || tracked[p] || strings.HasPrefix(p, ".") || p == "HubScan.qml" {
			return nil
		}
		if !relative(p) {
			return fmt.Errorf("unsupported path in installed runtime: %q", p)
		}
		if repo != "" {
			if _, err := os.Stat(filepath.Join(repo, p)); err == nil {
				return nil
			} else if !os.IsNotExist(err) {
				return err
			}
		}
		additions = append(additions, p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	_, after, err := readManifest(root, name)
	if err != nil || after == nil || !sameEntry(info, after) {
		return nil, errors.New("installed manifest changed during addition scan")
	}
	return additions, nil
}

type UserChangesMetadata struct {
	Source      string `json:"source_dir,omitempty"`
	Label       string `json:"label,omitempty"`
	Full        bool   `json:"full_runtime_copy,omitempty"`
	PreservedAt string `json:"preserved_at"`
	FromCommit  string `json:"from_commit"`
	Modified    int    `json:"modified_count"`
	Added       int    `json:"additions_count"`
}

func preserveUserChanges(ctx context.Context, target, dir, commit, modified, added string, keep int) (string, error) {
	return preserveChanges(ctx, target, dir, commit, modified, added, keep, false)
}

func preserveChanges(ctx context.Context, target, dir, commit, modified, added string, keep int, legacy bool) (string, error) {
	if !filepath.IsAbs(target) || !filepath.IsAbs(dir) || keep < 1 {
		return "", errors.New("expected absolute runtime and backup paths and positive retention")
	}
	source, err := os.OpenRoot(target)
	if err != nil {
		return "", err
	}
	defer source.Close()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(realTarget, dir); err != nil || filepath.IsLocal(rel) {
		return "", errors.New("backup directory is inside the runtime")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	stage, err := os.MkdirTemp(dir, ".user-mods-")
	if err != nil {
		return "", err
	}
	defer root.RemoveAll(filepath.Base(stage))
	dest, err := os.OpenRoot(stage)
	if err != nil {
		return "", err
	}
	defer dest.Close()
	now := time.Now()
	meta := UserChangesMetadata{PreservedAt: now.Format(time.RFC3339), FromCommit: commit}
	if legacy {
		meta.Source, meta.Label, meta.Full = target, "legacy-runtime", true
		copy := exec.CommandContext(ctx, "rsync", "-a", "--exclude=.git/", "--exclude=.ii-manifest", "--exclude=.inir-manifest", "--", realTarget+"/", filepath.Join(stage, meta.Label)+"/")
		if err := copy.Run(); err != nil {
			return "", err
		}
		if err := fs.WalkDir(dest.FS(), meta.Label, func(_ string, d fs.DirEntry, e error) error {
			if e == nil && d.Type().IsRegular() {
				meta.Modified++
			}
			return e
		}); err != nil {
			return "", err
		}
	}
	seen := map[string]bool{}
	for i, paths := range []string{modified, added} {
		for _, p := range strings.Split(paths, "\n") {
			if p == "" {
				continue
			}
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if !relative(p) || p == "metadata.json" || p == "_additions" || strings.HasPrefix(p, "_additions/") || seen[p] {
				return "", fmt.Errorf("invalid or duplicate user modification: %q", p)
			}
			seen[p] = true
			out := p
			if i == 1 {
				out = path.Join("_additions", p)
			}
			if err := preserveRegularFile(source, dest, p, out); err != nil {
				return "", err
			}
			if i == 0 {
				meta.Modified++
			} else {
				meta.Added++
			}
		}
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return "", err
	}
	if err := dest.WriteFile("metadata.json", append(data, '\n'), 0600); err != nil {
		return "", err
	}
	id := fmt.Sprintf("%s-%09d", now.Format("20060102-150405"), now.Nanosecond())
	fd, err := root.Open(".")
	if err != nil {
		return "", err
	}
	defer fd.Close()
	if err := unix.Renameat2(int(fd.Fd()), filepath.Base(stage), int(fd.Fd()), id, unix.RENAME_NOREPLACE); err != nil {
		return "", err
	}
	// Do not prune directories whose ownership cannot be established.
	items, err := fs.ReadDir(root.FS(), ".")
	if err == nil {
		var owned []string
		for _, d := range items {
			if !d.IsDir() || (len(d.Name()) != 15 && len(d.Name()) != 25) {
				continue
			}
			if _, err := time.Parse("20060102-150405", d.Name()[:15]); err != nil {
				continue
			}
			if len(d.Name()) == 25 && (d.Name()[15] != '-' || strings.Trim(d.Name()[16:], "0123456789") != "") {
				continue
			}
			info, err := root.Lstat(path.Join(d.Name(), "metadata.json"))
			if err != nil || !info.Mode().IsRegular() || info.Size() > 1024*1024 {
				continue
			}
			data, err := root.ReadFile(path.Join(d.Name(), "metadata.json"))
			var m UserChangesMetadata
			if err == nil && json.Unmarshal(data, &m) == nil && m.PreservedAt != "" {
				owned = append(owned, d.Name())
			}
		}
		slices.Sort(owned)
		slices.Reverse(owned)
		for _, name := range owned[min(keep, len(owned)):] {
			if name != id {
				_ = root.RemoveAll(name)
			}
		}
	}
	return filepath.Join(dir, id), nil
}

func preserveRegularFile(source, dest *os.Root, from, to string) error {
	in, err := source.OpenFile(from, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("not a regular source file: %s", from)
	}
	if err := dest.MkdirAll(path.Dir(to), 0700); err != nil {
		return err
	}
	out, err := dest.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err := errors.Join(err, out.Sync(), out.Close()); err != nil {
		return err
	}
	after, err := source.Stat(from)
	if err != nil || !sameEntry(info, after) {
		return fmt.Errorf("source file changed while preserving: %s", from)
	}
	return nil
}

type SavedUserChange struct {
	Source string
	Path   string
	Added  bool
}

func SavedUserChanges(backup *os.Root) ([]SavedUserChange, error) {
	var files []SavedUserChange
	seen := map[string]bool{}
	err := fs.WalkDir(backup.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() || name == "metadata.json" {
			return nil
		}
		p, added := strings.CutPrefix(name, "_additions/")
		if !relative(p) || p == "metadata.json" || seen[p] {
			return fmt.Errorf("invalid or duplicate saved path: %q", name)
		}
		seen[p] = true
		files = append(files, SavedUserChange{Source: name, Path: p, Added: added})
		return nil
	})
	return files, err
}

func RestoreUserChanges(backup *os.Root, target string, files []SavedUserChange, out io.Writer) error {
	root, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer root.Close()
	seen := map[string]bool{}
	// Reject a linked destination or parent before writing any saved file.
	for _, file := range files {
		if !relative(file.Source) || !relative(file.Path) || seen[file.Path] {
			return fmt.Errorf("invalid restore path: %q", file.Path)
		}
		seen[file.Path] = true
		for p := file.Path; p != "."; p = path.Dir(p) {
			info, err := root.Lstat(p)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil || (p == file.Path && !info.Mode().IsRegular()) || (p != file.Path && !info.IsDir()) {
				return fmt.Errorf("refusing to restore through non-regular path: %s", p)
			}
		}
	}
	for i, file := range files {
		tmp := path.Join(path.Dir(file.Path), fmt.Sprintf(".inir-restore-%d-%d", time.Now().UnixNano(), i))
		if err := preserveRegularFile(backup, root, file.Source, tmp); err != nil {
			_ = root.Remove(tmp)
			return err
		}
		if err := noLinkedParents(root, file.Path); err != nil {
			_ = root.Remove(tmp)
			return err
		}
		if err := root.Rename(tmp, file.Path); err != nil {
			_ = root.Remove(tmp)
			return err
		}
		fmt.Fprintln(out, "Restored:", file.Path)
	}
	return nil
}

func UserChangesCommand(ctx context.Context, args []string, output, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(output, "user-modifications-v1")
		return 0
	}
	var err error
	switch {
	case len(args) == 3 && args[0] == "modified":
		var name string
		name, err = userManifest(args[1], args[2])
		if err == nil {
			var paths []string
			paths, err = installedModifications(ctx, args[1], name, "")
			if err == nil {
				for _, p := range paths {
					fmt.Fprintln(output, p)
				}
			}
		}
	case len(args) == 4 && args[0] == "added":
		var paths []string
		paths, err = InstalledAdditions(ctx, args[1], args[2], args[3])
		if err == nil {
			for _, p := range paths {
				fmt.Fprintln(output, p)
			}
		}
	case len(args) == 6 && args[0] == "preserve":
		var backup string
		backup, err = preserveUserChanges(ctx, args[1], args[2], args[3], args[4], args[5], 5)
		if err == nil {
			fmt.Fprintln(output, backup)
		}
	default:
		fmt.Fprintln(stderr, "user-modifications: invalid arguments")
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "user-modifications:", err)
		return 1
	}
	return 0
}

func compareLegacy(ctx context.Context, target, repo string, out io.Writer) error {
	tree, err := Open(repo)
	if err != nil {
		return err
	}
	defer tree.Close()
	root, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := tree.scan(ctx, nil)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !codeFile(e.name) || !e.info.Mode().IsRegular() {
			continue
		}
		st, err := root.Lstat(e.name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			continue
		}
		a, err := digestFile(tree.root, e.name, e.info, sha256.New())
		if err != nil {
			return err
		}
		b, err := digestFile(root, e.name, st, sha256.New())
		if err != nil {
			return err
		}
		if a != b {
			fmt.Fprintln(out, e.name)
		}
	}
	return tree.verify(ctx, entries, nil)
}
