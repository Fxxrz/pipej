package main

import (
	"testing"

	"pipej/internal/telemetry"
)

func TestDashboardNavigationKeepsProfileChoiceSeparate(t *testing.T) {
	d := dashboard{selected: "a", active: &menuRun{name: "a"}}
	d.navigate("down")
	if action, _ := d.navigate("enter"); action != setupMenuProfile {
		t.Fatalf("unexpected focused action %v", action)
	}
	d.navigate("?")
	if d.page != "help" {
		t.Fatal("help did not open")
	}
	if action, _ := d.navigate("4"); action != noMenuAction {
		t.Fatal("menu shortcut triggered within help")
	}
	d.navigate("escape")
	if action, _ := d.navigate("4"); action != startMenuSource {
		t.Fatalf("unexpected shortcut action %v", action)
	}
	d.page, d.names = "profiles", []string{"a", "b"}
	d.navigate("down")
	if err := d.handle("enter"); err != nil || d.selected != "b" || d.active.name != "a" {
		t.Fatalf("choosing a profile affected the active run: %v", err)
	}
}

func TestDashboardDistinguishesUnavailableAndExpired(t *testing.T) {
	for _, tc := range []struct {
		state        telemetry.State
		status, want string
	}{
		{telemetry.Waiting, "", "wartet auf Messwerte"},
		{telemetry.Stale, "expired", "abgelaufen"},
		{telemetry.Stale, "source_unavailable", "unverfügbar"},
		{telemetry.Stale, "source_clock_ahead", "Quelluhr geht vor"},
	} {
		got := sourceDataLabel(dataStatus{snapshot: telemetry.Snapshot{State: tc.state, Status: tc.status}})
		if got != tc.want {
			t.Errorf("%q / %q: got %q, want %q", tc.state, tc.status, got, tc.want)
		}
	}
}
