package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/snowarch/inir-cli/internal/shell"
)

type auditDestination struct {
	ID, Family string
	Safe       bool
	SettleMs   int
}

type auditArea struct {
	path     *regexp.Regexp
	prefixes []string
}

func auditRoutes() []auditArea {
	return []auditArea{
		{regexp.MustCompile(`^modules/iris/.*$`), []string{"iris"}},
		{regexp.MustCompile(`^modules/ii/sidebarLeft/aiChat/.*$`), []string{"sidebar-left/ai", "settings/ai"}},
		{regexp.MustCompile(`^modules/ii/sidebarLeft/AiChat\.qml$`), []string{"sidebar-left/ai", "settings/ai"}},
		{regexp.MustCompile(`^modules/ii/sidebarLeft/ApiInputBoxIndicator\.qml$`), []string{"sidebar-left/ai", "settings/ai"}},
		{regexp.MustCompile(`^services/Ai\.qml$`), []string{"sidebar-left/ai", "settings/ai"}},
		{regexp.MustCompile(`^services/ai/.*$`), []string{"sidebar-left/ai", "settings/ai"}},
		{regexp.MustCompile(`^modules/ii/sidebarLeft/widgets/.*$`), []string{"sidebar-left/widgets"}},
		{regexp.MustCompile(`^modules/ii/sidebarLeft/WidgetsView\.qml$`), []string{"sidebar-left/widgets"}},
		{regexp.MustCompile(`^modules/ii/sidebarLeft/.*AnimeSchedule.*$`), []string{"sidebar-left/anime-schedule"}},
		{regexp.MustCompile(`^modules/ii/sidebarLeft/.*Anime.*$`), []string{"sidebar-left/anime"}},
		{regexp.MustCompile(`^modules/ii/sidebarLeft/.*News.*$`), []string{"sidebar-left/news"}},
		{regexp.MustCompile(`^modules/ii/sidebarLeft/.*Software.*$`), []string{"sidebar-left/software"}},
		{regexp.MustCompile(`^modules/ii/sidebarLeft/.*YtMusic.*$`), []string{"sidebar-left/ytmusic"}},
		{regexp.MustCompile(`^modules/ii/sidebarLeft/innertune(/.*)?$`), []string{"sidebar-left/ytmusic"}},
		{regexp.MustCompile(`^modules/ii/sidebarLeft/.*Translator.*$`), []string{"sidebar-left/translator"}},
		{regexp.MustCompile(`^modules/ii/sidebarLeft/.*Wallhaven.*$`), []string{"sidebar-left/wallhaven"}},
		{regexp.MustCompile(`^modules/ii/sidebarLeft/.*Tools.*$`), []string{"sidebar-left/tools"}},
		{regexp.MustCompile(`^modules/ii/sidebarLeft/plugins(/.*)?$`), []string{"sidebar-left/tools"}},
		{regexp.MustCompile(`^modules/ii/sidebarRight/notifications/.*$`), []string{"sidebar-right/notifications"}},
		{regexp.MustCompile(`^modules/ii/sidebarRight/events/.*$`), []string{"sidebar-right/events"}},
		{regexp.MustCompile(`^modules/ii/sidebarRight/todo/.*$`), []string{"sidebar-right/todo"}},
		{regexp.MustCompile(`^modules/ii/sidebarRight/notepad/.*$`), []string{"sidebar-right/notepad"}},
		{regexp.MustCompile(`^modules/ii/sidebarRight/calculator/.*$`), []string{"sidebar-right/calculator"}},
		{regexp.MustCompile(`^modules/ii/sidebarRight/weather/.*$`), []string{"sidebar-right/weather"}},
		{regexp.MustCompile(`^modules/ii/controlPanel/.*$`), []string{"control-panel"}},
		{regexp.MustCompile(`^modules/ii/dashboard/.*$`), []string{"dashboard"}},
		{regexp.MustCompile(`^modules/shared/mediaControls/.*$`), []string{"media-controls"}},
		{regexp.MustCompile(`^modules/shared/clipboard/.*$`), []string{"clipboard", "overview/clipboard"}},
		{regexp.MustCompile(`^modules/shared/cheatsheet/.*$`), []string{"cheatsheet"}},
		{regexp.MustCompile(`^modules/shared/overview/.*$`), []string{"overview"}},
		{regexp.MustCompile(`^modules/shared/wallpaperSelector/.*$`), []string{"wallpaper"}},
		{regexp.MustCompile(`^modules/tilingAssistance/.*$`), []string{"tiling"}},
		{regexp.MustCompile(`^modules/waffle/startMenu/.*$`), []string{"waffle/start", "waffle/all-apps", "waffle/search"}},
		{regexp.MustCompile(`^modules/waffle/actionCenter/.*$`), []string{"waffle/action-center"}},
		{regexp.MustCompile(`^modules/waffle/notificationCenter/.*$`), []string{"waffle/notification-center"}},
		{regexp.MustCompile(`^modules/waffle/widgets/.*$`), []string{"waffle/widgets"}},
		{regexp.MustCompile(`^modules/waffle/taskView/.*$`), []string{"waffle/taskview"}},
		{regexp.MustCompile(`^services/Notifications\.qml$`), []string{"sidebar-right/notifications", "waffle/notification-center"}},
		{regexp.MustCompile(`^services/Weather\.qml$`), []string{"sidebar-right/weather", "dashboard"}},
		{regexp.MustCompile(`^services/Events\.qml$`), []string{"sidebar-right/calendar", "sidebar-right/events", "dashboard"}},
		{regexp.MustCompile(`^services/Calendar.*\.qml$`), []string{"sidebar-right/calendar", "sidebar-right/events", "dashboard"}},
		{regexp.MustCompile(`^services/Todo\.qml$`), []string{"sidebar-right/todo", "dashboard"}},
	}

}
func auditChanges(ctx context.Context, dir string) []string {
	var changed []string
	scan := func(base, prefix string) {
		for _, args := range [][]string{{"diff", "--name-only", "-z", "--relative", "HEAD", "--", "."}, {"ls-files", "--others", "--exclude-standard", "-z", "--", "."}} {
			cmd := exec.CommandContext(ctx, "git", args...)
			cmd.Dir = base
			if b, err := cmd.Output(); err == nil {
				for _, p := range strings.Split(string(b), "\x00") {
					if p != "" {
						changed = append(changed, prefix+p)
					}
				}
			}
		}
	}
	scan(dir, "")
	links, _ := filepath.Glob(filepath.Join(dir, "modules/*"))
	for _, link := range links {
		if _, err := os.Readlink(link); err == nil {
			scan(link, "modules/"+filepath.Base(link)+"/")
		}
	}
	return changed
}

