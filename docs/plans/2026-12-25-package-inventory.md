# Package Inventory Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Every rpm/dpkg host reports its installed packages (N-E-V-R.A plus
source); the server makes them searchable across the fleet at `/packages` and
`GET /api/packages`, and lists one host's packages on its host page.

**Architecture:** The client collects the inventory only when the package
database fingerprint changes, every 6 hours, or when the server asks, and
publishes it gzipped on `systems.inventory.<host>`. The check-in carries only
the inventory's hash and status. The server stores inventories in their own
bbolt bucket, keeps them in an in-memory index, and asks a host for its
inventory when the check-in hash differs from the stored one. Search is a
linear scan of the index.

**Tech Stack:** Go (client and server are separate modules), NATS, bbolt,
gorilla/mux, vanilla JS pages embedded in the server binary.

**Design:** `docs/plans/2026-12-25-package-inventory-design.md`. Refinements
made while planning (fold them into the design doc in Task 17):

- The check-in also carries `inventory_status` (`ok`, `unsupported`,
  `failed`), so the server never parses error text.
- A host whose latest collection failed keeps its last good inventory in
  search, shown with its age; it appears under "no inventory" only if it has
  never sent one.
- Search only considers hosts in the `systems` bucket, so deleting a host
  needs no change to the in-memory index (the stored inventory is still
  deleted in the same transaction).

**Conventions (read before starting):**

- Every `go`/`make` command runs through flox: `flox activate -- make test`.
  Single-package runs: `cd client && flox activate -- go test ./inventory/ -run TestX -v`.
- The production muc-server runs on this machine (ports 4222/8111). Never
  start a test server on those ports or with Consul registration; see Task 18.
- Comments in this codebase explain *why*, often at length. Match the style;
  do not narrate *what*.
- Commit after every task with a conventional message (`feat:`, `test:`,
  `docs:`). Do not push.
- `client/` module path is `github.com/stahnma/muc/client`; `server/` module
  path is `server`.

---

## Part A: client

### Task 1: Package type and rpm parser

**Files:**
- Create: `client/inventory/inventory.go`
- Create: `client/inventory/rpm.go`
- Test: `client/inventory/rpm_test.go`

**Step 1: Write the failing test**

```go
package inventory

import (
	"reflect"
	"testing"
)

func TestParseRPM(t *testing.T) {
	out := "cronie-anacron\t(none)\t1.5.7\t13.el9\tx86_64\tcronie-1.5.7-13.el9.src.rpm\n" +
		"glibc\t(none)\t2.34\t100.el9\ti686\tglibc-2.34-100.el9.src.rpm\n" +
		"glibc\t(none)\t2.34\t100.el9\tx86_64\tglibc-2.34-100.el9.src.rpm\n" +
		"openssl-libs\t1\t3.0.7\t27.el9\tx86_64\topenssl-3.0.7-27.el9.src.rpm\n" +
		"gpg-pubkey\t(none)\t8483c65d\t5ccc5b19\t(none)\t(none)\n" +
		"\n"

	got, err := parseRPM([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	want := []Package{
		{Name: "cronie-anacron", Epoch: "0", Version: "1.5.7", Release: "13.el9", Arch: "x86_64", Source: "cronie"},
		{Name: "glibc", Epoch: "0", Version: "2.34", Release: "100.el9", Arch: "i686", Source: "glibc"},
		{Name: "glibc", Epoch: "0", Version: "2.34", Release: "100.el9", Arch: "x86_64", Source: "glibc"},
		{Name: "openssl-libs", Epoch: "1", Version: "3.0.7", Release: "27.el9", Arch: "x86_64", Source: "openssl"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseRPM:\n got %+v\nwant %+v", got, want)
	}
}

func TestParseRPMRejectsShortLines(t *testing.T) {
	if _, err := parseRPM([]byte("bash\t(none)\t5.1\n")); err == nil {
		t.Fatal("want an error for a line with too few fields")
	}
}

func TestSourceFromSRPM(t *testing.T) {
	cases := map[string]string{
		"cronie-1.5.7-13.el9.src.rpm":        "cronie",
		"python-rpm-macros-3.9-52.el9.src.rpm": "python-rpm-macros",
		"kernel-5.14.0-427.el9.nosrc.rpm":    "kernel",
		"(none)":                              "",
		"":                                    "",
	}
	for in, want := range cases {
		if got := sourceFromSRPM(in); got != want {
			t.Errorf("sourceFromSRPM(%q) = %q, want %q", in, got, want)
		}
	}
}
```

**Step 2: Run it and watch it fail**

Run: `cd client && flox activate -- go test ./inventory/ -v`
Expected: build failure, `undefined: parseRPM`.

**Step 3: Implement**

`client/inventory/inventory.go`:

```go
// Package inventory lists the system packages installed on this host, so the
// server can answer "which hosts have package X, at which versions?".
//
// It covers rpm and dpkg only. brew, Nix and container images are left for
// later: they are not the system's own packages, and each needs its own idea
// of what a version is.
package inventory

// Package is one installed package, N-E-V-R.A plus the source package it was
// built from. Epoch is always set ("0" when the package has none) so two
// records compare field by field. Release is empty for a dpkg version with no
// Debian revision. Its JSON must stay in step with the server's
// models.InventoryPackage.
type Package struct {
	Name    string `json:"name"`
	Epoch   string `json:"epoch"`
	Version string `json:"version"`
	Release string `json:"release,omitempty"`
	Arch    string `json:"arch"`
	Source  string `json:"source,omitempty"`
}
```

`client/inventory/rpm.go`:

```go
package inventory

import (
	"fmt"
	"strings"
)

// rpmQueryFormat asks for one tab-separated line per package. %{EPOCH} rather
// than %{EPOCHNUM}, which older rpm releases (EL7) do not know; "(none)" is
// mapped to "0" below.
const rpmQueryFormat = `%{NAME}\t%{EPOCH}\t%{VERSION}\t%{RELEASE}\t%{ARCH}\t%{SOURCERPM}\n`

func parseRPM(out []byte) ([]Package, error) {
	var pkgs []Package
	for i, line := range strings.Split(string(out), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 6 {
			return nil, fmt.Errorf("rpm output line %d has %d fields, want 6: %q", i+1, len(f), line)
		}
		// gpg-pubkey "packages" are imported signing keys, not software.
		if f[0] == "gpg-pubkey" {
			continue
		}
		epoch := f[1]
		if epoch == "(none)" || epoch == "" {
			epoch = "0"
		}
		pkgs = append(pkgs, Package{
			Name: f[0], Epoch: epoch, Version: f[2], Release: f[3], Arch: f[4],
			Source: sourceFromSRPM(f[5]),
		})
	}
	return pkgs, nil
}

// sourceFromSRPM turns "cronie-1.5.7-13.el9.src.rpm" into "cronie": strip the
// suffix, then the version and release, which never contain a dash.
func sourceFromSRPM(srpm string) string {
	s, ok := strings.CutSuffix(srpm, ".src.rpm")
	if !ok {
		if s, ok = strings.CutSuffix(srpm, ".nosrc.rpm"); !ok {
			return ""
		}
	}
	for range 2 {
		i := strings.LastIndexByte(s, '-')
		if i <= 0 {
			return ""
		}
		s = s[:i]
	}
	return s
}
```

**Step 4: Run tests, expect PASS.** Same command as Step 2.

**Step 5: Commit**

```bash
git add client/inventory
git commit -m "feat(client): parse installed rpm packages into N-E-V-R.A records"
```

---

### Task 2: dpkg parser

**Files:**
- Create: `client/inventory/dpkg.go`
- Test: `client/inventory/dpkg_test.go`

