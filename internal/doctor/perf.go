package doctor

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/snowarch/inir-cli/internal/session"
	"github.com/snowarch/inir-cli/internal/shell"
)

func perfRead(name string) string       { b, _ := os.ReadFile(name); return strings.TrimSpace(string(b)) }
func perfFiles(pattern string) []string { p, _ := filepath.Glob(pattern); return p }
func perfNumber(s string) int           { v, _ := strconv.Atoi(s); return v }
func perfOutput(name string, args ...string) string {
	v, _ := stdout(5*time.Second, name, args...)
	return strings.TrimSpace(v)
}

func PerfSnapshot(e *Env, out, stderr io.Writer) int {
	pids := shell.Instances(filepath.Join(e.RuntimeDir, "shell.qml"))
	if len(pids) == 0 {
		fmt.Fprintln(stderr, "iNiR: no running shell found. Start it with 'inir' or 'inir restart' first.")
		return 1
	}
	pid := strconv.Itoa(pids[0])
	proc := "/proc/" + pid + "/"
	envList, err := shell.Environ(pids[0])
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	env := session.NewEnv(envList)
	compositor := session.Compositor(env)
	print := func(format string, args ...any) { fmt.Fprintf(out, format, args...) }
	var tips []string
	cfgFile := filepath.Join(e.ConfDir, "config.json")
	var cfg map[string]any
	readJSON(cfgFile, &cfg)
	version := perfRead(filepath.Join(e.RuntimeDir, "VERSION"))
	commit := perfOutput("git", "-C", e.RuntimeDir, "rev-parse", "--short", "HEAD")
	qs, _ := shell.Exe(pid)
	qsVer, _ := run(5*time.Second, qs, "--version")
	print("=== iNiR perf snapshot ===\nDate:       %s\nVersion:    %s (%s)\nQuickshell: %s | Qt: %s | Compositor: %s\n", time.Now().Format("2006-01-02 15:04:05 MST"), cmp.Or(version, "(unknown)"), cmp.Or(commit, "(unknown)"), cmp.Or(regexp.MustCompile(`\d+\.\d+\.\d+`).FindString(qsVer), "unknown"), cmp.Or(tripleEnd.FindString(readlinkF("/usr/lib/libQt6Core.so.6")), "unknown"), compositor)
	pressure := func(dir, suffix string) {
		for _, kind := range []string{"cpu", "memory", "io"} {
			for _, entry := range lines(perfRead(filepath.Join(dir, kind+suffix))) {
				print("  %s: %s\n", kind, entry)
			}
		}
	}
	print("\n=== System pressure (10/60/300 seconds) ===\n")
	pressure("/proc/pressure", "")
	if group, ok := strings.CutPrefix(perfRead(proc+"cgroup"), "0::/"); ok && filepath.IsLocal(group) {
		print("\n=== Shell cgroup pressure ===\n")
		pressure(filepath.Join("/sys/fs/cgroup", group), ".pressure")
	}
	if compositor == "jay" {
		print("  I/O PSI includes io_uring completion waits on Jay versions that account them as I/O wait. Check device latency separately.\n")
	}
	status := map[string]int{}
	for _, line := range lines(perfRead(proc + "status")) {
		if fields := strings.Fields(line); len(fields) > 1 {
			status[fields[0]] = perfNumber(fields[1])
		}
	}
	maps := perfRead(proc + "maps")
	fds := perfFiles(proc + "fd/*")
	cpu := strings.Fields(perfOutput("ps", "-p", pid, "-o", "%cpu=,etime="))
	print("\n=== Shell process (PID %s) ===\n  RSS:        %d MB\n  VmSize:     %d MB\n  Swap:       %d MB\n  Threads:    %d\n  FDs open:   %d\n  Maps:       %d\n  CPU avg:    %s\n", pid, status["VmRSS:"]/1024, status["VmSize:"]/1024, status["VmSwap:"]/1024, status["Threads:"], len(fds), len(lines(maps)), strings.Join(cpu, "% over "))
	if status["VmRSS:"] > 600*1024 {
		tips = append(tips, "High RSS (>600 MB). See #156 for known causes and active sub-issues.")
	}
	tips = append(tips, perfMemory(proc, out)...)
	tips = append(tips, perfGraphics(pid, env, maps, fds, digBool(cfg, "resources.monitorGpu", true), out)...)
	tips = append(tips, perfProcesses(pid, out)...)
	if cfg != nil {
		blur := digBool(cfg, "background.effects.enableBlur", true)
		compositorBlur := digBool(cfg, "performance.compositorBlur", true)
		var widgets []string
		items, _ := dig(cfg, "background.widgets").(map[string]any)
		for key, item := range items {
			if digBool(item, "enable", false) {
				widgets = append(widgets, key)
			}
		}
		slices.Sort(widgets)
		print("\n=== Enabled features ===\n  Config file:     %s\n  Style:           %s\n  Panel family:    %s\n  Animations:      %t\n  Background blur: %t\n  Compositor blur: %t\n  Widgets enabled: %s\n", cfgFile, cmp.Or(digString(cfg, "material.style.globalStyle"), "material"), cmp.Or(digString(cfg, "panelFamily"), "ii"), !digBool(cfg, "performance.reduceAnimations", false), blur, compositorBlur, cmp.Or(strings.Join(widgets, " "), "(none)"))
		if blur && !compositorBlur {
			tips = append(tips, "Background blur on without compositor blur. Toggle compositor blur in settings for cheaper rendering.")
		}
	}
	print("\n=== Recommendations ===\n")
	if len(tips) == 0 {
		print("  (no issues flagged by heuristics)\n")
	}
	for _, tip := range tips {
		print("  - %s\n", tip)
	}
	print("\nTracker: https://github.com/snowarch/iNiR/issues/156\n")
	return 0
}

