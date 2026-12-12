package deps

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/snowarch/inir-cli/internal/prebuilt"
)

const umbrielPrefix = "/usr/local"

type UmbrielPins struct {
	Commit, SHA256, PortalCommit, PortalSHA256 string
}

var sourceSHA256 = regexp.MustCompile(`^[a-f0-9]{64}$`)
var sourceCommit = regexp.MustCompile(`^[a-f0-9]{40}$`)

// The payload's pins are authoritative, including when an older base is
// restored. Read the literal assignments; never execute its legacy script.
func LoadUmbrielPins(payload string) (UmbrielPins, error) {
	data, err := os.ReadFile(filepath.Join(payload, "sdata/lib/user-providers.sh"))
	if err != nil {
		return UmbrielPins{}, err
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		key, val, ok := strings.Cut(line, "=")
		if !ok || len(val) < 2 || !strings.HasPrefix(val, `"`) || !strings.HasSuffix(val, `"`) {
			continue
		}
		switch key {
		case "UMBRIEL_COMMIT", "UMBRIEL_SHA256", "UMBRIEL_PORTAL_COMMIT", "UMBRIEL_PORTAL_SHA256":
			if _, exists := values[key]; exists {
				return UmbrielPins{}, fmt.Errorf("duplicate source pin %s", key)
			}
			values[key] = val[1 : len(val)-1]
		}
	}
	p := UmbrielPins{values["UMBRIEL_COMMIT"], values["UMBRIEL_SHA256"], values["UMBRIEL_PORTAL_COMMIT"], values["UMBRIEL_PORTAL_SHA256"]}
	if !sourceCommit.MatchString(p.Commit) || !sourceCommit.MatchString(p.PortalCommit) || !sourceSHA256.MatchString(p.SHA256) || !sourceSHA256.MatchString(p.PortalSHA256) {
		return UmbrielPins{}, fmt.Errorf("invalid Umbriel source pins in %s", payload)
	}
	return p, nil
}

func (p UmbrielPins) Identity() string { return p.Commit + ":" + p.PortalCommit }

func builtBinaryRuns(sys System, path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	var magic [4]byte
	_, err = io.ReadFull(f, magic[:])
	f.Close()
	if err != nil || string(magic[:]) != "\x7fELF" {
		return false
	}
	out, code := sys.Query("ldd", path)
	return code == 0 && !strings.Contains(out, "not found")
}

func umbrielRecord(dataHome string) string {
	return filepath.Join(dataHome, "inir/providers/umbriel")
}

func UmbrielBuildCurrent(sys System, prefix, dataHome string, pins UmbrielPins) bool {
	data, err := os.ReadFile(umbrielRecord(dataHome))
	return err == nil && strings.TrimSpace(string(data)) == pins.Identity() &&
		builtBinaryRuns(sys, filepath.Join(prefix, "bin/umbriel")) && builtBinaryRuns(sys, filepath.Join(prefix, "libexec/xdg-desktop-portal-umbriel"))
}

func umbrielJobs(meminfo string, cores int) int {
	jobs := 1
	for _, line := range strings.Split(meminfo, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "MemAvailable:" {
			if n, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
				jobs = max(1, int(n/1500000))
			}
			break
		}
	}
	return max(1, min(jobs, cores))
}