func auditScope(items []auditDestination, paths, requested []string, all bool) ([]string, error) {
	selected := map[string]bool{}
	auditAreas := auditRoutes()
	normalize := regexp.MustCompile(`[^a-z0-9]`)
	key := func(s string) string { return normalize.ReplaceAllString(strings.ToLower(s), "") }
	for _, item := range items {
		if !item.Safe || item.ID == "" {
			continue
		}
		if len(requested) > 0 {
			if slices.Contains(requested, item.ID) {
				selected[item.ID] = true
			}
			continue
		}
		if all {
			selected[item.ID] = true
			continue
		}
		for _, path := range paths {
			if strings.HasSuffix(path, "/plugin.json") {
				continue
			}
			if strings.HasPrefix(item.ID, "settings/") {
				area := ""
				if strings.HasPrefix(path, "modules/ii/settings/") && strings.HasSuffix(path, "Config.qml") {
					area = strings.TrimSuffix(filepath.Base(path), "Config.qml")
				}
				if strings.HasPrefix(path, "modules/waffle/settings/pages/W") && strings.HasSuffix(path, "Page.qml") {
					area = strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "W"), "Page.qml")
				}
				if area != "" && key(area) == key(strings.TrimPrefix(item.ID, "settings/")) {
					selected[item.ID] = true
				}
			}
			for _, route := range auditAreas {
				if !route.path.MatchString(path) {
					continue
				}
				for _, prefix := range route.prefixes {
					if item.ID == prefix || strings.HasPrefix(item.ID, prefix+"/") {
						selected[item.ID] = true
					}
				}
				break
			}
		}
	}
	for _, id := range requested {
		if !selected[id] {
			return nil, fmt.Errorf("Unknown or unsafe development destination: %s", id)
		}
	}
	var ids []string
	for id := range selected {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}