func perfMemory(proc string, out io.Writer) []string {
	type mapping struct {
		name string
		size int
	}
	var top, faces []mapping
	var name string
	var heap, deleted, count, fontRSS int
	fonts := map[string]int{}
	for _, line := range lines(perfRead(proc + "smaps")) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if strings.Contains(fields[0], "-") && len(fields) >= 5 {
			name = cmp.Or(strings.Join(fields[5:], " "), "[anon]")
		}
		if fields[0] != "Rss:" {
			continue
		}
		rss := perfNumber(fields[1])
		if rss >= 5000 {
			top = append(top, mapping{name, rss})
		}
		if strings.Contains(name, "JSGCHeap") {
			heap += rss
			count++
			if strings.HasSuffix(name, " (deleted)") {
				deleted++
			}
		}
		font := strings.TrimSuffix(name, " (deleted)")
		if slices.Contains([]string{".ttf", ".otf", ".ttc"}, filepath.Ext(font)) {
			fontRSS += rss
			fonts[font]++
		}
	}
	less := func(a, b mapping) int { return cmp.Or(cmp.Compare(b.size, a.size), cmp.Compare(a.name, b.name)) }
	slices.SortFunc(top, less)
	fmt.Fprintln(out, "\n=== Top memory segments ===")
	for _, m := range top[:min(8, len(top))] {
		fmt.Fprintf(out, "  %6d MB  %s\n", m.size/1024, m.name)
	}
	fmt.Fprintf(out, "\n=== JS heap footprint ===\n  JSGCHeap RSS:       %d MB\n  JSGCHeap mappings:  %d total, %d deleted\n\n=== Font cache footprint ===\n  Total fonts RSS:  %d MB\n  Top fonts (mappings × file):\n", heap/1024, count, deleted, fontRSS/1024)
	var tips []string
	if deleted >= 50 {
		tips = append(tips, fmt.Sprintf("Many deleted JSGCHeap mappings (%d). This points at QML Loader/context churn. See #163/#164.", deleted))
	}
	for path, num := range fonts {
		faces = append(faces, mapping{path, num})
		if num >= 10 && strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)) == "MaterialSymbolsRounded" {
			tips = append(tips, fmt.Sprintf("MaterialSymbolsRounded mapped %d times. See #158.", num))
		}
	}
	slices.SortFunc(faces, less)
	for _, m := range faces[:min(5, len(faces))] {
		fmt.Fprintf(out, "    %4d× %s\n", m.size, m.name)
	}
	return tips
}