func writeProviderRecord(path, identity string) error {
	if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() {
		return fmt.Errorf("preserving nonregular build record: %s", path)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".inir-provider-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := fmt.Fprintln(f, identity); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0644); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

type umbrielSource struct {
	name, commit, hash string
	options            []string
}

func (p UmbrielPins) sources() []umbrielSource {
	return []umbrielSource{
		{"umbriel", p.Commit, p.SHA256, []string{"-Dtests=disabled", "-Dharness=disabled"}},
		{"xdg-desktop-portal-umbriel", p.PortalCommit, p.PortalSHA256, []string{"-Dtests=false"}},
	}
}

// Compile both verified projects before elevating either install. The
// existing Meson install contracts carry their compositor/portal integration.
func buildUmbriel(ctx context.Context, sys System, temp string, pins UmbrielPins, jobs int, prepare func(context.Context, string, string, string, int) error, elevate func(...string) error) error {
	var builds []string
	for _, source := range pins.sources() {
		src := filepath.Join(temp, source.name)
		url := "https://github.com/noctalia-dev/" + source.name + "/archive/" + source.commit + ".tar.gz"
		if err := prepare(ctx, url, source.hash, src, 1); err != nil {
			return fmt.Errorf("fetch verified %s source: %w", source.name, err)
		}
		build := filepath.Join(temp, source.name+"-build")
		if err := sys.Run("meson", append([]string{"setup", build, src, "--prefix", umbrielPrefix, "--buildtype", "release"}, source.options...)...); err != nil {
			return err
		}
		if err := sys.Run("meson", "compile", "-C", build, "-j", strconv.Itoa(jobs)); err != nil {
			return err
		}
		builds = append(builds, build)
	}
	for _, build := range builds {
		if err := elevate("meson", "install", "-C", build, "--no-rebuild"); err != nil {
			return err
		}
	}
	return nil
}

func (p compositorProvider) buildUmbriel(payload, distro string) error {
	pins, err := LoadUmbrielPins(payload)
	if err != nil {
		return err
	}
	dataHome := os.Getenv("XDG_DATA_HOME")
	if dataHome == "" {
		dataHome = filepath.Join(os.Getenv("HOME"), ".local/share")
	}
	if UmbrielBuildCurrent(p.sys, umbrielPrefix, dataHome, pins) {
		return nil
	}
	if os.Getenv("SKIP_ALLDEPS") == "true" {
		return fmt.Errorf("Umbriel source build skipped with --skip-deps")
	}
	if os.Geteuid() == 0 {
		return fmt.Errorf("build Umbriel as the desktop user; only the install needs elevation")
	}
	var packages []string
	switch distro {
	case "void":
		packages = append([]string{"xbps-install", "-Sy"}, strings.Fields("base-devel pkg-config meson ninja curl xorg-server-xwayland wayland-devel wayland-protocols wlroots0.20-devel libxkbcommon-devel libinput-devel libei-devel pixman-devel tomlplusplus-devel json-c++ cairo-devel pango-devel libdrm-devel libdisplay-info-devel eudev-libudev-devel lcms2-devel libglvnd-devel libgbm-devel jemalloc-devel libxcb-devel xcb-util-wm-devel glib-devel sdbus-c++-devel pipewire-devel gtk4-devel")...)
	case "aerynos":
		packages = append([]string{"moss", "pkg", "add", "-y"}, strings.Fields("clang meson ninja pkgconf xwayland binary(wayland-scanner) binary(glib-compile-resources) pkgconfig(wayland-server) pkgconfig(wayland-client) pkgconfig(wayland-protocols) pkgconfig(wlroots-0.20) pkgconfig(xkbcommon) pkgconfig(libinput) pkgconfig(libeis-1.0) pkgconfig(pixman-1) pkgconfig(tomlplusplus) pkgconfig(nlohmann_json) pkgconfig(cairo) pkgconfig(pangocairo) pkgconfig(libdrm) pkgconfig(libdisplay-info) pkgconfig(libudev) pkgconfig(libsystemd) pkgconfig(lcms2) pkgconfig(egl) pkgconfig(glesv2) pkgconfig(gbm) pkgconfig(jemalloc) pkgconfig(xcb) pkgconfig(xcb-icccm) pkgconfig(xcb-ewmh) pkgconfig(xcb-shape) pkgconfig(xcb-randr) pkgconfig(xcb-render) pkgconfig(sdbus-c++) pkgconfig(libpipewire-0.3) pkgconfig(gtk4)")...)
	default:
		return fmt.Errorf("no source-build dependency recipe for %s", distro)
	}
	if err := p.elevate(packages...); err != nil {
		return err
	}
	temp, err := os.MkdirTemp("", "inir-umbriel-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	mem, _ := os.ReadFile("/proc/meminfo")
	fmt.Fprintf(p.out, "Building Umbriel %.12s and its screen-sharing portal\n", pins.Commit)
	if err := buildUmbriel(p.ctx, p.sys, temp, pins, umbrielJobs(string(mem), runtime.NumCPU()), prebuilt.PrepareArchive, p.elevate); err != nil {
		return err
	}
	if !builtBinaryRuns(p.sys, filepath.Join(umbrielPrefix, "bin/umbriel")) || !builtBinaryRuns(p.sys, filepath.Join(umbrielPrefix, "libexec/xdg-desktop-portal-umbriel")) {
		return fmt.Errorf("installed Umbriel or its portal cannot load its libraries")
	}
	if err := writeProviderRecord(umbrielRecord(dataHome), pins.Identity()); err != nil {
		return err
	}
	fmt.Fprintf(p.out, "Umbriel %.12s and its portal installed in %s\n", pins.Commit, umbrielPrefix)
	return nil
}
