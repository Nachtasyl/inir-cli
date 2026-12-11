package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func clipHistoryDecode(ctx context.Context, binary, accel, entry string, output io.Writer) error {
	var cmd *exec.Cmd
	id, _, _ := strings.Cut(strings.TrimSpace(entry), "\t")
	if _, err := strconv.ParseUint(id, 10, 64); err == nil {
		cmd = exec.CommandContext(ctx, binary, "decode", id)
	} else {
		if !strings.Contains(filepath.Base(binary), "cliphist") {
			return fmt.Errorf("invalid history entry")
		}
		cmd = exec.CommandContext(ctx, binary, "decode")
		cmd.Stdin = strings.NewReader(entry + "\n")
	}
	cmd.Stderr = os.Stderr
	if accel == "" {
		cmd.Stdout = output
		return cmd.Run()
	}
	// Complete the decode before filtering or changing the selection.
	f, err := os.CreateTemp("", "inir-decode-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	cmd.Stdout = f
	if err = cmd.Run(); err != nil {
		return err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	filter := exec.CommandContext(ctx, accel, "clipboard-store", "--filter")
	filter.Stdin, filter.Stdout, filter.Stderr = f, output, os.Stderr
	return filter.Run()
}

func clipHistoryFile(ctx context.Context, binary, accel, entry, path string, cache bool) error {
	if cache {
		if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".inir-decode-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := clipHistoryDecode(ctx, binary, accel, entry, f); err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() == 0 {
		return fmt.Errorf("empty history entry")
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func copyHistoryEntry(ctx context.Context, binary, accel, entry string) error {
	f, err := os.CreateTemp("", "inir-clip-copy-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := clipHistoryDecode(ctx, binary, accel, entry, f); err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() == 0 {
		return fmt.Errorf("empty history entry")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if runClipboardInput(nil, f) != 0 {
		return fmt.Errorf("clipboard copy failed")
	}
	return nil
}

func clipUndoDir() string {
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		base = filepath.Join(os.TempDir(), fmt.Sprintf("inir-%d", os.Getuid()))
	}
	return filepath.Join(base, "inir-undo")
}

// limitPreview discards bytes after the preview limit without interrupting
// either decoder, so the pipeline can still report its actual exit status.
type limitPreview struct {
	output io.Writer
	left   int
}

func (w *limitPreview) Write(p []byte) (int, error) {
	n := len(p)
	if w.left > 0 {
		if len(p) > w.left {
			p = p[:w.left]
		}
		written, err := w.output.Write(p)
		w.left -= written
		if err != nil {
			return written, err
		}
		if written != len(p) {
			return written, io.ErrShortWrite
		}
	}
	return n, nil
}

func runClipHistory(args []string) int {
	fail := func(err error) int { fmt.Fprintln(os.Stderr, "inir cliphist:", err); return 1 }
	if len(args) < 2 {
		return fail(fmt.Errorf("expected operation and history binary"))
	}
	op, binary := args[0], args[1]
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	switch op {
	case "decode", "cache", "save", "copy", "paste", "superpaste":
		if len(args) < 4 || args[2] == "" {
			break
		}
		accel, entry := args[2], args[3]
		switch op {
		case "decode":
			if len(args) == 4 || len(args) == 5 {
				var out io.Writer = os.Stdout
				if len(args) == 5 {
					n, err := strconv.Atoi(args[4])
					if err != nil || n < 0 || n > 1000000 {
						return fail(fmt.Errorf("invalid preview limit"))
					}
					out = &limitPreview{output: out, left: n}
				}
				if err := clipHistoryDecode(ctx, binary, accel, entry, out); err != nil {
					return fail(err)
				}
				return 0
			}
		case "cache", "save":
			if len(args) == 5 {
				if err := clipHistoryFile(ctx, binary, accel, entry, args[4], op == "cache"); err != nil {
					return fail(err)
				}
				return 0
			}
		case "copy", "paste", "superpaste":
			delay := time.Duration(0)
			entries := []string{entry}
			if op == "superpaste" {
				seconds, err := strconv.ParseFloat(entry, 64)
				if err != nil || !(seconds >= 0 && seconds <= 5) || len(args) > 404 {
					return fail(fmt.Errorf("invalid paste sequence"))
				}
				delay = time.Duration(seconds * float64(time.Second))
				entries = args[4:]
			} else if len(args) != 4 {
				break
			}
			for i, e := range entries {
				if err := copyHistoryEntry(ctx, binary, accel, e); err != nil {
					return fail(err)
				}
				if op != "copy" {
					time.Sleep(delay)
					cmd := exec.CommandContext(ctx, "ydotool", "key", "-d", "1", "29:1", "47:1", "47:0", "29:0")
					cmd.Stderr = os.Stderr
					if err := cmd.Run(); err != nil {
						return fail(err)
					}
				}
				if i+1 < len(entries) {
					time.Sleep(delay)
				}
			}
			return 0
		}
	case "keep":
		if len(args) == 3 {
			dir := clipUndoDir()
			if err := os.MkdirAll(dir, 0700); err != nil {
				return fail(err)
			}
			f, err := os.CreateTemp(dir, "clip-")
			if err != nil {
				return fail(err)
			}
			defer f.Close()
			if err := clipHistoryDecode(ctx, binary, "", args[2], f); err != nil {
				os.Remove(f.Name())
				return fail(err)
			}
			if err := f.Close(); err != nil {
				os.Remove(f.Name())
				return fail(err)
			}
			fmt.Println(f.Name())
			return 0
		}
	case "restore":
		if len(args) == 3 {
			path := filepath.Clean(args[2])
			if filepath.Dir(path) != clipUndoDir() || !strings.HasPrefix(filepath.Base(path), "clip-") {
				return fail(fmt.Errorf("invalid undo entry"))
			}
			f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
			if err != nil {
				return fail(err)
			}
			defer f.Close()
			cmd := exec.CommandContext(ctx, binary, "store")
			cmd.Stdin, cmd.Stderr = f, os.Stderr
			if err := cmd.Run(); err != nil {
				return fail(err)
			}
			if err := os.Remove(path); err != nil {
				return fail(err)
			}
			return 0
		}
	}
	return fail(fmt.Errorf("invalid history operation %q", op))
}
