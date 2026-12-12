package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSupervisorSetup(t *testing.T) {
	home := t.TempDir()
	write := func(name, body string) string {
		dst := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
		return dst
	}
	read := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	e := Env{"HOME": home, "INIR_TURNSTILE_EXAMPLES": filepath.Join(home, "examples")}
	t.Setenv("PATH", filepath.Join(home, ".local/bin"))
	launcher := write(".local/bin/inir", "")
	for _, name := range []string{"pipewire", "wireplumber", "xembedsniproxy"} {
		write(".local/bin/"+name, "")
	}
	write("examples/dbus.run", "dbus")
	write("examples/dbus.check", "check")
	conf := write(".config/service/turnstile-ready/conf", "core_services=\"other\"\n")
	personal := write(".config/service/pipewire/run", "personal")
	path := write("startup", `spawn-at-startup "user"
spawn-at-startup "bash" "-c" "systemctl --user import-environment XDG_MENU_PREFIX && kbuildsycoca6"
`)
	link := write(".config/niri/config.d/other", "")
	if err := os.Symlink(path, filepath.Join(filepath.Dir(link), "50-startup.kdl")); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"turnstile", "runsvdir", "systemd"} {
		run := func() {
			if err := syncSupervisor(t.Context(), e, kind, false, true); err != nil {
				t.Fatal(err)
			}
		}
		run()
		first := read(path)
		run()
		if first != read(path) || strings.Count(first, "__session-handoff") != 1 || !strings.Contains(first, launcher) || !strings.Contains(first, `"user"`) || strings.Contains(first, `"bash"`) {
			t.Fatal(first)
		}
		if read(personal) != "personal" || read(conf) != "core_services=\"other dbus\"\n" {
			t.Fatal("unrelated service changed")
		}
		r := Runit{Dir: filepath.Join(home, ".config/service/inir"), Launcher: launcher}
		if err := r.ownedRun(); err != nil {
			t.Fatal(err)
		}
		if read(filepath.Join(r.Dir, "run")) != r.script(kind == "turnstile") {
			t.Fatal(kind)
		}
	}
}
