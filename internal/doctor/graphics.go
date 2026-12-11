package doctor

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// GraphicsPreflight checks the actual render nodes and negotiated VirtIO
// features. Non-VirtIO GPUs do not expose a VirtIO feature bitmap.
func GraphicsPreflight(getenv func(string) string) (string, int) {
	if getenv("INIR_SKIP_GRAPHICS_PREFLIGHT") == "1" {
		return "Graphics preflight skipped by INIR_SKIP_GRAPHICS_PREFLIGHT=1", 0
	}
	dri, sys := getenv("INIR_DRI_ROOT"), getenv("INIR_SYSFS_ROOT")
	if dri == "" {
		dri = "/dev/dri"
	}
	if sys == "" {
		sys = "/sys"
	}
	nodes, _ := filepath.Glob(filepath.Join(dri, "renderD*"))
	usable := 0
	noVirgl := false
	for _, node := range nodes {
		if unix.Access(node, unix.R_OK|unix.W_OK) != nil {
			continue
		}
		usable++
		device, _ := filepath.EvalSymlinks(filepath.Join(sys, "class", "drm", filepath.Base(node), "device"))
		var features []string
		if device != "" {
			features, _ = filepath.Glob(filepath.Join(device, "virtio*", "features"))
		}
		if len(features) == 0 {
			return "DRM render node available: " + node, 0
		}
		for _, feature := range features {
			f, err := os.Open(feature)
			if err != nil {
				continue
			}
			var bit [1]byte
			n, _ := f.Read(bit[:])
			f.Close()
			if n != 1 {
				continue
			}
			if bit[0] == '1' {
				return "VirtIO VirGL render node available: " + node, 0
			}
			noVirgl = noVirgl || bit[0] == '0'
		}
	}
	if usable == 0 {
		return fmt.Sprintf("No accessible DRM render node was found under %s.\nVoid must already have working kernel/firmware and Mesa or vendor graphics support before installing iNiR.", dri), 2
	}
	if noVirgl {
		return "VirtIO GPU has no VirGL support. Niri cannot use this VM renderer configuration.\nEnable 3D acceleration with virtio-vga-gl or virtio-gpu-gl; lavapipe/software EGL is not a supported fallback here.", 3
	}
	return "DRM render node available.", 0
}

func VoidReleaseProfile(getenv func(string) string) (string, int) {
	if skip := getenv("INIR_SKIP_VOID_PROFILE_PREFLIGHT"); skip == "true" || skip == "1" {
		return "Void release-profile preflight skipped by INIR_SKIP_VOID_PROFILE_PREFLIGHT=1", 0
	}
	arch := getenv("INIR_TEST_VOID_ARCH")
	if arch == "" {
		out, _ := exec.Command("uname", "-m").Output()
		arch = strings.TrimSpace(string(out))
	}
	if arch != "x86_64" {
		return fmt.Sprintf("Unsupported Void architecture: %s\nThis iNiR release supports Void Linux x86_64 glibc only.", arch), 2
	}
	libc := getenv("INIR_TEST_VOID_LIBC")
	if libc == "" {
		out, _ := exec.Command("getconf", "GNU_LIBC_VERSION").Output()
		libc = strings.TrimSpace(string(out))
	}
	if !strings.HasPrefix(libc, "glibc ") {
		if libc == "" {
			libc = "unknown/musl"
		}
		return fmt.Sprintf("Unsupported Void libc: %s\nThis iNiR release supports Void Linux x86_64 glibc only; musl is not a release target.", libc), 3
	}
	return fmt.Sprintf("Void release profile supported: %s / %s", arch, libc), 0
}
