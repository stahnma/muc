package nats

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"server/inventory"
	"server/models"
	"testing"
	"time"

	nats "github.com/nats-io/nats.go"
)

type fakeInventorySaver struct {
	saved []models.Inventory
	err   error
}

func (f *fakeInventorySaver) SaveInventory(inv models.Inventory) error {
	if f.err != nil {
		return f.err
	}
	f.saved = append(f.saved, inv)
	return nil
}

func gz(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gzJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return gz(t, raw)
}

// TestInventoryHandlerRecords also pins that the subject, not the payload,
// names the host: a client must not be able to overwrite another's list.
func TestInventoryHandlerRecords(t *testing.T) {
	saver := &fakeInventorySaver{}
	idx := inventory.NewIndex(nil)
	inv := models.Inventory{Hostname: "db1", Manager: "rpm", Hash: "abc",
		Packages: []models.InventoryPackage{{Name: "bash", Epoch: "0", Version: "5.1", Arch: "x86_64"}}}

	inventoryHandler(saver, idx)(&nats.Msg{Subject: "systems.inventory.web1", Data: gzJSON(t, inv)})

	if len(saver.saved) != 1 || saver.saved[0].Hostname != "web1" {
		t.Fatalf("saved %+v; want one inventory under web1", saver.saved)
	}
	got, ok := idx.Get("web1")
	if !ok || got.Hash != "abc" || len(got.Packages) != 1 {
		t.Fatalf("index has %+v, %v", got, ok)
	}
	if _, ok := idx.Get("db1"); ok {
		t.Fatal("the payload's hostname was believed over the subject's")
	}
}

func TestInventoryHandlerDropsBadData(t *testing.T) {
	huge := append([]byte(`{"hostname":"web1","manager":"`), bytes.Repeat([]byte("a"), maxInventoryBytes+1)...)
	huge = append(huge, `"}`...)
	cases := map[string][]byte{
		"not gzip":       []byte(`{"hostname":"web1"}`),
		"not json":       gz(t, []byte("not json")),
		"too big":        gz(t, huge),
		"truncated gzip": gzJSON(t, models.Inventory{Hostname: "web1"})[:10],
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			saver := &fakeInventorySaver{}
			idx := inventory.NewIndex(nil)
			inventoryHandler(saver, idx)(&nats.Msg{Subject: "systems.inventory.web1", Data: data})
			if len(saver.saved) != 0 || len(idx.Snapshot()) != 0 {
				t.Fatalf("bad data was recorded: saved %d, indexed %d", len(saver.saved), len(idx.Snapshot()))
			}
		})
	}
}

// TestInventoryHandlerSaveFailureLeavesIndex keeps memory and disk agreeing:
// an inventory that did not reach the database must not be searchable, or it
// would vanish on the next restart with nothing to say why.
func TestInventoryHandlerSaveFailureLeavesIndex(t *testing.T) {
	saver := &fakeInventorySaver{err: errors.New("disk full")}
	idx := inventory.NewIndex(nil)
	inventoryHandler(saver, idx)(&nats.Msg{Subject: "systems.inventory.web1", Data: gzJSON(t, models.Inventory{Hash: "x"})})
	if _, ok := idx.Get("web1"); ok {
		t.Fatal("an unsaved inventory was indexed")
	}
}

func TestInventoryAsker(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	idx := inventory.NewIndex(map[string]models.Inventory{"same": {Hostname: "same", Hash: "h1"}})
	var sent []string
	a := newInventoryAsker(idx, func() time.Time { return now }, func(h string) { sent = append(sent, h) })

	stale := models.System{Hostname: "web1", InventoryStatus: "ok", InventoryHash: "new"}
	a.observe(stale)
	if len(sent) != 1 || sent[0] != "web1" {
		t.Fatalf("sent %v; want one request to web1", sent)
	}
	now = now.Add(inventoryAskInterval - time.Second)
	a.observe(stale)
	if len(sent) != 1 {
		t.Fatalf("asked again within %s: %v", inventoryAskInterval, sent)
	}
	now = now.Add(time.Second)
	a.observe(stale)
	if len(sent) != 2 {
		t.Fatalf("did not ask again after %s: %v", inventoryAskInterval, sent)
	}

	sent = nil
	for _, sys := range []models.System{
		{Hostname: "same", InventoryStatus: "ok", InventoryHash: "h1"},
		{Hostname: "nohash", InventoryStatus: "ok"},
		{Hostname: "deb", InventoryStatus: "unsupported", InventoryHash: "x"},
		{Hostname: "broken", InventoryStatus: "failed", InventoryHash: "x"},
		{Hostname: "old"},
	} {
		a.observe(sys)
	}
	if len(sent) != 0 {
		t.Fatalf("asked hosts that should not be asked: %v", sent)
	}
}

// TestCheckInCallsAfterSave is how the asker sees check-ins: only ones that
// were actually saved, so a request never races a record that is not there.
func TestCheckInCallsAfterSave(t *testing.T) {
	store := newMemStore()
	var seen []models.System
	checkInHandler(store, func(s models.System) { seen = append(seen, s) })(msg(t, "systems.updates.web1", models.System{
		Hostname: "web1", InventoryStatus: "ok", InventoryHash: "abc",
	}))
	if len(seen) != 1 || seen[0].InventoryHash != "abc" {
		t.Fatalf("afterSave saw %+v", seen)
	}
}
