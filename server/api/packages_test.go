package api

import (
	"encoding/json"
	"net/http"
	"server/inventory"
	"server/models"
	"testing"
	"time"
)

func packagesFixture() (*fakeStorage, *inventory.Index) {
	at := time.Now().UTC().Format(time.RFC3339)
	bash := []models.InventoryPackage{{Name: "bash", Epoch: "0", Version: "5.1", Release: "1", Arch: "x86_64", Source: "bash"}}
	store := storeWithGroups([]models.System{
		{Hostname: "web1", InventoryStatus: "ok", InventoryHash: "a"},
		{Hostname: "web2", InventoryStatus: "ok", InventoryHash: "b"},
		{Hostname: "old", ClientVersion: "1.0.0"},
	}, models.Group{Name: "web", Members: []string{"web1"}})
	idx := inventory.NewIndex(map[string]models.Inventory{
		"web1": {Hostname: "web1", Manager: "rpm", CollectedAt: at, Hash: "a", Packages: bash},
		"web2": {Hostname: "web2", Manager: "rpm", CollectedAt: at, Hash: "b", Packages: bash},
	})
	return store, idx
}

func decodeSearch(t *testing.T, body []byte) inventory.Result {
	t.Helper()
	var res inventory.Result
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("decoding %s: %v", body, err)
	}
	return res
}

func TestPackagesHandlerNeedsQuery(t *testing.T) {
	store, idx := packagesFixture()
	for _, path := range []string{"/api/packages", "/api/packages?q=%20%20"} {
		rec := doJSON(PackagesHandler(store, idx), http.MethodGet, path, "", nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", path, rec.Code)
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] == "" {
			t.Errorf("%s: body %q is not a JSON error", path, rec.Body.String())
		}
	}
}

func TestPackagesHandlerRejectsBadLimit(t *testing.T) {
	store, idx := packagesFixture()
	rec := doJSON(PackagesHandler(store, idx), http.MethodGet, "/api/packages?q=bash&limit=lots", "", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", rec.Code)
	}
}

func TestPackagesHandlerSearchesEveryHost(t *testing.T) {
	store, idx := packagesFixture()
	rec := doJSON(PackagesHandler(store, idx), http.MethodGet, "/api/packages?q=bash", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	res := decodeSearch(t, rec.Body.Bytes())
	if len(res.Packages) != 1 || res.Packages[0].Versions[0].Count != 2 {
		t.Fatalf("result %+v; want bash on two hosts", res)
	}
	if len(res.NoInventory) != 1 || res.NoInventory[0].Hostname != "old" || res.NoInventory[0].State != inventory.StateNotReported {
		t.Fatalf("no_inventory %+v; want old, not_reported", res.NoInventory)
	}
}

func TestPackagesHandlerGroupFilter(t *testing.T) {
	store, idx := packagesFixture()
	rec := doJSON(PackagesHandler(store, idx), http.MethodGet, "/api/packages?q=bash&group=web", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	res := decodeSearch(t, rec.Body.Bytes())
	if len(res.Packages) != 1 || res.Packages[0].Versions[0].Count != 1 ||
		res.Packages[0].Versions[0].Hosts[0].Hostname != "web1" || len(res.NoInventory) != 0 {
		t.Fatalf("result %+v; want only web1", res)
	}
}

func TestPackagesHandlerUnknownGroup(t *testing.T) {
	store, idx := packagesFixture()
	rec := doJSON(PackagesHandler(store, idx), http.MethodGet, "/api/packages?q=bash&group=nope", "", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", rec.Code)
	}
}

func TestSystemPackagesHandlerUnknownHost(t *testing.T) {
	store, idx := packagesFixture()
	rec := doJSON(SystemPackagesHandler(store, idx), http.MethodGet, "/api/systems/ghost/packages", "",
		map[string]string{"hostname": "ghost"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", rec.Code)
	}
}

func TestSystemPackagesHandlerListsPackages(t *testing.T) {
	store, idx := packagesFixture()
	rec := doJSON(SystemPackagesHandler(store, idx), http.MethodGet, "/api/systems/web1/packages", "",
		map[string]string{"hostname": "web1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var got SystemPackages
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.State != inventory.StateCurrent || got.Manager != "rpm" || len(got.Packages) != 1 ||
		got.Packages[0].EVR != "0:5.1-1" || got.Packages[0].Source != "bash" {
		t.Fatalf("got %+v", got)
	}
}

// TestSystemPackagesHandlerNoInventory pins packages as [] rather than null,
// so the page can iterate it without a guard.
func TestSystemPackagesHandlerNoInventory(t *testing.T) {
	store, idx := packagesFixture()
	rec := doJSON(SystemPackagesHandler(store, idx), http.MethodGet, "/api/systems/old/packages", "",
		map[string]string{"hostname": "old"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if string(raw["packages"]) != "[]" {
		t.Fatalf("packages = %s, want []", raw["packages"])
	}
	if string(raw["state"]) != `"not_reported"` {
		t.Fatalf("state = %s, want not_reported", raw["state"])
	}
}

// TestDeleteSystemForgetsInventory keeps a deleted host out of memory as well
// as off disk: otherwise a host re-added with the same packages would not be
// asked for its list, and the server would lose it at the next restart.
func TestDeleteSystemForgetsInventory(t *testing.T) {
	store, idx := packagesFixture()
	rec := doJSON(DeleteSystemHandler(store, idx), http.MethodDelete, "/api/systems/web1", "",
		map[string]string{"hostname": "web1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if _, ok := idx.Get("web1"); ok {
		t.Fatal("the deleted host's inventory is still in the index")
	}
}

// TestDeleteSystemKeepsInventoryOnFailure: a delete that did not happen must
// not forget anything.
func TestDeleteSystemKeepsInventoryOnFailure(t *testing.T) {
	store, idx := packagesFixture()
	store.err = errNotFound{}
	rec := doJSON(DeleteSystemHandler(store, idx), http.MethodDelete, "/api/systems/web1", "",
		map[string]string{"hostname": "web1"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", rec.Code)
	}
	if _, ok := idx.Get("web1"); !ok {
		t.Fatal("a failed delete dropped the inventory")
	}
}

func TestDeleteSystemWithoutForgetter(t *testing.T) {
	store, _ := packagesFixture()
	rec := doJSON(DeleteSystemHandler(store, nil), http.MethodDelete, "/api/systems/web1", "",
		map[string]string{"hostname": "web1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestPackagesHandlerBadGlob(t *testing.T) {
	store, idx := packagesFixture()
	rec := doJSON(PackagesHandler(store, idx), http.MethodGet, "/api/packages?q=lib%5B%2A", "", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400: %s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] == "" {
		t.Fatalf("body %q is not a JSON error", rec.Body.String())
	}
}
