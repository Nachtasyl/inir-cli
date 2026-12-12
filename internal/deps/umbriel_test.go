package deps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureUmbrielPins() UmbrielPins {
	return UmbrielPins{strings.Repeat("a", 40), strings.Repeat("b", 64), strings.Repeat("c", 40), strings.Repeat("d", 64)}
}

func TestUmbrielPins(t *testing.T) {
	p := fixtureUmbrielPins()
	root := t.TempDir()
	path := filepath.Join(root, "sdata/lib/user-providers.sh")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	content := fmt.Sprintf("UMBRIEL_COMMIT=%q\nUMBRIEL_SHA256=%q\nUMBRIEL_PORTAL_COMMIT=%q\nUMBRIEL_PORTAL_SHA256=%q\n", p.Commit, p.SHA256, p.PortalCommit, p.PortalSHA256)
	for _, invalid := range []string{"", content + "UMBRIEL_COMMIT=\"duplicate\"\n", strings.Replace(content, p.SHA256, "bad", 1)} {
		if err := os.WriteFile(path, []byte(invalid), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadUmbrielPins(root); err == nil {
			t.Fatal("invalid pin file accepted")
		}
	}
	if err := os.WriteFile(path, []byte(content+"touch /never-executed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadUmbrielPins(root); err != nil || got != p {
		t.Fatalf("pins: %+v %v", got, err)
	}
}

func TestUmbrielBuildOrder(t *testing.T) {
	for _, failure := range []string{"", "archive", "compile", "install"} {
		t.Run("failure="+failure, func(t *testing.T) {
			p := fixtureUmbrielPins()
			prepared, compiled, elevated := 0, 0, 0
			prepare := func(_ context.Context, url, sha, dest string, strip int) error {
				want := p.sources()[prepared]
				if sha != want.hash || !strings.HasSuffix(url, "/"+want.commit+".tar.gz") || filepath.Base(dest) != want.name || strip != 1 {
					t.Fatalf("unverified archive: %s %s %s", url, sha, dest)
				}
				prepared++
				if failure == "archive" && prepared == 2 {
					return errors.New("checksum failed")
				}
				return nil
			}
			sys := System{Run: func(name string, args ...string) error {
				if name != "meson" {
					t.Fatalf("unexpected %s", name)
				}
				if args[0] == "compile" {
					compiled++
					if failure == "compile" && compiled == 2 {
						return errors.New("compile failed")
					}
				}
				return nil
			}}
			err := buildUmbriel(context.Background(), sys, t.TempDir(), p, 2, prepare, func(args ...string) error {
				if prepared != 2 || compiled != 2 {
					t.Fatal("elevated before both builds completed")
				}
				elevated++
				if failure == "install" {
					return errors.New("denied")
				}
				return nil
			})
			want := 2
			if failure == "archive" || failure == "compile" {
				want = 0
			} else if failure == "install" {
				want = 1
			}
			if (err != nil) != (failure != "") || elevated != want {
				t.Fatalf("error=%v elevated=%d want=%d", err, elevated, want)
			}
		})
	}
}

func TestUmbrielBuildCurrent(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	prefix := filepath.Join(root, "prefix")
	p := fixtureUmbrielPins()
	for _, path := range []string{filepath.Join(prefix, "bin/umbriel"), filepath.Join(prefix, "libexec/xdg-desktop-portal-umbriel")} {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("\x7fELFfixture"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeProviderRecord(umbrielRecord(data), p.Identity()); err != nil {
		t.Fatal(err)
	}
	sys := System{Query: func(string, ...string) (string, int) { return "lib.so => /usr/lib/lib.so", 0 }}
	if !UmbrielBuildCurrent(sys, prefix, data, p) {
		t.Fatal("current rejected")
	}
	sys.Query = func(string, ...string) (string, int) { return "lib.so => not found", 0 }
	if UmbrielBuildCurrent(sys, prefix, data, p) {
		t.Fatal("broken dependency accepted")
	}
	sys.Query = func(string, ...string) (string, int) { return "", 1 }
	if UmbrielBuildCurrent(sys, prefix, data, p) {
		t.Fatal("failed ldd accepted")
	}
}

func TestUmbrielBuildJobs(t *testing.T) {
	for _, tc := range []struct {
		mem         string
		cores, want int
	}{{"MemAvailable: 700000 kB", 8, 1}, {"MemAvailable: 6000000 kB", 8, 4}, {"MemAvailable: 30000000 kB", 4, 4}, {"bad", 8, 1}} {
		if got := umbrielJobs(tc.mem, tc.cores); got != tc.want {
			t.Errorf("jobs: %d != %d", got, tc.want)
		}
	}
}
