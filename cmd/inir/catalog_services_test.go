package main

import (
	"reflect"
	"testing"
)

func TestCatalogAction(t *testing.T) {
	has := func(s string) bool { return s == "pacman" || s == "yay" || s == "paccache" }
	cases := []struct {
		action, manager, pkg string
		want                 []string
	}{
		{"install", "auto-aur", "foo-bar", []string{"yay", "-S", "--", "foo-bar"}},
		{"install", "auto", "foo", []string{"sudo", "pacman", "-S", "--", "foo"}},
		{"remove", "xbps", "foo", []string{"sudo", "xbps-remove", "-R", "--", "foo"}},
		{"install", "flatpak", "org.example.App", []string{"flatpak", "install", "-y", "--", "org.example.App"}},
		{"update", "auto", "", []string{"yay"}},
		{"clean", "auto", "", []string{"sudo", "paccache", "-rk1"}},
	}
	for _, c := range cases {
		got, err := catalogAction(c.action, c.manager, c.pkg, has)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%v: %v %v", c, got, err)
		}
	}
	for _, pkg := range []string{"", "--flag", "foo;touch bad", "a b"} {
		if _, err := catalogAction("install", "pacman", pkg, has); err == nil {
			t.Fatalf("accepted invalid package %q", pkg)
		}
	}
}