func perfLayers(pid string, env session.Env) []string {
	args := map[string][]string{"niri": {"niri", "msg", "-j", "layers"}, "hyprland": {"hyprctl", "-j", "layers"}, "umbriel": {"umbriel", "layers", "--json"}, "jay": {"jay", "--json", "tree", "query", "-r", "--all-clients", "root"}}[session.Compositor(env)]
	if len(args) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	child := session.NewEnv(os.Environ())
	for _, key := range strings.Fields("XDG_RUNTIME_DIR XDG_CURRENT_DESKTOP WAYLAND_DISPLAY NIRI_SOCKET UMBRIEL_SOCKET HYPRLAND_INSTANCE_SIGNATURE") {
		child[key] = env[key]
	}
	cmd.Env = child.List()
	b, err := cmd.Output()
	if err != nil {
		return nil
	}
	var root any
	if json.Unmarshal(b, &root) != nil {
		return nil
	}
	var names []string
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, child := range x {
				walk(child)
			}
		case map[string]any:
			if name, ok := x["namespace"].(string); ok && name != "" {
				names = append(names, name)
			}
			if x["type"] == "layer-surface" && fmt.Sprint(dig(x, "client.pid")) == pid {
				names = append(names, fmt.Sprintf("layer-surface (%vx%v)", dig(x, "position.width"), dig(x, "position.height")))
			}
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(root)
	slices.Sort(names)
	return names
}

