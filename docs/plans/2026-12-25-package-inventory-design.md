# Package inventory: design

Date: 2026-12-25
Status: implemented. This document reflects what was built, including the
refinements made while planning and implementing it.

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
| source  | name parsed from `%{SOURCERPM}`, else the package name | first word of `${Source}`, else the package name |

dpkg packages are kept when their current state (the second letter of
`${db:Status-Abbrev}`) is installed: `ii`, and also `hi` (held), `ri` and `pi`
(marked for removal, not yet removed). Their files are on disk, and dropping a
held package would hide exactly the hosts that pinned a vulnerable version.
`rc` (removed, config left) and the half-done states are dropped.

The source is never empty: an rpm with no usable `%{SOURCERPM}` and a dpkg
package whose `${Source}` is blank (it is blank when the source is named like
the package) both use the package name. `gpg-pubkey` entries are imported
signing keys, not software, and are dropped entirely. dpkg's `${Source}` rather than
`${source:Package}`, which older dpkg releases lack; a trailing `(version)` is
dropped.

Multilib duplicates (`glibc.i686`, `glibc.x86_64`) are separate records.

## Data flow

### Client

A new `client/inventory` package collects the list from the host's own package
manager, which it detects itself rather than reusing the update check's: dpkg
when apt and `dpkg-query` are present, otherwise rpm when dnf, yum or zypper is, and
otherwise none. apt comes first because a Debian host may have rpm installed
with an empty rpmdb, and rpm alone does not count for the same reason. The list is sorted and hashed (sha256).

The client publishes it as gzipped JSON on `systems.inventory.<host>`:

- at startup;
- after a package-database change, reusing the existing settle timer and
  rpmdb/dpkg fingerprint (`client/recheck.go`, `client/pkgdb.go`), so `upd`
  runs and hand-run dnf/apt are covered;
- every 6 hours as a floor;
- when the server asks on `systems.commands.inventory.<host>`;
- on the next check (every five minutes) after a publish that failed on the
  wire. Until a publish succeeds the client reports no hash, which the server
  reads as nothing to ask for, so without the retry the server would not see
  the list until the 6-hour floor. A collection failure or an oversized list
  is not retried early: neither is likely to come right in five minutes.

~3,000 packages is ~250 KB of JSON, ~25 KB gzipped. If the gzipped payload
exceeds 900 KB the client does not send it and reports an error instead.

The check-in (`System`) gains four small fields:

- `inventory_hash`
- `inventory_collected_at`
- `inventory_status`: `ok`, `unsupported` or `failed`, so the server never
  has to parse error text to tell "no package manager" from "rpm broke"
- `inventory_error` (empty when collection succeeded)

The inventory itself never rides in the check-in: the server rewrites the
whole `System` record and pushes it to every browser on every check-in.

### Server

- New bbolt bucket `inventory`: hostname → `{collected_at, hash, manager,
  packages[]}`. Deleting a host deletes its inventory in the same transaction,
  and drops its entry from the in-memory index. Search would skip it anyway
  (below), but a stale entry would stop the server asking for the list of a
  host re-added with the same packages, whose stored copy is gone.
- Inventories are never broadcast over the WebSocket.
- On check-in, if `inventory_status` is `ok` and `inventory_hash` is set and
  differs from the stored hash, or nothing is stored, the server requests the
  inventory. A check-in with no hash, or any other status, never prompts a
  request. At most one request
  per host per 10 minutes.
- All inventories are held in memory (loaded at startup, replaced on write);
  search is a linear scan. At tens to low hundreds of hosts this is
  milliseconds. No index until it is needed.
- Search only considers hosts in the `systems` bucket, so the set of hosts it
  answers for is the set the dashboard shows, and an inventory left behind by
  any path is never searched.

### Hosts without an inventory

A host is listed under "no inventory", never silently omitted, so a missing
package is never mistaken for "not installed". One function classifies every
host, so the API, the pages and the metric cannot disagree. States:

- `current`, `stale`: an inventory is stored, and searched; stale once it is
  more than 12 hours old (twice the client's floor), shown with an "as of" age.
- `unsupported`: no rpm or dpkg package manager (brew, NixOS).
- `failed`: the latest collection failed (`inventory_error`) and nothing is
  stored.
- `pending`: the client reports inventories (any `inventory_status` or hash)
  but none has arrived yet. That includes status `ok` with no hash and nothing
  stored: the client listed its packages but has not published them
  successfully, and calling it "does not report packages" would send someone
  looking for an old client that is not there.
- `not_reported`: no inventory fields at all, so the client is too old; the
  detail names its version.

A stored inventory wins over the check-in's status: a host whose latest
collection failed keeps its last good inventory in search, shown with its age,
and appears under "no inventory" only if it has never sent one. The host page
still shows the latest error beside the older list.

## Search

### Matching

- Case-insensitive, against both binary and source name.
- Plain text is a substring match: `anacron` finds `cronie-anacron`.
- A query containing `*` or `?` is a glob anchored to the whole name.
- Names only. Version is a result column, not a query term.

### API

`GET /api/packages?q=<query>[&group=<group>][&limit=<n>]`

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
  "no_inventory": [{"hostname": "mac1", "state": "unsupported",
                    "detail": "no rpm or dpkg package manager"}],
  "truncated": false
}
```

- `group` narrows to an existing host group.
- `pending_update` comes from the pending-update data the server already has.
- At most `limit` package names, 200 by default (or when `limit` is 0);
  `truncated` says more matched. A negative or non-numeric `limit` is a 400.
- A blank query, or a malformed glob such as `lib[*`, is a 400. A bad pattern
  would otherwise match nothing, which reads as "installed nowhere".
- Versions are ordered by a simple natural sort, for reading only.

`GET /api/systems/{hostname}/packages` returns one host's full inventory.

Both are documented on `/apidoc`.

### UI

- New `/packages` page, linked in the sidebar site navigation. Debounced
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

One gauge on `/metrics`, `hosts_by_inventory_state{state}`, over the six
states above. Every state is set on every update, zeros included, so no series
vanishes from a scrape and comes back.

## Testing

- Client parsers, table-driven against captured `rpm` and `dpkg-query`
  output: `(none)` epochs, multilib, `rc` packages dropped, source name from
  `*.src.rpm`, dpkg epochs, hash stable under input reordering.
- Server: storage round-trip and delete cascade; matching (substring, glob,
  source name, group, truncation, no-inventory reasons); request-on-mismatch
  and its rate limit; API handlers.
- End to end: a fake NATS host publishes an inventory; check the Packages page
  and the host page in headless Chromium.
