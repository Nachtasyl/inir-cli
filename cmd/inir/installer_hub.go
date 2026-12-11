package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/snowarch/inir-cli/internal/hub"
	"github.com/snowarch/inir-cli/internal/session"
)

func installerHubUpdate(args []string) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Println("hub-update-v1")
		return 0
	}
	if len(args) != 2 || (args[0] != "all" && args[0] != "data") || (args[0] == "all" && args[1] != "") {
		fmt.Fprintln(os.Stderr, "hub-update: expected all '' or data REGISTRY")
		return 2
	}
	ctx := context.Background()
	e := hub.Default()
	var restart func() int
	if args[0] == "all" {
		sessionEnv := session.NewEnv(os.Environ())
		allowed, supervised := session.UpdateRestartPolicy(sessionEnv)
		if allowed {
			restart = func() int {
				if supervised {
					return session.VerifyRestart(ctx, sessionEnv, 30*time.Second, false, os.Stderr, os.Stderr)
				}
				// For an unsupervised session use the native launcher, but
				// retain the checkpoint: a successful launch is not proof
				// that the selected family's QML has loaded.
				if e.Shell != "" {
					if _, err := os.Stat(filepath.Join(e.Shell, "scripts/inir")); err == nil {
						if bin, err := os.Executable(); err == nil {
							cmd := exec.CommandContext(ctx, bin, "restart", "-q", "-c", e.Shell)
							cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
							_ = cmd.Run()
						}
					}
				}
				return 2
			}
		}
	}
	registry, err := e.UpdateInstalled(args[0] == "data", args[1], restart, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "hub-update:", err)
		if hub.Code(err) == 24 {
			fmt.Println(err.Error())
			return 24
		}
		return 1
	}
	if registry != "" {
		fmt.Println(registry)
	}
	return 0
}
