# KGPanel v1

<img src="panel/internal/web/static/img/logo.png" alt="KGPanel" width="110" align="right">

Self-hosted game server management — **panel + wings** — written from scratch in Go.
A clean-room re-implementation of the panel/daemon architecture (Pelican/Pterodactyl class),
**not a fork**: no AGPL code is copied (wings-style daemon design is MIT-compatible; ours is
original code under MIT).

Runs on **Docker**, **bare Linux**, and **Windows (native .exe)**. One static binary per component.

```
┌─────────────┐   HTTP/WS    ┌─────────────┐   Docker API   ┌──────────────┐
│   PANEL     │ ───────────► │    WINGS    │ ─────────────► │  game server │
│  web UI +   │              │  node agent │   (container   │  containers  │
│  API + auth │ ◄─────────── │  power/fs/  │    lifecycle)  │  (isolated)  │
└─────────────┘              │  console    │                └──────────────┘
```

---

## Install

**One command.** On a fresh Debian/Ubuntu/RHEL/Fedora/Arch box, this installs the panel and wings
as systemd services, generates their secrets, wires the panel to its local wings, imports the
bundled game eggs, and creates your admin account:

```bash
curl -fsSL https://raw.githubusercontent.com/MrKnuckls/kgpanel/main/install.sh | sudo bash
```

When it finishes it prints the panel URL and your login. Docker is installed automatically if it is
missing. Re-running the exact same command **upgrades in place** and leaves your data, users and
servers untouched.

Then log in — your local node is already connected — pick an egg (Minecraft, FiveM, Arma Reforger
and a generic Python one ship pre-installed) and hit **New server**.

| Flag | Purpose |
|---|---|
| `--port N` / `--wings-port N` | Listen ports (default 8080 / 8081) |
| `--data-dir DIR` | Where panel state lives (default `/var/lib/kgpanel`) |
| `--admin-user NAME` / `--admin-password PASS` | Set the first admin yourself instead of generating one |
| `--version TAG` | Install a specific release instead of the latest |
| `--no-wings` | Panel only |
| `--dry-run` | Show what would happen, change nothing |
| `--uninstall` | Remove it (`--purge` also deletes data) |

`install.sh --help` lists everything.

<details>
<summary><b>Prefer Docker Compose, or installing by hand?</b></summary>

**Docker Compose** — any OS, including macOS and Windows:

```bash
git clone https://github.com/MrKnuckls/kgpanel && cd kgpanel
cp .env.example .env      # then edit: set KGPANEL_SECRET and KGWINGS_TOKEN
docker compose up -d --build
```

**Manual** — download a release and run the binaries yourself: see
[`docs/INSTALL.md`](docs/INSTALL.md), which also covers exposing the panel to the outside —
Cloudflare Tunnel, an SSH tunnel, your own reverse proxy, or Tailscale/WireGuard.

</details>

---

## ⭐ Built-in FiveM resource manager

**Start, stop and restart individual FiveM resources from the panel — no console typing, no `txAdmin`
tab-switching, no third-party addon.** This is the feature stock Pterodactyl and Pelican do **not**
ship: both leave resource control to a plugin (or to txAdmin, if you happen to run one).

![resources tab](docs/img/screenshot-resources.png)

What it does:

- **Live list, straight from the running server** — read out of FXServer's own registry, so it is
  correct for **any** resource set: QBCore, ESX, vRP, or plain cfx resources, on any profile layout.
- **Start / stop / restart any single resource** with one click, right next to it.
- **Four views:** a paged `resources` list (25 per page) plus `all`, `started` and `stopped` pills
  that show every match at once, with live counts. Filter by name inside any of them.
- **One-click install.** The panel writes the bridge resource into your server, adds it to
  `server.cfg`, and restarts — you never touch a file. Re-running it is safe: it keeps your token
  and never duplicates the config line.
- **No configuration.** The resources folder and the game port are both discovered automatically
  (see below), so it works on a bare FXServer, an fxserver-data layout, or a txAdmin profile.

| `all` — every resource, no paging | `stopped` — just the ones that are down |
|---|---|
| ![all](docs/img/screenshot-resources-all.png) | ![stopped](docs/img/screenshot-resources-stopped.png) |

### Why it needs a bridge at all

KGPanel creates game containers **without stdin**, so there is no way to type a command into a
running server — the console tab can show you output but cannot send input. Rather than fake it, the
panel installs a tiny resource (`kg_resources`, ~5 KB of Lua) that answers on the game's own HTTP
port: it lists resources and accepts `start`/`stop`/`restart`, guarded by a token stored beside it
and read back through the node's file API, so the two can never drift.

