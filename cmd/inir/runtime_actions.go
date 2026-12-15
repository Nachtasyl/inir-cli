package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/snowarch/inir-cli/internal/session"
)

func runSetAvatar(args []string) int {
	check := len(args) > 0 && args[0] == "--check"
	if check {
		args = args[1:]
	}
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "Usage: inir __set-avatar [--check] IMAGE_FILE")
		return 2
	}
	st, err := os.Stat(args[0])
	if err != nil || !st.Mode().IsRegular() {
		return 2
	}
	path, err := filepath.Abs(args[0])
	if err == nil {
		err = setAvatar(path, st.Size(), check)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "inir avatar:", err)
		return 1
	}
	return 0
}

func setAvatar(path string, size int64, check bool) error {
	name := os.Getenv("USER")
	if name == "" {
		u, err := user.Current()
		if err != nil {
			return err
		}
		name = u.Username
	}
	cmd := exec.Command("busctl", "--system", "call", "org.freedesktop.Accounts",
		"/org/freedesktop/Accounts", "org.freedesktop.Accounts", "FindUserByName", "s", name)
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		return err
	}
	object, err := strconv.Unquote(strings.TrimPrefix(strings.TrimSpace(string(data)), "o "))
	if err != nil || !strings.HasPrefix(object, "/org/freedesktop/Accounts/User") {
		return fmt.Errorf("could not resolve AccountsService user object")
	}
	if check {
		fmt.Println(object)
		return nil
	}
	ext := strings.ToLower(filepath.Ext(path))
	if size > 1048576 || (ext != ".png" && ext != ".jpg" && ext != ".jpeg") {
		im, err := exec.LookPath("magick")
		if err != nil {
			im, err = exec.LookPath("convert")
			if err != nil {
				return fmt.Errorf("ImageMagick is needed to shrink the avatar")
			}
		}
		cache, err := os.UserCacheDir()
		if err != nil {
			return err
		}
		dir := filepath.Join(cache, "inir")
		if err = os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		f, err := os.CreateTemp(dir, ".avatar-*.png")
		if err != nil {
			return err
		}
		tmp := f.Name()
		f.Close()
		defer os.Remove(tmp)
		for _, side := range []string{"512", "256"} {
			dims := side + "x" + side
			cmd := exec.Command(im, path+"[0]", "-auto-orient", "-resize", dims+"^",
				"-gravity", "center", "-extent", dims, "-depth", "8", "-strip", tmp)
			cmd.Stderr = os.Stderr
			if err = cmd.Run(); err != nil {
				return err
			}
			st, err := os.Stat(tmp)
			if err != nil {
				return err
			}
			if st.Size() > 0 && st.Size() <= 1048576 {
				out := filepath.Join(dir, "avatar.png")
				if err = os.Rename(tmp, out); err != nil {
					return err
				}
				path = out
				break
			}
			if side == "256" {
				return fmt.Errorf("avatar exceeds AccountsService size limit")
			}
		}
	}
	cmd = exec.Command("busctl", "--system", "call", "org.freedesktop.Accounts",
		object, "org.freedesktop.Accounts.User", "SetIconFile", "s", path)
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

const (
	defaultKeyringObjectPath = "/org/freedesktop/secrets/aliases/default"
	loginKeyringObjectPath   = "/org/freedesktop/secrets/collection/login"
)

type keyringActions struct {
	lookupSecret   func() ([]byte, error)
	collectionProp func(objectPath string) (string, error)
	loginExists    func() bool
	readPassword   func() ([]byte, bool)
	unlockDaemon   func(username string, env []string, password []byte) error
}

func defaultKeyringActions() keyringActions {
	return keyringActions{
		lookupSecret: func() ([]byte, error) {
			return exec.Command("secret-tool", "lookup", "application", "illogical-impulse").Output()
		},
		collectionProp: func(objectPath string) (string, error) {
			out, err := exec.Command("busctl", "--user", "get-property", "org.freedesktop.secrets",
				objectPath, "org.freedesktop.Secret.Collection", "Locked").Output()
			if err != nil {
				return "", err
			}
			return strings.TrimSpace(string(out)), nil
		},
		loginExists:  loginKeyringExists,
		readPassword: readUnlockPassword,
		unlockDaemon: runKeyringDaemonLogin,
	}
}

func loginKeyringPath() string {
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return ""
		}
		data = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(data, "keyrings", "login.keyring")
}

