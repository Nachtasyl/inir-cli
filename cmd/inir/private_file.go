package main

import (
	"context"
	"fmt"
	"io"
	"mime"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

func writePrivateFile(path string, input io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".inir-write-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := io.Copy(f, input); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Copy a selected file or tree into the private Shelf. Publish only a complete
// copy, leaving the original untouched and permitting reflinks where supported.
func copyPrivateFile(ctx context.Context, source, target string) error {
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".inir-copy-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	tmp := filepath.Join(stage, "data")
	cmd := exec.CommandContext(ctx, "cp", "-r", "--reflink=auto", "--", source, tmp)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		return fmt.Errorf("copy target already exists or cannot be accessed")
	}
	return os.Rename(tmp, target)
}

func prepareShelf(dir, shots string) error {
	if shots != "" {
		// An unavailable screenshot directory must not make saved Shelf items
		// inaccessible (e.g. a removed external drive).
		_ = os.MkdirAll(shots, 0755)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, "state.json")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = io.WriteString(f, "{}")
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func prepareGowallShims(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// Use a real executable rather than writing shell scripts.
	truePath, err := exec.LookPath("true")
	if err != nil {
		return err
	}
	truePath, err = filepath.Abs(truePath)
	if err != nil {
		return err
	}
	for _, name := range []string{"kitty", "xdg-open"} {
		path := filepath.Join(dir, name)
		if old, err := os.Readlink(path); err == nil && old == truePath {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := os.Symlink(truePath, path); err != nil {
			return err
		}
	}
	return nil
}

func runPrivateFile(args []string) int {
	fail := func(err error) int { fmt.Fprintln(os.Stderr, "inir private file:", err); return 1 }
	if len(args) == 0 {
		return fail(fmt.Errorf("missing operation"))
	}
	// This command is a short-lived process; only private output gets this mask.
	syscall.Umask(0077)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var err error
	switch args[0] {
	case "write":
		if len(args) != 2 {
			return fail(fmt.Errorf("write requires a path"))
		}
		err = writePrivateFile(args[1], os.Stdin)
	case "copy", "hold":
		if len(args) != 3 {
			return fail(fmt.Errorf("copy/hold requires source and target"))
		}
		if args[0] == "copy" {
			err = copyPrivateFile(ctx, args[1], args[2])
		} else {
			if err = os.MkdirAll(filepath.Dir(args[2]), 0700); err == nil {
				cmd := exec.CommandContext(ctx, "mv", "--", args[1], args[2])
				cmd.Stderr = os.Stderr
				err = cmd.Run()
			}
		}
	case "prepare-shelf":
		if len(args) != 3 {
			return fail(fmt.Errorf("prepare-shelf requires state and screenshot paths"))
		}
		err = prepareShelf(args[1], args[2])
	case "prepare-gowall":
		if len(args) != 2 {
			return fail(fmt.Errorf("prepare-gowall requires shim directory"))
		}
		err = prepareGowallShims(args[1])
	case "selection":
		if len(args) != 3 {
			return fail(fmt.Errorf("selection requires type and path"))
		}
		f, e := os.Open(args[2])
		if e != nil {
			return fail(e)
		}
		defer f.Close()
		var opts []string
		if args[1] == "image" {
			if t := mime.TypeByExtension(filepath.Ext(args[2])); t != "" {
				opts = []string{"--type", t}
			}
		} else if args[1] != "text" {
			return fail(fmt.Errorf("invalid selection type"))
		}
		return runClipboardInput(opts, f)
	default:
		return fail(fmt.Errorf("unknown operation %q", args[0]))
	}
	if err != nil {
		return fail(err)
	}
	return 0
}
