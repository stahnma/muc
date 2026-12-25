# My Update Center (MUC)

A distributed system monitoring tool that tracks pending package updates across your home network. The system consists of client that run on each machine and a server that aggregates and displays update information via a web interface.

## Overview

This project monitors system updates across multiple machines in your network:
- **Client**: Runs on each machine (macOS, Linux) and periodically checks for pending updates
- **Server**: Aggregates update information from all clients and provides a web dashboard
- **Communication**: Uses NATS for messaging between clients and server

## Supported Systems

### Package Managers
- **Linux**: apt (Debian/Ubuntu), dnf (Fedora/RHEL), yum (older RHEL/CentOS), zypper (openSUSE/SLES), nixos-rebuild (NixOS)
- **macOS**: Homebrew (brew)

### Platforms
- macOS (darwin)
- Linux (ARM64, x86_64)

## Architecture

- **Clients** connect to a NATS server and publish system information including pending updates every minute
- **Server** can run an embedded NATS server (default) or connect to an external NATS instance
- **Storage** uses BoltDB to persist system state
- **Web Interface** provides a real-time dashboard to view all systems and their update status

## Building

### Build All Components
```bash
make build
```

### Build Individual Components
```bash
make client    # Build client only
make server    # Build server only
```

### Cross-Compilation
```bash
make linux     # Build Linux binaries for all architectures (ARM64, AMD64)
make linux-all # Build both client and server for all Linux architectures
```

### Other Targets
```bash
make help      # Show all available make targets
make clean     # Clean build artifacts
make test      # Run tests
make fmt       # Format code
```

### Nix

The repository is a flake. It provides `muc-server` (Linux) and `muc-client`
(Linux and Apple Silicon macOS) as packages, an overlay, and NixOS modules.

```bash
nix run github:stahnma/muc#muc-client       # try the client
nix profile install github:stahnma/muc#muc-server
```

On NixOS, add the flake as an input and import the modules:

```nix
{
  inputs.muc.url = "github:stahnma/muc";

  outputs = { nixpkgs, muc, ... }: {
    nixosConfigurations.myhost = nixpkgs.lib.nixosSystem {
      system = "x86_64-linux";
      modules = [
        muc.nixosModules.default
        {
          # The server: dashboard on 8080, embedded NATS on 4222.
          services.muc-server = {
            enable = true;
            openFirewall = true;
            settings.remote_updates = false;   # any key from server/dist/config.yml
          };

          # The client: leave settings empty to use DNS/Consul discovery.
          services.muc-client = {
            enable = true;
            settings.nats_url = "nats://muc-server.lan:4222"; # keys from client/dist/client.yml
          };
        }
      ];
    };
  };
}
```

`settings` is written to `/etc/muc/config.yml` or `/etc/muc/client.yml`. The
server runs as a dynamic `muc` user with its database in `/var/lib/muc`.
`nix flake check` builds both packages and runs a two-VM NixOS test in which a
client checks in with a server.

When you change a `go.mod`/`go.sum`, update `vendorHash` in `nix/muc-*.nix`.
To get the new value, set it to `lib.fakeHash`, run `nix build .#muc-server`
(or `.#muc-client`), and copy the hash from the error.

## Configuration

### Server Configuration

The server can be configured via multiple sources, loaded in the following priority order (highest to lowest):

1. **Environment variables** (prefixed with `MUC_`)
2. **`.env` file** in the working directory
3. **`config.yml`** in the working directory or `/etc/muc/`
4. **Built-in defaults**