**Step 1: Write the failing test**

```go
package inventory

import (
	"reflect"
	"testing"
)

func TestParseDpkg(t *testing.T) {
	out := "ii \tanacron\t2.3-36\tamd64\t\n" +
		"ii \tlibssl3\t3.0.11-1~deb12u2\tamd64\topenssl\n" +
		"ii \tlibc6\t2.36-9+deb12u4\ti386\tglibc\n" +
		"ii \tbsdutils\t1:2.38.1-5+deb12u1\tamd64\tutil-linux (2.38.1-5+deb12u1)\n" +
		"ii \ttzdata\t2024a\tall\t\n" +
		"rc \toldthing\t1.0-1\tamd64\t\n" +
		"iU \thalfway\t1.0-1\tamd64\t\n"

	got, err := parseDpkg([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	want := []Package{
		{Name: "anacron", Epoch: "0", Version: "2.3", Release: "36", Arch: "amd64", Source: "anacron"},
		{Name: "libssl3", Epoch: "0", Version: "3.0.11", Release: "1~deb12u2", Arch: "amd64", Source: "openssl"},
		{Name: "libc6", Epoch: "0", Version: "2.36", Release: "9+deb12u4", Arch: "i386", Source: "glibc"},
		{Name: "bsdutils", Epoch: "1", Version: "2.38.1", Release: "5+deb12u1", Arch: "amd64", Source: "util-linux"},
		{Name: "tzdata", Epoch: "0", Version: "2024a", Release: "", Arch: "all", Source: "tzdata"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseDpkg:\n got %+v\nwant %+v", got, want)
	}
}

func TestSplitDebianVersion(t *testing.T) {
	cases := []struct{ in, e, v, r string }{
		{"2.3-36", "0", "2.3", "36"},
		{"1:2.38.1-5+deb12u1", "1", "2.38.1", "5+deb12u1"},
		{"2024a", "0", "2024a", ""},
		{"1.2-3-4", "0", "1.2-3", "4"}, // upstream may contain dashes; revision may not
		{"2:1.0", "2", "1.0", ""},
	}
	for _, c := range cases {
		e, v, r := splitDebianVersion(c.in)
		if e != c.e || v != c.v || r != c.r {
			t.Errorf("splitDebianVersion(%q) = %q %q %q, want %q %q %q", c.in, e, v, r, c.e, c.v, c.r)
		}
	}
}
```

**Step 2: Run, expect FAIL** (`undefined: parseDpkg`).

**Step 3: Implement** `client/inventory/dpkg.go`:

```go
package inventory

import (
	"fmt"
	"strings"
)

// dpkgQueryFormat asks for status, name, version, arch and source per line.
// ${Source} rather than ${source:Package}, which older dpkg releases lack; it
// is empty when the source is named like the package, and may carry a
// "(version)" suffix when the two versions differ.
const dpkgQueryFormat = `${db:Status-Abbrev}\t${Package}\t${Version}\t${Architecture}\t${Source}\n`

func parseDpkg(out []byte) ([]Package, error) {
	var pkgs []Package
	for i, line := range strings.Split(string(out), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 5 {
			return nil, fmt.Errorf("dpkg-query output line %d has %d fields, want 5: %q", i+1, len(f), line)
		}
		// Only "ii" is installed. "rc" is removed with config left behind,
		// and the rest are half-done states; listing any of them would answer
		// "do I have X?" with a yes that is not true.
		if !strings.HasPrefix(f[0], "ii") {
			continue
		}
		source, _, _ := strings.Cut(strings.TrimSpace(f[4]), " ")
		if source == "" {
			source = f[1]
		}
		e, v, r := splitDebianVersion(f[2])
		pkgs = append(pkgs, Package{Name: f[1], Epoch: e, Version: v, Release: r, Arch: f[3], Source: source})
	}
	return pkgs, nil
}

// splitDebianVersion splits [epoch:]upstream[-revision]. The epoch ends at the
// first colon; the revision starts after the last dash, since upstream
// versions may contain dashes but revisions may not.
func splitDebianVersion(s string) (epoch, version, release string) {
	epoch = "0"
	if e, rest, ok := strings.Cut(s, ":"); ok {
		epoch, s = e, rest
	}
	if i := strings.LastIndexByte(s, '-'); i >= 0 {
		return epoch, s[:i], s[i+1:]
	}
	return epoch, s, ""
}
```

**Step 4: Run, expect PASS.**

**Step 5: Commit** — `feat(client): parse installed dpkg packages, dropping removed ones`

---

### Task 3: Hash and wire encoding

**Files:**
- Modify: `client/inventory/inventory.go`
- Test: `client/inventory/inventory_test.go`

**Step 1: Write the failing test**

```go
package inventory

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"testing"
)

var sample = []Package{
	{Name: "bash", Epoch: "0", Version: "5.1.8", Release: "9.el9", Arch: "x86_64", Source: "bash"},
	{Name: "glibc", Epoch: "0", Version: "2.34", Release: "100.el9", Arch: "x86_64", Source: "glibc"},
	{Name: "glibc", Epoch: "0", Version: "2.34", Release: "100.el9", Arch: "i686", Source: "glibc"},
}

func TestHashIgnoresOrder(t *testing.T) {
	reversed := []Package{sample[2], sample[1], sample[0]}
	if Hash(sample) != Hash(reversed) {
		t.Fatal("hash depends on input order")
	}
}

func TestHashChangesWithAnyField(t *testing.T) {
	changed := append([]Package(nil), sample...)
	changed[0].Release = "10.el9"
	if Hash(sample) == Hash(changed) {
		t.Fatal("hash ignored a release change")
	}
}

func TestEncodeRoundTrips(t *testing.T) {
	inv := New("web1", "rpm", sample)
	data, err := Encode(inv)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(zr)
	var back Inventory
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.Hash != inv.Hash || len(back.Packages) != 3 || back.Packages[0].Name != "bash" {
		t.Fatalf("round trip lost data: %+v", back)
	}
	// New sorts, so the i686 glibc comes before x86_64.
	if back.Packages[1].Arch != "i686" {
		t.Fatalf("packages not sorted: %+v", back.Packages)
	}
}
```

**Step 2: Run, expect FAIL.**

**Step 3: Implement** — append to `client/inventory/inventory.go`:

```go
import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// MaxEncodedBytes is the largest gzipped inventory the client will publish.
// The embedded NATS server allows 1 MB per message and an external one may
// allow less; staying under it means an oversized host reports an error
// instead of losing the message silently.
const MaxEncodedBytes = 900 * 1024

// Inventory is what the client publishes. Its JSON must stay in step with the
// server's models.Inventory.
type Inventory struct {
	Hostname    string    `json:"hostname"`
	Manager     string    `json:"manager"` // rpm or dpkg
	CollectedAt string    `json:"collected_at"`
	Hash        string    `json:"hash"`
	Packages    []Package `json:"packages"`
}

// New sorts pkgs (name, then arch, then the rest) and stamps the hash.
func New(hostname, manager string, pkgs []Package) Inventory {
	pkgs = slices.Clone(pkgs)
	slices.SortFunc(pkgs, func(a, b Package) int { return strings.Compare(line(a), line(b)) })
	return Inventory{
		Hostname:    hostname,
		Manager:     manager,
		CollectedAt: time.Now().UTC().Format(time.RFC3339),
		Hash:        Hash(pkgs),
		Packages:    pkgs,
	}
}

func line(p Package) string {
	return strings.Join([]string{p.Name, p.Arch, p.Epoch, p.Version, p.Release, p.Source}, "\t")
}

// Hash identifies a package set regardless of order. The check-in carries
// it, so the server can tell whether its stored copy is current without the
// list itself travelling every five minutes.
func Hash(pkgs []Package) string {
	lines := make([]string, len(pkgs))
	for i, p := range pkgs {
		lines[i] = line(p)
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// Encode gzips the inventory's JSON, refusing anything over MaxEncodedBytes.
func Encode(inv Inventory) ([]byte, error) {
	raw, err := json.Marshal(inv)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > MaxEncodedBytes {
		return nil, fmt.Errorf("inventory of %d packages is %d bytes compressed, over the %d-byte limit",
			len(inv.Packages), buf.Len(), MaxEncodedBytes)
	}
	return buf.Bytes(), nil
}
```

