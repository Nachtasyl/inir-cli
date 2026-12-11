package deps

import (
	"errors"
	"io"
	"reflect"
	"testing"
)

func TestCompositorProviderArch(t *testing.T) {
	for _, tc := range []struct {
		kind                  string
		repo, fail, installed bool
		want                  []string
	}{
		{"umbriel", true, false, false, []string{"pacman", "-S", "--needed", "umbriel", "xdg-desktop-portal-umbriel"}},
		{"umbriel", false, false, false, []string{"paru", "-S", "--needed", "umbriel-git"}},
		{"hyprland", true, false, false, []string{"pacman", "-S", "--needed", "--noconfirm", "hyprland"}},
		{"jay", false, false, false, []string{"paru", "-S", "--needed", "--noconfirm", "jay"}},
		{"umbriel", true, true, false, []string{"pacman", "-S", "--needed", "umbriel", "xdg-desktop-portal-umbriel"}},
		{"niri", false, false, true, nil},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			t.Setenv("SKIP_ALLDEPS", "false")
			installed := tc.installed
			var calls [][]string
			run := func(args ...string) error {
				calls = append(calls, args)
				if tc.fail {
					return errors.New("transaction failed")
				}
				installed = true
				return nil
			}
			p := compositorProvider{out: io.Discard, has: func(name string) bool { return name == "paru" }, elevate: run, sys: System{
				Query: func(name string, args ...string) (string, int) {
					if name == "pacman" {
						if tc.repo {
							return "", 0
						}
						return "", 1
					}
					if installed {
						return "Hyprland 0.55.1\n", 0
					}
					return "", 1
				},
				Run: func(name string, args ...string) error { return run(append([]string{name}, args...)...) },
			}}
			err := p.install(t.TempDir(), tc.kind, Distribution{Group: "arch"})
			if (err != nil) != tc.fail {
				t.Fatalf("install: %v", err)
			}
			if tc.want == nil {
				if len(calls) != 0 {
					t.Fatalf("already installed: %v", calls)
				}
				return
			}
			if len(calls) != 1 || !reflect.DeepEqual(calls[0], tc.want) {
				t.Fatalf("transactions: %v, expected %v", calls, tc.want)
			}
		})
	}
}

func TestHyprlandCompatibility(t *testing.T) {
	for version, want := range map[string]bool{"Hyprland 0.54.9": false, "Hyprland 0.55.0": true, "Hyprland 1.0.0": true, "unknown": false} {
		p := compositorProvider{sys: System{Query: func(string, ...string) (string, int) { return version, 0 }}}
		if got := p.available("hyprland"); got != want {
			t.Errorf("%q: %v", version, got)
		}
	}
}

func TestNoctaliaSuite(t *testing.T) {
	for _, tc := range []struct {
		codename string
		unstable bool
		suite    string
		target   []string
	}{
		{"trixie", false, "trixie", []string{"-t", "trixie-backports"}},
		{"resolute", false, "resolute", []string{"-t", "resolute-backports"}},
		{"forky", true, "unstable", nil},
		{"stonking", false, "stonking", nil},
		{"bookworm", false, "", nil},
	} {
		got, target, err := noctaliaSuite(tc.codename, tc.unstable)
		if got != tc.suite || !reflect.DeepEqual(target, tc.target) || (err != nil) != (tc.suite == "") {
			t.Errorf("%s: %q %v %v", tc.codename, got, target, err)
		}
	}
}