Configuration is powered by [Viper](https://github.com/spf13/viper).

**Configuration Keys:**

| Key | Env Var | Default | Description |
|-----|---------|---------|-------------|
| `nats_url` | `MUC_NATS_URL` | `embedded` | NATS server URL (`embedded` runs a built-in NATS server) |
| `nats_port` | `MUC_NATS_PORT` | `4222` | Port for embedded NATS server |
| `db_path` | `MUC_DB_PATH` | `systems.db` | Path to BoltDB database file |
| `http_port` | `MUC_HTTP_PORT` | `8080` | Web server port |
| `consul_url` | `MUC_CONSUL_URL` | `http://localhost:8500` | Consul agent URL for service registration |
| `consul_tags` | `MUC_CONSUL_TAGS` | (none) | Comma-separated Consul tags for the HTTP (`muc`) service |
| `consul_nats_tags` | `MUC_CONSUL_NATS_TAGS` | (falls back to `consul_tags`) | Comma-separated Consul tags for the NATS (`muc-nats`) service |
| `remote_updates` | `MUC_REMOTE_UPDATES` | `false` | Allow the dashboard to run updates on hosts that have opted in (see [Running updates from the dashboard](#running-updates-from-the-dashboard)) |
| `remote_reboot` | `MUC_REMOTE_REBOOT` | `false` | Allow the dashboard to reboot hosts that have opted in (see [Rebooting a host from the dashboard](#rebooting-a-host-from-the-dashboard)) |

Grouping hosts needs no configuration at all — see [Grouping hosts](#grouping-hosts). The group routes are always available; a group update or reboot is gated by the same `remote_updates` / `remote_reboot` flags as its single-host counterpart.

**CLI Flags:**
- `--dev`: Enable dev mode (debug logging enabled)
- `--json`: Output logs in JSON format (default: text format)

**Example using environment variables:**
```bash
export MUC_HTTP_PORT=3000
export MUC_DB_PATH=/var/lib/muc/systems.db
export MUC_CONSUL_TAGS=production,us-east-1
./muc-server --dev
```

**Example `.env` file:**
```
MUC_HTTP_PORT=3000
MUC_DB_PATH=/var/lib/muc/systems.db
MUC_CONSUL_URL=http://consul.local:8500
MUC_CONSUL_TAGS=production,us-east-1
```

**Example `config.yml`:**
```yaml
nats_url: embedded
nats_port: 4222
db_path: /var/lib/muc/systems.db
http_port: 8080
consul_url: http://consul.local:8500
consul_tags:
  - production
  - us-east-1
# Optional: tag the muc-nats service differently. Omit to reuse consul_tags.
consul_nats_tags:
  - production
  - nats
# Off by default. See "Running updates from the dashboard".
remote_updates: false
# Also off by default, and separate. See "Rebooting a host from the dashboard".
remote_reboot: false
```

### Client Configuration

The client supports automatic server discovery using multiple methods, tried in order:

1. **Environment Variable Override**: `MUC_NATS_URL` (highest priority)
2. **DNS SRV Records**: Looks for `_muc-server._tcp`, `_muc-nats._tcp`, or `_nats._tcp` service records (tried in order)
3. **Consul Service Discovery**: Queries Consul for `nats`, `muc-nats`, or `muc-server` services (tried in order, most generic first)
4. **Environment Variable Fallback**: `MUC_NATS_SERVER_IP` with default port 4222
5. **Hardcoded Default**: `192.168.1.157:4222` (last resort)

**Environment Variables:**
- `MUC_NATS_URL`: NATS server URL (e.g., `nats://192.168.1.157:4222`) - **explicit override, highest priority**
- `MUC_NATS_SERVER_IP`: NATS server IP address (fallback if discovery fails)
- `MUC_NATS_PORT`: NATS server port (default: `4222`)
- `MUC_NATS_DISCOVERY_DOMAIN`: Domain for DNS SRV lookup (default: tries hostname domain, `local`, `lan`, `home.arpa`)
- `MUC_NATS_DISCOVERY_SERVICE`: Service name for DNS SRV lookup (default: tries `muc-server`, `muc-nats`, `nats` in order)
- `MUC_CONSUL_HTTP_ADDR`: Consul API address (default: `localhost:8500`)
- `MUC_NATS_CONSUL_SERVICE`: Consul service name to query (default: tries `nats`, `muc-nats`, `muc-server` in order)
- `MUC_ALLOW_REMOTE_UPDATES`: Let the dashboard run updates on this host (default: `false`)
- `MUC_UPDATE_COMMAND`: The update script to run (default: the packaged `/usr/libexec/muc/upd`)
- `MUC_ALLOW_REMOTE_REBOOT`: Let the dashboard reboot this host when it reports a pending reboot (default: `false`)

**CLI Flags:**
- `--dev`: Enable dev mode (debug logging enabled)
- `--json`: Output logs in JSON format (default: text format)

**Examples:**

Explicit configuration:
```bash
export MUC_NATS_URL=nats://192.168.1.157:4222
./muc-client --dev
```

DNS SRV record discovery (requires DNS configuration):
```bash
# Configure DNS SRV records (tried in order):
# - _muc-server._tcp.example.com (most specific, tried first)
# - _muc-nats._tcp.example.com
# - _nats._tcp.example.com (generic, tried last)
# Example: _muc-server._tcp.example.com -> server.example.com:4222
export MUC_NATS_DISCOVERY_DOMAIN=example.com
./muc-client

# Or specify a specific service name:
export MUC_NATS_DISCOVERY_DOMAIN=example.com
export MUC_NATS_DISCOVERY_SERVICE=muc-server
./muc-client
```

Consul service discovery:
```bash
# Ensure Consul is running and service is registered
# Service names tried in order: nats, muc-nats, muc-server
export MUC_CONSUL_HTTP_ADDR=consul.example.com:8500
export MUC_NATS_CONSUL_SERVICE=nats  # Optional: specify a specific service name
./muc-client
```

Automatic discovery (no configuration needed if DNS/Consul is set up):
```bash
./muc-client  # Will try DNS SRV, then Consul, then fallback to default
```

### Logging

The application uses structured logging with `log/slog`:

- **Default**: Info level, text format (syslog-like) on stdout
- **Dev Mode** (`--dev`): Debug level enabled, shows detailed debug information
- **JSON Output** (`--json`): Outputs logs in JSON format for log aggregation systems

Examples:
```bash
# Default: Info level, text format
./muc-server

# Dev mode: Debug level, text format
./muc-server --dev

# JSON output
./muc-server --json

# Dev mode with JSON output
./muc-server --dev --json
```

### Running as a Service

The client can be run as a systemd service. See `client/contrib/systemd.unit` for an example systemd unit file.

The packages install `muc-client.service` plus a `muc-client-recheck.path` unit
that watches `/var/lib/rpm` and `/var/lib/dpkg`. After any package transaction it
reloads the client, which re-checks for updates once things settle — so the
dashboard reflects a `dnf upgrade` within seconds instead of at the next poll
(every 5 minutes). The client still polls if the path unit is unavailable.

### Keeping update data fresh

The client runs as **root** and keeps no state of its own — it writes nothing to
disk, owns no system user, and has no `StateDirectory`. Its whole job is asking
the system package manager what is pending, and every package manager it is
packaged for needs root to answer usefully:

- **apt and zypper** cannot refresh their repository metadata at all without
  root, so an unprivileged check silently under-reports.

- **dnf and yum** *can* refresh unprivileged — but into a per-user cache that
  your own `sudo dnf` never reads, and the client pins a shorter expiry (1h) than
  stock repos use for interactive work (6h). Between those two marks the client
  has re-synced and your shell has not, so the dashboard correctly lists an
  update that `sudo dnf update` reports as "nothing to do". Running as root puts
  both on `/var/cache/dnf`, and the client's hourly refresh then warms the very
  cache your shell reads — so the two cannot drift apart, and your interactive
  `dnf update` gets more accurate as a side effect.

  If you ever see the dashboard claim updates your shell denies, compare using
  `dnf check-update --refresh` — without `--refresh`, dnf answers from a cache it
  still considers valid. A client running unprivileged logs a warning saying
  exactly this.

`/var/lib/muc` belongs to **muc-server** alone, which runs as the unprivileged
`muc` user and keeps `systems.db` there. The client deliberately does not share
it: `StateDirectory=` makes systemd re-chown the directory to the unit's user on
every start, recursively, so a root client sharing it would take the directory
away from the server — which then keeps working until its next restart, because
permission is checked at `open()` rather than per write. Upgrading the client
package repairs the ownership on hosts where an older version already did this.

One more consequence is worth knowing:

- **Repository signing keys are accepted unattended.** A repo with
  `repo_gpgcheck=1` verifies `repomd.xml` against a GPG keyring under the cache
  dir, separate from the system rpm keyring. The client passes `-y` so it adopts
  those keys without prompting — otherwise the prompt is declined and
  `skip_if_unavailable` drops the repo along with all of its updates.

  The trade-off is deliberate: the client trusts whatever key the repo's
  configured `gpgkey=` URL serves. `check-update` installs nothing, so this only
  affects which keys are trusted for *metadata* verification; package
  installation still verifies against the root-owned rpm keyring. Note that with
  the client on the shared `/var/cache/dnf`, that keyring is the same one your own
  `dnf` consults, rather than a muc-owned copy. Every import is logged, so you can
  audit what a host has trusted:

  ```bash
  journalctl -u muc-client | grep "imported repository signing keys"
  ```

  If a repo still cannot be read for another reason (network, a mirror outage),
  the client reports it rather than hiding it: the host shows "Status unknown" (or
  a ⚠ next to its update badge) with the skipped repo named in the expanded row.

**Last Seen** is the dashboard's one timestamp: the server stamps it when it
receives a check-in, so it means the host is reachable. The client also reports
when it actually queried its package manager (`updates_checked_at`, available
over the API), but the dashboard does not show it as a second time — two
timestamps in two places mostly serve to disagree with each other. Instead, when
the two diverge the host's update badge is flagged with a ⚠, so a badge backed
by hours-old data is not mistaken for a fresh one.

### Package inventory

Besides what is *pending*, each rpm or dpkg host reports what is *installed*, so
"which of my hosts have openssl, and at which version?" has an answer. Search it
on the **Packages** page (`/packages?q=openssl` is a link you can bookmark or
send), over the API at `GET /api/packages?q=…`, or open the Packages section on
a host's page for that host's whole list.

**What is collected.** One record per installed package: name, epoch, version,
release, architecture and source package — from `rpm -qa` on dnf, yum and zypper
hosts, and `dpkg-query -W` on apt hosts. dpkg packages count while their files
are on disk (`ii`, and held or marked-for-removal `hi`, `ri`, `pi`); removed
packages with config left behind (`rc`) do not. Listing changes nothing on the
host.

**When.** A full listing is a package-database query worth not repeating, so
the client does not run it on every check-in. It lists them at startup, after the
package database changes (the same rpmdb/dpkg fingerprint that triggers an
update re-check), at least every 6 hours, and when the server asks. A publish
that fails on the wire is retried at the next check. The check-in itself only
carries a hash of the list and whether collecting it worked; when collecting
worked and the check-in's hash differs from the copy the server holds, or the
server holds none (after losing its database, say), the server asks the host for
the list, at most once per host every 10 minutes. A check-in with no hash yet
prompts no request; the client's own retry covers that.

**NATS subjects.** The list travels gzipped on `systems.inventory.<host>`, apart
from the check-in, since it is a few hundred KB of JSON where a check-in is a
few. The server asks for it on `systems.commands.inventory.<host>`. A list over
900 KB gzipped is not sent; the host reports the error instead.

**Hosts without one.** A host the server has no list for is named under "Not
searched" with the reason, rather than left out — a missing host would read as
"not installed there". Homebrew and NixOS hosts show as *unsupported*, clients
from before this feature as *does not report packages*. A host whose latest
listing failed keeps its last good list in search, shown with its age. Lists more
than 12 hours old are marked with an "as of" age. Deleting a host deletes its
list with it. The `hosts_by_inventory_state` gauge on `/metrics` counts hosts in
each of these states.

### Reboot detection

The dashboard's reboot flag comes from whatever the host can answer it with, in
order: the `/run/reboot-required` flag file on Debian and Ubuntu,
`needs-restarting -r` on the RHEL/Fedora side, `zypper needs-rebooting` on SUSE,
and — where none of those exist — a comparison of the running kernel against the
newest installed one.

That last fallback only sees kernel updates, so a host that needs a reboot for
glibc or systemd looks fine. The rpm package therefore **recommends**
`/usr/bin/needs-restarting`, which dnf installs by default: the command lives in
`dnf-utils` on EL8 and EL9 and in `yum-utils` on EL10, so the dependency is on
the file rather than on a name that has moved twice. It is a recommendation and
not a requirement because the same rpm installs on SUSE, which packages no such
command and does not need it.

If you install with weak dependencies turned off (`--setopt=install_weak_deps=False`),
install it yourself to get reboot flags you can trust:

```bash
sudo dnf install /usr/bin/needs-restarting
```

## Usage

1. **Start the server**:
   ```bash
   cd server
   make run
   # Or with dev mode for debug logging:
   ./muc-server --dev
   ```
   The web interface will be available at `http://localhost:8080` (or your configured MUC_HTTP_PORT).

2. **Run clients on each machine**:
   ```bash
   cd client
   ./muc-client
   # Or with dev mode for debug logging:
   ./muc-client --dev
   ```
   The client will automatically connect to the NATS server and start reporting system information.

3. **View the dashboard**: Open your browser to the server's HTTP port to see all systems and their update status.

## Web Interface

The web dashboard provides:
- Overview of all monitored systems
- System details (hostname, OS, architecture, IP address)
- Pending update lists with package names and versions
- Sortable columns
- Expandable rows to view detailed update information
- Last seen timestamps, plus when the update data itself was collected
- Warnings when an update check was incomplete (e.g. a repository was skipped)
- Tailnet status for hosts that use Tailscale (see below)
- A check-in button on every host, to refresh a row now rather than at its next poll (see [Asking a host to check in](#asking-a-host-to-check-in))
- An update button for hosts that have opted in (see [Running updates from the dashboard](#running-updates-from-the-dashboard))
- Group chips that filter the table, and run check-in, updates or a reboot across a whole group at once — groups you make yourself, plus derived ones like `os:fedora`, `pkg:rpm` and `state:needs-reboot` that the server works out for itself (see [Grouping hosts](#grouping-hosts))
- An operations log of every update, reboot and check-in asked for, and how each one went (see [Operations log](#operations-log))
- A Packages page that searches every host's installed packages, and a Packages section on each host's page (see [Package inventory](#package-inventory))

### Tailnet status

Hosts that are on a [Tailscale](https://tailscale.com) tailnet get a dot ahead of
their hostname: green when the host is on a tailnet right now, grey when it
belongs to one but is not connected. Hovering the dot names the tailnet, which is
the point of the indicator — a host can belong to several tailnets but can only
be joined to one at a time. The expanded row spells the same thing out as a
**Tailnet** field. The dot sits in a fixed-width gutter, so hostnames stay
aligned whether or not a given host has one.

Nothing needs to be configured. The client asks tailscaled directly over its
local API socket (`/run/tailscale/tailscaled.sock`), which needs no CLI on the
host at all. Where the socket is not where the client looks, notably on macOS,
it falls back to `tailscale status --json`, and failing that to looking for a
tailnet address on a Tailscale interface — which proves the host is connected
but cannot name the tailnet.

Finding the CLI is its own hunt, because there is no one place it lives: `PATH`
first, then the usual install locations (`/usr/bin`, `/usr/local/bin`,
`/opt/homebrew/bin`, the macOS app bundle, and so on), and as a last resort
whatever `systemctl cat tailscaled.service` — or `tailscale.service` — says
tailscaled was started from. That covers both a unit that names the daemon
directly, where the CLI is its neighbour, and one that runs it through an
environment wrapper such as `flox activate -d <dir> -- tailscaled`, where the
directory being activated leads to the same bin directory. If none of that finds
it, the client gives up on the CLI and uses the sources above.

Hosts that have never been seen on a tailnet report nothing at all and show no
dot, so a fleet that does not use Tailscale never sees this feature. The reverse
is sticky: once a host has been seen on a tailnet the server remembers which one,
so a host that drops off — or whose client stops reporting Tailscale entirely —
shows a grey dot naming the tailnet it was last on, rather than silently losing
its indicator.

## Asking a host to check in

A client checks in every five minutes, and out of band whenever the package
database changes underneath it (see [Keeping update data fresh](#keeping-update-data-fresh)).
When you want an answer sooner than either — you have just patched a host by
hand, or a row looks wrong and you want to know whether it still is — expand the
host's row and press **🔄 Check in now**. The host reads its package manager and
publishes the result, and the row updates when it arrives.

Unlike the update button this is on for every host, with nothing to enable at
either end. A check-in installs nothing and changes nothing: it publishes exactly
what the client publishes on its own every few minutes, so there is no state for
the button to put a host into that time would not have put it into anyway.

What it does cost is a package-manager query, and on dnf that means talking to
every configured repository. So the client refuses a second command within **10
seconds** of the last one it accepted, and says how long to wait — enough that
anything on the network that can reach NATS still cannot hold a host at a
continuous metadata refresh, and short enough that pressing the button twice
because you doubt the first answer is not an argument.

The request is answered when the host accepts it, not when the check has run: a
cold `dnf check-update --refresh` against a slow mirror can take longer than
anyone will hold an HTTP request open for. The button therefore waits for the
check-in itself to arrive rather than for its own response, and gives up after
two minutes if nothing does. A host that is offline — or running a client from
before this existed — answers nothing at all, and the dashboard says so.

The same thing over the API:

```bash
curl -X POST http://muc-server:8080/api/systems/web01/checkin
```

## Running updates from the dashboard

The dashboard can ask a host to install its pending updates: expand the host's
row and press **⬇️ Run updates now**. The host runs `upd` — the same script you
would run in its shell, shipped with the client package at
`/usr/libexec/muc/upd` — which picks the package manager from what is installed
rather than from the distro name.

**It is off by default, and both ends have to agree before anything can happen:**

| Where | Setting | Effect |
|-------|---------|--------|
| Each host (`/etc/muc/client.yml`) | `allow_remote_updates: true` | The client subscribes to its update-command subject. Without it the command reaches nobody. |
| The server (`/etc/muc/config.yml`) | `remote_updates: true` | The dashboard draws the button and `POST /api/systems/{hostname}/update` works. Without it the route returns 403. |

The host's opt-in is the one that actually gates anything. A client that has not
set `allow_remote_updates` never subscribes, so no server configuration — and no
one poking the API by hand — can make it install a thing. That is why the opt-in
lives with the host being patched rather than only on the server: the machine
that takes the risk is the machine that consents to it.

**This is a convenience for a trusted network, not an authorization boundary.**
Neither the dashboard nor NATS authenticates anyone, so on a host that has opted
in, anything that can reach the NATS port can trigger an update. That is an
acceptable trade on a home LAN and is not one anywhere else.

Enable it on a host:

```yaml
# /etc/muc/client.yml
allow_remote_updates: true
# Optional; defaults to the packaged /usr/libexec/muc/upd, then
# /usr/local/bin/upd, /usr/bin/upd, then 'upd' on PATH.
# update_command: /usr/local/bin/upd
```

```bash
systemctl restart muc-client
```

A host that opts in but has no usable update script logs the reason and does not
advertise the capability, so the dashboard shows no button for it rather than
one that always fails.

### What happens during a run

The request is answered as soon as the host accepts it, and the run reports back
separately, so the dashboard shows progress as it goes: **⏳ Update running**
next to the host's update badge, and in the expanded row a **Command output**
pane that fills in live as the package manager works. One run at a time per host
— a second request while one is in progress is refused with "an update is
already running on this host". When the run finishes the client immediately
re-reads the package manager and checks in again — the update command has
already exited, so there is nothing to wait for — and the host's badge drops to
**Up to date** as soon as that check completes, rather than still listing the
packages that were just installed until the next poll.

### Where the update actually runs

Two paths, chosen per host rather than assumed:

**With systemd, as root**, the client starts the command in a named transient
unit (`systemd-run --unit=muc-update-<id> --wait`) rather than forking it. Two
reasons, both of which otherwise look like a mysteriously half-finished upgrade:

- The transaction may upgrade `muc-client` itself, whose scriptlet restarts the
  unit — and a restart kills everything in the unit's control group, including
  the `dnf` running the transaction. `setsid` does not help: a forked child in
  its own session still dies, because the cgroup is what is being killed.
- `muc-client.service` is sandboxed, and a forked child inherits all of it:
  `ProtectSystem=full` (a read-only `/usr` no package manager can install into),
  `PrivateTmp`, `ProtectHome`, and `NoNewPrivileges` — which also blocks the
  SELinux transitions rpm scriptlets may expect. A transient unit starts in a
  context close to what `sudo dnf update` would have given it.

**Everywhere else** — a host without systemd, a container, macOS, an
unprivileged client, or a systemd that refuses the transient unit — the client
forks the command directly and reads its output from pipes. Streaming, the exit
status, and the run record all behave the same; the difference is that the
update inherits whatever environment the client has.

That path is not left fragile: `muc-client.service` sets `KillMode=process`, so
systemd signals only the client and an update it forked runs to completion even
if a transaction restarts the unit underneath it. On a host with no systemd
there is no such hazard to begin with.

Either way, a run whose client was restarted mid-flight completes on the host but
never reports its result. The dashboard shows such a
run as **❓ Update result unknown** after 45 minutes rather than claiming it is
still going, and the next check-in shows what actually got installed.

Runs are bounded at 30 minutes.

### Live output, and what is kept

Output is streamed as it is produced, coalesced into a chunk every 400 ms (or
sooner once 16 KB has piled up) rather than sent line by line — an upgrade emits
hundreds of short lines, and one message each would be a message storm nobody
could read anyway. The pane opens by itself while a run is going and on a
failure, where the output is the answer; after a success it collapses, since it
is mostly package names.

Two different things hold that output, and they are worth telling apart:

The unit's output goes to the journal, and the client follows it there
(`journalctl --follow _SYSTEMD_UNIT=muc-update-<id>.service`) to produce the live
stream. The obvious alternative, `systemd-run --pipe`, hands the client's own
file descriptors to the unit — but passing them travels over D-Bus, and on an
SELinux system that message is refused for a service in `unconfined_service_t`:
the bus drops the connection and `systemd-run` reports `Failed to start
transient service unit: Connection reset by peer` **without running anything at
all**. Rocky 10 does exactly this. Going through the journal asks nothing of the
bus beyond starting the unit, and leaves the full log on the host as a side
effect.

- **The live buffer** is in memory on the server, 64 KB per host, for the run in
  flight. It is what a page opened or reloaded mid-run is seeded from, through
  `GET /api/systems/{hostname}/update/output`. It is not persisted: a server
  restart forgets it, which is the right trade for a running commentary.
- **The saved tail** is the last 8 KB, stored with the system when the run ends.
  That is what survives a reload once the run is over, and what the dashboard
  shows for a run it did not watch.

A browser that watched a run keeps the fuller live text on screen after it
finishes, so nothing shrinks under you; reload and you get the 8 KB tail.

Streaming stops after 2 MB in one run, on the theory that anything past that is a
repository serving something strange rather than output worth reading. The run
still finishes and its tail still arrives. Chunks are numbered, and the server
drops them rather than queueing without limit if a browser cannot keep up — the
pane says `[… some live output was dropped …]` where that happened rather than
splicing two unrelated moments together.

### When a run fails before it starts

`Failed to start transient service unit: ...` in the output pane means systemd
would not create the unit, so **the update command never ran and nothing was
installed** — the exit status belongs to `systemd-run`, not to the package
manager.

One instance of this is fixed rather than diagnosed: `Connection reset by peer`
was `--pipe`'s file-descriptor passing being refused by SELinux, and the client
no longer uses `--pipe` (see above). If some other reason turns up, the client
probes before each run: when a transient unit cannot be started it says so at
the top of the output, runs the command directly, and warns when the sandbox
will defeat that too (a direct run under `ProtectSystem=full` cannot write
`/usr`). To find out why systemd refused, on the affected host:

```bash
# does it work at all, from a root shell?
sudo systemd-run --quiet --pipe --wait --collect /bin/true && echo ok

# what confinement is the client actually running under?
systemctl show muc-client -p ProtectSystem -p NoNewPrivileges -p PrivateTmp -p SELinuxContext

# what did the client and systemd say at the time?
journalctl -u muc-client -n 50 --no-pager
sudo ausearch -m avc -ts recent | tail -20   # SELinux denials, if any
```

If the root shell works and the client does not, the client's confinement is
what is blocking it. If neither works, it is the host's systemd or D-Bus. Where
transient units cannot be made to work, let the direct run install packages
with an override:

```bash
sudo systemctl edit muc-client
# [Service]
# ProtectSystem=false
```

That trades the sandbox for a working update, and leaves the other hazard in
place: a transaction that upgrades `muc-client` restarts the unit and kills the
package manager with it, since both are then in the same control group.

The complete, untruncated output stays on the host, in the journal, under the
unit the run used:

```bash
journalctl -u muc-update-<id>            # <id> is shown in the dashboard's run record
journalctl -u 'muc-update-*' --since -1d # every run of the last day
```

`--collect` removes the unit once it has finished, but its journal entries are
records and outlive it.

## Rebooting a host from the dashboard

An update often ends with the ⟳ **Reboot required** flag beside the hostname.
The dashboard can finish the job: expand the host's row, tick **Confirm reboot**,
and press **⏻ Reboot**. The checkbox is the confirmation — there is no dialog —
so a stray click on the button does nothing, and the tick is dropped when the
reboot is sent or the row is collapsed.

**It is off by default, gated exactly like remote updates, but by its own pair
of flags.** Letting the dashboard patch a host and letting it interrupt whatever
that host is doing are different decisions, so a host can allow one without the
other:

| Where | Setting | Effect |
|-------|---------|--------|
| Each host (`/etc/muc/client.yml`) | `allow_remote_reboot: true` | The client subscribes to its reboot-command subject. Without it the command reaches nobody. |
| The server (`/etc/muc/config.yml`) | `remote_reboot: true` | The dashboard draws the control and `POST /api/systems/{hostname}/reboot` works. Without it the route returns 403. |

The same caveat as updates applies: this is a convenience for a trusted network,
not an authorization boundary.

```yaml
# /etc/muc/client.yml
allow_remote_reboot: true
```

```bash
systemctl restart muc-client
```

### When the control is enabled

Only when the host's last check-in reported a reboot pending, no update run is
in progress on it, and no reboot is already under way. Otherwise both the
checkbox and the button are drawn disabled, with the reason as a tooltip. The
host checks for itself when the command arrives — the dashboard's flag may date
from before a reboot someone did by hand — and refuses if it no longer sees one
pending, or if an update is running.

There is no "reboot anyway". The flag is deliberately conservative (see [Reboot
detection](#reboot-detection)), so a host whose flag under-reports needs
`needs-restarting` installed, or a reboot from its own shell.

### What happens during a reboot

The host answers the request, publishes a reboot record, and then runs
`systemctl reboot` (or `shutdown -r now` without systemd). From that point
nothing on the host can report anything — the client goes down with it — so:

- The hostname shows a pulsing **⏻** in place of the reboot-required flag, and
  the expanded row says **Rebooting — requested N ago**.
- The record is marked **Rebooted** by the server when the host next checks in
  with an uptime that puts its boot after the request. The client checks in as
  soon as it starts, so this is typically within a minute or two of the host
  being back.
- If no such check-in arrives within ten minutes, the indicator turns orange
  and the row says the host has not checked in since — it may still be coming
  up, or it may need a look at the console.

A reboot command that fails outright (it can — a stuck inhibitor, say) is the
one outcome the host can still report, and it does: the row shows **Reboot
failed** with the command's own error, and the control comes back.

The request is logged on the host before the reboot, with the address it came
from, so `journalctl -u muc-client -b -1` says who did it.

## Grouping hosts

Patching a dozen machines one row at a time is the thing this dashboard was
worst at. A **group** is a named set of hosts that the three per-host
actions — check in, update, reboot — can be run against all at once.

There are two kinds. **Ordinary groups** are the ones you make and fill
yourself: `prod`, `the noisy ones in the basement`. **Derived groups** are
computed by the server from what the hosts already report — every Fedora box,
everything rpm-based, everything needing a reboot — and need no maintenance at
all. They behave identically once they exist; only where their membership
comes from differs.

Groups are kept by the server and managed from the dashboard. **Nothing changes
on a host**: there is no key in `/etc/muc/client.yml`, no client to restart, and
a host is never told which groups it is in. That is deliberate. A group is a
convenience for whoever is doing the patching, not a property of the machine,
and putting it in the client config would make it one more thing to deploy and
keep in step with a dashboard that can already see every host anyway.

Nothing has to be configured on the server either. The group routes are always
on; what stays gated is what was already gated — a group update still needs
`remote_updates`, and a group reboot still needs `remote_reboot`.

A host can be in as many groups as you like. `web01` can be in `prod` and `web`
and `rocky10` at once, and show up under each.

### Using them

The bar above the table holds a chip per group. Clicking one filters the table
to its members and reveals the actions for that group; clicking **All hosts**
puts it back. **Ungrouped** is there too, which is the quickest way to find a
host you forgot to file.

The table itself stays flat — one row per host, however many groups it is in —
and each row carries its groups as small labels beside the hostname.

To put a host in a group, expand its row: the **Groups** block in the details
holds a checkbox per group. New groups are made from **+ New group** on the bar,
which is a separate act on purpose: a typo that founds a group of one is much
harder to notice afterwards than a typo that is simply refused.

### Derived groups

Some groups are not worth maintaining by hand, because the server can already
see the answer. "Every Fedora box" and "everything rpm-based" are facts about
the fleet rather than decisions about it, so MUC derives them for you.

They appear in the bar marked with a ◆ and a dashed outline, ahead of your own
groups:

| Group | Members |
|---|---|
| `os:fedora`, `os:debian`, `os:rocky`, `os:ubuntu`, … | one per distribution actually present |
| `pkg:rpm`, `pkg:deb`, `pkg:pacman`, `pkg:nix`, `pkg:brew`, … | the package family, which is what `all rpm` and `all deb` mean |
| `arch:x86_64`, `arch:aarch64` | one per architecture present |
| `state:needs-reboot`, `state:has-updates` | what the fleet is currently reporting |

A derived group exists only while something matches it. Boot a Debian machine
and `pkg:deb` appears; retire the last one and it is gone. There is nothing to
create and nothing to clean up, which is the point — a list of every
distribution MUC has heard of would be noise, so the bar shows the fleet you
actually have.

Anything you can do to a group you can do to a derived one:

```bash
curl -X POST http://muc-server:8080/api/groups/pkg:rpm/update
curl -X POST http://muc-server:8080/api/groups/state:needs-reboot/reboot
```

That second one is worth noticing. A derived group's members are worked out
when the action runs, not when the page was drawn, so "reboot everything that
needs a reboot" means what is true at the moment you press it.

**They cannot be edited.** There is no renaming, no deleting, and no adding a
host — a machine joins `os:fedora` by being a Fedora box, and the dashboard
draws the controls accordingly rather than offering them and then refusing. The
expanded row shows a host's derived groups as plain labels beside its editable
ones. If you want a hand-picked set, make an ordinary group.

The `:` in the name is what keeps the two kinds apart, so it is reserved: an
ordinary group name may not contain one. Without that, a hand-made `os:fedora`
could sit beside the computed one and a group action would be ambiguous about
which set of hosts it meant.

The derived groups are also why **Ungrouped** means "in none of *your* groups".
Every host is in several derived groups, so counting those would make it
permanently empty and useless.

#### Where the distribution comes from

The package family is inferred from the OS string the host already reports —
its own `PRETTY_NAME`, the same string the dashboard uses to pick a distro
icon. Nothing has to be configured and nothing has to be upgraded: every host
already checking in is grouped, including ones running an older client.

The trade is that it is a matching table, in `server/models/derived.go`, and a
distribution it does not recognise joins **no** `os:` or `pkg:` group at all —
it still gets its `arch:` group, since the architecture is reported rather than
guessed. That silence is deliberate. Guessing is how a host ends up in `all
rpm` and gets handed a `dnf` command it cannot run; a distribution missing from
the list is a one-line fix, and a wrong guess is an incident.

SUSE is listed as `pkg:rpm`. It reaches rpm through zypper rather than dnf, but
"which hosts take an rpm" has one answer, and the `upd` script picks the right
manager per host regardless.

### What a group action does

All the members at once, not one after another. The fleet this serves is tens of
hosts rather than thousands; running a group check-in in sequence would make it
take minutes for no benefit, and the hosts enforce their own minimum gap between
commands regardless. A group of fifty finishes in about as long as the slowest
single host.

**A member that cannot take the command is skipped, not an error.** One machine
that has not opted into remote updates should not stop the other eleven being
patched. Every member comes back with its own outcome, and the report under the
action bar lists them:

| Outcome | What it means |
|---|---|
| **accepted** | The host took the command. It reports back separately, exactly as it does for the single-host button. |
| **skipped** | It was never a candidate: not opted in, no reboot pending, or not a host this server knows. |
| **refused** | The host itself said no, and said why — "an update is already running on this host", say. |
| **unreachable** | Nothing answered. The host is off, or its client no longer listens for that command. |
| **failed** | The request broke for some other reason. |

*Skipped* and *refused* are worth telling apart: the first is what the server
knew before it sent anything, the second is what the host said back.

A group reboot only reboots members that reported a pending reboot, which is
what makes it safe to press straight after a group update — it reboots what
needs it and leaves the rest alone. It uses the same **Confirm reboot** checkbox
as the per-host control, for the same reason and with no extra dialog. Check-in
and update have no checkbox; they are the ones you will press most often.

Accepted hosts get the same ⏳ indicators in their rows as if you had pressed
each button yourself, because that is all a group action is.

### Members the server does not know

A group can name a host that has never checked in, and it keeps naming a host
whose row you delete. Both are intentional. Deleting a row is a tidying gesture
— the dashboard says as much, "it will reappear when it checks in again" — so
losing the grouping you did by hand would be a poor trade; and building a group
before its machines exist is a reasonable way to work.

Such a member shows in the group's count as "not currently known", and a group
action skips it. To get rid of one for good:

```bash
curl -X DELETE http://muc-server:8080/api/groups/prod/members/retired01
```

### The same thing over the API

```bash
# make a group and fill it
curl -X POST http://muc-server:8080/api/groups -d '{"name":"prod"}'
curl -X PUT  http://muc-server:8080/api/groups/prod \
     -d '{"members":["web01","web02","db01"]}'

# run updates across it
curl -X POST http://muc-server:8080/api/groups/prod/update
```

```json
{
  "group": "prod",
  "action": "update",
  "requested": 3,
  "accepted": 2,
  "skipped": 1,
  "failed": 0,
  "results": [
    { "hostname": "db01", "outcome": "skipped", "code": "not_opted_in",
      "reason": "This host has not opted into remote updates (set allow_remote_updates: true in its client config)" },
    { "hostname": "web01", "outcome": "accepted", "id": "9f2c1b0a4d5e6f70" },
    { "hostname": "web02", "outcome": "accepted", "id": "1a2b3c4d5e6f7081" }
  ]
}
```

The status is **200 whenever the group exists and the feature is enabled**, even
when every member was skipped. The call was "fan this out and tell me what
happened", and it did; no status code can summarise a dozen different answers,
so it does not try. Read the body.

Group names ignore case — `prod` and `Prod` are one group, and cannot both
exist, because two chips that look alike and hold different hosts is the one
mistake here that goes unnoticed.

### How much this is trusted

The earlier sections say that remote updates and reboots are a convenience for a
trusted network, not an authorization boundary. That is still true and now it
matters more: **the blast radius of a group action is the whole group.** One
unauthenticated HTTP POST, from anything that can reach the dashboard, now
reboots twelve machines instead of one.

Nothing here changes who is allowed to do what — a host that has not opted in is
still untouchable, and that remains the only real gate. But two things follow
from it. Keep a group no larger than the thing you actually want to act on. And
`remote_reboot` has no business being enabled anywhere the dashboard is
reachable by something you do not trust.

Every group action is logged at WARN with the group, the action, the address it
came from and the counts, so "who rebooted production" is one `grep` away:

```bash
journalctl -u muc-server | grep "Group action"
```

## Operations log

Every update, reboot and check-in asked of a host — from its row, from a
group, or straight from the API — is written to an operations log in the
server's database, along with what the host reported afterwards. A request
the server never sent (the host had not opted in, or a reboot was not
pending) is logged too, with the reason, so "I pressed the button and
nothing happened" has an answer.

| What happened | Logged when |
|---|---|
| `requested` | The server asked, or decided not to. `outcome` says which: `accepted`, `skipped`, `refused`, `unreachable` or `failed`. |
| `running`, `succeeded`, `failed` | An update run reported its start and its end. |
| `rebooting`, `failed` | A host reported going down for a reboot, or that its reboot command failed. |
| `rebooted` | The host's next check-in showed it had booted since the request. |

A request and the results that follow it share an `id`, and a request made
through a group names the group.

Open **Operations log** in the dashboard's footer to see the whole fleet, or
**Operations log for this host** in a host's expanded details to see one
machine. From the API:

```sh
curl http://muc-server:8080/api/operations                 # newest 100, every host
curl http://muc-server:8080/api/systems/web01/operations   # one host
curl 'http://muc-server:8080/api/operations?limit=50&before=1200'   # page back
```

The log keeps the newest 10,000 entries. A host's entries stay after the
host is removed, so its history is still there to read.

## Alternatives

Instead of using this tool, you could run a cron job or systemd timer to auto-update. However, this approach has drawbacks:
- Sometimes reboots are required after updates
- Services (like Docker) may crash during updates
- You lose visibility and control over when updates are applied

This tool gives you visibility into pending updates across all your systems, allowing you to plan updates appropriately.

## License

This project is licensed under the Apache License. See the [LICENSE](LICENSE) file for details.
