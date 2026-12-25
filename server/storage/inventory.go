package storage

import (
	"encoding/json"
	"log/slog"
	"server/models"

	bolt "go.etcd.io/bbolt"
)

// inventoryBucket holds package inventories apart from the systems bucket,
// so the check-in path, which rewrites a system every five minutes, never
// has to read or write a few hundred KB of package list.
var inventoryBucket = []byte("inventory")

// SaveInventory replaces a host's stored inventory.
func (s *BboltStorage) SaveInventory(inv models.Inventory) error {
	data, err := json.Marshal(inv)
	if err != nil {
		return err
	}
	s.Lock()
	defer s.Unlock()
	return s.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(inventoryBucket)
		if err != nil {
			return err
		}
		return b.Put([]byte(inv.Hostname), data)
	})
}

// GetAllInventories returns every stored inventory, keyed by hostname. A
// record that will not decode is logged and skipped, as GetAllSystems does:
// one bad record must not keep the server from starting.
func (s *BboltStorage) GetAllInventories() (map[string]models.Inventory, error) {
	all := map[string]models.Inventory{}
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(inventoryBucket)
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, v []byte) error {
			var inv models.Inventory
			if err := json.Unmarshal(v, &inv); err != nil {
				slog.Error("Skipping unreadable inventory", "hostname", string(k), "error", err)
				return nil
			}
			all[string(k)] = inv
			return nil
		})
	})
	return all, err
}

// deleteInventory runs inside DeleteSystem's transaction.
func deleteInventory(tx *bolt.Tx, hostname string) error {
	b := tx.Bucket(inventoryBucket)
	if b == nil {
		return nil
	}
	return b.Delete([]byte(hostname))
}
