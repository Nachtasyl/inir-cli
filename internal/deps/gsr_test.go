package deps

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCompatibleGSR(t *testing.T) {
	for _, tc := range []struct {
		version string
		want    bool
	}{{"", false}, {"gpu-screen-recorder", false}, {"5.13.7", false}, {"5.13.8", true}, {"5.14.0\n", true}, {"6.2.1", true}, {"10.0.0", true}} {
		if got := compatibleGSR(tc.version); got != tc.want {
			t.Errorf("%q compatible=%t, want %t", tc.version, got, tc.want)
		}
	}
}

func TestBuildGSR(t *testing.T) {
	commit := strings.Repeat("a", 40)
	for _, tc := range []string{"success", "wrong-pin", "build-failure", "symlink", "wrong-version", "install-failure"} {
		t.Run(tc, func(t *testing.T) {
			temp := t.TempDir()
			var calls, elevated [][]string
			r := gsrRunner{
				run: func(name string, args ...string) error {
					calls = append(calls, append([]string{name}, args...))
					if name == "meson" && args[0] == "compile" {
						if tc == "build-failure" {
							return errors.New("compiler failed")
						}
						build := filepath.Join(temp, "build")
						if err := os.MkdirAll(build, 0755); err != nil {
							return err
						}
						for _, binary := range []string{"gpu-screen-recorder", "gsr-cli", "gsr-kms-server"} {
							path := filepath.Join(build, binary)
							if tc == "symlink" && binary == "gsr-kms-server" {
								if err := os.Symlink("gpu-screen-recorder", path); err != nil {
									return err
								}
							} else if err := os.WriteFile(path, []byte("fixture"), 0755); err != nil {
								return err
							}
						}
					}
					return nil
				},
				output: func(name string, args ...string) (string, error) {
					if name == "git" {
						if tc == "wrong-pin" {
							return strings.Repeat("b", 40), nil
						}
						return commit + "\n", nil
					}
					if tc == "wrong-version" {
						return "6.2.0", nil
					}
					return "6.2.1\n", nil
				},
				install: func(args ...string) error {
					elevated = append(elevated, slices.Clone(args))
					if tc == "install-failure" {
						return errors.New("denied")
					}
					return nil
				},
			}
			err := buildGSR(r, temp, "6.2.1", commit)
			if tc == "success" {
				if err != nil || len(calls) != 3 || len(elevated) != 4 {
					t.Fatalf("build: %v; commands=%v elevated=%v", err, calls, elevated)
				}
				if !slices.Equal(elevated[2], []string{"setcap", "cap_sys_admin+ep", "/usr/local/bin/gsr-kms-server"}) {
					t.Fatalf("unexpected capability target: %v", elevated[2])
				}
				return
			}
			if err == nil {
				t.Fatal("invalid build accepted")
			}
			if tc == "install-failure" {
				if len(elevated) != 1 {
					t.Fatalf("continued after elevation failure: %v", elevated)
				}
			} else if len(elevated) != 0 {
				t.Fatalf("unverified build elevated: %v", elevated)
			}
		})
	}
}
