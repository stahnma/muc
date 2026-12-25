package inventory

import (
	"errors"
	"server/models"
	"testing"
	"time"
)

var searchNow = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

func pkg(name, evr, arch, source string) models.InventoryPackage {
	// evr here is version-release with epoch 0, which is all the fixture needs.
	p := models.InventoryPackage{Name: name, Epoch: "0", Arch: arch, Source: source}
	for i := len(evr) - 1; i >= 0; i-- {
		if evr[i] == '-' {
			p.Version, p.Release = evr[:i], evr[i+1:]
			return p
		}
	}
	p.Version = evr
	return p
}

// fixture: two rpm hosts on the same cronie, one with a pending update, and a
// Debian host; plus an rpm host that has checked in without an inventory.
func fixture() ([]models.System, map[string]models.Inventory) {
	at := searchNow.Add(-time.Hour).Format(time.RFC3339)
	systems := []models.System{
		{Hostname: "web1", OS: "rocky", InventoryStatus: "ok", InventoryHash: "1",
			PendingUpdates: []models.Update{{Name: "cronie-anacron.x86_64", Version: "1.5.7-14.el9"}}},
		{Hostname: "web2", OS: "rocky", InventoryStatus: "ok", InventoryHash: "2"},
		{Hostname: "deb1", OS: "debian", InventoryStatus: "ok", InventoryHash: "3",
			PendingUpdates: []models.Update{{Name: "anacron", Version: "2.3-37"}}},
		{Hostname: "new1", OS: "rocky", InventoryStatus: "ok", InventoryHash: "4"},
	}
	invs := map[string]models.Inventory{
		"web1": {Hostname: "web1", CollectedAt: at, Packages: []models.InventoryPackage{
			pkg("cronie-anacron", "1.5.7-13.el9", "x86_64", "cronie"),
			pkg("glibc", "2.34-100.el9", "x86_64", "glibc"),
			pkg("glibc", "2.34-100.el9", "i686", "glibc"),
			pkg("libstdc++", "11.4.1-3.el9", "x86_64", "gcc"),
		}},
		"web2": {Hostname: "web2", CollectedAt: at, Packages: []models.InventoryPackage{
			pkg("cronie-anacron", "1.5.7-13.el9", "x86_64", "cronie"),
			pkg("glibc", "2.34-100.el9", "x86_64", "glibc"),
		}},
		"deb1": {Hostname: "deb1", CollectedAt: at, Packages: []models.InventoryPackage{
			pkg("anacron", "2.3-36", "amd64", "anacron"),
		}},
		// A host deleted from systems: its inventory must not be searched.
		"gone": {Hostname: "gone", CollectedAt: at, Packages: []models.InventoryPackage{
			pkg("anacron", "2.3-36", "amd64", "anacron"),
		}},
	}
	return systems, invs
}

func search(t *testing.T, q string, limit int) Result {
	t.Helper()
	systems, invs := fixture()
	res, err := Search(q, systems, invs, limit, searchNow)
	if err != nil {
		t.Fatalf("Search(%q): %v", q, err)
	}
	return res
}

func names(res Result) []string {
	var out []string
	for _, p := range res.Packages {
		out = append(out, p.Name)
	}
	return out
}

