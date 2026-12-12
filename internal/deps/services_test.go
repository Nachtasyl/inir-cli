package deps

import (
	"os"
	"path/filepath"
	"testing"
)

func TestServiceSetup(t *testing.T) {
	for _, input := range []string{"# manage_rundir = yes\n", "  manage_rundir= yes\n# keep\n"} {
		got := turnstileConfig(input)
		if got != turnstileConfig(got) || (got != "# manage_rundir = yes\nmanage_rundir = no\n" && got != "manage_rundir = no\n# keep\n") {
			t.Fatal(got)
		}
	}
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "source"), filepath.Join(dir, "service")
	if err := os.Mkdir(src, 0755); err != nil {
		t.Fatal(err)
	}
	calls := 0
	root := func(argv ...string) error { calls++; return os.Symlink(argv[2], argv[3]) }
	for range 2 {
		if err := serviceLink(src, dst, root); err != nil {
			t.Fatal(err)
		}
	}
	if serviceLink(dir, dst, root) == nil || calls != 1 {
		t.Fatal("replaced existing service")
	}
}

func TestNetworkRollback(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "packaged")
	if err := os.Mkdir(source, 0755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "dhcpcd")
	if err := os.Symlink("../dhcpcd", old); err != nil {
		t.Fatal(err)
	}
	root := func(argv ...string) error {
		if argv[0] == "unlink" {
			return os.Remove(argv[1])
		}
		if len(argv) == 4 {
			return os.ErrPermission
		}
		return os.Symlink(argv[3], argv[4])
	}
	for _, approved := range [][]string{nil, {old, "../dhcpcd"}} {
		if err := switchNetwork(source, dir, approved, root); err == nil {
			t.Fatal("expected failure")
		}
		if target, err := os.Readlink(old); err != nil || target != "../dhcpcd" {
			t.Fatal(target, err)
		}
	}
}
