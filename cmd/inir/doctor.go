package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/snowarch/inir-cli/internal/doctor"
	"github.com/snowarch/inir-cli/internal/ui"
)

func runVoidPreflight(name string, args []string) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Println(name + "-v1")
		return 0
	}
	if len(args) != 0 {
		return 2
	}
	var out string
	var code int
	if name == "void-graphics" {
		out, code = doctor.GraphicsPreflight(os.Getenv)
	} else {
		out, code = doctor.VoidReleaseProfile(os.Getenv)
	}
	if code != 0 {
		fmt.Fprintln(os.Stderr, out)
	} else {
		fmt.Println(out)
	}
	return code
}

// runDoctor is `inir doctor [--check] [--json] [-y] [--only=N,M] [WHAT...]`.
// --check changes nothing.
func runDoctor(args []string) (int, bool) {
	opt := doctor.Options{Fix: true, Out: os.Stdout, Pretty: true}
	asJSON := false
	var perf, abi bool
	var dir string
	for len(args) > 0 {
		a := args[0]
		args = args[1:]
		switch {
		case a == "--check":
			opt.Fix = false
		case a == "--json":
			asJSON = true
		case a == "--offline":
			opt.Offline = true
		case a == "-y" || a == "--yes" || a == "-n" || a == "--noninteractive" || a == "--non-interactive":
			opt.Yes = true
		case strings.HasPrefix(a, "--only="):
			for _, f := range strings.Split(strings.TrimPrefix(a, "--only="), ",") {
				n, err := strconv.Atoi(f)
				if err != nil || n < 1 || n > len(doctor.Steps) {
					ui.Log("inir doctor").Error("no such step", "step", f, "steps", fmt.Sprintf("1-%d", len(doctor.Steps)))
					return 2, true
				}
				opt.Only = append(opt.Only, n)
			}
		case a == "-h" || a == "--help":
			fmt.Print(`Usage: inir doctor [--check] [--json] [-y] [--offline] [--only=N,M] [WHAT...]

Checks the install and fixes what it can. With words, only what they name:
inir doctor wallpaper, inir doctor sound.
  --check     only check; change nothing
  --json      print the report as JSON
  -y          no questions
  --only=N,M  just these steps
  --offline   do not fetch the repo's remote
  --fix-abi   rebuild Quickshell against the installed Qt
  --perf      snapshot of graphics and media at runtime
`)
			return 0, true
		case !strings.HasPrefix(a, "-"):
			found := doctor.Find(a)
			if len(found) == 0 {
				ui.Log("inir doctor").Error("nothing to check by that name", "name", a)
				return 2, true
			}
			opt.Only = append(opt.Only, found...)
		case a == "--fix-abi":
			abi = true
		case a == "--perf":
			perf = true
		case a == "-c" || a == "--config":
			if len(args) == 0 || args[0] == "" {
				fmt.Fprintln(os.Stderr, "Missing path after", a)
				return 1, true
			}
			dir, args = args[0], args[1:]
		case strings.HasPrefix(a, "--config="):
			dir = strings.TrimPrefix(a, "--config=")
		default:
			ui.Log("inir doctor").Error("no such option", "option", a, "help", "inir doctor --help")
			return 2, true
		}
	}
	if asJSON {
		opt.Pretty = false
		opt.Out = os.Stderr
	}
	e := doctor.NewEnv()
	if dir != "" {
		real, err := filepath.Abs(dir)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1, true
		}
		if _, err := os.Stat(filepath.Join(real, "shell.qml")); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1, true
		}
		e.RuntimeDir = real
		if _, err := os.Stat(filepath.Join(real, "setup")); err == nil {
			e.SetupDir = real
		}
	}
	if perf {
		return doctor.PerfSnapshot(e, os.Stdout, os.Stderr), true
	}
	if abi {
		return doctor.FixABI(e, opt.Yes, os.Stderr), true
	}
	r := doctor.Run(e, opt)
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.Encode(r)
	}
	if r.OK() {
		return 0, true
	}
	return 1, true
}
