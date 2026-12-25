package inventory

import (
	"server/models"
	"testing"
)

func TestIndexPutGetSnapshot(t *testing.T) {
	idx := NewIndex(map[string]models.Inventory{"a": {Hostname: "a", Hash: "1"}})
	idx.Put(models.Inventory{Hostname: "b", Hash: "2"})
	if inv, ok := idx.Get("b"); !ok || inv.Hash != "2" {
		t.Fatalf("Get(b) = %+v %v", inv, ok)
	}
	if h, ok := idx.Hash("a"); !ok || h != "1" {
		t.Fatalf("Hash(a) = %q %v", h, ok)
	}
	if _, ok := idx.Hash("missing"); ok {
		t.Fatal("Hash reported an inventory for a host with none")
	}
	snap := idx.Snapshot()
	idx.Put(models.Inventory{Hostname: "c"})
	if len(snap) != 2 {
		t.Fatalf("snapshot changed under a later Put: %d entries", len(snap))
	}
}