func find(t *testing.T, res Result, name string) PackageHit {
	t.Helper()
	for _, p := range res.Packages {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("%q not in results %v", name, names(res))
	return PackageHit{}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestSearchSubstring(t *testing.T) {
	if got := names(search(t, "anacron", 0)); !equal(got, []string{"anacron", "cronie-anacron"}) {
		t.Fatalf("got %v", got)
	}
}

func TestSearchIgnoresCase(t *testing.T) {
	if got := names(search(t, "AnaCron", 0)); !equal(got, []string{"anacron", "cronie-anacron"}) {
		t.Fatalf("got %v", got)
	}
}

func TestSearchMatchesSource(t *testing.T) {
	if got := names(search(t, "gcc", 0)); !equal(got, []string{"libstdc++"}) {
		t.Fatalf("got %v; want libstdc++ by its source gcc", got)
	}
	if got := names(search(t, "cronie", 0)); !equal(got, []string{"cronie-anacron"}) {
		t.Fatalf("got %v", got)
	}
}

func TestSearchGlobIsAnchored(t *testing.T) {
	if got := names(search(t, "anacron*", 0)); !equal(got, []string{"anacron"}) {
		t.Fatalf("anacron*: got %v", got)
	}
	if got := names(search(t, "*anacron", 0)); !equal(got, []string{"anacron", "cronie-anacron"}) {
		t.Fatalf("*anacron: got %v", got)
	}
}

func TestSearchCollapsesHostsOnOneVersion(t *testing.T) {
	hit := find(t, search(t, "cronie-anacron", 0), "cronie-anacron")
	if len(hit.Versions) != 1 || hit.Versions[0].Count != 2 || hit.Versions[0].EVR != "0:1.5.7-13.el9" {
		t.Fatalf("versions %+v; want one row of two hosts", hit.Versions)
	}
	if h := hit.Versions[0].Hosts; h[0].Hostname != "web1" || h[1].Hostname != "web2" {
		t.Fatalf("hosts not sorted: %+v", h)
	}

	glibc := find(t, search(t, "glibc", 0), "glibc")
	if len(glibc.Versions) != 2 || glibc.Versions[0].Arch != "i686" || glibc.Versions[1].Arch != "x86_64" ||
		glibc.Versions[1].Count != 2 {
		t.Fatalf("glibc versions %+v; want i686 x1 and x86_64 x2 as separate rows", glibc.Versions)
	}
}

func TestSearchFillsPendingUpdate(t *testing.T) {
	res := search(t, "anacron", 0)
	rpm := find(t, res, "cronie-anacron").Versions[0].Hosts
	if rpm[0].PendingUpdate != "1.5.7-14.el9" || rpm[1].PendingUpdate != "" {
		t.Fatalf("dnf-style pending update not matched by name.arch: %+v", rpm)
	}
	deb := find(t, res, "anacron").Versions[0].Hosts
	if len(deb) != 1 || deb[0].PendingUpdate != "2.3-37" {
		t.Fatalf("apt-style pending update not matched by bare name: %+v", deb)
	}
}

func TestSearchListsHostsWithoutInventory(t *testing.T) {
	res := search(t, "anacron", 0)
	if len(res.NoInventory) != 1 || res.NoInventory[0].Hostname != "new1" ||
		res.NoInventory[0].State != StatePending || res.NoInventory[0].Detail == "" {
		t.Fatalf("no_inventory %+v; want only new1, pending", res.NoInventory)
	}
	for _, v := range find(t, res, "anacron").Versions {
		for _, h := range v.Hosts {
			if h.Hostname == "gone" {
				t.Fatal("a host missing from systems was searched")
			}
		}
	}
}

func TestSearchLimit(t *testing.T) {
	res := search(t, "anacron", 1)
	if len(res.Packages) != 1 || !res.Truncated {
		t.Fatalf("got %d packages, truncated=%v; want 1 and true", len(res.Packages), res.Truncated)
	}
	if res := search(t, "anacron", 0); res.Truncated {
		t.Fatal("truncated under the default limit")
	}
}

func TestSearchSortsVersionsNaturally(t *testing.T) {
	systems := []models.System{{Hostname: "a"}, {Hostname: "b"}, {Hostname: "c"}}
	invs := map[string]models.Inventory{
		"a": {Packages: []models.InventoryPackage{pkg("foo", "1.10-1", "x86_64", "")}},
		"b": {Packages: []models.InventoryPackage{pkg("foo", "1.9-1", "x86_64", "")}},
		"c": {Packages: []models.InventoryPackage{pkg("foo", "1.9-2", "x86_64", "")}},
	}
	res, err := Search("foo", systems, invs, 0, searchNow)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, v := range res.Packages[0].Versions {
		got = append(got, v.EVR)
	}
	if !equal(got, []string{"0:1.9-1", "0:1.9-2", "0:1.10-1"}) {
		t.Fatalf("versions in order %v", got)
	}
}

func TestSearchRejectsEmptyQuery(t *testing.T) {
	systems, invs := fixture()
	for _, q := range []string{"", "   "} {
		if _, err := Search(q, systems, invs, 0, searchNow); err == nil {
			t.Errorf("Search(%q) did not fail", q)
		}
	}
}

func TestNaturalCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int // sign
	}{
		{"1.9", "1.10", -1},
		{"1.10", "1.9", 1},
		{"1.010", "1.10", 0},
		{"2.0", "2.0a", -1},
		{"abc", "abd", -1},
	}
	sign := func(n int) int {
		switch {
		case n < 0:
			return -1
		case n > 0:
			return 1
		}
		return 0
	}
	for _, c := range cases {
		if got := sign(naturalCompare(c.a, c.b)); got != c.want {
			t.Errorf("naturalCompare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

// TestSearchRejectsBadGlob: a malformed pattern matches nothing, which would
// read as "installed nowhere". It has to be an error instead.
func TestSearchRejectsBadGlob(t *testing.T) {
	systems, invs := fixture()
	if _, err := Search("lib[*", systems, invs, 0, searchNow); !errors.Is(err, ErrBadPattern) {
		t.Fatalf("Search(lib[*) error = %v, want ErrBadPattern", err)
	}
}

// TestSearchCountsHostOnce: a host whose package database lists the same
// N-E-V-R.A twice is still one host on that version.
func TestSearchCountsHostOnce(t *testing.T) {
	p := pkg("foo", "1.0-1", "x86_64", "")
	systems := []models.System{{Hostname: "a"}, {Hostname: "b"}}
	invs := map[string]models.Inventory{
		"a": {Packages: []models.InventoryPackage{p, p}},
		"b": {Packages: []models.InventoryPackage{p}},
	}
	res, err := Search("foo", systems, invs, 0, searchNow)
	if err != nil {
		t.Fatal(err)
	}
	v := res.Packages[0].Versions[0]
	if v.Count != 2 || len(v.Hosts) != 2 {
		t.Fatalf("count %d, hosts %+v; want each host once", v.Count, v.Hosts)
	}
}
