package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// wornPlugins reads the config keys declared by the installed families, not a
// fixed list of family-specific settings. Keep the legacy config precedence.
func (e *Env) wornPlugins(runtime string) (map[string]bool, error) {
	worn := map[string]bool{}
	var config map[string]any
	for _, name := range []string{"illogical-impulse", "inir"} {
		file := filepath.Join(e.ConfigHome, name, "config.json")
		data, err := os.ReadFile(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &config); err != nil || config == nil {
			return nil, fmt.Errorf("cannot read plugin selections in %s", file)
		}
		break
	}
	if config == nil {
		return worn, nil
	}
	entries, err := os.ReadDir(filepath.Join(runtime, "modules"))
	if errors.Is(err, os.ErrNotExist) {
		return worn, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		file := filepath.Join(runtime, "modules", entry.Name(), "plugin.json")
		data, err := os.ReadFile(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var manifest Item
		if err := json.Unmarshal(data, &manifest); err != nil || manifest == nil {
			return nil, fmt.Errorf("cannot read plugin manifest %s", file)
		}
		for _, key := range strs(manifest, "wears") {
			var value any = config
			for _, part := range strings.Split(key, ".") {
				object, ok := value.(map[string]any)
				if !ok {
					value = nil
					break
				}
				value = object[part]
			}
			if id, ok := value.(string); ok && id != "" {
				worn[id] = true
			}
		}
	}
	return worn, nil
}

func requiredPlugins(items []Item, sources []Source, worn map[string]bool, runtime, tree string) ([]string, error) {
	available := len(sources) == 0
	for _, source := range sources {
		if source.Source == Official && source.Error != "" {
			return nil, fail(ExitNetwork, "The official Hub catalogue is unavailable; keeping the current runtime.")
		}
		available = available || source.Error == "" || source.Count > 0
	}
	if !available || len(items) == 0 {
		var reasons []string
		for _, source := range sources {
			if source.Error != "" {
				reasons = append(reasons, source.Error)
			}
		}
		if len(reasons) == 0 {
			reasons = append(reasons, "the hub catalogue came back empty")
		}
		return nil, fail(ExitNetwork, "%s", strings.Join(reasons, "; "))
	}
	var ids, blocked []string
	for _, item := range items {
		id, name, provides := str(item, "id"), str(item, "kind"), str(item, "provides")
		kind, ok := KindOf(name)
		if !ok || !kind.Plugin || !validID(kind, id) || provides != "modules/"+id || !validProvides(provides) {
			continue
		}
		installed := str(item, "installed") != ""
		required := installed || name == "family" || worn[id]
		if required {
			var reason string
			switch {
			case item["orphan"] == true:
				reason = "installed source no longer lists this item"
			case item["sourceOffline"] == true:
				reason = "source could not be refreshed"
			case item["reachReview"] != nil && (name != "component" || !installed):
				detail := "unknown"
				if review, ok := item["reachReview"].(*ReachReview); ok && review != nil {
					detail = review.Reason
				}
				reason = "permission review required (" + detail + ")"
			}
			if reason != "" {
				source := str(item, "source")
				if source == "" {
					source = "unknown source"
				}
				blocked = append(blocked, fmt.Sprintf("  %s: %s [%s]", id, reason, source))
			}
		}
		if _, err := os.Stat(filepath.Join(tree, provides)); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		legacy, err := os.Lstat(filepath.Join(runtime, provides))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if required || err == nil && legacy.IsDir() {
			ids = append(ids, id)
		}
	}
	if len(blocked) != 0 {
		return nil, fail(ExitConsent, "Hub items require review or a reachable source before updating:\n%s", strings.Join(blocked, "\n"))
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

// RequiredPlugins computes the installer selection while holding the registry
// lock. FetchPrepared/InstallPrepared independently verify the candidate set.
func (e *Env) RequiredPlugins(runtime, tree string) ([]string, error) {
	unlock, err := e.ReadLock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, err := e.loadRecords(); err != nil {
		return nil, err
	}
	worn, err := e.wornPlugins(runtime)
	if err != nil {
		return nil, err
	}
	items, sources := e.Catalogue(0)
	return requiredPlugins(e.Annotate(items), sources, worn, runtime, tree)
}

var installerTokenRE = regexp.MustCompile(`^[a-f0-9]{64}$`)

func validInstallerRegistry(token string) bool {
	return token == "absent" || installerTokenRE.MatchString(token)
}

// InstallerPluginsCommand is the private setup bridge, with the same package
// integrity, consent and registry guards as the public hub commands.
func InstallerPluginsCommand(e *Env, args []string, out, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(out, "hub-plugins-v1")
		return 0
	}
	e.CandidateBase = true
	e.PreserveHeld = true
	var err error
	switch {
	case len(args) == 3 && args[0] == "needed":
		var ids []string
		ids, err = e.RequiredPlugins(args[1], args[2])
		if err == nil {
			for _, id := range ids {
				fmt.Fprintln(out, id)
			}
		}
	case len(args) >= 3 && args[0] == "fetch" && semverRE.MatchString(args[1]):
		var token string
		_, token, err = e.FetchPrepared(args[2:], args[1])
		if err == nil && (!installerTokenRE.MatchString(token) || !validInstallerRegistry(e.RegistryToken)) {
			err = fail(ExitIntegrity, "invalid prepared Hub identity")
		}
		if err == nil {
			fmt.Fprintf(out, "%s\t%s\n", token, e.RegistryToken)
		}
	case len(args) >= 4 && args[0] == "install" && installerTokenRE.MatchString(args[1]) && validInstallerRegistry(args[2]):
		e.ExpectedRegistry = args[2]
		_, err = e.InstallPrepared(args[3:], args[1])
		if err == nil && !validInstallerRegistry(e.RegistryToken) {
			err = fail(ExitIntegrity, "invalid installed Hub registry identity")
		}
		if err == nil {
			fmt.Fprintln(out, e.RegistryToken)
		}
	default:
		err = fail(ExitUsage, "hub-plugins: needed RUNTIME TREE; fetch VERSION ID...; install TOKEN REGISTRY ID...")
	}
	if err != nil {
		fmt.Fprintln(stderr, "hub-plugins:", err)
		return Code(err)
	}
	return 0
}
