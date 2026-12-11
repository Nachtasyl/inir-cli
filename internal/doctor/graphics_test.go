package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGraphicsPreflight(t *testing.T) {
	root := t.TempDir()
	dri := filepath.Join(root, "dri")
	sys := filepath.Join(root, "sys")
	gpu := filepath.Join(sys, "devices", "gpu")
	render := filepath.Join(sys, "class", "drm", "renderD128")
	for _, p := range []string{dri, gpu, render} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{"INIR_DRI_ROOT": dri, "INIR_SYSFS_ROOT": sys}
	check := func(code int, text string) {
		t.Helper()
		out, got := GraphicsPreflight(func(k string) string { return env[k] })
		if got != code || !strings.Contains(out, text) {
			t.Fatalf("expected %d %q; got %d %s", code, text, got, out)
		}
	}
	check(2, "No accessible DRM render node")
	env["INIR_SKIP_GRAPHICS_PREFLIGHT"] = "1"
	check(0, "skipped")
	delete(env, "INIR_SKIP_GRAPHICS_PREFLIGHT")
	if err := os.WriteFile(filepath.Join(dri, "renderD128"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gpu, filepath.Join(render, "device")); err != nil {
		t.Fatal(err)
	}
	check(0, "DRM render node available")
	virtio := filepath.Join(gpu, "virtio0")
	if err := os.Mkdir(virtio, 0700); err != nil {
		t.Fatal(err)
	}
	features := filepath.Join(virtio, "features")
	for _, item := range []struct {
		bits string
		code int
		text string
	}{
		{"0100\n", 3, "VirtIO GPU has no VirGL support"},
		{"1100\n", 0, "VirtIO VirGL render node available"},
	} {
		if err := os.WriteFile(features, []byte(item.bits), 0600); err != nil {
			t.Fatal(err)
		}
		check(item.code, item.text)
	}
}

func TestVoidReleaseProfile(t *testing.T) {
	for _, item := range []struct {
		arch, libc, skip string
		code             int
	}{
		{"x86_64", "glibc 2.41", "", 0},
		{"aarch64", "glibc 2.41", "", 2},
		{"x86_64", "musl", "", 3},
		{"aarch64", "musl", "true", 0},
		{"aarch64", "musl", "1", 0},
	} {
		env := map[string]string{"INIR_TEST_VOID_ARCH": item.arch, "INIR_TEST_VOID_LIBC": item.libc, "INIR_SKIP_VOID_PROFILE_PREFLIGHT": item.skip}
		if out, code := VoidReleaseProfile(func(k string) string { return env[k] }); code != item.code {
			t.Fatalf("%+v: %d %s", item, code, out)
		}
	}
}
