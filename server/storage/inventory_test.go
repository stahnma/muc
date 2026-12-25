package storage

import (
	"server/models"
	"testing"
)

// TestInventoryRoundTripAndDelete also pins that deleting a host takes its
// inventory with it, so a deleted host cannot reappear in a search after a
// restart reloads the index from disk.
func TestInventoryRoundTripAndDelete(t *testing.T) {
	s := newTestStore(t)
	if err := s.SaveSystem("web1", models.System{Hostname: "web1"}); err != nil {
		t.Fatal(err)
	}
	inv := models.Inventory{Hostname: "web1", Manager: "rpm", Hash: "abc",
		Packages: []models.InventoryPackage{{Name: "bash", Epoch: "0", Version: "5.1", Arch: "x86_64"}}}
	if err := s.SaveInventory(inv); err != nil {
		t.Fatal(err)
	}
	all, err := s.GetAllInventories()
	if err != nil || len(all) != 1 || all["web1"].Hash != "abc" || len(all["web1"].Packages) != 1 {
		t.Fatalf("GetAllInventories = %+v, %v", all, err)
	}
	if err := s.DeleteSystem("web1"); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.GetAllInventories(); len(all) != 0 {
		t.Fatalf("inventory survived its host: %+v", all)
	}
}

// TestGetAllInventoriesWithoutBucket covers a database from before
// inventories: no bucket is an empty set, not an error that stops startup.
func TestGetAllInventoriesWithoutBucket(t *testing.T) {
	s := newTestStore(t)
	all, err := s.GetAllInventories()
	if err != nil || len(all) != 0 {
		t.Fatalf("GetAllInventories on a fresh database = %+v, %v", all, err)
	}
}
