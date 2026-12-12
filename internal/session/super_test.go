package session

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSuperService(t *testing.T) {
	home := filepath.Join(t.TempDir(), "a user's home")
	t.Setenv("PATH", t.TempDir())
	e := Env{"HOME": home}
	accel := filepath.Join(home, ".local/share/inir/accel/current/inir-accel")
	if err := os.MkdirAll(filepath.Dir(accel), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(accel, nil, 0755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".config/service/inir-super-overview")
	path := filepath.Join(dir, "run")
	for _, kind := range []string{"turnstile", "runsvdir"} {
		if err := syncSuper(t.Context(), e, true, kind, "", io.Discard); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if err != nil || !executable(path) || strings.Contains(string(b), "chpst") != (kind == "turnstile") || !strings.Contains(string(b), shellQuote(accel)) {
			t.Fatalf("%s %v", b, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "keep"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := syncSuper(t.Context(), e, false, "runsvdir", "", io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("run not removed")
	}
	if err := os.WriteFile(path, []byte("external"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := syncSuper(t.Context(), e, true, "runsvdir", "", io.Discard); err == nil {
		t.Fatal("overwrote external run")
	}
	if err := syncSuper(t.Context(), e, false, "runsvdir", "", io.Discard); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "external" {
		t.Fatal("removed external run")
	}
}
