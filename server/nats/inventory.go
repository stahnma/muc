package nats

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"server/inventory"
	"server/metrics"
	"server/models"
	"strings"
	"sync"
	"time"

	nats "github.com/nats-io/nats.go"
)

const (
	// inventorySubject carries each host's gzipped package inventory. It
	// has its own subject because the list is a few hundred KB and changes
	// a few times a week, while the check-in goes out every five minutes.
	inventorySubject              = "systems.inventory.>"
	inventorySubjectPrefix        = "systems.inventory."
	inventoryCommandSubjectPrefix = "systems.commands.inventory."

	// maxInventoryBytes bounds a decompressed inventory. A host with 10,000
	// packages is about 1 MB of JSON; this leaves room and stops a small
	// gzip message from expanding into all of the server's memory.
	maxInventoryBytes = 32 << 20

	// inventoryAskInterval is the least time between two requests to one
	// host, so a client whose publishes keep failing cannot turn every
	// check-in into a request.
	inventoryAskInterval = 10 * time.Minute
)

// InventorySaver is the storage the handler needs. BboltStorage has it; it
// is kept out of storage.Storage so every fake store does not have to grow
// a method only this handler calls.
type InventorySaver interface {
	SaveInventory(models.Inventory) error
}

// inventoryHandler stores an inventory and makes it searchable. The index is
// updated only after the save succeeds, so what search shows is always what
// a restart will load.
func inventoryHandler(store InventorySaver, idx *inventory.Index) nats.MsgHandler {
	return func(m *nats.Msg) {
		metrics.NATSMessagesReceived.WithLabelValues(m.Subject).Inc()
		hostname := strings.TrimPrefix(m.Subject, inventorySubjectPrefix)
		if hostname == "" || hostname == m.Subject {
			slog.Error("Ignoring inventory on an unexpected subject", "subject", m.Subject)
			return
		}
		inv, err := decodeInventory(m.Data)
		if err != nil {
			slog.Error("Dropping unreadable inventory", "hostname", hostname, "error", err)
			return
		}
		// The subject, not the payload, says whose inventory this is, as for
		// every other result.
		inv.Hostname = hostname
		if err := store.SaveInventory(inv); err != nil {
			slog.Error("Failed to save inventory", "hostname", hostname, "error", err)
			return
		}
		idx.Put(inv)
		slog.Info("Recorded package inventory", "hostname", hostname,
			"packages", len(inv.Packages), "manager", inv.Manager)
	}
}

func decodeInventory(data []byte) (models.Inventory, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return models.Inventory{}, fmt.Errorf("not gzip: %w", err)
	}
	raw, err := io.ReadAll(io.LimitReader(zr, maxInventoryBytes+1))
	if err != nil {
		return models.Inventory{}, err
	}
	if len(raw) > maxInventoryBytes {
		return models.Inventory{}, fmt.Errorf("decompresses past %d bytes", maxInventoryBytes)
	}
	var inv models.Inventory
	if err := json.Unmarshal(raw, &inv); err != nil {
		return models.Inventory{}, err
	}
	return inv, nil
}

// inventoryAsker requests an inventory when a check-in shows the server's
// copy is missing or out of date: a restored database, a publish the server
// missed while it was down, or one the client could not deliver.
type inventoryAsker struct {
	idx  *inventory.Index
	now  func() time.Time
	send func(hostname string)

	mu   sync.Mutex
	last map[string]time.Time
}

func newInventoryAsker(idx *inventory.Index, now func() time.Time, send func(hostname string)) *inventoryAsker {
	return &inventoryAsker{idx: idx, now: now, send: send, last: map[string]time.Time{}}
}

// observe looks at one saved check-in. Only a host that says its last
// collection worked and names a hash is asked: anything else has nothing
// newer to send, and asking would only earn a refusal.
func (a *inventoryAsker) observe(sys models.System) {
	if sys.InventoryStatus != models.InventoryStatusOK || sys.InventoryHash == "" {
		return
	}
	if h, ok := a.idx.Hash(sys.Hostname); ok && h == sys.InventoryHash {
		return
	}
	a.mu.Lock()
	now := a.now()
	if t, ok := a.last[sys.Hostname]; ok && now.Sub(t) < inventoryAskInterval {
		a.mu.Unlock()
		return
	}
	a.last[sys.Hostname] = now
	a.mu.Unlock()
	a.send(sys.Hostname)
}

// RequestInventory asks one host to publish its inventory. The inventory
// arrives on its own subject; the reply is only an ack.
func (c *Conn) RequestInventory(hostname string) error {
	req, err := json.Marshal(struct {
		ID          string `json:"id"`
		RequestedAt string `json:"requested_at"`
		RequestedBy string `json:"requested_by,omitempty"`
	}{newRequestID(), time.Now().UTC().Format(time.RFC3339), "muc-server"})
	if err != nil {
		return fmt.Errorf("marshalling inventory request: %w", err)
	}
	msg, err := c.nc.Request(inventoryCommandSubjectPrefix+hostname, req, requestTimeout)
	switch {
	case errors.Is(err, nats.ErrNoResponders):
		return models.ErrHostNotListening
	case errors.Is(err, nats.ErrTimeout):
		return fmt.Errorf("%s did not answer within %s", hostname, requestTimeout)
	case err != nil:
		return err
	}
	var ack struct {
		Accepted bool   `json:"accepted"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal(msg.Data, &ack); err != nil {
		return fmt.Errorf("unreadable answer from %s: %w", hostname, err)
	}
	if !ack.Accepted {
		return fmt.Errorf("%s refused: %s", hostname, ack.Reason)
	}
	return nil
}