func loginKeyringExists() bool {
	path := loginKeyringPath()
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

func (k keyringActions) collectionLocked(objectPath string) (locked, ok bool) {
	val, err := k.collectionProp(objectPath)
	if err != nil {
		return false, false
	}
	switch strings.TrimSpace(val) {
	case "b false":
		return false, true
	case "b true":
		return true, true
	default:
		return false, false
	}
}

// defaultUnlocked checks the default secrets alias first so passwordless
// Default_keyring setups without a login collection are not reported as locked.
func (k keyringActions) defaultUnlocked() bool {
	if locked, ok := k.collectionLocked(defaultKeyringObjectPath); ok {
		return !locked
	}
	locked, ok := k.collectionLocked(loginKeyringObjectPath)
	return ok && !locked
}

func keyringUnlocked() bool {
	return defaultKeyringActions().defaultUnlocked()
}

func (k keyringActions) lookup() (string, int) {
	out, _ := k.lookupSecret()
	if trimmed := bytes.TrimRight(out, "\n"); len(trimmed) > 0 {
		return string(trimmed), 0
	}
	if k.defaultUnlocked() {
		return "not found", 1
	}
	return "locked", 2
}

func runKeyringLookup() int {
	msg, code := defaultKeyringActions().lookup()
	fmt.Println(msg)
	return code
}

func readUnlockPassword() ([]byte, bool) {
	password := []byte(os.Getenv("UNLOCK_PASSWORD"))
	if len(password) > 0 {
		return password, true
	}
	if !term.IsTerminal(os.Stdin.Fd()) {
		return nil, false
	}
	fmt.Fprint(os.Stderr, "Login password: ")
	password, err := term.ReadPassword(os.Stdin.Fd())
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return nil, false
	}
	return password, true
}

func runKeyringDaemonLogin(username string, env []string, password []byte) error {
	kill := exec.Command("killall", "-q", "-u", username, "gnome-keyring-daemon")
	kill.Env = env
	_ = kill.Run()
	cmd := exec.Command("gnome-keyring-daemon", "--daemonize", "--login")
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(password)
	// The old shell evaluated its environment on exit; no caller could
	// inherit it. Never evaluate or print the daemon's response.
	return cmd.Run()
}

func (k keyringActions) unlock() int {
	// Only password-encrypted login keyrings need unlocking; running
	// gnome-keyring-daemon --login without one creates login.keyring on disk
	// and breaks passwordless autologin boots with a gcr-prompter dialog.
	if !k.loginExists() {
		return 0
	}
	if locked, ok := k.collectionLocked(loginKeyringObjectPath); ok && !locked {
		return 1
	}
	password, ok := k.readPassword()
	if !ok {
		return 1
	}
	defer clear(password)
	env := session.NewEnv(os.Environ())
	env.Unset("UNLOCK_PASSWORD")
	u, err := user.Current()
	if err != nil {
		return 1
	}
	if err := k.unlockDaemon(u.Username, env.List(), password); err != nil {
		return 1
	}
	return 0
}

func runKeyringUnlock() int {
	return defaultKeyringActions().unlock()
}

func runVoiceRecord(args []string) int {
	duration := 8
	if len(args) > 1 {
		return 2
	}
	if len(args) == 1 {
		n, err := strconv.Atoi(args[0])
		if err != nil || n <= 0 || n > 86400 {
			return 2
		}
		duration = n
	}
	dir := filepath.Join(os.TempDir(), "quickshell", "media", "voicesearch")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return 1
	}
	path := filepath.Join(dir, "recording.wav")
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	deadline, cancel := context.WithTimeout(ctx, time.Duration(duration)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(deadline, "pw-record", "--format=s16", "--rate=16000", "--channels=1", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 2 * time.Second
	_ = cmd.Run()
	if ctx.Err() != nil {
		_ = os.Remove(path)
		return 1
	}
	if st, err := os.Stat(path); err == nil && st.Size() > 0 {
		fmt.Println(path)
		return 0
	}
	fmt.Fprintln(os.Stderr, "error: recording failed")
	return 1
}

func runYtDlp(args []string) int {
	path, err := ytDlpExecutable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "iNiR YT Music runtime: yt-dlp is unavailable")
		return 127
	}
	if err = syscall.Exec(path, append([]string{path}, args...), os.Environ()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 126
	}
	return 0
}

func runPrivilegedGUI(args []string) int {
	if len(args) == 0 {
		return 2
	}
	program, err := exec.LookPath(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "Privileged graphical application not found:", args[0])
		return 127
	}
	pkexec, err := exec.LookPath("pkexec")
	if err != nil {
		return 127
	}
	env, err := exec.LookPath("env")
	if err != nil {
		return 127
	}
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		fmt.Fprintln(os.Stderr, "No graphical display is available for", program)
		return 1
	}
	argv := []string{pkexec, env}
	for _, key := range []string{"DISPLAY", "WAYLAND_DISPLAY", "XDG_RUNTIME_DIR", "XDG_SESSION_TYPE", "QT_QPA_PLATFORM", "GDK_BACKEND", "XAUTHORITY"} {
		if value := os.Getenv(key); value != "" {
			argv = append(argv, key+"="+value)
		}
	}
	argv = append(argv, program)
	argv = append(argv, args[1:]...)
	if err = syscall.Exec(pkexec, argv, os.Environ()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 126
	}
	return 0
}
