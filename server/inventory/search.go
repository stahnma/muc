package inventory

import (
	"cmp"
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"server/models"
)

// DefaultLimit caps the package names one search returns, so a query like
// "lib" stays readable. Truncated says more matched.
const DefaultLimit = 200

type Result struct {
	Query       string       `json:"query"`
	Packages    []PackageHit `json:"packages"`
	NoInventory []HostState  `json:"no_inventory"`
	Truncated   bool         `json:"truncated"`
}

type PackageHit struct {
	Name     string       `json:"name"`
	Source   string       `json:"source,omitempty"`
	Versions []VersionHit `json:"versions"`
}

type VersionHit struct {
	EVR   string    `json:"evr"`
	Arch  string    `json:"arch"`
	Count int       `json:"count"`
	Hosts []HostHit `json:"hosts"`
}

type HostHit struct {
	Hostname      string `json:"hostname"`
	OS            string `json:"os"`
	CollectedAt   string `json:"collected_at"`
	Stale         bool   `json:"stale,omitempty"`
	PendingUpdate string `json:"pending_update,omitempty"`
}

type HostState struct {
	Hostname string `json:"hostname"`
	State    string `json:"state"`
	Detail   string `json:"detail,omitempty"`
}

var ErrEmptyQuery = errors.New("a search needs a package name")

// ErrBadPattern is a malformed glob such as "lib[*". path.Match would say no
// name matches it, which reads as "installed nowhere"; it is an error instead.
var ErrBadPattern = errors.New("the search is not a valid pattern: * and ? are wildcards, and [ must be closed by ]")

// Search matches query against every package name and source name in the
// hosts given. systems is the set to search (already narrowed by group); an
// inventory for a host not in it is ignored, which is how a deleted host
// drops out without the index having to hear about the delete.
func Search(query string, systems []models.System, invs map[string]models.Inventory, limit int, now time.Time) (Result, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return Result{}, ErrEmptyQuery
	}
	if limit <= 0 {
		limit = DefaultLimit
	}
	if strings.ContainsAny(q, "*?") {
		if _, err := path.Match(q, ""); err != nil {
			return Result{}, ErrBadPattern
		}
	}
	match := matcher(q)

	res := Result{Query: query, Packages: []PackageHit{}, NoInventory: []HostState{}}
	// The source is part of the key because rpm and dpkg can give one name
	// different sources, and a row should not claim a source some of its
	// hosts do not have.
	type key struct{ name, source string }
	type vkey struct{ evr, arch string }
	hits := map[key]map[vkey]*VersionHit{}

	for _, sys := range systems {
		inv, have := invs[sys.Hostname]
		state, detail := Classify(sys, inv, have, now)
		if !have {
			res.NoInventory = append(res.NoInventory, HostState{sys.Hostname, state, detail})
			continue
		}
		pending := pendingByName(sys.PendingUpdates)
		for _, p := range inv.Packages {
			if !match(p.Name) && (p.Source == "" || !match(p.Source)) {
				continue
			}
			k := key{p.Name, p.Source}
			if hits[k] == nil {
				hits[k] = map[vkey]*VersionHit{}
			}
			vk := vkey{p.EVR(), p.Arch}
			v := hits[k][vk]
			if v == nil {
				v = &VersionHit{EVR: vk.evr, Arch: vk.arch}
				hits[k][vk] = v
			}
			// A package database can list one N-E-V-R.A twice; that is
			// still one host on this version. A host's packages are all
			// visited before the next host's, so the last entry is enough.
			if n := len(v.Hosts); n > 0 && v.Hosts[n-1].Hostname == sys.Hostname {
				continue
			}
			v.Count++
			v.Hosts = append(v.Hosts, HostHit{
				Hostname:      sys.Hostname,
				OS:            sys.OS,
				CollectedAt:   inv.CollectedAt,
				Stale:         state == StateStale,
				PendingUpdate: pendingFor(pending, p),
			})
		}
	}

	keys := make([]key, 0, len(hits))
	for k := range hits {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b key) int {
		return cmp.Or(strings.Compare(a.name, b.name), strings.Compare(a.source, b.source))
	})
	if len(keys) > limit {
		keys, res.Truncated = keys[:limit], true
	}
	for _, k := range keys {
		hit := PackageHit{Name: k.name, Source: k.source}
		for _, v := range hits[k] {
			slices.SortFunc(v.Hosts, func(a, b HostHit) int { return strings.Compare(a.Hostname, b.Hostname) })
			hit.Versions = append(hit.Versions, *v)
		}
		// The last comparison only breaks ties naturalCompare calls equal
		// (1.010 and 1.10), so the order never depends on map iteration.
		slices.SortFunc(hit.Versions, func(a, b VersionHit) int {
			return cmp.Or(naturalCompare(a.EVR, b.EVR), strings.Compare(a.Arch, b.Arch), strings.Compare(a.EVR, b.EVR))
		})
		res.Packages = append(res.Packages, hit)
	}
	slices.SortFunc(res.NoInventory, func(a, b HostState) int { return strings.Compare(a.Hostname, b.Hostname) })
	return res, nil
}

// matcher: a query with * or ? is a glob over the whole name; anything else
// is a substring. Both are case-insensitive (q is already lowered).
func matcher(q string) func(string) bool {
	if strings.ContainsAny(q, "*?") {
		return func(name string) bool {
			ok, _ := path.Match(q, strings.ToLower(name))
			return ok
		}
	}
	return func(name string) bool { return strings.Contains(strings.ToLower(name), q) }
}

// pendingByName indexes pending updates by the name the package manager
// gave: "name.arch" on dnf and yum, the bare name on apt and zypper.
func pendingByName(updates []models.Update) map[string]string {
	m := make(map[string]string, len(updates))
	for _, u := range updates {
		m[u.Name] = u.Version
	}
	return m
}

func pendingFor(pending map[string]string, p models.InventoryPackage) string {
	if v, ok := pending[p.Name+"."+p.Arch]; ok {
		return v
	}
	return pending[p.Name]
}

// naturalCompare orders strings with digit runs compared as numbers, so
// 1.10 sorts after 1.9. It is for reading only: it is not rpm's or dpkg's
// version order, and nothing decides "affected" with it.
func naturalCompare(a, b string) int {
	for a != "" && b != "" {
		if isDigit(a[0]) && isDigit(b[0]) {
			na, restA := digitRun(a)
			nb, restB := digitRun(b)
			na, nb = strings.TrimLeft(na, "0"), strings.TrimLeft(nb, "0")
			if len(na) != len(nb) {
				return len(na) - len(nb)
			}
			if c := strings.Compare(na, nb); c != 0 {
				return c
			}
			a, b = restA, restB
			continue
		}
		if a[0] != b[0] {
			return int(a[0]) - int(b[0])
		}
		a, b = a[1:], b[1:]
	}
	return len(a) - len(b)
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func digitRun(s string) (run, rest string) {
	i := 0
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	return s[:i], s[i:]
}