**Step 4: Run, expect PASS.**

**Step 5: Commit** — `feat(client): hash and gzip a package inventory for the wire`

---

### Task 4: Collect from the host's package manager

**Files:**
- Create: `client/inventory/collect.go`
- Test: `client/inventory/collect_test.go`

Manager choice mirrors how `client/updates` detects managers (`/usr/bin/apt`,
`/usr/bin/dnf`, `/usr/bin/yum`, `/usr/bin/zypper`): dpkg on apt hosts, rpm on
dnf/yum/zypper hosts, otherwise unsupported. apt is checked first because a
Debian host may have rpm installed with an empty database.

**Step 1: Write the failing test**

```go
package inventory

import (
	"errors"
	"testing"
)

func fakeEnv(present ...string) Env {
	have := map[string]bool{}
	for _, p := range present {
		have[p] = true
	}
	return Env{
		Exists: func(p string) bool { return have[p] },
		Run: func(name string, args ...string) ([]byte, error) {
			switch name {
			case "/usr/bin/rpm":
				return []byte("bash\t(none)\t5.1\t1.el9\tx86_64\tbash-5.1-1.el9.src.rpm\n"), nil
			case "/usr/bin/dpkg-query":
				return []byte("ii \tbash\t5.2-1\tamd64\t\n"), nil
			}
			return nil, errors.New("unexpected command " + name)
		},
	}
}

func TestCollectPicksManager(t *testing.T) {
	cases := []struct {
		present []string
		manager string
		status  string
	}{
		{[]string{"/usr/bin/apt", "/usr/bin/dpkg-query", "/usr/bin/rpm"}, "dpkg", StatusOK},
		{[]string{"/usr/bin/dnf", "/usr/bin/rpm"}, "rpm", StatusOK},
		{[]string{"/usr/bin/zypper", "/usr/bin/rpm"}, "rpm", StatusOK},
		{[]string{"/usr/bin/rpm"}, "", StatusUnsupported}, // rpm alone is not the system's manager
		{nil, "", StatusUnsupported},
	}
	for _, c := range cases {
		res := Collect(fakeEnv(c.present...))
		if res.Status != c.status || res.Manager != c.manager {
			t.Errorf("present %v: got status %q manager %q, want %q %q",
				c.present, res.Status, res.Manager, c.status, c.manager)
		}
		if c.status == StatusOK && len(res.Packages) != 1 {
			t.Errorf("present %v: got %d packages", c.present, len(res.Packages))
		}
	}
}

func TestCollectReportsFailure(t *testing.T) {
	env := fakeEnv("/usr/bin/dnf", "/usr/bin/rpm")
	env.Run = func(string, ...string) ([]byte, error) { return nil, errors.New("rpmdb locked") }
	res := Collect(env)
	if res.Status != StatusFailed || res.Err == "" || res.Packages != nil {
		t.Fatalf("got %+v, want a failure with no packages", res)
	}
}
```

**Step 2: Run, expect FAIL.**

**Step 3: Implement** `client/inventory/collect.go`:

```go
package inventory

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// Statuses reported in the check-in's inventory_status.
const (
	StatusOK          = "ok"
	StatusUnsupported = "unsupported"
	StatusFailed      = "failed"
)

// queryTimeout bounds one rpm/dpkg query. A full listing takes about a second;
// a minute means the database is locked or the host is in trouble.
const queryTimeout = time.Minute

// Env is how Collect reaches the host, so tests can fake it.
type Env struct {
	Exists func(path string) bool
	Run    func(name string, args ...string) ([]byte, error)
}

// HostEnv is the real host.
func HostEnv() Env {
	return Env{
		Exists: func(p string) bool { _, err := os.Stat(p); return err == nil },
		Run: func(name string, args ...string) ([]byte, error) {
			ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Env = append(os.Environ(), "LC_ALL=C")
			return cmd.Output()
		},
	}
}

// Result is one collection attempt. Packages is nil unless Status is ok: a
// partial list would answer "is X installed?" with a false no.
type Result struct {
	Status   string
	Manager  string
	Packages []Package
	Err      string
}

func Collect(env Env) Result {
	switch {
	case env.Exists("/usr/bin/apt") && env.Exists("/usr/bin/dpkg-query"):
		return run(env, "dpkg", parseDpkg, "/usr/bin/dpkg-query", "-W", "-f="+dpkgQueryFormat)
	case env.Exists("/usr/bin/rpm") &&
		(env.Exists("/usr/bin/dnf") || env.Exists("/usr/bin/yum") || env.Exists("/usr/bin/zypper")):
		return run(env, "rpm", parseRPM, "/usr/bin/rpm", "-qa", "--qf", rpmQueryFormat)
	default:
		return Result{Status: StatusUnsupported, Err: "no rpm or dpkg package manager on this host"}
	}
}

func run(env Env, manager string, parse func([]byte) ([]Package, error), name string, args ...string) Result {
	out, err := env.Run(name, args...)
	if err != nil {
		return Result{Status: StatusFailed, Manager: manager, Err: fmt.Sprintf("%s: %v", name, err)}
	}
	pkgs, err := parse(out)
	if err != nil {
		return Result{Status: StatusFailed, Manager: manager, Err: err.Error()}
	}
	if len(pkgs) == 0 {
		return Result{Status: StatusFailed, Manager: manager, Err: name + " listed no packages"}
	}
	return Result{Status: StatusOK, Manager: manager, Packages: pkgs}
}
```

Check: `/usr/bin/apt` path matches `client/updates/updates_apt.go:13`; the
rpm-family paths match `updates_dnf.go`, `updates_yum.go:25`,
`updates_zypper.go:43`. If `dnfPath` there is not `/usr/bin/dnf`, use its value.

**Step 4: Run, expect PASS.**

**Step 5: Commit** — `feat(client): collect the inventory from the host's own package manager`

---

### Task 5: Publisher — when to collect, when to publish

**Files:**
- Create: `client/inventorypub.go` (package `main`)
- Test: `client/inventorypub_test.go`

The publisher holds the last collection and decides, on each check, whether to
collect again. It is called from the main loop's `check()` before the check-in
is built, and from the command listener (Task 6), so it is mutex-guarded.

Rules:
- collect when **forced** (server asked), when **never collected**, when the
  last attempt is **≥ 6h old**, or when the package **DB fingerprint differs**
  from the one at the last attempt;
- publish after a successful collection unless the only trigger was a
  fingerprint change and the hash is unchanged (our own rpm reads);
- the check-in reports the hash of the **last published** inventory, so a
  failed publish shows up on the server as a mismatch and gets re-requested.

**Step 1: Write the failing test**

