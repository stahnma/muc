package main

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stahnma/muc/client/inventory"
)

type pubHarness struct {
	now       time.Time
	collects  int
	published int
	result    inventory.Result
	pubErr    error
}

func newHarness() (*pubHarness, *inventoryPublisher) {
	h := &pubHarness{now: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)}
	h.result = inventory.Result{Status: inventory.StatusOK, Manager: "rpm",
		Packages: []inventory.Package{{Name: "bash", Epoch: "0", Version: "5.1", Release: "1", Arch: "x86_64"}}}
	p := &inventoryPublisher{
		hostname: "web1",
		now:      func() time.Time { return h.now },
		collect:  func() inventory.Result { h.collects++; return h.result },
		publish: func(subject string, data []byte) error {
			if subject != "systems.inventory.web1" {
				panic(subject)
			}
			if h.pubErr != nil {
				return h.pubErr
			}
			h.published++
			return nil
		},
	}
	return h, p
}

func TestPublisherCollectsOnceThenWaits(t *testing.T) {
	h, p := newHarness()
	p.refresh("fp1", true, false)
	p.refresh("fp1", true, false)
	if h.collects != 1 || h.published != 1 {
		t.Fatalf("collects=%d published=%d, want 1 and 1", h.collects, h.published)
	}
	if r := p.report(); r.Status != inventory.StatusOK || r.Hash == "" || r.CollectedAt == "" {
		t.Fatalf("report %+v", r)
	}
}

// Our own rpm query rewrites the database's files, so a fingerprint change
// alone must not put the same list on the wire again.
func TestPublisherRecollectsOnFingerprintChangeButSkipsSameHash(t *testing.T) {
	h, p := newHarness()
	p.refresh("fp1", true, false)
	p.refresh("fp2", true, false)
	if h.collects != 2 || h.published != 1 {
		t.Fatalf("collects=%d published=%d, want 2 and 1", h.collects, h.published)
	}
	h.result.Packages[0].Release = "2"
	p.refresh("fp3", true, false)
	if h.published != 2 {
		t.Fatalf("changed packages not published")
	}
}

func TestPublisherFloorAndForce(t *testing.T) {
	h, p := newHarness()
	p.refresh("fp1", true, false)
	h.now = h.now.Add(inventoryFloor)
	p.refresh("fp1", true, false)
	p.refresh("fp1", true, true)
	if h.collects != 3 || h.published != 3 {
		t.Fatalf("collects=%d published=%d, want 3 and 3", h.collects, h.published)
	}
}

func TestPublisherFailedPublishKeepsOldHash(t *testing.T) {
	h, p := newHarness()
	h.pubErr = errors.New("nats down")
	p.refresh("fp1", true, false)
	if r := p.report(); r.Hash != "" {
		t.Fatalf("reported hash %q for an inventory that never left", r.Hash)
	}
}

// A host whose first publish failed reports no hash, which the server cannot
// tell from a client that has not collected yet, so it never asks. The client
// has to retry on its own rather than wait out the floor.
func TestPublisherRetriesAFailedPublish(t *testing.T) {
	h, p := newHarness()
	h.pubErr = errors.New("nats down")
	p.refresh("fp1", true, false)
	h.pubErr = nil
	p.refresh("fp1", true, false)
	if h.published != 1 || p.report().Hash == "" {
		t.Fatalf("published=%d report=%+v; want the retry to go out", h.published, p.report())
	}
	p.refresh("fp1", true, false)
	if h.collects != 2 {
		t.Fatalf("collects=%d; want no retry once a publish succeeded", h.collects)
	}
}

func TestPublisherReportsFailure(t *testing.T) {
	h, p := newHarness()
	p.refresh("fp1", true, false)
	good := p.report().Hash
	h.result = inventory.Result{Status: inventory.StatusFailed, Err: "rpmdb locked"}
	p.refresh("fp2", true, false)
	r := p.report()
	if r.Status != inventory.StatusFailed || r.Error != "rpmdb locked" || r.Hash != good {
		t.Fatalf("report %+v; want failed, the error, and the last good hash", r)
	}
}