> **"Will it work on my server?"** It is deliberately built to be dropped anywhere:
> the resources folder is found by walking the file tree (so `resources/`,
> `server-data/resources` and `txData/<profile>/resources` all work — profiles are preferred,
> because that is what FXServer actually loads), and the game port is found by probing the
> server's own port allocations (so a non-standard FXServer port works with no setting to change).
>
> One honest limit: resource control is an **FXServer** feature, so it appears on FiveM servers
> only. On other games the tab says so instead of offering the button.

**Full walkthrough: [`docs/FIVEM-RESOURCES.md`](docs/FIVEM-RESOURCES.md)**

---

## Download

Grab prebuilt binaries for Linux (amd64/arm64) and Windows (native `.exe`) from
the **[Releases](https://github.com/MrKnuckls/kgpanel/releases)** page — or build
from source (`make build`).

Want the source? Use the green **Code ▾ → Download ZIP** button above, or:

```bash
git clone https://github.com/MrKnuckls/kgpanel.git
cd kgpanel
```

## Install

**Visual step-by-step walkthrough with screenshots: [`docs/GUIDE.html`](docs/GUIDE.html)**
(open it in any browser — it walks install → first run → add a game → domain + SSL on any OS)

**Full reference: [`docs/INSTALL.md`](docs/INSTALL.md)**

Covers: requirements → download → panel install (binary + systemd, or Docker
Compose) → first-run admin setup → wings install (Linux + Windows) → adding
eggs → deploying a first server → **domain + free SSL via Cloudflare (one-command
scripts for Linux/macOS/WSL *and* native Windows)** → securing, backups,
troubleshooting.

No database, no PHP, no Redis — just one binary and a JSON data directory.

## Domain + SSL in one command

Point a domain at your panel without touching your router, certs, or firewall:

```bash
# Linux / macOS / WSL
bash <(curl -fsSL https://raw.githubusercontent.com/MrKnuckls/kgpanel/main/deploy/kgpanel-cloudflare.sh) \
  --domain panel.example.com --cf-token "$CF_TOKEN" --cf-account YOUR_ACCOUNT_ID
```

```powershell
# Windows — no WSL needed
powershell -ExecutionPolicy Bypass -File deploy\kgpanel-cloudflare.ps1 `
  -Domain panel.example.com -CfToken $env:CF_TOKEN -CfAccount YOUR_ACCOUNT_ID
```

Creates the Cloudflare Tunnel, DNS record (proxied), ingress, optional
email-gate, and a boot-start cloudflared service — SSL served automatically.

**Prefer a different route?** That's one of five ways to expose the panel.
[`docs/INSTALL.md` §12](docs/INSTALL.md) also walks through:

- **SSH tunnel** — `ssh -N -L 8080:localhost:8080 you@panel-host`, then browse
  `localhost:8080`. Nothing installed on the server, nothing exposed.
- **Your own reverse proxy** — nginx / Caddy / Traefik configs, including the
  **websocket headers the live console needs** (miss these and the console
  connects and then goes silent).
- **Tailscale / WireGuard** — a private panel reachable from anywhere, with no
  DNS or certificate to manage.

| Approach | Domain needed | Ports opened | Public IP exposed |
|---|---|---|---|
| Nothing (LAN only) | no | none | no |
| Cloudflare Tunnel | yes (on Cloudflare) | none | no |
| SSH tunnel | no | none | no |
| Own reverse proxy | yes | 80/443 | **yes** |
| Tailscale / WireGuard | no | none | no |

## Screenshots

| Sign in | Dashboard (live state per server) |
|---|---|
| ![sign in](docs/img/screenshot-login.png) | ![dashboard](docs/img/screenshot-dashboard.png) |

| Server detail — power, live metrics, console | Files |
|---|---|
| ![server detail](docs/img/screenshot-server.png) | ![files](docs/img/screenshot-files.png) |

| Databases | Backups |
|---|---|
| ![databases](docs/img/screenshot-databases.png) | ![backups](docs/img/screenshot-backups.png) |

| Schedules | Users & subusers |
|---|---|
| ![schedules](docs/img/screenshot-schedules.png) | ![users](docs/img/screenshot-users.png) |

| Startup variables | Settings |
|---|---|
| ![startup](docs/img/screenshot-startup.png) | ![settings](docs/img/screenshot-settings.png) |

| Network / allocations | Activity log |
|---|---|
| ![network](docs/img/screenshot-network.png) | ![activity](docs/img/screenshot-activity.png) |

| Admin — nodes | Admin — eggs |
|---|---|
| ![nodes](docs/img/screenshot-nodes.png) | ![eggs](docs/img/screenshot-eggs.png) |

| Admin — updates (self-update) | |
|---|---|
| ![admin updates](docs/img/screenshot-updates.png) | |

## Quick start (Docker)

```bash
docker compose up -d          # panel on :8080, wings on :8081
```

First run: open the panel, complete the one-time **setup** page (creates the admin
account), then register your node (wings address + its token).

## Quick start (bare Linux)

```bash
# panel
./kgpanel --listen :8080 --data /var/lib/kgpanel --secret <random>

# wings (on each game node)
./wings --listen :8081 --token <shared-secret> --data /var/lib/wings
```

## What v1 does

- **Panel** — user auth (bcrypt + HMAC-signed tokens), server CRUD, node management,
  egg (server template) management, power control, live console streaming, audit log.
- **Wings** — runs on each game node, talks to Docker (via the CLI, no daemon-in-daemon),
  starts/stops/restarts/kills containers, streams container logs, reports real state.
- **Eggs** — declarative JSON server templates (image, startup command, stop command,
  variables, ports). Drop one in and you can deploy that game.
- **Status is evidence-based** — panel asks wings for the container's real state; it
  never trusts a regex against empty stdout. A live server never shows OFFLINE.
- **File manager** — browse, edit, upload, rename and delete on a running server. Download any
  file on its own, or any **folder as a `.zip`** built on the fly and streamed straight to you —
  archiving a 90 MB folder costs the panel no memory.
- **Backups** — create, download, restore and rotate per server.
- **Startup report** — the console tab opens with a summary of the last boot: whether the database
  came up (and the line that decided it), how many resources started, which failed, warnings and
  errors, and how long it took. Only the current boot is counted. Re-checks itself at 3/10/25/50/90s
  after a power action. Same idea as txAdmin's banner, for servers that aren't FiveM.
- **Schedules** — cron-style tasks per server (restart, backup, command).
- **Subusers** — hand someone one server with `view` / `control` / `admin` and nothing else.
- **FiveM resource manager** — see [above](#-built-in-fivem-resource-manager).
- **Live console** — opens with the current run's recent output, then streams continuously.
  Reconnects on its own after a wings restart, a network blip or a laptop sleep (capped backoff,
  forever), and reconnects the moment you come back to the tab.
- **Branding** — themeable palette + logo, GitHub-dark look. The whole UI keys off CSS custom
  properties in `panel/internal/web/static/css/kg.css`, so re-skinning is a few variable overrides.

## Configuration

Everything is a flag or an env var (env wins), so the same binary runs under Docker Compose or bare.

| Env var | Flag | Default | Purpose |
|---|---|---|---|
| `KGPANEL_SECRET` | `--secret` | — (**required**) | Signs login tokens. `openssl rand -hex 32` |
| `KGPANEL_DATA` | `--data` | `./data` | Where the JSON state lives. Back this up. |
| `KGPANEL_LISTEN` | `--listen` | `:8080` | Panel listen address |
| `KGPANEL_UPDATE_URL` | `--update-url` | this repo's releases | Self-update feed |
| `KGWINGS_TOKEN` | `--token` | — (**required** on wings) | Shared panel↔wings secret; must match |
| `KGPANEL_SITE_FEED` | `--site-feed` | *(empty)* | Optional public status feed — see below |

**`KGPANEL_SITE_FEED`** configures the no-auth `GET /api/public/status` endpoint that a website can
poll for live server state. It is optional and works unset: the feed then reports every server you
have, with a slug derived from its name. Set it as one line of JSON to pin site URLs, mark games you
don't host as deliberately offline, or attach per-game player lists:

```json
{
  "host": "203.0.113.10",
  "slugs":   {"palworld": "<server-id>"},
  "offline": {"dayz": "DayZ"},
  "probes":  {"palworld": {"url": "http://127.0.0.1:8212/v1/api/players",
                           "user": "admin", "pass": "<password>"}},
  "rcon":    {"arma": {"addr": "127.0.0.1:2303",
                       "config": "/var/lib/wings/servers/<server-id>/files/config.json"}}
}
```

Use `config` rather than `pass` for RCON: the password is then read out of the game's own server
config file, so no secret has to be duplicated into the panel's environment.

Rather than inline JSON you can point at a file with a leading `@` — easier in a systemd unit, and
it lets the file be `chmod 600`:

```
--site-feed @/etc/kgpanel/site-feed.json
```

See [`.env.example`](.env.example) for a copy-paste template.

## Layout

```
panel/     Go web panel (API + embedded UI)        → kgpanel binary
wings/     Go node agent (Docker lifecycle)         → wings binary
panel/internal/eggs/   JSON server templates, compiled into the binary
deploy/    Dockerfiles (multi-stage) + helper scripts
docs/      install guide, architecture notes, FiveM resource-manager walkthrough
```

## Roadmap (post-v1)

- Postgres/SQLite backend behind the storage interface (v1 uses JSON files)
- Multi-node dashboard with per-node resource graphs
- Egg marketplace / one-click install scripts per egg
- More first-class game integrations alongside the FiveM resource manager

## License

MIT — original code. Not derived from Pelican or Pterodactyl.
