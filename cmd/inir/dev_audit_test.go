package main

import (
	"slices"
	"testing"
)

func TestAuditScope(t *testing.T) {
	items := []auditDestination{{ID: "dashboard", Safe: true}, {ID: "sidebar-right/weather", Safe: true}, {ID: "settings/quick-actions", Safe: true}, {ID: "iris/lock"}, {ID: "iris/bar", Safe: true}}
	got, err := auditScope(items, []string{"services/Weather.qml", "modules/ii/settings/QuickActionsConfig.qml", "modules/iris/plugin.json"}, nil, false)
	if err != nil || !slices.Equal(got, []string{"dashboard", "settings/quick-actions", "sidebar-right/weather"}) {
		t.Fatal(got, err)
	}
	if _, err := auditScope(items, nil, []string{"iris/lock"}, true); err == nil {
		t.Fatal("unsafe destination accepted")
	}
	got, err = auditScope(items, nil, []string{"iris/bar"}, true)
	if err != nil || !slices.Equal(got, []string{"iris/bar"}) {
		t.Fatal(got, err)
	}
}