func TestPublisherUnsupportedHostWaitsOutTheFloor(t *testing.T) {
	h, p := newHarness()
	h.result = inventory.Result{Status: inventory.StatusUnsupported, Err: "no rpm or dpkg"}
	p.refresh("", false, false)
	p.refresh("", false, false)
	if h.collects != 1 || h.published != 0 {
		t.Fatalf("collects=%d published=%d, want 1 and 0", h.collects, h.published)
	}
	if r := p.report(); r.Status != inventory.StatusUnsupported || r.Hash != "" {
		t.Fatalf("report %+v", r)
	}
}

// Without a hostname the subject would be "systems.inventory.", addressed to
// no host, so there is nothing worth running rpm for.
func TestPublisherDoesNothingWithoutAHostname(t *testing.T) {
	h, p := newHarness()
	p.hostname = ""
	p.refresh("fp1", true, true)
	p.refresh("fp2", true, false)
	if h.collects != 0 || h.published != 0 {
		t.Fatalf("collects=%d published=%d, want 0 and 0", h.collects, h.published)
	}
}

// A failed publish is retried every check, but an inventory too big to send
// or a collection that keeps failing will not come right in five minutes;
// those wait for the floor or a database change like any other check.
func TestPublisherStopsRetryingWhenTheRetryCannotHelp(t *testing.T) {
	h, p := newHarness()
	h.pubErr = errors.New("nats down")
	p.refresh("fp1", true, false)
	h.pubErr = nil
	h.result = inventory.Result{Status: inventory.StatusFailed, Err: "rpmdb locked"}
	p.refresh("fp1", true, false) // the retry; collection fails
	p.refresh("fp1", true, false)
	if h.collects != 2 {
		t.Fatalf("collects=%d, want 2: a failed collection must not keep the retry armed", h.collects)
	}

	h, p = newHarness()
	h.pubErr = errors.New("nats down")
	p.refresh("fp1", true, false)
	h.pubErr = nil
	big := make([]inventory.Package, 0, 100000)
	for i := range 100000 {
		big = append(big, inventory.Package{Name: fmt.Sprintf("pkg-%d-%x", i, i*7919), Epoch: "0",
			Version: fmt.Sprintf("%d.%d", i, i*31), Release: fmt.Sprintf("%x", i*104729), Arch: "x86_64"})
	}
	h.result = inventory.Result{Status: inventory.StatusOK, Manager: "rpm", Packages: big}
	p.refresh("fp1", true, false) // the retry; too big to encode
	if r := p.report(); r.Status != inventory.StatusFailed {
		t.Fatalf("report %+v; want the oversized inventory reported as failed", r)
	}
	p.refresh("fp1", true, false)
	if h.collects != 2 {
		t.Fatalf("collects=%d, want 2: an oversized inventory must not keep the retry armed", h.collects)
	}
}

// A fingerprint change with the same packages (rpm --import, apt-mark hold, a
// same-version reinstall) re-lists without publishing. It must not restart the
// floor, or a few such touches would keep the server's copy looking stale
// while it is current.
func TestPublisherFloorCountsFromTheLastPublish(t *testing.T) {
	h, p := newHarness()
	start := h.now
	p.refresh("fp1", true, false)
	h.now = start.Add(5 * time.Hour)
	p.refresh("fp2", true, false) // same packages: re-listed, not published
	if h.collects != 2 || h.published != 1 {
		t.Fatalf("collects=%d published=%d, want 2 and 1", h.collects, h.published)
	}
	h.now = start.Add(inventoryFloor)
	p.refresh("fp2", true, false)
	if h.published != 2 {
		t.Fatalf("published=%d at %s since the last publish, want 2", h.published, inventoryFloor)
	}
}

// Counting the floor from the last publish must not turn a host whose
// collection started failing into one that re-runs it on every check.
func TestPublisherFailingCollectionWaitsOutTheFloorAfterAPublish(t *testing.T) {
	h, p := newHarness()
	start := h.now
	p.refresh("fp1", true, false)
	h.result = inventory.Result{Status: inventory.StatusFailed, Err: "rpmdb locked"}
	h.now = start.Add(7 * time.Hour)
	p.refresh("fp1", true, false)
	h.now = h.now.Add(5 * time.Minute)
	p.refresh("fp1", true, false)
	if h.collects != 2 {
		t.Fatalf("collects=%d, want 2: a failing collection re-ran on the next check", h.collects)
	}
}
