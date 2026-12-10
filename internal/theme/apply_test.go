package theme

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestApplyRouting(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "scripts", "colors")
	current := filepath.Join(root, "defaults", "colors")
	if err := os.MkdirAll(legacy, 0755); err != nil {
		t.Fatal(err)
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(legacy, "apply-targets.sh"), "printf 'legacy:%s\\n' \"$@\"\n")
	bin := filepath.Join(root, "accel")
	t.Setenv("INIR_ACCEL", bin)
	var out bytes.Buffer
	run := func(want string, fail bool) {
		t.Helper()
		out.Reset()
		err := Apply(root, []string{"gtk-kde", "terminals"}, &out, &out)
		if (err != nil) != fail || out.String() != want {
			t.Fatalf("Apply: %v, output %q, want %q (fail=%v)", err, out.String(), want, fail)
		}
	}
	write(bin, "#!/bin/sh\nexit 1\n")
	run("legacy:gtk-kde\nlegacy:terminals\n", false)
	if err := os.MkdirAll(filepath.Join(current, "targets"), 0755); err != nil {
		t.Fatal(err)
	}
	run("", true)
	write(bin, "#!/bin/sh\nif [ \"$2\" = --capability ]; then echo apply-targets-native-v1; exit; fi\nprintf '%s\\n' \"$@\"\n")
	run("apply-targets-native\n"+current+"\ngtk-kde\nterminals\n", false)
	// A native writer failure must not replay the request via a legacy script.
	if err := os.Remove(filepath.Join(current, "targets")); err != nil {
		t.Fatal(err)
	}
	write(bin, "#!/bin/sh\nif [ \"$2\" = --capability ]; then echo apply-targets-native-v1; exit; fi\necho failed-native\nexit 7\n")
	run("failed-native\n", true)
}
