package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/snowarch/inir-cli/internal/ipc"
	"github.com/snowarch/inir-cli/internal/session"
)

func namedIPCArgs(args []string) (config string, call []string, help, ok bool) {
	if len(args) == 0 {
		return "", nil, false, false
	}
	target, rest := args[0], args[1:]
	for len(rest) > 0 {
		switch rest[0] {
		case "-c", "--config":
			if len(rest) < 2 || rest[1] == "" {
				return "", nil, false, false
			}
			config, rest = rest[1], rest[2:]
		case "-h", "--help":
			return config, []string{target}, true, true
		case "--":
			return config, append([]string{target}, rest[1:]...), false, true
		default:
			return config, append([]string{target}, rest...), false, !strings.HasPrefix(rest[0], "-")
		}
	}
	return config, []string{target}, false, true
}

func dispatchNamedIPC(args []string) (int, bool) {
	config, call, help, ok := namedIPCArgs(args)
	if !ok {
		fmt.Fprintln(os.Stderr, "Usage: inir <target> [-c PATH] <function> [args...]")
		return 2, true
	}
	if help {
		if dir, err := launcherDir(config); err == nil {
			if reg, err := ipc.Load(filepath.Join(dir, "scripts/lib/ipc.json")); err == nil {
				if target, ok := reg.Target(call[0]); ok {
					printTargetHelp(os.Stdout, target)
					return 0, true
				}
			}
		}
		fmt.Fprintf(os.Stdout, "Usage: inir %s [-c PATH] <function> [args...]\n", call[0])
		return 0, true
	}
	return dispatchIPC(config, call, false)
}

func printTargetHelp(out io.Writer, target *ipc.Target) {
	fmt.Fprintf(out, "%s — %s\n\nAvailable functions:\n", target.Name, target.Description)
	for _, fn := range target.Functions {
		label := strings.TrimSpace(fn.Name + " " + strings.Join(fn.Args, " "))
		fmt.Fprintf(out, "  %-28s %s\n", label, fn.Description)
	}
	if target.Family != "" {
		fmt.Fprintf(out, "\nFamily: %s\n", target.Family)
	}
	if target.Example != "" {
		fmt.Fprintf(out, "\nExample keybind:\n  %s\n", strings.ReplaceAll(target.Example, "\n", "\n  "))
	}
}

func unknownTarget(out io.Writer, name string, reg *ipc.Registry) {
	fmt.Fprintf(out, "Unknown command: '%s'\n\n", name)
	if reg != nil {
		input := strings.ToLower(name)
		var suggested []string
		for _, target := range reg.Targets {
			candidate := strings.ToLower(target.Name)
			if strings.Contains(candidate, input) || len(input) >= 3 && strings.HasPrefix(candidate, input[:3]) {
				if len(suggested) == 0 {
					fmt.Fprintln(out, "Did you mean?")
				}
				suggested = append(suggested, target.Name)
				desc, _, _ := strings.Cut(target.Description, ".")
				fmt.Fprintf(out, "  %-24s %s\n", target.Name, desc)
			}
		}
	}
	fmt.Fprintln(out, "Run 'inir help' for all commands.")
}

func ipcNeedsShell(function string) bool {
	return !slices.Contains([]string{"close", "hide", "deactivate", "dismiss"}, function)
}

func equalizerDisabled(config string) bool {
	data, err := os.ReadFile(config)
	if os.IsNotExist(err) {
		return false
	}
	var cfg struct {
		Panels []string `json:"enabledPanels"`
	}
	return err != nil || json.Unmarshal(data, &cfg) != nil || !slices.Contains(cfg.Panels, "iiEqualizer")
}

// dispatchIPC binds the call to one payload and display. Explicit IPC allows
// unregistered plugin functions, while a mistyped ordinary command must not
// start the shell. Only definite protocol readiness errors may be retried.
func dispatchIPC(config string, args []string, raw bool) (int, bool) {
	if len(args) == 0 {
		return 2, true
	}
	if len(args) >= 2 && args[0] == "lock" && args[1] == "prepareSleep" {
		// N4 owns the secure sleep-lock adapter. Keep its existing launcher
		// route until that native owner is integrated; never use a raw call.
		if raw {
			argv := []string{"lock"}
			if config != "" {
				argv = append(argv, "-c", config)
			}
			delegate(append(argv, args[1:]...))
		}
		return 0, false
	}
	dir, pid, live := windowShell(config)
	if !live {
		var err error
		dir, err = launcherDir(config)
		if err != nil {
			fmt.Fprintln(os.Stderr, "inir ipc:", err)
			return 1, true
		}
	}
	reg, _ := ipc.Load(filepath.Join(dir, "scripts/lib/ipc.json"))
	targetName := args[0]
	var target *ipc.Target
	if reg != nil {
		target, _ = reg.Target(targetName)
		if target != nil {
			targetName = target.Name
		}
	}
	if len(args) < 2 {
		if target != nil {
			printTargetHelp(os.Stdout, target)
		} else {
			unknownTarget(os.Stderr, targetName, reg)
		}
		return 1, true
	}
	function := args[1]
	if !raw && target != nil {
		if _, ok := target.Function(function); !ok {
			fmt.Fprintf(os.Stderr, "Unknown function '%s' for target '%s'.\n\n", function, targetName)
			printTargetHelp(os.Stderr, target)
			return 1, true
		}
	}
	if targetName == "equalizer" && equalizerDisabled(session.ConfigFile(session.NewEnv(os.Environ()))) {
		fmt.Fprintln(os.Stderr, "EasyEffects Equalizer is disabled.\nOpen Settings with: inir settings\nThen go to: Modules → Optional → EasyEffects Equalizer\nEnable that switch, then run this command again.")
		return 1, true
	}
	if !live {
		if target == nil && !raw {
			unknownTarget(os.Stderr, targetName, reg)
			return 1, true
		}
		if !ipcNeedsShell(function) {
			fmt.Fprintln(os.Stderr, "No running iNiR shell on this display")
			return 1, true
		}
		if code, _ := runLifecycleOptions("start", lifecycleOptions{dir: dir, quiet: true}); code != 0 {
			return code, true
		}
		_, pid, live = windowShell(dir)
		if !live {
			fmt.Fprintln(os.Stderr, "Timed out waiting for iNiR to start")
			return 1, true
		}
	}
	call := append([]string{targetName}, args[1:]...)
	if target == nil && !raw {
		var out, stderr bytes.Buffer
		code, handled := callLiveTargetTo(pid, call, &out, &stderr)
		if handled && code == 255 && out.Len() == 0 && strings.TrimSpace(stderr.String()) == "Target not found." {
			unknownTarget(os.Stderr, targetName, reg)
			return 1, true
		}
		_, _ = os.Stdout.Write(out.Bytes())
		_, _ = os.Stderr.Write(stderr.Bytes())
		if handled {
			return code, true
		}
	} else if code, handled := callLiveTarget(pid, call); handled {
		return code, true
	}
	fmt.Fprintln(os.Stderr, "Cannot identify the selected iNiR shell executable")
	return 1, true
}
