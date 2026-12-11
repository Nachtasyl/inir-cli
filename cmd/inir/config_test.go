package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/snowarch/inir-cli/internal/look"
)

func TestConfigSummaryKeepsExplicitFalse(t *testing.T) {
	value, err := look.Parse([]byte(`{"panelFamily":"iris","material":{"bar":{"vertical":false}}}`))
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := look.Parse([]byte(`{"material":{"bar":{"vertical":true,"bottom":true},"style":{"globalStyle":"glass"}},"search":{"engineBaseUrl":"https://example.com/?q="}}`))
	if err != nil {
		t.Fatal(err)
	}
	summary := configSummary(value.(*look.Object), defaults.(*look.Object))
	for _, want := range []string{"Panel Family: iris", "Bar (ii): bottom", "Global Style (ii): glass", "Search: https://example.com/"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("missing %q in %q", want, summary)
		}
	}
}

func TestResetConfigBacksUpOriginal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	original := []byte("{\"panelFamily\":\"iris\",\"private\":true}\n")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	value, err := look.Parse([]byte(`{"panelFamily":"ii"}`))
	if err != nil {
		t.Fatal(err)
	}
	defaults := value.(*look.Object)
	if err := resetConfig(path, defaults); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(look.Format(defaults)) {
		t.Fatalf("config = %s, err = %v", got, err)
	}
	backups, _ := filepath.Glob(path + ".backup.*")
	if len(backups) != 1 {
		t.Fatalf("backups = %v", backups)
	}
	saved, err := os.ReadFile(backups[0])
	if err != nil || string(saved) != string(original) {
		t.Fatalf("backup = %s, err = %v", saved, err)
	}
}