func perfGraphics(pid string, env session.Env, maps string, fds []string, monitor bool, out io.Writer) []string {
	var tips, devices, drivers []string
	print := func(format string, args ...any) { fmt.Fprintf(out, format, args...) }
	print("\n=== Sensor selection ===\n")
	type sensor struct {
		path, label    string
		temp, priority int
	}
	chosen := map[string]sensor{}
	for _, path := range append(perfFiles("/sys/class/hwmon/hwmon*/temp*_input"), perfFiles("/sys/class/thermal/thermal_zone*/temp")...) {
		base := filepath.Dir(path)
		name := cmp.Or(perfRead(base+"/name"), perfRead(base+"/type"))
		label := perfRead(strings.TrimSuffix(path, "_input") + "_label")
		kind, rank := "", 1
		switch name {
		case "coretemp", "k10temp", "zenpower", "cpu_thermal", "x86_pkg_temp", "cpu-thermal", "acpitz":
			kind = "CPU"
		case "amdgpu", "radeon", "nouveau", "nvidia", "i915", "xe", "gpu-thermal":
			kind = "GPU"
		default:
			continue
		}
		if name != "acpitz" {
			rank++
		}
		if strings.Contains(path, "hwmon") {
			rank++
		}
		if slices.Contains([]string{"Tctl", "Package id 0", "edge"}, label) {
			rank++
		}
		t, err := strconv.Atoi(perfRead(path))
		if err == nil && t > 0 && rank > chosen[kind].priority {
			chosen[kind] = sensor{path, strings.TrimSuffix(name+"/"+label, "/"), t / 1000, rank}
		}
	}
	for _, k := range []string{"CPU", "GPU"} {
		if s, ok := chosen[k]; ok {
			print("  %s temp:       %s = %d°C (%s)\n", k, s.path, s.temp, s.label)
		}
	}
	if len(chosen) == 0 {
		print("  CPU/GPU temp:   no hwmon or thermal_zone sensor selected\n")
	}
	usage, hybrid := "none", "none detected"
	cards := perfFiles("/sys/class/drm/card[0-9]*/device/vendor")
	for _, v := range cards {
		dir := filepath.Dir(v)
		vendor := perfRead(v)
		boot := perfRead(dir + "/boot_vga")
		if vendor == "0x10de" && lookPath("nvidia-smi") != "" {
			usage = "nvidia-smi " + lookPath("nvidia-smi")
		} else if usage == "none" && isFile(dir+"/gpu_busy_percent") {
			usage = "sysfs " + dir + "/gpu_busy_percent"
		}
		if len(cards) > 1 && boot == "0" {
			p := dir + "/power/runtime_status"
			state := perfRead(p)
			hybrid = p + " = " + state
			if monitor && state == "active" {
				tips = append(tips, "GPU monitoring is enabled while the dGPU is active. Try disabling Resource Monitor GPU polling to test idle temperature.")
			}
		}
		for _, r := range perfFiles(dir + "/drm/renderD*") {
			node := filepath.Base(r)
			access := "no"
			if syscall.Access("/dev/dri/"+node, 6) == nil {
				access = "yes"
			}
			devices = append(devices, fmt.Sprintf("%s -> %s, driver=%s, vendor=%s, device=%s, boot_vga=%s, render_access=%s", filepath.Base(filepath.Dir(dir)), node, filepath.Base(readlinkF(dir+"/driver")), vendor, perfRead(dir+"/device"), boot, access))
		}
	}
	print("  GPU usage:      %s\n  Hybrid dGPU:    %s\n  GPU monitoring: %t\n", usage, hybrid, monitor)
	threads := perfOutput("ps", "-T", "-p", pid, "-o", "comm=")
	rhi := "unknown"
	vk := strings.Contains(maps, "/libvulkan.so")
	gl := regexp.MustCompile(`/lib(EGL|GLX)|/radeonsi_dri\.so`).MatchString(maps)
	switch {
	case strings.Contains(threads, "qs:vk"):
		rhi = "vulkan (renderer thread)"
	case strings.Contains(threads, "qs:gl"):
		rhi = "opengl (renderer thread)"
	case gl && vk:
		rhi = "ambiguous (OpenGL and Vulkan libraries loaded)"
	case gl:
		rhi = "opengl (renderer library)"
	case vk:
		rhi = "vulkan (renderer library)"
	}
	print("\n=== Graphics and media ===\n  RHI requested:        %s\n  RHI observed:         %s\n  Render loop:          %s (%d QSG render threads)\n  Qt platform:          %s | Wayland display: %s\n", cmp.Or(env["QSG_RHI_BACKEND"], "auto"), rhi, cmp.Or(env["QSG_RENDER_LOOP"], "auto"), strings.Count(threads, "QSGRenderThread"), cmp.Or(env["QT_QPA_PLATFORM"], "auto"), cmp.Or(env["WAYLAND_DISPLAY"], "unset"))
	policy, ok := env["QT_FFMPEG_DECODING_HW_DEVICE_TYPES"]
	if !ok {
		policy = "auto"
	} else if policy == "" {
		policy = "disabled"
		tips = append(tips, "Qt FFmpeg hardware decoding is disabled by an empty QT_FFMPEG_DECODING_HW_DEVICE_TYPES value.")
	}
	accels := lines(perfOutput("ffmpeg", "-hide_banner", "-hwaccels"))
	for _, pattern := range []string{"/usr/lib/dri/*_drv_video.so", "/usr/lib64/dri/*_drv_video.so", "/usr/lib/*/dri/*_drv_video.so"} {
		for _, p := range perfFiles(pattern) {
			drivers = append(drivers, filepath.Base(p))
		}
	}
	slices.Sort(drivers)
	media := map[string]int{}
	var paths []string
	renders := 0
	for _, fd := range fds {
		name, _ := os.Readlink(fd)
		if strings.HasPrefix(name, "/dev/dri/render") {
			renders++
		}
		if slices.Contains(strings.Fields(".mp4 .webm .mkv .avi .mov .gif .m4v .mpeg .mpg"), strings.ToLower(filepath.Ext(name))) {
			if media[name] == 0 {
				paths = append(paths, name)
			}
			media[name]++
		}
	}
	va := "no"
	if strings.Contains(maps, "/libva") {
		va = "yes"
	}
	print("  Qt FFmpeg policy:     %s\n  FFmpeg hwaccels:      %s\n  VA-API drivers:       %s\n  VA-API runtime:       libva loaded=%s, render-node FDs=%d\n", policy, cmp.Or(strings.Join(accels[min(1, len(accels)):], ", "), "ffmpeg unavailable"), cmp.Or(strings.Join(slices.Compact(drivers), ", "), "none"), va, renders)
	print("  Qt Multimedia:        %d demuxer, %d video, %d audio, %d codec workers\n  DRM devices:\n    %s\n  Open media files:\n", strings.Count(threads, "QFFmpeg::Demuxe"), strings.Count(threads, "QFFmpeg::VideoR"), strings.Count(threads, "QFFmpeg::AudioR"), strings.Count(threads, "av:"), cmp.Or(strings.Join(devices, "\n    "), "none"))
	slices.Sort(paths)
	if len(paths) == 0 {
		print("    none\n")
	}
	for _, name := range paths {
		print("    %d× %s\n", media[name], name)
		if media[name] > 1 {
			tips = append(tips, "The same media file is open more than once inside Quickshell. Check for duplicate video surfaces or retained decoders.")
		}
	}
	layers := perfLayers(pid, env)
	print("  Mapped layer surfaces:\n")
	if len(layers) > 0 {
		print("    %d total: %s\n", len(layers), strings.Join(layers, ", "))
	} else {
		print("    unavailable (compositor query failed or no mapped surfaces)\n")
	}
	return tips
}

