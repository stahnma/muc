package main

import (
	"log/slog"
	"sync"
	"time"

	"github.com/stahnma/muc/client/inventory"
)

// inventoryFloor is the longest the client goes without re-listing its
// packages. Database changes trigger a re-list on their own; this catches
// anything the fingerprint misses, and a server that lost its copy.
const inventoryFloor = 6 * time.Hour

// inventorySubjectPrefix carries the inventory itself, apart from the
// check-in: the list is a few hundred KB, the check-in goes out every five
// minutes, and the inventory changes far less often than that.
const inventorySubjectPrefix = "systems.inventory."

// inventoryReport is what the check-in says about the inventory.
type inventoryReport struct {
	Hash        string
	CollectedAt string
	Status      string
	Error       string
}

// inventoryPublisher decides, on each check, whether to list the packages
// again and whether to publish what it finds. It is called from the main loop
// and from the inventory command listener, hence the mutex; holding it across
// the collection is deliberate, so a forced listing and a scheduled one never
// run rpm side by side.
type inventoryPublisher struct {
	hostname string
	now      func() time.Time
	collect  func() inventory.Result
	publish  func(subject string, data []byte) error

	mu          sync.Mutex
	attempted   bool
	lastAttempt time.Time
	lastFP      string
	lastStatus  string
	lastErr     string
	// publishFailed makes the next check retry a publish that failed on the
	// wire, and only that: an encode or collection failure clears it. Without
	// it a host whose first publish failed would report no hash, which the
	// server reads as "nothing to ask for", and the server would not see an
	// inventory until the floor.
	publishFailed bool
	// publishedHash is of the last inventory that actually left, not the last
	// one collected: a server holding a different one then knows to ask.
	publishedHash string
	publishedAt   string
}

// refresh collects and publishes if it is due. fp and haveFP are the package
// database fingerprint the caller just took; forced means the server asked.
func (p *inventoryPublisher) refresh(fp string, haveFP, forced bool) {
	// Without a hostname the subject addresses no host, so a listing would
	// go nowhere useful; main logs the missing hostname once already.
	if p.hostname == "" {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.now()
	dbChanged := haveFP && fp != p.lastFP
	due := !p.attempted || p.publishFailed || now.Sub(p.lastAttempt) >= inventoryFloor
	if !forced && !due && !dbChanged {
		return
	}
	p.attempted, p.lastAttempt, p.lastFP = true, now, fp

	res := p.collect()
	p.lastStatus, p.lastErr = res.Status, res.Err
	if res.Status != inventory.StatusOK {
		// Nothing was left to publish, so there is no publish to retry; a
		// failing rpm is not likely to recover in five minutes, and the floor
		// and the fingerprint decide when to try again.
		p.publishFailed = false
		if res.Status == inventory.StatusFailed {
			slog.Error("Could not list installed packages", "error", res.Err)
		}
		return
	}

	inv := inventory.New(p.hostname, res.Manager, res.Packages)
	// Only a fingerprint change brought us here, and our own rpm query is
	// enough to cause one; an unchanged list is not worth sending again.
	if !forced && !due && inv.Hash == p.publishedHash {
		slog.Debug("Package database touched but the package set is unchanged")
		return
	}

	data, err := inventory.Encode(inv)
	if err != nil {
		// Too big to send is not going to change on a retry, so this is a
		// failed collection rather than a failed publish.
		p.publishFailed = false
		p.lastStatus, p.lastErr = inventory.StatusFailed, err.Error()
		slog.Error("Cannot publish the package inventory", "error", err)
		return
	}
	if err := p.publish(inventorySubjectPrefix+p.hostname, data); err != nil {
		p.publishFailed = true
		slog.Error("Failed to publish the package inventory", "error", err)
		return
	}
	p.publishFailed = false
	p.publishedHash, p.publishedAt = inv.Hash, inv.CollectedAt
	slog.Info("Published package inventory", "packages", len(inv.Packages), "bytes", len(data))
}

func (p *inventoryPublisher) report() inventoryReport {
	p.mu.Lock()
	defer p.mu.Unlock()
	return inventoryReport{Hash: p.publishedHash, CollectedAt: p.publishedAt, Status: p.lastStatus, Error: p.lastErr}
}
