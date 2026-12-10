package main

import "testing"

type statusTestFields map[string]string

func (f statusTestFields) Field(names ...string) string {
	for _, name := range names {
		if f[name] != "" {
			return f[name]
		}
	}
	return ""
}

func TestVersionFieldUsesFirstPresentAlias(t *testing.T) {
	fields := statusTestFields{"install_mode": "repo-link", "updateStrategy": "repo-setup"}
	if got := versionField(fields, "installMode", "install_mode"); got != "repo-link" {
		t.Fatalf("install mode = %q", got)
	}
	if got := versionField(fields, "updateStrategy", "update_strategy"); got != "repo-setup" {
		t.Fatalf("update strategy = %q", got)
	}
	if got := versionField(fields, "missing", "absent"); got != "" {
		t.Fatalf("missing field = %q", got)
	}
}