```go
package main

import (
	"errors"
	"testing"
	"time"

	"github.com/stahnma/muc/client/inventory"
)

type pubHarness struct {
	now       time.Time
	collects  int
	published []string // hashes
	result    inventory.Result
	pubErr    error
}

func newHarness() (*pubHarness, *inventoryPublisher) {
	h := &pubHarness{now: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)}
	h.result = inventory.Result{Status: inventory.StatusOK, Manager: "rpm",
		Packages: []inventory.Package{{Name: "bash", Epoch: "0", Version: "5.1", Release: "1", Arch: "x86_64"}}}
	p := &inventoryPublisher{
		hostname: "web1",
		now:      func() time.Time { return h.now },
		collect:  func() inventory.Result { h.collects++; return h.result },
		publish: func(subject string, data []byte) error {
			if subject != "systems.inventory.web1" {
				panic(subject)
			}
			if h.pubErr != nil {
				return h.pubErr
			}
			h.published = append(h.published, "x")
			return nil
		},
	}
	return h, p
}

func TestPublisherCollectsOnceThenWaits(t *testing.T) {
	h, p := newHarness()
	p.refresh("fp1", true, false)
	p.refresh("fp1", true, false)
	if h.collects != 1 || len(h.published) != 1 {
		t.Fatalf("collects=%d published=%d, want 1 and 1", h.collects, len(h.published))
	}
	if r := p.report(); r.Status != inventory.StatusOK || r.Hash == "" || r.CollectedAt == "" {
		t.Fatalf("report %+v", r)
	}
}

func TestPublisherRecollectsOnFingerprintChangeButSkipsSameHash(t *testing.T) {
	h, p := newHarness()
	p.refresh("fp1", true, false)
	p.refresh("fp2", true, false) // our own read touched the db; same packages
	if h.collects != 2 || len(h.published) != 1 {
		t.Fatalf("collects=%d published=%d, want 2 and 1", h.collects, len(h.published))
	}
	h.result.Packages[0].Release = "2"
	p.refresh("fp3", true, false)
	if len(h.published) != 2 {
		t.Fatalf("changed packages not published")
	}
}

func TestPublisherFloorAndForce(t *testing.T) {
	h, p := newHarness()
	p.refresh("fp1", true, false)
	h.now = h.now.Add(inventoryFloor)
	p.refresh("fp1", true, false)
	p.refresh("fp1", true, true)
	if h.collects != 3 || len(h.published) != 3 {
		t.Fatalf("collects=%d published=%d, want 3 and 3", h.collects, len(h.published))
	}
}

func TestPublisherFailedPublishKeepsOldHash(t *testing.T) {
	h, p := newHarness()
	h.pubErr = errors.New("nats down")
	p.refresh("fp1", true, false)
	if r := p.report(); r.Hash != "" {
		t.Fatalf("reported hash %q for an inventory that never left", r.Hash)
	}
}

func TestPublisherReportsFailure(t *testing.T) {
	h, p := newHarness()
	p.refresh("fp1", true, false)
	good := p.report().Hash
	h.result = inventory.Result{Status: inventory.StatusFailed, Err: "rpmdb locked"}
	p.refresh("fp2", true, false)
	r := p.report()
	if r.Status != inventory.StatusFailed || r.Error != "rpmdb locked" || r.Hash != good {
		t.Fatalf("report %+v; want failed, the error, and the last good hash", r)
	}
}
```

**Step 2: Run, expect FAIL** — `cd client && flox activate -- go test . -run TestPublisher -v`.

**Step 3: Implement** `client/inventorypub.go`:

```go
package main

import (
	"log/slog"
	"sync"
	"time"

	"github.com/stahnma/muc/client/inventory"
)

// inventoryFloor is the longest the client goes without re-listing its
// packages. Database changes trigger a re-list on their own; this catches
// anything the fingerprint misses, and a server that lost its copy.
const inventoryFloor = 6 * time.Hour

const inventorySubjectPrefix = "systems.inventory."

// inventoryReport is what the check-in says about the inventory.
type inventoryReport struct {
	Hash        string
	CollectedAt string
	Status      string
	Error       string
}

type inventoryPublisher struct {
	hostname string
	now      func() time.Time
	collect  func() inventory.Result
	publish  func(subject string, data []byte) error

	mu            sync.Mutex
	attempted     bool
	lastAttempt   time.Time
	lastFP        string
	lastStatus    string
	lastErr       string
	publishedHash string
	publishedAt   string
}

// refresh collects and publishes if the rules above say so. fp/haveFP are
// the package database fingerprint the caller just took.
func (p *inventoryPublisher) refresh(fp string, haveFP, forced bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.now()
	dbChanged := haveFP && fp != p.lastFP
	due := !p.attempted || now.Sub(p.lastAttempt) >= inventoryFloor
	if !forced && !due && !dbChanged {
		return
	}
	p.attempted, p.lastAttempt, p.lastFP = true, now, fp

	res := p.collect()
	p.lastStatus, p.lastErr = res.Status, res.Err
	if res.Status != inventory.StatusOK {
		if res.Status == inventory.StatusFailed {
			slog.Error("Could not list installed packages", "error", res.Err)
		}
		return
	}

	inv := inventory.New(p.hostname, res.Manager, res.Packages)
	if !forced && !due && inv.Hash == p.publishedHash {
		slog.Debug("Package database touched but the package set is unchanged")
		return
	}

	data, err := inventory.Encode(inv)
	if err != nil {
		p.lastStatus, p.lastErr = inventory.StatusFailed, err.Error()
		slog.Error("Cannot publish the package inventory", "error", err)
		return
	}
	if err := p.publish(inventorySubjectPrefix+p.hostname, data); err != nil {
		slog.Error("Failed to publish the package inventory", "error", err)
		return
	}
	p.publishedHash, p.publishedAt = inv.Hash, inv.CollectedAt
	slog.Info("Published package inventory", "packages", len(inv.Packages), "bytes", len(data))
}

func (p *inventoryPublisher) report() inventoryReport {
	p.mu.Lock()
	defer p.mu.Unlock()
	return inventoryReport{Hash: p.publishedHash, CollectedAt: p.publishedAt, Status: p.lastStatus, Error: p.lastErr}
}
```

**Step 4: Run, expect PASS.**

**Step 5: Commit** — `feat(client): decide when to re-list and publish the package inventory`

---

### Task 6: Wire into the check-in, and listen for inventory requests

**Files:**
- Modify: `client/main.go` (`System` struct :41-88; `sendSystemUpdate` :198; `check` :517-523; listener setup :462-485)
- Create: `client/remoteinventory.go`
- Test: `client/remoteinventory_test.go`

**Step 1: Write the failing test** for the listener's rate limit, modelled
on `client/remotecheckin_test.go` (read it first and reuse its helpers):

```go
func TestInventoryListenerRateLimits(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	var forced int
	l := &inventoryListener{
		hostname:    "web1",
		now:         func() time.Time { return now },
		minInterval: time.Minute,
		refresh:     func() { forced++ },
	}
	if ack := l.decide(inventoryRequest{ID: "a"}); !ack.Accepted {
		t.Fatalf("first request refused: %+v", ack)
	}
	if ack := l.decide(inventoryRequest{ID: "b"}); ack.Accepted || ack.Reason == "" {
		t.Fatalf("second request within a minute accepted: %+v", ack)
	}
	now = now.Add(time.Minute)
	if ack := l.decide(inventoryRequest{ID: "c"}); !ack.Accepted {
		t.Fatalf("request after the interval refused: %+v", ack)
	}
	// decide starts the refresh on a goroutine; give it a moment.
	time.Sleep(50 * time.Millisecond)
	if forced != 2 {
		t.Fatalf("refresh ran %d times, want 2", forced)
	}
}
```

(`forced` is read after a sleep; if the race detector complains, use an
`atomic.Int32`.)

**Step 2: Run, expect FAIL.**

