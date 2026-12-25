package main

import (
	"errors"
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
