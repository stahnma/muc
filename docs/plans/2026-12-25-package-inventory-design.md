# Package inventory: design

Date: 2026-12-25
Status: approved, not yet implemented

## Goal

Answer "do any of my hosts have package X, and at which versions?" across the
fleet, and lay down data that a later package-stats feature can use.

The motivating workflow: a CVE names a package and an affected version range.
I search the package, see every installed version with how many hosts run it,
decide for myself which versions are affected, and see per host whether an
update is already pending. muc does no version-range logic; it lists, I judge.

## Scope

In: system packages from rpm (dnf, yum, zypper hosts) and dpkg (apt hosts).
Current inventory only.

Out, for now: Nix, Docker, brew; inventory history; version-range queries or
saved CVE rules; package stats. The data shape keeps all of these possible.

## Data

One record per installed package, N-E-V-R.A plus source:

| field   | rpm source            | dpkg source                      |
|---------|-----------------------|----------------------------------|
| name    | `%{NAME}`             | `${Package}`                     |
| epoch   | `%{EPOCH}` (`(none)` → 0) | part before `:` in `${Version}`, else 0 |
| version | `%{VERSION}`          | upstream part of `${Version}`    |
| release | `%{RELEASE}`          | part after the last `-`, may be empty |
| arch    | `%{ARCH}`             | `${Architecture}`                |
| source  | name parsed from `%{SOURCERPM}` | `${source:Package}`    |

dpkg packages are kept only when fully installed (`ii`); `rc` (removed,
config left) and other states are dropped.

Multilib duplicates (`glibc.i686`, `glibc.x86_64`) are separate records.

## Data flow

### Client

A new `client/inventory` package collects the list from the package manager
the update check detected (not from every database present: a Debian host with
rpm installed has an empty rpmdb). The list is sorted and hashed (sha256).

The client publishes it as gzipped JSON on `systems.inventory.<host>`:

- at startup;
- after a package-database change, reusing the existing settle timer and
  rpmdb/dpkg fingerprint (`client/recheck.go`, `client/pkgdb.go`), so `upd`
  runs and hand-run dnf/apt are covered;
- every 6 hours as a floor;
- when the server asks on `systems.commands.inventory.<host>`.

~3,000 packages is ~250 KB of JSON, ~25 KB gzipped. If the gzipped payload
exceeds 900 KB the client does not send it and reports an error instead.

The check-in (`System`) gains three small fields:

- `inventory_hash`
- `inventory_collected_at`
- `inventory_error` (empty when collection succeeded)

The inventory itself never rides in the check-in: the server rewrites the
whole `System` record and pushes it to every browser on every check-in.

### Server

- New bbolt bucket `inventory`: hostname → `{collected_at, hash, manager,
  packages[]}`. Deleting a host deletes its inventory in the same transaction.
- Inventories are never broadcast over the WebSocket.
- On check-in, if `inventory_hash` is set and differs from the stored hash, or
  nothing is stored, the server requests the inventory. At most one request
  per host per 10 minutes.
- All inventories are held in memory (loaded at startup, replaced on write);
  search is a linear scan. At tens to low hundreds of hosts this is
  milliseconds. No index until it is needed.

### Hosts without an inventory

A host is listed under "no inventory", never silently omitted, so a missing
package is never mistaken for "not installed". Reasons:

- client too old (no `inventory_hash`), with its client version;
- unsupported package manager (brew, NixOS);
- collection failed (`inventory_error`);
- not yet received.

A host whose inventory is old (offline host) keeps its last inventory, shown
with an "as of" age.

## Search

### Matching

- Case-insensitive, against both binary and source name.
- Plain text is a substring match: `anacron` finds `cronie-anacron`.
- A query containing `*` or `?` is a glob anchored to the whole name.
- Names only. Version is a result column, not a query term.

### API

`GET /api/packages?q=<query>[&group=<group>]`

```json
{
  "query": "anacron",
  "packages": [{
    "name": "cronie-anacron", "source": "cronie",
    "versions": [{
      "evr": "0:1.5.7-13.el9", "arch": "x86_64", "count": 4,
      "hosts": [{"hostname": "web1", "os": "Rocky 9.4",
                 "collected_at": "...", "pending_update": "1.5.7-14.el9"}]
    }]
  }],
  "no_inventory": [{"hostname": "mac1", "reason": "unsupported"}],
  "truncated": false
}
```

- `group` narrows to an existing host group.
- `pending_update` comes from the pending-update data the server already has.
- At most 200 package names; `truncated` says more matched.
- Versions are ordered by a simple natural sort, for reading only.

`GET /api/systems/{hostname}/packages` returns one host's full inventory.

Both are documented on `/apidoc`.

### UI

- New `/packages` page, linked in the masthead navigation. Debounced
  search-as-you-type; the query lives in the URL (`/packages?q=anacron`) so a
  CVE check is a bookmarkable link. Each matching package is a block with a
  table of versions and host counts; a version expands to its hosts, each
  linking to `/hosts/{hostname}`. "No inventory" hosts are a muted line at the
  bottom; stale inventories show their age.
- Host page: a collapsed "Packages (N)" section with its own filter box,
  fetched only when opened.

## Errors

- Collection failure or non-zero exit: send nothing (the server keeps the last
  good inventory) and set `inventory_error`. A partial list is worse than a
  stale one: it says "not installed" falsely.
- Undecodable inventory message: server logs and drops it; stored data stays.
- Request rate limit (above) stops a broken client turning every check-in into
  a request.

## Compatibility

Upgrade clients and servers in any order.

- New server, old client: no `inventory_hash` → "no inventory: client too old".
- New client, old server: inventory messages go to a subject nobody
  subscribes to; extra check-in fields are ignored.

## Metrics

One gauge on `/metrics`: hosts by inventory state (current, stale, none).

## Testing

- Client parsers, table-driven against captured `rpm` and `dpkg-query`
  output: `(none)` epochs, multilib, `rc` packages dropped, source name from
  `*.src.rpm`, dpkg epochs, hash stable under input reordering.
- Server: storage round-trip and delete cascade; matching (substring, glob,
  source name, group, truncation, no-inventory reasons); request-on-mismatch
  and its rate limit; API handlers.
- End to end: a fake NATS host publishes an inventory; check the Packages page
  and the host page in headless Chromium.