func perfProcesses(pid string, out io.Writer) []string {
	var tips []string
	print := func(format string, args ...any) { fmt.Fprintf(out, format, args...) }
	print("\n=== Child processes ===\n")
	children := lines(perfOutput("ps", "--ppid", pid, "-o", "pid=,args="))
	cava := 0
	for _, row := range children {
		id, cmd, ok := strings.Cut(strings.TrimSpace(row), " ")
		if !ok {
			continue
		}
		if perfRead("/proc/"+id+"/comm") == "cava" {
			cava++
		}
		print("  PID %s  %s\n", id, strings.TrimSpace(cmd))
	}
	if cava >= 2 {
		tips = append(tips, fmt.Sprintf("Cava duplication (%d processes for one audio stream). See #160.", cava))
	}
	print("\n=== inir.service cgroup ===\n")
	unit := map[string]string{}
	for _, entry := range lines(perfOutput("systemctl", "--user", "show", "inir.service", "-p", "MemoryCurrent,ControlGroup,MainPID")) {
		if key, v, ok := strings.Cut(entry, "="); ok {
			unit[key] = v
		}
	}
	if mem := perfNumber(unit["MemoryCurrent"]); mem > 0 {
		print("  MemoryCurrent: %d MB\n", mem/1048576)
	}
	group := unit["ControlGroup"]
	if group == "" || group == "/" {
		print("  (no processes found under inir.service)\n")
		return tips
	}
	print("  ControlGroup:  %s\n  MainPID:       %s\n", group, unit["MainPID"])
	format := "  %-7s %-7s %-7s %-18s %-42s %s\n"
	print(format, "PID", "PPID", "RSS_MB", "COMM", "NOTE", "COMMAND")
	possible := false
	for _, row := range lines(perfOutput("ps", "-eo", "pid=,ppid=,rss=,args=")) {
		fields := strings.Fields(row)
		if len(fields) < 4 {
			continue
		}
		dir := "/proc/" + fields[0]
		path := strings.TrimPrefix(perfRead(dir+"/cgroup"), "0::")
		if path != group && !strings.HasPrefix(path, group+"/") {
			continue
		}
		name := perfRead(dir + "/comm")
		cmd := strings.Join(fields[3:], " ")
		note := "shell helper"
		switch {
		case fields[0] == pid || name == "qs":
			note = "shell"
		case name == "awww-daemon":
			note = "wallpaper daemon counted under iNiR"
			tips = append(tips, "awww-daemon is inside inir.service, so cgroup totals include wallpaper memory and CPU.")
		case name == "wl-copy":
			note = "clipboard helper counted under iNiR"
			tips = append(tips, "wl-copy is inside inir.service. Clipboard helpers may appear as iNiR resource usage.")
		case name == "cava":
			note = "audio visualizer helper"
		case name == "nmcli":
			note = "NetworkManager monitor"
		case strings.Contains(cmd, "keyboard-lock-daemon"):
			note = "keyboard lock daemon"
		case !strings.Contains(cmd, "inir") && name != "udevadm":
			note = "possible launched app/helper inside iNiR cgroup"
			possible = true
		}
		if len(cmd) > 120 {
			cmd = cmd[:117] + "..."
		}
		print(format, fields[0], fields[1], strconv.Itoa(perfNumber(fields[2])/1024), name, note, cmd)
	}
	if possible {
		tips = append(tips, "Non-shell processes are inside inir.service. Check #167 before trusting cgroup-level app totals.")
	}
	return tips
}
