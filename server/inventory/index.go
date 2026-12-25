// Package inventory holds every host's package inventory in memory and
// searches it. A fleet of a few hundred hosts with a few thousand packages
// each is well under a million records: a linear scan answers in
// milliseconds, so there is no index beyond the map.
package inventory

import (
	"maps"
	"server/models"
	"sync"
)

// Index is safe for concurrent use. Stored inventories are never modified
// after Put, so a snapshot can share them.
type Index struct {
	mu     sync.RWMutex
	byHost map[string]models.Inventory
}

// NewIndex takes ownership of initial, normally what storage loaded at
// startup.
func NewIndex(initial map[string]models.Inventory) *Index {
	if initial == nil {
		initial = map[string]models.Inventory{}
	}
	return &Index{byHost: initial}
}

func (x *Index) Put(inv models.Inventory) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.byHost[inv.Hostname] = inv
}

// Delete forgets a host, as deleting it from storage does. Search would skip
// it anyway, but the entry would also keep the asker from requesting the
// list of a host re-added with the same packages, whose stored copy is gone.
func (x *Index) Delete(hostname string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	delete(x.byHost, hostname)
}

func (x *Index) Get(hostname string) (models.Inventory, bool) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	inv, ok := x.byHost[hostname]
	return inv, ok
}

// Hash is what a check-in's hash is compared against to decide whether to
// ask the host for its inventory.
func (x *Index) Hash(hostname string) (string, bool) {
	inv, ok := x.Get(hostname)
	return inv.Hash, ok
}

// Snapshot copies the map, not the inventories, so a search can run without
// holding the lock while a new inventory arrives.
func (x *Index) Snapshot() map[string]models.Inventory {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return maps.Clone(x.byHost)
}
