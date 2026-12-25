package main

import (
	"strings"
	"testing"
	"time"
)

// TestInventoryListenerRateLimits is what makes an ungated command subject
// acceptable: a caller cannot use it to hold a host at a continuous rpm -qa.
func TestInventoryListenerRateLimits(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	refreshed := make(chan struct{}, 4)
	l := &inventoryListener{
		hostname:    "web1",
		now:         func() time.Time { return now },
		minInterval: minInventoryInterval,
		refresh:     func() { refreshed <- struct{}{} },
	}
	waitRefresh := func(what string) {
		t.Helper()
		select {
		case <-refreshed:
		case <-time.After(time.Second):
			t.Fatalf("%s: accepted without starting a refresh", what)
		}
	}

	if ack := l.decide(inventoryRequest{ID: "a"}); !ack.Accepted || ack.ID != "a" || ack.Hostname != "web1" {
		t.Fatalf("first request: %+v", ack)
	}
	waitRefresh("first request")

	now = now.Add(20 * time.Second)
	ack := l.decide(inventoryRequest{ID: "b"})
	if ack.Accepted {
		t.Fatalf("second request within the interval accepted: %+v", ack)
	}
	if !strings.Contains(ack.Reason, "40s") {
		t.Errorf("reason = %q, want it to say how long to wait (40s)", ack.Reason)
	}

	now = now.Add(40 * time.Second)
	if ack := l.decide(inventoryRequest{ID: "c"}); !ack.Accepted {
		t.Fatalf("request after the interval refused: %+v", ack)
	}
	waitRefresh("request after the interval")

	select {
	case <-refreshed:
		t.Fatal("the refused request started a refresh")
	case <-time.After(50 * time.Millisecond):
	}
}

// decide runs inside the NATS callback, and a listing can take a minute on a
// busy host; the ack must not wait for it.
func TestInventoryListenerDoesNotBlockOnTheRefresh(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	l := &inventoryListener{
		hostname:    "web1",
		now:         time.Now,
		minInterval: minInventoryInterval,
		refresh:     func() { <-release },
	}
	done := make(chan inventoryAck, 1)
	go func() { done <- l.decide(inventoryRequest{ID: "a"}) }()
	select {
	case ack := <-done:
		if !ack.Accepted {
			t.Fatalf("refused: %+v", ack)
		}
	case <-time.After(time.Second):
		t.Fatal("decide waited for the refresh to finish")
	}
}