func runDevAudit(args []string) int {
	var requested []string
	all, families := false, false
	for _, arg := range args {
		switch arg {
		case "--all":
			all = true
		case "--all-families":
			families = true
		case "--help", "-h":
			fmt.Println("Usage: inir dev audit [--all] [--all-families] [DESTINATION...]\n\nAudit destinations related to changed worktree files, or the destinations named explicitly. --all visits every safe destination. --all-families visits installed families.")
			return 0
		default:
			if strings.HasPrefix(arg, "--") {
				fmt.Fprintln(os.Stderr, "Unknown option:", arg)
				return 1
			}
			requested = append(requested, arg)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dir, pid, live := windowShell("")
	if !live {
		var err error
		dir, err = launcherDir("")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if code, _ := runLifecycleOptions("start", lifecycleOptions{dir: dir, quiet: true}); code != 0 {
			return code
		}
		dir, pid, live = windowShell("")
	}
	qs, ok := shell.Exe(fmt.Sprint(pid))
	if !live || !ok {
		fmt.Fprintln(os.Stderr, "Timed out waiting for iNiR to start")
		return 1
	}
	call := func(args ...string) string {
		var out, stderr bytes.Buffer
		if code, ok := callLiveTargetTo(pid, args, &out, &stderr); !ok || code != 0 {
			return strings.TrimSpace(stderr.String())
		}
		return strings.TrimSpace(out.String())
	}
	var items []auditDestination
	if json.Unmarshal([]byte(call("dev", "list")), &items) != nil || items == nil {
		fmt.Fprintln(os.Stderr, "dev list did not return a JSON array")
		return 1
	}
	var paths []string
	if !all && len(requested) == 0 {
		paths = auditChanges(ctx, dir)
	}
	ids, err := auditScope(items, paths, requested, all)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(ids) == 0 {
		fmt.Println("No changed UI areas were detected. Pass a destination or use --all.")
		return 0
	}
	fmt.Println("Scope:", strings.Join(ids, ", "))
	current := func() string {
		if cfg, err := loadConfig(); err == nil {
			if v, ok := cfg.Get("panelFamily"); ok {
				if name, ok := v.(string); ok && name != "" {
					return name
				}
			}
		}
		return "ii"
	}
	original := current()
	list := []string{original}
	if families {
		list = nil
		manifests, _ := filepath.Glob(filepath.Join(dir, "modules/*/plugin.json"))
		for _, p := range manifests {
			var m struct{ Kind string }
			if b, err := os.ReadFile(p); err == nil && json.Unmarshal(b, &m) == nil && m.Kind == "family" {
				list = append(list, filepath.Base(filepath.Dir(p)))
			}
		}
		if len(list) == 0 {
			fmt.Fprintln(os.Stderr, "No installed families found")
			return 1
		}
	}
	defer func() {
		call("dev", "close")
		if current() != original {
			call("panelFamily", "set", original)
		}
	}()
	wait := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	logs := func() ([]byte, int) { return readQSLog(qs, []string{"-p", dir, "log", "--rules", "*=true"}) }
	issues := regexp.MustCompile(`WARN scene:|ReferenceError|TypeError|Unable to assign|Binding loop|Cannot assign|Cannot open|Failed to load|Error loading`)
	visited, failed := 0, 0
	for _, family := range list {
		if ctx.Err() != nil {
			return 130
		}
		if current() != family {
			response := call("panelFamily", "set", family)
			for i := 0; i < 20 && current() != family; i++ {
				if !wait(250 * time.Millisecond) {
					return 130
				}
			}
			if current() != family {
				fmt.Printf("FAIL family/%-35s %s\n", family, response)
				failed++
				continue
			}
		}
		fmt.Printf("\nFamily: %s\n", family)
		if !wait(1500 * time.Millisecond) {
			return 130
		}
		for _, item := range items {
			if !item.Safe || (item.Family != "shared" && item.Family != family) || !slices.Contains(ids, item.ID) {
				continue
			}
			visited++
			before, first := logs()
			reply := call("dev", "open", item.ID)
			if reply != "ok:"+item.ID {
				fmt.Printf("FAIL %-42s %s\n", item.ID, reply)
				failed++
				call("dev", "close")
				continue
			}
			ms := item.SettleMs
			if ms <= 0 {
				ms = 350
			}
			if !wait(time.Duration(ms) * time.Millisecond) {
				return 130
			}
			after, last := logs()
			call("dev", "close")
			bad := first != 0 || last != 0
			if bad {
				fmt.Fprintln(os.Stderr, "Could not read the shell log")
			}
			lines := bytes.Split(after, []byte("\n"))
			n := bytes.Count(before, []byte("\n"))
			if n >= len(lines) {
				n = 0
			}
			for i, line := range lines[n:] {
				if issues.Match(line) {
					fmt.Printf("%d:%s\n", i+1, line)
					bad = true
				}
			}
			if bad {
				failed++
				fmt.Println("FAIL", item.ID)
			} else {
				fmt.Println("PASS", item.ID)
			}
		}
	}
	fmt.Printf("\nVisited: %d  Failures: %d  Original family: %s\n", visited, failed, original)
	if failed > 0 {
		return 1
	}
	return 0
}
