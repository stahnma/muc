package api

import (
	"errors"
	"log/slog"
	"net/http"
	"server/inventory"
	"server/models"
	"server/storage"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"
)

// PackagesHandler searches every host's package inventory:
// GET /api/packages?q=…&group=…&limit=…
//
// The search runs over the systems bucket, not over the index, so the set of
// hosts it answers for is the set the dashboard shows; group narrows that the
// same way it narrows a group action.
func PackagesHandler(store storage.Storage, idx *inventory.Index) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		params := r.URL.Query()
		q := params.Get("q")
		if strings.TrimSpace(q) == "" {
			writeAPIError(w, http.StatusBadRequest, inventory.ErrEmptyQuery.Error())
			return
		}
		limit := 0
		if s := params.Get("limit"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 0 {
				writeAPIError(w, http.StatusBadRequest, "limit must be a whole number, or 0 for the default")
				return
			}
			limit = n
		}

		systems, err := store.GetAllSystems()
		if err != nil {
			slog.Error("Failed to get all systems", "error", err)
			writeAPIError(w, http.StatusInternalServerError, "Failed to fetch systems")
			return
		}

		if name := strings.TrimSpace(params.Get("group")); name != "" {
			group, err := resolveGroup(store, name)
			if err != nil {
				if isNotFound(err) {
					writeAPIError(w, http.StatusNotFound, "Group not found")
					return
				}
				slog.Error("Failed to get group", "group", name, "error", err)
				writeAPIError(w, http.StatusInternalServerError, "Failed to fetch group")
				return
			}
			members := make(map[string]bool, len(group.Members))
			for _, m := range group.Members {
				members[m] = true
			}
			kept := systems[:0:0]
			for _, s := range systems {
				if members[s.Hostname] {
					kept = append(kept, s)
				}
			}
			systems = kept
		}

		res, err := inventory.Search(q, systems, idx.Snapshot(), limit, time.Now())
		if err != nil {
			if errors.Is(err, inventory.ErrEmptyQuery) || errors.Is(err, inventory.ErrBadPattern) {
				writeAPIError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeAPIError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, res)
	}
}

// SystemPackages is one host's full package list, for its host page.
type SystemPackages struct {
	Hostname    string `json:"hostname"`
	State       string `json:"state"`
	Detail      string `json:"detail,omitempty"`
	Manager     string `json:"manager,omitempty"`
	CollectedAt string `json:"collected_at,omitempty"`
	// InventoryError is the check-in's, shown even while an older inventory
	// is still listed: the list is then the last one that worked, and the
	// page should say why it is not newer.
	InventoryError string           `json:"inventory_error,omitempty"`
	Packages       []PackageSummary `json:"packages"`
}

// PackageSummary is one installed package in the form the page shows.
type PackageSummary struct {
	Name   string `json:"name"`
	EVR    string `json:"evr"`
	Arch   string `json:"arch"`
	Source string `json:"source,omitempty"`
}

// SystemPackagesHandler lists one host's packages:
// GET /api/systems/{hostname}/packages
func SystemPackagesHandler(store storage.Storage, idx *inventory.Index) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hostname := strings.TrimSpace(mux.Vars(r)["hostname"])
		sys, err := store.GetSystem(hostname)
		if err != nil {
			if isNotFound(err) {
				writeAPIError(w, http.StatusNotFound, "System not found")
				return
			}
			slog.Error("Failed to get system", "hostname", hostname, "error", err)
			writeAPIError(w, http.StatusInternalServerError, "Failed to fetch system")
			return
		}

		inv, have := idx.Get(hostname)
		state, detail := inventory.Classify(sys, inv, have, time.Now())
		out := SystemPackages{
			Hostname:       hostname,
			State:          state,
			Detail:         detail,
			Manager:        inv.Manager,
			CollectedAt:    inv.CollectedAt,
			InventoryError: sys.InventoryError,
			Packages:       make([]PackageSummary, 0, len(inv.Packages)),
		}
		for _, p := range inv.Packages {
			out.Packages = append(out.Packages, packageSummary(p))
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func packageSummary(p models.InventoryPackage) PackageSummary {
	return PackageSummary{Name: p.Name, EVR: p.EVR(), Arch: p.Arch, Source: p.Source}
}