**Step 3: Implement**

`client/remoteinventory.go` — same shape as `remotecheckin.go`
(`checkInRequest`/`checkInAck`/`decide`/`reply`; reuse `newRunID` and
`ceilSeconds`). Differences:

- subject prefix `systems.commands.inventory.`;
- `minInventoryInterval = time.Minute`;
- on accept, `go l.refresh()` instead of signalling the main loop: the
  listing must not wait for a check-in and must not block the NATS callback.
- types `inventoryRequest{ID, RequestedAt, RequestedBy}` and
  `inventoryAck{ID, Hostname, Accepted, Reason}`.

`client/main.go`:

1. Add to `System` after `BenchmarkSupported`:

```go
	// Inventory* describe the package inventory, which travels on its own
	// subject: the list is a few hundred KB, and this record goes out every
	// five minutes. The hash is of the last inventory actually published, so
	// a server holding a different one knows to ask. Status is ok,
	// unsupported or failed.
	InventoryHash        string `json:"inventory_hash,omitempty"`
	InventoryCollectedAt string `json:"inventory_collected_at,omitempty"`
	InventoryStatus      string `json:"inventory_status,omitempty"`
	InventoryError       string `json:"inventory_error,omitempty"`
```

2. Change `sendSystemUpdate(nc *nats.Conn, caps capabilities)` to take an
   extra `inv inventoryReport` and set the four fields right after
   `collectSystemData` returns. Update every caller (`grep -n sendSystemUpdate client/`).

3. After the benchmark listener block, build the publisher and listener:

```go
	inv := &inventoryPublisher{
		hostname: hostname,
		now:      time.Now,
		collect:  func() inventory.Result { return inventory.Collect(inventory.HostEnv()) },
		publish: func(subject string, data []byte) error {
			if err := nc.Publish(subject, data); err != nil {
				return err
			}
			return nc.FlushTimeout(5 * time.Second)
		},
	}
	if hostErr != nil {
		slog.Error("Hostname is unknown; not listening for inventory requests", "error", hostErr)
	} else if err := startInventoryListener(nc, hostname, func() {
		fp, ok := packageDBFingerprint(packageDBFiles)
		inv.refresh(fp, ok, true)
	}); err != nil {
		slog.Error("Cannot listen for inventory requests", "error", err)
	}
```

4. In `check()`, after `lastDB, haveDB = packageDBFingerprint(...)`:

```go
		inv.refresh(lastDB, haveDB, false)
		sendSystemUpdate(nc, caps, inv.report())
```

   Publishing the inventory before the check-in means the server normally
   has the new inventory by the time the check-in's hash arrives, so it does
   not ask for it again.

**Step 4: Run** `flox activate -- make test` and `flox activate -- make build`. Expect PASS.

**Step 5: Commit** — `feat(client): publish the package inventory and answer requests for it`

---

## Part B: server

### Task 7: Models

**Files:**
- Create: `server/models/inventory.go`
- Modify: `server/models/models.go` (System struct, after `Benchmark`)
- Test: `server/models/inventory_test.go`

**Step 1: Failing test**

```go
func TestEVR(t *testing.T) {
	cases := []struct {
		p    InventoryPackage
		want string
	}{
		{InventoryPackage{Epoch: "0", Version: "1.5.7", Release: "13.el9"}, "0:1.5.7-13.el9"},
		{InventoryPackage{Epoch: "1", Version: "2.38.1", Release: "5+deb12u1"}, "1:2.38.1-5+deb12u1"},
		{InventoryPackage{Epoch: "0", Version: "2024a"}, "0:2024a"},
		{InventoryPackage{Version: "3"}, "0:3"},
	}
	for _, c := range cases {
		if got := c.p.EVR(); got != c.want {
			t.Errorf("EVR(%+v) = %q, want %q", c.p, got, c.want)
		}
	}
}
```

**Step 2: Run** `cd server && flox activate -- go test ./models/ -run TestEVR -v`, expect FAIL.

**Step 3: Implement** `server/models/inventory.go`:

```go
package models

// Inventory is one host's installed system packages, as its client last
// published them. It is stored apart from System: System is rewritten and
// pushed to every browser on every check-in, and this is a few hundred KB
// that changes a few times a week. Its JSON must stay in step with the
// client's inventory.Inventory.
type Inventory struct {
	Hostname    string             `json:"hostname"`
	Manager     string             `json:"manager"`
	CollectedAt string             `json:"collected_at"`
	Hash        string             `json:"hash"`
	Packages    []InventoryPackage `json:"packages"`
}

// InventoryPackage is one installed package, N-E-V-R.A plus its source
// package. Epoch is "0" when the package has none.
type InventoryPackage struct {
	Name    string `json:"name"`
	Epoch   string `json:"epoch"`
	Version string `json:"version"`
	Release string `json:"release,omitempty"`
	Arch    string `json:"arch"`
	Source  string `json:"source,omitempty"`
}

// EVR is epoch:version-release, the form search results show. The epoch is
// always written so two versions that differ only in it do not look alike.
func (p InventoryPackage) EVR() string {
	e := p.Epoch
	if e == "" {
		e = "0"
	}
	if p.Release == "" {
		return e + ":" + p.Version
	}
	return e + ":" + p.Version + "-" + p.Release
}

// Inventory statuses a client reports in its check-in.
const (
	InventoryStatusOK          = "ok"
	InventoryStatusUnsupported = "unsupported"
	InventoryStatusFailed      = "failed"
)
```

Add to `System` (`models.go`, after `Benchmark`), the same four fields as the
client's (Task 6), with a comment saying they mirror the client and that a
client from before inventories leaves them empty.

**Step 4: Run, expect PASS.**

**Step 5: Commit** — `feat(server): model a host's package inventory`

---

### Task 8: Storage

**Files:**
- Create: `server/storage/inventory.go`
- Modify: `server/storage/bbolt.go` (`DeleteSystem`, before `removeHostFromGroups`)
- Test: `server/storage/inventory_test.go`

Not added to the `Storage` interface: only `main.go` (load at startup) and
the NATS handler (save) use it, and adding it would mean stubbing it into
every fake store. The NATS package declares its own one-method interface.

**Step 1: Failing test** (see `server/storage/groups_test.go` for how tests
open a temporary database; reuse that helper):

```go
func TestInventoryRoundTripAndDelete(t *testing.T) {
	s := newTestStore(t) // use the helper groups_test.go uses
	if err := s.SaveSystem("web1", models.System{Hostname: "web1"}); err != nil {
		t.Fatal(err)
	}
	inv := models.Inventory{Hostname: "web1", Manager: "rpm", Hash: "abc",
		Packages: []models.InventoryPackage{{Name: "bash", Epoch: "0", Version: "5.1", Arch: "x86_64"}}}
	if err := s.SaveInventory(inv); err != nil {
		t.Fatal(err)
	}
	all, err := s.GetAllInventories()
	if err != nil || len(all) != 1 || all["web1"].Hash != "abc" {
		t.Fatalf("GetAllInventories = %+v, %v", all, err)
	}
	if err := s.DeleteSystem("web1"); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.GetAllInventories(); len(all) != 0 {
		t.Fatalf("inventory survived its host: %+v", all)
	}
}
```

**Step 2: Run, expect FAIL.**

**Step 3: Implement** `server/storage/inventory.go`:

```go
package storage

import (
	"encoding/json"
	"log/slog"
	"server/models"

	bolt "go.etcd.io/bbolt"
)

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
// record that will not decode is logged and skipped, as GetAllSystems does.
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
```

In `DeleteSystem`, before `return removeHostFromGroups(tx, hostname)`:

