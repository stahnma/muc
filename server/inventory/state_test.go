package inventory

import (
	"server/models"
	"testing"
	"time"
)

func TestClassify(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	fresh := models.Inventory{Hostname: "h", Hash: "x", CollectedAt: now.Add(-time.Hour).Format(time.RFC3339)}
	old := models.Inventory{Hostname: "h", Hash: "x", CollectedAt: now.Add(-StaleAfter - time.Minute).Format(time.RFC3339)}

	cases := []struct {
		name       string
		sys        models.System
		inv        models.Inventory
		have       bool
		wantState  string
		wantDetail string
	}{
		{"current", models.System{InventoryStatus: "ok", InventoryHash: "x"}, fresh, true, StateCurrent, ""},
		{"stale", models.System{InventoryStatus: "ok", InventoryHash: "x"}, old, true, StateStale, ""},
		// A failed collection leaves the last good inventory searchable.
		{"failed but stored", models.System{InventoryStatus: "failed", InventoryError: "rpmdb locked"}, fresh, true, StateCurrent, ""},
		{"failed but stored, old", models.System{InventoryStatus: "failed"}, old, true, StateStale, ""},
		{"unsupported", models.System{InventoryStatus: "unsupported"}, models.Inventory{}, false, StateUnsupported, "no rpm or dpkg package manager"},
		{"failed", models.System{InventoryStatus: "failed", InventoryError: "rpmdb locked"}, models.Inventory{}, false, StateFailed, "rpmdb locked"},
		{"pending", models.System{InventoryStatus: "ok", InventoryHash: "x"}, models.Inventory{}, false, StatePending, "inventory not received yet"},
		// The client collected but its publish failed, so it reports no
		// hash yet; it is still a client that knows about inventories.
		{"pending without hash", models.System{InventoryStatus: "ok"}, models.Inventory{}, false, StatePending, "inventory not received yet"},
		{"not reported", models.System{ClientVersion: "1.2.0"}, models.Inventory{}, false, StateNotReported, "client 1.2.0 does not report packages"},
		{"not reported, no version", models.System{}, models.Inventory{}, false, StateNotReported, "client does not report packages"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			state, detail := Classify(c.sys, c.inv, c.have, now)
			if state != c.wantState || detail != c.wantDetail {
				t.Errorf("Classify = %q, %q; want %q, %q", state, detail, c.wantState, c.wantDetail)
			}
		})
	}
}

func TestCountStates(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	at := now.Format(time.RFC3339)
	systems := []models.System{
		{Hostname: "a"}, {Hostname: "b"},
		{Hostname: "c", InventoryStatus: "unsupported"},
		{Hostname: "d", InventoryStatus: "ok", InventoryHash: "x"},
	}
	invs := map[string]models.Inventory{
		"a": {CollectedAt: at},
		"b": {CollectedAt: at},
		// Deleted hosts are not counted.
		"gone": {CollectedAt: at},
	}
	got := CountStates(systems, invs, now)
	want := map[string]int{StateCurrent: 2, StateUnsupported: 1, StatePending: 1}
	if len(got) != len(want) {
		t.Fatalf("CountStates = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("CountStates = %v, want %v", got, want)
		}
	}
}

// TestStatesListsEveryState: the metric sets every state each tick, zero or
// not, so a scrape never sees a series vanish and come back.
func TestStatesListsEveryState(t *testing.T) {
	want := []string{StateCurrent, StateStale, StateUnsupported, StateFailed, StatePending, StateNotReported}
	if len(States) != len(want) {
		t.Fatalf("States = %v, want %v", States, want)
	}
	for i := range want {
		if States[i] != want[i] {
			t.Fatalf("States = %v, want %v", States, want)
		}
	}
}
