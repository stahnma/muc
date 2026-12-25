package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
)

// An inventory command asks this host to list its installed packages and
// publish them now. The server sends one when a check-in's inventory hash
// differs from the copy it holds, which is how a server that restarted empty,
// or missed a publish, catches up without waiting out inventoryFloor.
//
// Like check-ins it needs no opt-in: the inventory is published anyway, and
// nothing here changes the host. The rpm or dpkg query is the work worth
// bounding, hence minInventoryInterval.
const (
	// inventoryCommandSubjectPrefix carries the request, addressed to one
	// host, outside "systems.inventory.>" where the inventory itself travels.
	inventoryCommandSubjectPrefix = "systems.commands.inventory."

	// minInventoryInterval is the shortest gap between two commanded
	// listings. Longer than the check-in's, because nothing interactive waits
	// on this one: the server asks on its own, and asking again within a
	// minute only means the first answer has not landed yet.
	minInventoryInterval = time.Minute
)

// inventoryRequest is what the server publishes to ask for an inventory.
type inventoryRequest struct {
	ID          string `json:"id"`
	RequestedAt string `json:"requested_at"`
	RequestedBy string `json:"requested_by,omitempty"`
}

// inventoryAck is the immediate reply: whether this host will publish. The
// inventory itself arrives on its own subject, as any other one does.
type inventoryAck struct {
	ID       string `json:"id"`
	Hostname string `json:"hostname"`
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason,omitempty"`
}

type inventoryListener struct {
	hostname string
	// refresh lists and publishes the inventory, forced. It runs on its own
	// goroutine rather than through the main loop: the listing should not wait
	// for a check-in, and must not block the NATS callback while rpm runs.
	refresh func()
	// now and minInterval are fields so the guard can be tested without
	// waiting it out.
	now         func() time.Time
	minInterval time.Duration

	mu sync.Mutex
	// last is when a command was last accepted, not when its listing
	// finished: the point is to rate-limit the asking.
	last time.Time
}

// startInventoryListener subscribes to this host's inventory command subject.
func startInventoryListener(nc *nats.Conn, hostname string, refresh func()) error {
	l := &inventoryListener{
		hostname:    hostname,
		refresh:     refresh,
		now:         time.Now,
		minInterval: minInventoryInterval,
	}

	subject := inventoryCommandSubjectPrefix + hostname
	if _, err := nc.Subscribe(subject, l.handle); err != nil {
		return fmt.Errorf("subscribing to %s: %w", subject, err)
	}

	slog.Info("Listening for inventory commands", "subject", subject,
		"min_interval", minInventoryInterval)
	return nil
}

func (l *inventoryListener) handle(m *nats.Msg) {
	var req inventoryRequest
	if len(m.Data) > 0 {
		if err := json.Unmarshal(m.Data, &req); err != nil {
			slog.Error("Ignoring malformed inventory command", "error", err)
			l.reply(m, inventoryAck{Hostname: l.hostname, Reason: "malformed inventory command: " + err.Error()})
			return
		}
	}
	if req.ID == "" {
		req.ID = newRunID()
	}

	l.reply(m, l.decide(req))
}

// decide answers one request and, when it accepts, starts the listing.
func (l *inventoryListener) decide(req inventoryRequest) inventoryAck {
	ack := inventoryAck{ID: req.ID, Hostname: l.hostname}

	l.mu.Lock()
	now := l.now()
	wait := l.minInterval - now.Sub(l.last)
	if !l.last.IsZero() && wait > 0 {
		l.mu.Unlock()
		slog.Debug("Refusing inventory command; one was accepted moments ago",
			"id", req.ID, "requested_by", req.RequestedBy, "retry_in", wait)
		ack.Reason = fmt.Sprintf("this host listed its packages less than %s ago; try again in %s",
			l.minInterval, ceilSeconds(wait))
		return ack
	}
	l.last = now
	l.mu.Unlock()

	slog.Info("Accepted inventory command", "id", req.ID, "requested_by", req.RequestedBy)
	ack.Accepted = true
	go l.refresh()
	return ack
}

func (l *inventoryListener) reply(m *nats.Msg, ack inventoryAck) {
	if m.Reply == "" {
		return
	}
	data, err := json.Marshal(ack)
	if err != nil {
		slog.Error("Failed to marshal inventory ack", "error", err)
		return
	}
	if err := m.Respond(data); err != nil {
		slog.Error("Failed to reply to inventory command", "error", err)
	}
}