```go
		// Its inventory goes with it: a deleted host must not keep turning up
		// in package searches.
		if err := deleteInventory(tx, hostname); err != nil {
			return err
		}
```

**Step 4: Run** `cd server && flox activate -- go test ./storage/ -v`, expect PASS.

**Step 5: Commit** — `feat(server): store package inventories, and drop them with their host`

---

### Task 9: In-memory index

**Files:**
- Create: `server/inventory/index.go`
- Test: `server/inventory/index_test.go`

**Step 1: Failing test**

```go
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
	snap := idx.Snapshot()
	idx.Put(models.Inventory{Hostname: "c"})
	if len(snap) != 2 {
		t.Fatalf("snapshot changed under a later Put: %d entries", len(snap))
	}
}
```

**Step 2: Run, expect FAIL.**

**Step 3: Implement**

```go
// Package inventory holds every host's package inventory in memory and
// searches it. A fleet of a few hundred hosts with a few thousand packages
// each is well under a million records: a linear scan answers in
// milliseconds, so there is no index beyond the map.
package inventory

import (
	"maps"
	"server/models"
	"sync"
)

// Index is safe for concurrent use. Stored inventories are never modified
// after Put, so a snapshot can share them.
type Index struct {
	mu   sync.RWMutex
	byHost map[string]models.Inventory
}

func NewIndex(initial map[string]models.Inventory) *Index {
	if initial == nil {
		initial = map[string]models.Inventory{}
	}
	return &Index{byHost: initial}
}

func (x *Index) Put(inv models.Inventory) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.byHost[inv.Hostname] = inv
}

func (x *Index) Get(hostname string) (models.Inventory, bool) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	inv, ok := x.byHost[hostname]
	return inv, ok
}

func (x *Index) Hash(hostname string) (string, bool) {
	inv, ok := x.Get(hostname)
	return inv.Hash, ok
}

func (x *Index) Snapshot() map[string]models.Inventory {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return maps.Clone(x.byHost)
}
```

**Step 4: Run, expect PASS.** **Step 5: Commit** — `feat(server): keep package inventories in memory`

---

### Task 10: Host state classification

**Files:**
- Create: `server/inventory/state.go`
- Test: `server/inventory/state_test.go`

One function decides what the dashboard, the API's `no_inventory` list, and
the metric say about a host's inventory, so the three cannot disagree.

