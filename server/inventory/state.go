package inventory

import (
	"server/models"
	"time"
)

// StaleAfter is when a stored inventory is shown as old: twice the client's
// six-hour floor, so one missed refresh is not enough.
const StaleAfter = 12 * time.Hour

const (
	StateCurrent     = "current"
	StateStale       = "stale"
	StateUnsupported = "unsupported"
	StateFailed      = "failed"
	StatePending     = "pending"
	StateNotReported = "not_reported"
)

// States is every state Classify can return, in a fixed order, so the metric
// can set each one every time, zeros included.
var States = []string{StateCurrent, StateStale, StateUnsupported, StateFailed, StatePending, StateNotReported}

// Classify says what is known about one host's inventory. The dashboard, the
// API's no_inventory list and the metric all go through it, so they cannot
// disagree. detail is a sentence for the states where the host has nothing
// searchable.
//
// A stored inventory wins over the check-in's status: a host whose latest
// collection failed keeps its last good list in search, shown with its age,
// rather than vanishing from it.
func Classify(sys models.System, inv models.Inventory, have bool, now time.Time) (state, detail string) {
	if have {
		t, err := time.Parse(time.RFC3339, inv.CollectedAt)
		if err == nil && now.Sub(t) > StaleAfter {
			return StateStale, ""
		}
		return StateCurrent, ""
	}
	switch {
	case sys.InventoryStatus == models.InventoryStatusUnsupported:
		return StateUnsupported, "no rpm or dpkg package manager"
	case sys.InventoryStatus == models.InventoryStatusFailed:
		return StateFailed, sys.InventoryError
	// Any status at all means the client knows about inventories. One that
	// says ok without a hash collected a list but has not yet published it
	// successfully; calling that "does not report packages" would send
	// someone looking for an old client that is not there.
	case sys.InventoryHash != "" || sys.InventoryStatus != "":
		return StatePending, "inventory not received yet"
	case sys.ClientVersion == "":
		return StateNotReported, "client does not report packages"
	default:
		return StateNotReported, "client " + sys.ClientVersion + " does not report packages"
	}
}

// CountStates tallies Classify over systems, for the metric. Like Search it
// counts only hosts in systems, so a deleted host's leftover entry in the
// index is not counted.
func CountStates(systems []models.System, invs map[string]models.Inventory, now time.Time) map[string]int {
	counts := map[string]int{}
	for _, sys := range systems {
		inv, have := invs[sys.Hostname]
		state, _ := Classify(sys, inv, have, now)
		counts[state]++
	}
	return counts
}
