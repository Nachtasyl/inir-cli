package hub

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type installerUpdates struct {
	ids, names, held []string
	code             bool
}

func chooseInstallerUpdates(items []Item, dataOnly bool) installerUpdates {
	var selected installerUpdates
	for _, item := range items {
		if item["update"] != true || item["compatible"] != true {
			continue
		}
		id, name := str(item, "id"), str(item, "name")
		if item["reachReview"] != nil || item["sourceOffline"] == true {
			selected.held = append(selected.held, id)
			continue
		}
		if item["conflict"] == true || str(item, "blocked") != "" {
			continue
		}
		kind, ok := KindOf(str(item, "kind"))
		if !ok || !validID(kind, id) || (dataOnly && kind.Plugin) {
			continue
		}
		if name == "" {
			name = id
		}
		selected.ids = append(selected.ids, id)
		selected.names = append(selected.names, name)
		selected.code = selected.code || kind.Plugin
	}
	return selected
}

// Promote the prior generation only if the registry is still the one this
// update published. A concurrent operation must not lose its recovery point.
func (e *Env) promoteInstallerCheckpoint(keep string) error {
	unlock, err := e.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := e.checkExpectedRegistry(); err != nil {
		return err
	}
	previous := filepath.Join(e.State, "last-good")
	if _, err := os.Lstat(previous); errors.Is(err, os.ErrNotExist) {
		return os.Rename(keep, previous)
	} else if err != nil {
		return err
	}
	retired, err := os.MkdirTemp(e.State, ".previous-")
	if err != nil {
		return err
	}
	old := filepath.Join(retired, "hub")
	if err := os.Rename(previous, old); err != nil {
		_ = os.Remove(retired)
		return err
	}
	if err := os.Rename(keep, previous); err != nil {
		if restoreErr := os.Rename(old, previous); restoreErr != nil {
			return fmt.Errorf("cannot publish checkpoint: %w; prior checkpoint retained at %s: %v", err, old, restoreErr)
		}
		_ = os.Remove(retired)
		return err
	}
	if err := os.RemoveAll(retired); err != nil {
		return fmt.Errorf("checkpoint published at %s, but retired generation at %s could not be removed: %w", previous, retired, err)
	}
	return nil
}

// UpdateInstalled is the setup-only Hub update transaction. All metadata,
// package publication, checkpointing and rollback use the native Hub owner.
// A restart callback returns 0 verified, 1 failed, 2 unconfirmed; nil means
// the user has disabled restarts or there is no live graphical session.
// No restart is attempted for data-only updates, as the base restarts once.
func (e *Env) UpdateInstalled(dataOnly bool, baseline string, restart func() int, log io.Writer) (string, error) {
	if baseline != "" && !validInstallerRegistry(baseline) {
		return "", fail(ExitUsage, "invalid Hub registry identity")
	}
	e.ExpectedRegistry = baseline
	unlock, err := e.ReadLock()
	if err != nil {
		return "", err
	}
	var selected installerUpdates
	err = func() error {
		defer unlock()
		if _, err := e.loadRecords(); err != nil {
			return err
		}
		if err := e.checkExpectedRegistry(); err != nil {
			return err
		}
		items, states := e.Catalogue(0)
		available := false
		for _, s := range states {
			available = available || s.Error == "" || s.Count > 0
		}
		if !available {
			return nil // no reachable catalogue; leave installed packages alone
		}
		selected = chooseInstallerUpdates(e.Annotate(items), dataOnly)
		return e.markRegistry()
	}()
	if err != nil {
		return "", err
	}
	if len(selected.held) > 0 {
		fmt.Fprintf(log, "Hub updates held for review or an unavailable source: %s (see inir hub info ID)\n", strings.Join(selected.held, ", "))
	}
	if len(selected.ids) == 0 {
		return "", nil
	}
	e.ExpectedRegistry = e.RegistryToken
	keep, err := os.MkdirTemp(e.State, ".update-")
	if err != nil {
		return "", err
	}
	checkpoint := filepath.Join(keep, "hub")
	retained := false
	defer func() {
		if !retained {
			_ = os.RemoveAll(keep)
		}
	}()
	if err := e.Checkpoint(checkpoint); err != nil {
		return "", fmt.Errorf("could not save a complete Hub rollback checkpoint; no Hub update was applied: %w", err)
	}
	e.ExpectedRegistry = e.RegistryToken
	if _, err := e.Update(selected.ids); err != nil {
		// An outstanding transaction may still need the checkpoint for recovery.
		if _, pendingErr := os.Lstat(e.transactionPath()); !errors.Is(pendingErr, os.ErrNotExist) {
			retained = true
			fmt.Fprintf(log, "Hub rollback checkpoint retained at %s\n", checkpoint)
		}
		return "", fmt.Errorf("could not update %s from the hub; inir update tries again: %w", strings.Join(selected.names, " "), err)
	}
	registry := e.RegistryToken
	e.ExpectedRegistry = registry
	fmt.Fprintf(log, "Updated from the hub: %s\n", strings.Join(selected.names, " "))
	if selected.code && restart != nil {
		switch restart() {
		case 0:
		case 1:
			if err := e.RestoreCheckpoint(checkpoint); err == nil && restart() == 0 {
				return "", fail(24, "The new %s did not load, so iNiR went back to the one you had. inir update tries again", strings.Join(selected.names, " "))
			}
			retained = true
			return "", fail(24, "Hub rollback could not be verified; checkpoint retained at %s", checkpoint)
		default:
			retained = true
			fmt.Fprintf(log, "Shell restart not confirmed; 'inir logs' shows how it went\nHub rollback checkpoint retained at %s\n", checkpoint)
			return registry, nil
		}
	}
	if err := e.promoteInstallerCheckpoint(checkpoint); err != nil {
		retained = true
		return "", fmt.Errorf("could not finish Hub checkpoint promotion: %w (staging path %s)", err, checkpoint)
	}
	return registry, nil
}