States: `current`, `stale` (stored, older than `StaleAfter` = 12h, twice the
client's floor), and for hosts with nothing stored: `unsupported`, `failed`,
`pending` (client reports a hash; the inventory has not arrived), and
`not_reported` (client too old to report one).

**Step 1: Failing test** — table test over `Classify(system, inv, have, now)`
covering each state; include a host with status `failed` *and* a stored
inventory, which must classify as `current`/`stale` (it stays searchable),
and a `failed` host with nothing stored, which classifies as `failed` with the
client's error as the detail.

**Step 3: Implement**

```go
package inventory

import (
	"server/models"
	"time"
)

// StaleAfter is when a stored inventory is shown as old: twice the client's
// six-hour floor, so one missed refresh is not enough.
const StaleAfter = 12 * time.Hour

const (
	StateCurrent     = "current"
	StateStale       = "stale"
	StateUnsupported = "unsupported"
	StateFailed      = "failed"
	StatePending     = "pending"
	StateNotReported = "not_reported"
)

// Classify says what is known about one host's inventory. detail is a
// sentence for the states where the host has nothing searchable.
func Classify(sys models.System, inv models.Inventory, have bool, now time.Time) (state, detail string) {
	if have {
		t, err := time.Parse(time.RFC3339, inv.CollectedAt)
		if err == nil && now.Sub(t) > StaleAfter {
			return StateStale, ""
		}
		return StateCurrent, ""
	}
	switch {
	case sys.InventoryStatus == models.InventoryStatusUnsupported:
		return StateUnsupported, "no rpm or dpkg package manager"
	case sys.InventoryStatus == models.InventoryStatusFailed:
		return StateFailed, sys.InventoryError
	case sys.InventoryHash != "":
		return StatePending, "inventory not received yet"
	default:
		return StateNotReported, "client " + sys.ClientVersion + " does not report packages"
	}
}
```

**Step 4/5:** Run, PASS, commit — `feat(server): classify what is known about a host's inventory`

---

### Task 11: Search

**Files:**
- Create: `server/inventory/search.go`
- Test: `server/inventory/search_test.go`

**Step 1: Failing tests.** Build a fixture of three systems and their
inventories and assert, each as its own test:

1. `anacron` matches `cronie-anacron` (substring) and `anacron` exactly.
2. Matching is case-insensitive (`AnaCron`).
3. A query matches on source: `cronie` returns `cronie-anacron` (source `cronie`).
4. `anacron*` is a glob anchored to the whole name: matches `anacron`, not
   `cronie-anacron`; `*anacron` matches both.
5. Two hosts on the same EVR+arch collapse into one version row with
   `count: 2`; `glibc.i686` and `glibc.x86_64` are separate rows.
6. `pending_update` is filled from `System.PendingUpdates`, whose names are
   `name.arch` on dnf (`cronie-anacron.x86_64`) and bare on apt.
7. A system missing from the snapshot shows in `NoInventory` with its state
   and detail; a host present in the snapshot but absent from `systems`
   (deleted) appears nowhere.
8. With `limit: 1` and two matching names, one package comes back and
   `Truncated` is true.
9. Version rows sort naturally: `1.10` after `1.9`.
10. An empty or whitespace query returns an error.

**Step 3: Implement**

```go
package inventory

import (
	"errors"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"server/models"
)

// DefaultLimit caps the package names one search returns, so a query like
// "lib" stays readable. Truncated says more matched.
const DefaultLimit = 200

type Result struct {
	Query       string        `json:"query"`
	Packages    []PackageHit  `json:"packages"`
	NoInventory []HostState   `json:"no_inventory"`
	Truncated   bool          `json:"truncated"`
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

// Search matches query against every package name and source name in the
// hosts given. systems is the set to search (already narrowed by group); an
// inventory for a host not in it is ignored.
func Search(query string, systems []models.System, invs map[string]models.Inventory, limit int, now time.Time) (Result, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return Result{}, ErrEmptyQuery
	}
	if limit <= 0 {
		limit = DefaultLimit
	}
	match := matcher(q)

	res := Result{Query: query, Packages: []PackageHit{}, NoInventory: []HostState{}}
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
			if !match(p.Name) && !(p.Source != "" && match(p.Source)) {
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
			v.Count++
			v.Hosts = append(v.Hosts, HostHit{
				Hostname: sys.Hostname, OS: sys.OS, CollectedAt: inv.CollectedAt,
				Stale:         state == StateStale,
				PendingUpdate: pendingFor(pending, p),
			})
		}
	}

	keys := make([]key, 0, len(hits))
	for k := range hits {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b key) int { return strings.Compare(a.name, b.name) })
	if len(keys) > limit {
		keys, res.Truncated = keys[:limit], true
	}
	for _, k := range keys {
		hit := PackageHit{Name: k.name, Source: k.source}
		for _, v := range hits[k] {
			slices.SortFunc(v.Hosts, func(a, b HostHit) int { return strings.Compare(a.Hostname, b.Hostname) })
			hit.Versions = append(hit.Versions, *v)
		}
		slices.SortFunc(hit.Versions, func(a, b VersionHit) int {
			if c := naturalCompare(a.EVR, b.EVR); c != 0 {
				return c
			}
			return strings.Compare(a.Arch, b.Arch)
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
		ra, rb := rune(a[0]), rune(b[0])
		if unicode.IsDigit(ra) && unicode.IsDigit(rb) {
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
		if ra != rb {
			return int(ra) - int(rb)
		}
		a, b = a[1:], b[1:]
	}
	return len(a) - len(b)
}

func digitRun(s string) (run, rest string) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i], s[i:]
}
```

**Step 4: Run** `cd server && flox activate -- go test ./inventory/ -v`, expect PASS.

**Step 5: Commit** — `feat(server): search package inventories by name or source`

---

### Task 12: NATS — receive inventories, ask for missing ones

**Files:**
- Create: `server/nats/inventory.go`
- Modify: `server/nats/subscriber.go` (`StartSubscriber`, `checkInHandler`)
- Modify: `server/nats/subscriber_test.go` (calls to `checkInHandler(store)` → `checkInHandler(store, nil)`)
- Test: `server/nats/inventory_test.go`

**Step 1: Failing tests**

1. `inventoryHandler` given a gzipped `models.Inventory` on
   `systems.inventory.web1` saves it to a fake saver and the index, taking
   the hostname from the subject even when the payload says otherwise.
2. It drops non-gzip data, undecodable JSON, and a payload that decompresses
   past `maxInventoryBytes`, leaving the index unchanged.
3. `inventoryAsker.observe`: given a check-in with status `ok` and a hash
   differing from the index (or nothing stored), it calls `send(hostname)`
   once; a second check-in within 10 minutes does not; one after 10 minutes
   does; a matching hash, an empty hash, or status `unsupported` never does.
   Inject `now` and a `send` that records calls (synchronously in tests).

**Step 3: Implement** `server/nats/inventory.go`:

```go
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
	inventorySubject              = "systems.inventory.>"
	inventorySubjectPrefix        = "systems.inventory."
	inventoryCommandSubjectPrefix = "systems.commands.inventory."

	// maxInventoryBytes bounds a decompressed inventory. A host with 10,000
	// packages is about 1 MB of JSON; this leaves room and stops a small
	// gzip message from expanding into all of the server's memory.
	maxInventoryBytes = 32 << 20

	// inventoryAskInterval is the least time between two requests to one
	// host, so a client that keeps failing cannot turn every check-in into
	// a request.
	inventoryAskInterval = 10 * time.Minute
)

// InventorySaver is the storage the handler needs. BboltStorage has it.
type InventorySaver interface {
	SaveInventory(models.Inventory) error
}

func inventoryHandler(store InventorySaver, idx *inventory.Index) nats.MsgHandler {
	return func(m *nats.Msg) {
		metrics.NATSMessagesReceived.WithLabelValues(inventorySubject).Inc()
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
// copy is missing or out of date.
type inventoryAsker struct {
	idx  *inventory.Index
	now  func() time.Time
	send func(hostname string)

	mu   sync.Mutex
	last map[string]time.Time
}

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
	req, _ := json.Marshal(struct {
		ID          string `json:"id"`
		RequestedAt string `json:"requested_at"`
	}{newRequestID(), time.Now().UTC().Format(time.RFC3339)})
	msg, err := c.nc.Request(inventoryCommandSubjectPrefix+hostname, req, requestTimeout)
	switch {
	case errors.Is(err, nats.ErrNoResponders):
		return models.ErrHostNotListening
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
```

`subscriber.go`:

- `StartSubscriber(store storage.Storage, runs *runlog.Store, invStore InventorySaver, idx *inventory.Index) error`.
  Build the asker with `send` running `c.RequestInventory` on a goroutine and
  logging the error at Warn, then pass `asker.observe` to `checkInHandler`.
  Subscribe `inventorySubject` to `inventoryHandler(invStore, idx)` in the same
  style as the other subscriptions.
- `checkInHandler(store storage.Storage, afterSave func(models.System))`:
  call `afterSave(system)` after a successful `SaveSystem` when it is non-nil.
  Update the existing tests to pass `nil`.

**Step 4: Run** `cd server && flox activate -- go test ./nats/ -v`, expect PASS.

**Step 5: Commit** — `feat(server): receive package inventories and ask for missing ones`

---

### Task 13: API handlers and wiring

**Files:**
- Create: `server/api/packages.go`
- Test: `server/api/packages_test.go` (reuse `fakeStorage` from `routes_test.go`)
- Modify: `server/web/server.go` (`StartWebServer` signature and routes)
- Modify: `server/main.go`

**Handlers:**

- `PackagesHandler(store storage.Storage, idx *inventory.Index) http.HandlerFunc`
  - `GET /api/packages?q=…&group=…&limit=…`
  - missing/blank `q` → 400 `{"error": "..."}` (match how other handlers
    write errors; check `routes.go`)
  - `group` → `resolveGroup(store, group)`; not found → 404; then keep only
    systems whose hostname is in `group.Members`
  - `inventory.Search(q, systems, idx.Snapshot(), limit, time.Now())`, encoded
    as JSON
- `SystemPackagesHandler(store storage.Storage, idx *inventory.Index)`
  - `GET /api/systems/{hostname}/packages`
  - unknown host → 404
  - otherwise 200 with:

    ```json
    {"hostname": "web1", "state": "current", "detail": "",
     "manager": "rpm", "collected_at": "...", "inventory_error": "",
     "packages": [{"name": "...", "evr": "0:1-2", "arch": "x86_64", "source": "..."}]}
    ```

    `packages` is `[]` (not null) when there is no inventory; `state`/`detail`
    come from `inventory.Classify`; `inventory_error` is the check-in's, shown
    even when an older inventory is still listed.

**Tests:** blank `q` → 400; unknown group → 404; group filter narrows;
host route 404 for an unknown host; host with no inventory returns `[]` and
state `not_reported`.

**Wiring:**

- `StartWebServer(..., runs *runlog.Store, idx *inventory.Index)`, routes:

  ```go
  // Package inventories: search across hosts, and one host's full list.
  r.HandleFunc("/api/packages", api.PackagesHandler(store, idx)).Methods("GET")
  r.HandleFunc("/api/systems/{hostname}/packages", api.SystemPackagesHandler(store, idx)).Methods("GET")
  r.HandleFunc("/packages", pageHandler("templates/packages.html", version))
  ```

  (The page template arrives in Task 15; until then the route 500s, which is
  fine for one commit, or add the template stub now.)
- `main.go`: after opening storage:

  ```go
  invs, err := store.GetAllInventories()
  if err != nil {
      slog.Error("Failed to load package inventories", "error", err)
      os.Exit(1)
  }
  idx := inventory.NewIndex(invs)
  ```

  Pass `store, idx` to `conn.StartSubscriber` and `idx` to `web.StartWebServer`.

**Run:** `flox activate -- make test && flox activate -- make build`. **Commit** —
`feat(server): search packages over the API`

---

### Task 14: Metric

**Files:**
- Modify: `server/metrics/metrics.go`
- Modify: `server/main.go` (30s business-metrics loop)

Add:

```go
	// HostsByInventoryState counts hosts by what is known about their package
	// inventory: current, stale, unsupported, failed, pending, not_reported.
	HostsByInventoryState = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "hosts_by_inventory_state",
			Help: "Hosts by the state of their package inventory",
		},
		[]string{"state"},
	)
```

In the loop, after the existing gauges: take `idx.Snapshot()`, `Classify` each
system, count per state, `HostsByInventoryState.Reset()` then `Set` each
count. Reset first so a state nobody is in drops to absent rather than
keeping its last value.

**Run** `make test build`. **Commit** — `feat(server): count hosts by inventory state on /metrics`

---

## Part C: UI and docs

### Task 15: Packages page

**Files:**
- Create: `server/web/templates/packages.html`
- Create: `server/web/static/packages.js`
- Modify: `server/web/static/styles.css` (append a `/* Packages page */` block; bump `styles.css?v=` in every template)
- Modify: nav in `index.html`, `host.html`, `operations.html`, `hardware.html`,
  `apidoc.html`: add `<a href="/packages">Packages</a>` after Hardware.

**Template:** copy `hardware.html`'s chrome (head, fonts, theme script,
sidebar, masthead, footer) and set `aria-current="page"` on the Packages
link. The body:

