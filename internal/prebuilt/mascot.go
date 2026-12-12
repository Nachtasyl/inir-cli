package prebuilt

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type mascotRecord struct {
	Schema    int      `json:"schema"`
	Tag       string   `json:"tag"`
	Archive   string   `json:"archive,omitempty"`
	Count     int      `json:"asset_count"`
	Tree      string   `json:"asset_tree_sha256"`
	Hash      string   `json:"archive_sha256"`
	Required  []string `json:"required_assets,omitempty"`
	Installed string   `json:"installed_at"`
}

func mascotTree(dir string) (int, string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, "", err
	}
	defer root.Close()
	count := 0
	sum := sha256.New()
	valid := regexp.MustCompile(`^inir-mascot-[a-z0-9]+(-[a-z0-9]+)*\.(png|gif)$`)
	for _, entry := range entries {
		name := entry.Name()
		if !valid.MatchString(name) {
			continue
		}
		info, err := inspect(root, name)
		if err != nil || info.Hash == "" {
			return 0, "", fmt.Errorf("invalid mascot asset: %s", name)
		}
		fmt.Fprintf(sum, "%s  %s\n", info.Hash, name)
		count++
	}
	return count, fmt.Sprintf("%x", sum.Sum(nil)), nil
}

func MascotCommand(ctx context.Context, args []string, out, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(out, "mascot-pack-v1")
		return 0
	}
	if len(args) != 5 || (args[0] != "install" && args[0] != "refresh") || !filepath.IsAbs(args[1]) || !filepath.IsAbs(args[2]) {
		return 2
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err := syncMascot(ctx, args[0] == "refresh", args[1], args[2], args[3], args[4], out); err != nil {
		fmt.Fprintln(stderr, "mascot pack:", err)
		return 1
	}
	return 0
}

func syncMascot(ctx context.Context, refresh bool, dest, state, base, tag string, out io.Writer) error {
	if tag == "" {
		tag = "unknown"
	}
	if refresh {
		var prev mascotRecord
		data, err := os.ReadFile(state)
		if err == nil && json.Unmarshal(data, &prev) == nil && prev.Schema == 1 && prev.Tag == tag && prev.Hash != "" {
			if n, sum, err := mascotTree(dest); err == nil && n == prev.Count && sum == prev.Tree {
				return nil
			}
		}
	}
	const archive = "inir-mascot-pack.tar.gz"
	read := func(ext string) ([]byte, error) {
		r, _, err := openURL(ctx, base+"/inir-mascot-pack."+ext)
		if err != nil {
			return nil, err
		}
		defer r.Close()
		data, err := io.ReadAll(io.LimitReader(r, 1024*1024+1))
		if len(data) > 1024*1024 {
			return nil, fmt.Errorf("oversized mascot metadata")
		}
		return data, err
	}
	var meta mascotRecord
	data, err := read("json")
	if err == nil {
		if json.Unmarshal(data, &meta) != nil || meta.Schema != 1 || meta.Archive != archive || meta.Count <= 10 || meta.Tree == "" {
			return fmt.Errorf("invalid mascot metadata")
		}
	} else {
		checksum, err := read("sha256")
		if err != nil {
			return err
		}
		fields := strings.Fields(string(checksum))
		if len(fields) == 0 {
			return fmt.Errorf("missing mascot checksum")
		}
		meta.Hash = fields[0]
	}
	dir, err := os.MkdirTemp("", "inir-mascot-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err = download(ctx, root, base+"/"+archive, archive, meta.Hash); err != nil {
		return err
	}
	stage := filepath.Join(dir, "stage")
	if err = os.Mkdir(stage, 0700); err != nil {
		return err
	}
	file, err := root.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	valid := regexp.MustCompile(`^inir-mascot-[a-z0-9]+(-[a-z0-9]+)*\.(png|gif)$`)
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		total += h.Size
		if h.Typeflag != tar.TypeReg || !valid.MatchString(h.Name) || total > 1<<30 {
			return fmt.Errorf("invalid mascot archive entry %q", h.Name)
		}
		f, err := root.OpenFile("stage/"+h.Name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, contextReader{ctx, tr})
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if err = archiveTail(ctx, gz); err != nil {
		return err
	}
	for _, name := range append(meta.Required, "inir-mascot-presence-idle-loop.gif") {
		if !valid.MatchString(name) {
			return fmt.Errorf("invalid required asset")
		}
		if _, err := root.Stat("stage/" + name); err != nil {
			return err
		}
	}
	count, tree, err := mascotTree(stage)
	if err != nil || count <= 10 || (meta.Schema == 1 && (count != meta.Count || tree != meta.Tree)) {
		return fmt.Errorf("mascot archive does not match metadata")
	}
	if err = os.MkdirAll(dest, 0755); err != nil {
		return err
	}
	if err = exec.CommandContext(ctx, "rsync", "-r", "--checksum", "--delay-updates", "--delete-delay", "--include=inir-mascot-*.png", "--include=inir-mascot-*.gif", "--exclude=*", "--", stage+"/", dest+"/").Run(); err != nil {
		return err
	}
	if n, sum, err := mascotTree(dest); err != nil || n != count || sum != tree {
		return fmt.Errorf("installed mascot verification failed")
	}
	record := mascotRecord{Schema: 1, Tag: tag, Hash: meta.Hash, Count: count, Tree: tree, Installed: time.Now().UTC().Format(time.RFC3339Nano)}
	encoded, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err = writeRecord(state, append(encoded, '\n'), 0600); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(filepath.Dir(state), "mascot-pack-version"))
	fmt.Fprintf(out, "Mascot pack installed and verified (%d assets in %s)\n", count, dest)
	return nil
}