```html
<div class="pkg-controls">
    <label for="pkg-query" class="hw-controls-label">Package</label>
    <input id="pkg-query" type="search" autocomplete="off" spellcheck="false"
           placeholder="anacron, openssl*, …" autofocus>
    <span id="pkg-status" class="oplog-status" role="status"></span>
</div>
<p class="pkg-hint">Matches package and source names. Plain text matches anywhere in a name;
   <code>*</code> and <code>?</code> match the whole name.</p>
<div id="pkg-results"></div>
<p id="pkg-no-inventory" class="hw-unmeasured"></p>
```

Load `theme.js`, `sidebar.js?v=1`, `packages.js?v=1` with `defer`, as
hardware.html does.

**`packages.js`** (IIFE like `hardware.js`; copy its `escapeHtml`,
`formatAgo`, `formatFullTimestamp`):

- On load, read `q` from `location.search` into the input and search if set.
- On `input`, debounce 250 ms; if the trimmed query is under 2 characters,
  clear results; otherwise `fetch('/api/packages?q=' + encodeURIComponent(q))`.
  Ignore responses that arrive for a query that is no longer current (keep a
  request counter).
- `history.replaceState(null, '', q ? '?q=' + encodeURIComponent(q) : location.pathname)`.
- Render each package as:

  ```html
  <section class="pkg-block">
    <h2>cronie-anacron <span class="pkg-source">from cronie</span></h2>
    <table class="pkg-table">
      <thead><tr><th>Version</th><th>Arch</th><th>Hosts</th></tr></thead>
      <tbody>
        <tr><td><code>0:1.5.7-13.el9</code></td><td>x86_64</td>
            <td><details><summary>4 hosts</summary>
                <ul class="pkg-hosts">
                  <li><a href="/hosts/web1">web1</a> <span class="pkg-os">Rocky 9.4</span>
                      <span class="pkg-pending">update: 1.5.7-14.el9</span>
                      <span class="pkg-stale" title="…full timestamp…">as of 2 days ago</span></li>
                </ul></details></td></tr>
      </tbody>
    </table>
  </section>
  ```

  Omit "from X" when source equals name; show `pkg-stale` only when `stale`.
- Status line: "N packages on M hosts", "No installed package matches",
  "Showing the first 200 matches; narrow the search", or the error text.
- `no_inventory`: "Not searched: mac1 (no rpm or dpkg package manager),
  old1 (client 1.4.0 does not report packages)". Hidden when empty.
- Every value goes through `escapeHtml`; host links use
  `encodeURIComponent`.

**CSS:** reuse the theme variables (`--bg-tertiary`, `--text-secondary`,
etc.; check `styles.css` for the actual names). Keep blocks visually like
`.hw-table`. `.pkg-pending` uses the accent colour the dashboard uses for
pending updates.

**Verify** (Task 18 does this properly): `flox activate -- make build`.

**Commit** — `feat(web): a Packages page to search installed packages across hosts`

---

### Task 16: Host page section

**Files:**
- Modify: `server/web/templates/host.html` (add the section after the table
  and before the footer; load the script)
- Create: `server/web/static/host-packages.js`
- Modify: `server/web/static/styles.css`

It lives outside the dashboard table on purpose: `app.js` redraws the
details row on every WebSocket update, which would close the section and
clear the filter.

```html
<details class="host-packages" id="host-packages">
    <summary>Packages <span id="host-packages-count"></span></summary>
    <div class="host-packages-body">
        <input id="host-packages-filter" type="search" placeholder="Filter" autocomplete="off">
        <span id="host-packages-status" class="oplog-status" role="status"></span>
        <table class="pkg-table">
            <thead><tr><th>Name</th><th>Version</th><th>Arch</th><th>Source</th></tr></thead>
            <tbody id="host-packages-rows"></tbody>
        </table>
    </div>
</details>
```

`host-packages.js`:
- hostname from `location.pathname` (`/hosts/<name>`, `decodeURIComponent`),
  as `app.js:25` does;
- on first `toggle` to open, fetch `/api/systems/{h}/packages`;
- fill the count (`(1,243)`, `toLocaleString`), and the status line with
  "rpm · as of 3 hours ago", plus `inventory_error` if set ("last listing
  failed: …"), or the `detail` when there are no packages;
- the filter hides rows whose name or source does not contain the text
  (case-insensitive). Build all rows once and toggle `hidden`; 3,000 rows is
  fine.

**Commit** — `feat(web): list a host's installed packages on its page`

---

### Task 17: Docs

**Files:**
- Modify: `server/web/templates/apidoc.html` — two `<div class="endpoint">`
  blocks for `GET /api/packages` and `GET /api/systems/{hostname}/packages`,
  in the style of the existing ones: parameters, an example response, and
  the meaning of each `no_inventory` state.
- Modify: `README.md` — a "Package inventory" section near "Keeping update
  data fresh" (:272): what is collected, when (DB change, 6 h, on request),
  the NATS subjects, and that brew/NixOS hosts show as unsupported. Add
  zypper to the supported-manager list while there (`README.md:14-16`).
- Modify: `docs/plans/2026-12-25-package-inventory-design.md` — fold in the
  three refinements listed at the top of this plan.

**Commit** — `docs: document package inventory and its API`

---

### Task 18: End-to-end verification

Follow the recipe in memory "UI verification without node/browser": a
throwaway flox env in the scratchpad for chromium, and a fake NATS host.

1. Start a test server on **non-production ports** with no Consul and a
   scratch DB, e.g. HTTP 18111, NATS 14222, `db_path` in the scratchpad.
   Check `server/config.go` for the exact keys/env vars. Never use
   4222/8111.
2. Run a real client against it (`MUC_NATS_URL` or its config key pointing
   at `nats://127.0.0.1:14222`); this host is rpm-based, so it should
   publish a real inventory. Confirm in the server log: "Recorded package
   inventory" with a plausible package count.
3. Publish a second, fake host's check-in (status `ok`, a hash) without an
   inventory and confirm the server logs a request to it (it will get no
   responders, which is fine). Publish a third check-in with no inventory
   fields and confirm it appears in `no_inventory` as `not_reported`.
4. `curl 'http://127.0.0.1:18111/api/packages?q=bash'` and
   `curl http://127.0.0.1:18111/api/systems/$(hostname)/packages | head -c 600`.
5. Headless chromium screenshots of `/packages?q=bash`, `/packages?q=lib*`
   (truncation off or on), and `/hosts/$(hostname)` with the Packages section
   opened (add `#host-packages` handling or click via a tiny script). Check
   both themes.
6. Do not install or remove packages on this host to exercise the
   fingerprint path; the Task 5 unit tests cover it.
7. `flox activate -- make lint && flox activate -- make test`. Both must pass.
8. Stop the test server and client; delete the scratch DB.

Report results with the actual output. **Commit** any fixes found.

---

## Done when

- `make test` and `make lint` pass.
- Searching `bash` on the test server lists this host's real bash version.
- A host with no inventory is listed under "Not searched" with a reason,
  never omitted.
- `/apidoc` and `README.md` describe the feature.
