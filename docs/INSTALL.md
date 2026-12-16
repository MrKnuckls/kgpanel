# Installing KGPanel

KGPanel is a self-hosted game server management panel. It ships as two small
static binaries — **panel** (web UI + API) and **wings** (node agent that runs
on each game server box) — plus a Docker Compose option.

This guide walks you through installing both, first-run setup, and deploying
your first game server. It follows the same shape as the panel-host docs you
may know (Pterodactyl/Pelican style), but KGPanel has **no database, no PHP,
no Redis** — data lives in plain JSON files and everything is a single Go
binary, so there is far less to break.

> Prefer pictures? See the **screenshot walkthrough** at
> [`docs/GUIDE.html`](GUIDE.html) — open it in a browser and follow along.

---

## Install in one command

If you just want it running, on a fresh Linux box this is the whole thing:

```bash
curl -fsSL https://raw.githubusercontent.com/MrKnuckls/kgpanel/main/install.sh | sudo bash
```

It installs the panel and wings as systemd services, generates their secrets,
connects the panel to its local wings, imports the bundled game eggs, and
creates your admin account — then prints the panel URL and your login. Docker is
installed automatically if it is missing.

Re-running the same command **upgrades in place** and leaves your data, users
and servers untouched. `install.sh --help` lists the options (`--port`,
`--data-dir`, `--admin-password`, `--version`, `--no-wings`, `--uninstall`,
`--dry-run`).

**Everything below is the manual route.** Read on if you want to control each
step yourself, install on Windows, use Docker Compose, or configure a node on a
different machine from the panel.

---

Here's what the panel looks like. (Screenshots are from the dev build with
sample data — your install will look the same.)

| Sign in | Dashboard |
|---|---|
| ![sign in](img/screenshot-login.png) | ![dashboard](img/screenshot-dashboard.png) |

| Server detail (power + console) | Admin → nodes |
|---|---|
| ![server detail](img/screenshot-server.png) | ![admin nodes](img/screenshot-nodes.png) |

| Admin → updates (self-update) |
|---|
| ![admin updates](img/screenshot-updates.png) |

---

## 1. Requirements

### Panel host

| Requirement | Minimum |
|---|---|
| OS | Linux (x86_64 or arm64), or Windows 10/11 |
| RAM | 512 MB |
| Disk | 200 MB |
| Ports | **8080** (panel web UI) |
| Docker | optional (only if using Docker Compose) |

### Wings node (the box running game servers)

| Requirement | Minimum |
|---|---|
| OS | Linux (x86_64/arm64) or Windows with Docker Desktop |
| RAM | 2 GB + whatever your games need |
| Ports | **8081** (wings API, panel → wings) + the game ports themselves |
| Docker | **Docker Engine required** (or Docker Desktop on Windows) |
| docker CLI | required — wings drives the daemon through the `docker` CLI |

> Each game server runs in its own container with a memory + CPU cap, so one
> node can host many servers without them interfering.

---

## 2. Download

Grab the latest binaries from the **Releases** page on GitHub:

- `kgpanel-linux-amd64` / `kgpanel-linux-arm64` — panel for Linux
- `kgpanel-windows-amd64.exe` — panel for Windows
- `wings-linux-amd64` / `wings-linux-arm64` — wings for Linux
- `wings-windows-amd64.exe` — wings for Windows

Or build from source:

```bash
git clone https://github.com/MrKnuckls/kgpanel.git
cd kgpanel
make build          # produces dist/kgpanel and dist/wings
```

---

## 3. Install the panel (Linux — binary)

```bash
# 1. move the binary into place
sudo install -m 0755 kgpanel-linux-amd64 /usr/local/bin/kgpanel

# 2. data directory (state lives here — back it up)
sudo mkdir -p /var/lib/kgpanel

# 3. generate a secret for signing login tokens — SAVE THIS
openssl rand -hex 32

# 4. run once to verify
sudo kgpanel --listen :8080 --data /var/lib/kgpanel --secret <the-secret-above>
```

Stop it (Ctrl+C) once you see `KGPanel listening on :8080`, then set it up as a
service with systemd:

```ini
# /etc/systemd/system/kgpanel.service
[Unit]
Description=KGPanel
After=network.target

[Service]
ExecStart=/usr/local/bin/kgpanel --listen :8080 --data /var/lib/kgpanel --secret YOUR_SECRET_HERE
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now kgpanel
sudo systemctl status kgpanel
```

Your panel is now live at `http://<server-ip>:8080`.

---

## 4. Install the panel (Docker Compose)

```bash
# clone the repo
git clone https://github.com/MrKnuckls/kgpanel.git
cd kgpanel

# set your secrets
cp .env.example .env
#   KGPANEL_SECRET=<random hex 32>
#   KGWINGS_TOKEN=<random string>

docker compose up -d --build
```

The panel comes up on `:8080` and wings on `:8081` (both in one stack). Skip to
**Section 7 (first run)**.

---

## 5. First run — create your admin account

Open `http://<server-ip>:8080`. You'll see the sign-in page. Because no
accounts exist yet, **any username + a password of 8+ characters creates your
admin account on first login** — do this once, then use those credentials from
then on.

> The panel only accepts anonymous setup while it has **zero** users. After
> that, logins are verified normally.

Log out and sign back in to confirm. The profile chip in the top bar should
show `you · admin`.

---

## 6. Add a node (the box running your games)

In the panel:

1. Click **admin** (top right) → **nodes** tab
2. Enter:
   - **name** — anything, e.g. `tower`
   - **url** — `http://<wings-host>:8081`
   - **wings token** — the same `KGWINGS_TOKEN` value you set on wings
3. Click **add**

## 7. Install wings

### Linux

```bash
sudo install -m 0755 wings-linux-amd64 /usr/local/bin/wings
sudo mkdir -p /var/lib/wings
```

Systemd unit:

```ini
# /etc/systemd/system/wings.service
[Unit]
Description=KG Wings
After=docker.service
Requires=docker.service

[Service]
ExecStart=/usr/local/bin/wings --listen :8081 --token YOUR_WINGS_TOKEN --data /var/lib/wings
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now wings
sudo systemctl status wings
```

### Windows

1. Install **Docker Desktop** and make sure the docker CLI is on your PATH
2. Create `C:\ProgramData\wings\` (or anywhere)
3. Run from a terminal:

```bat
wings-windows-amd64.exe --listen :8081 --token YOUR_WINGS_TOKEN --data C:\ProgramData\wings
```

Verify wings is up: `http://<wings-host>:8081/v1/health` should return
`{"status":"ok",...}`.

---

## 8. Add an egg (game template)

Eggs define how a game runs: docker image, startup command, stop command,
ports. Back in the panel admin → **eggs** tab:

1. **name** — e.g. `Minecraft (Paper)`
2. **docker image** — e.g. `ghcr.io/parkervcp/yolks:java_17` (any image that
   runs your game; for a first test `python:3.12-slim` works)
3. **startup** — e.g. `java -Xmx{{MEM}}M -jar server.jar`
4. **stop command** — what to send on graceful stop, e.g. `stop`
5. **ports** — comma separated, e.g. `25565/tcp`
6. **variables** — `{{VAR}}` names used in startup, e.g. `MEM,JAR`

Example eggs ship in the repo under `panel/internal/eggs/` (they are compiled
into the panel binary and imported automatically on first run, so you only need
this folder if you want to add your own).

---

## 9. Create your first server

1. On the dashboard click **+ new server**
2. Pick your egg and node, set memory (MB) + cpu %, and the ports the egg
   exposes
3. Click **create**

You'll see it in the grid. Open it:

- **power** buttons start/restart/stop/kill the container (kill is not in the
  UI on purpose — a hard kill should be deliberate)
- **console** streams the live container log; type a command and press Enter
  to send it to the server's stdin
- the status badge reports what wings actually observes on the container —
  a running game never shows OFFLINE because a log regex disagreed

---

## 10. FiveM: turn on the resource manager

KGPanel can start, stop and restart individual FiveM resources from the panel — no console typing,
no txAdmin, and no third-party addon. Stock Pterodactyl and Pelican do not ship this; both leave
resource control to a plugin.

It works on **any** FXServer, with nothing to configure: the panel finds the resources folder by
walking the server's file tree (bare `resources/`, `server-data/resources`, and
`txData/<profile>/resources` all work — profiles are preferred, because that is what FXServer
actually loads) and finds the game port by probing the server's own port allocations, so a
non-standard FXServer port needs no setting either.

**Turn it on**

1. Open the FiveM server in the panel and click the **resources** tab.
2. Click **⤓ install resource manager** and confirm the prompt.
3. The panel writes the bridge into the server's resources folder, adds `ensure kg_resources` to
   `server.cfg`, and restarts the server so it loads. The list appears within about 30 seconds.

That is the whole install — no files to copy, no config to edit. It needs `control` permission on
the server; nothing is installed panel-side.

**Using it**

| Control | What it does |
|---|---|
| `resources` | The paged view — 25 per page, with `page 1 / 5` at the bottom. |
| `all (N)` | Every resource the server knows about, no paging. |
| `started (N)` | Only running resources. |
| `stopped (N)` | Only stopped/crashed resources. |
| `filter by name…` | Narrows whichever view you are in. |

Every row has **↻ restart** and **■ stop** (or **▶ start** for a stopped resource). Actions are
written to the panel's audit log with the resource name.

**Notes**

- Re-running the install is idempotent: it keeps the existing token and never adds a second
  `ensure` line.
- The bridge is a ~5 KB Lua resource, kept in `panel/internal/api/bridge/` and embedded in the
  `kgpanel` binary with `go:embed`, so the installer works with nothing else checked out.
- `token.txt` guards the bridge and is generated per install. It is gitignored — never commit one.
- The tab appears on every server; on anything that is not an FXServer it explains itself rather
  than offering a button that cannot work.
- **Uninstall:** stop the server, delete `<profile>/resources/kg_resources/`, and remove the
  `ensure kg_resources` line from `server.cfg`.

Full walkthrough with screenshots: [`FIVEM-RESOURCES.md`](FIVEM-RESOURCES.md).

## 11. Auto-updating (push an upgrade, all clients follow)

KGPanel ships with a **self-updater built in**. When you publish a new release
(with the exact tag format `v1.2.3`), every installed panel and wings can
update **itself** — no SSH, no re-downloading, no manual binary swap.

How it works:

1. You tag a release → GitHub Actions builds all 6 platform binaries, generates
   `checksums.txt` (sha256 per binary) and publishes the release.
2. Each panel/wings checks the release feed (`/api/update/check` on panel,
   `/v1/update/check` on wings) — by default GitHub's latest release, or a
   custom feed via `--update-url` / `KGPANEL_UPDATE_URL` / `KGWINGS_UPDATE_URL`.
3. If a newer version exists, it downloads the binary **matching its own
   platform** (panel on Windows fetches `kgpanel-windows-amd64.exe`, etc),
   verifies the sha256 against `checksums.txt`, swaps the running binary, and
   restarts itself.

### In the UI

admin → **updates** tab → *check for update* / *apply update*. The panel tells
you what version it found and swaps itself with one click.

### From the CLI

```bash
# panel
curl -X POST http://localhost:8080/api/update -H "Authorization: Bearer <token>"

# wings
curl -X POST http://localhost:8081/v1/update -H "X-KG-Token: <wings-token>"
```

### Publishing a release

```bash
git tag v0.2.0 && git push origin v0.2.0
```

That's it — Actions builds, checksums, and attaches to a GitHub release, and
all your deployed panels/wings pick it up on their next check.

> Safety: the swap is atomic. On Windows the running `.exe` is renamed to
> `.old` first, the new binary moved in, the new process started, then the old
> exits — a failed swap rolls back. Checksums are verified before anything is
> replaced; a mismatch aborts the update.

---

## 12. Add a domain name + free SSL (works on any OS)

Your panel works fine on `http://<ip>:8080`, but for a public panel you want a
domain with HTTPS. KGPanel does this through **Cloudflare** — a tunnel from
your panel to Cloudflare's edge, which **serves SSL automatically** (valid
cert, auto-renewed, nothing to buy or install). DNS, tunnel, ingress, and SSL
are all API-driven, so the whole thing is scriptable and identical on every OS.

> Why a tunnel instead of opening ports? No port forwards, no firewall holes
> on your router, no public exposure of your panel's real IP, and SSL is free
> and automatic. Games themselves still publish their own ports (8211/udp etc)
> — the tunnel fronts the *panel*, not the game traffic.

Also note: the tunnel only exposes the **panel** (`:8080`). Wings (`:8081`)
finds the panel over your LAN/private network and is never reachable from the
internet — game ports stay local too (or forwarded deliberately).

### Pick your approach

You do not have to use Cloudflare. All of these work; pick by what you already
have and who needs in.

| Approach | What you need | Good for | Public IP exposed? |
|---|---|---|---|
| **Nothing at all** | — | panel on your own LAN | no |
| **Cloudflare Tunnel** (A / B below) | a domain on Cloudflare | a real HTTPS URL, no port forwarding, free SSL | no |
| **SSH tunnel** (Option C) | SSH access to the panel host | reaching the panel from your laptop, nothing installed on the server | no |
| **Your own reverse proxy** (Option D) | a domain, ports 80/443 open | you already run nginx / Caddy / Traefik | yes |
| **Tailscale / WireGuard** (Option E) | the VPN on both ends | a private panel for a few trusted people | no |

They combine — plenty of setups run a VPN for admin *and* a tunnel for a public
status page. If you're not sure, Option A is the least work and the least
exposure.

### Option C — SSH tunnel (no domain, nothing installed on the server)

If you can SSH to the panel's host, you can reach the panel without exposing
anything at all. Run this **on the machine you're browsing from**:

```bash
ssh -N -L 8080:localhost:8080 you@panel-host
```

Then open `http://localhost:8080`. The traffic rides inside SSH, so it's
encrypted and nothing is reachable from the internet. Add `-f` to background it.
Windows has the same `ssh` built in (PowerShell):

```powershell
ssh -N -L 8080:localhost:8080 you@panel-host
```

Variations worth knowing:

- panel on a *different* host than the SSH box: `ssh -N -L 8080:10.0.0.5:8080 you@gateway`
- local port 8080 already taken: `-L 9090:localhost:8080`, then browse `http://localhost:9090`

The catch: only you, only while the command is running, and no HTTPS — so
browsers will call it "not secure". Perfect for setup and occasional admin;
use Option A or E if it's your daily driver.

### Option D — your own reverse proxy (nginx / Caddy / Traefik)

Already running a web server? Point it at the panel and let it handle TLS. This
is the one option that needs inbound ports open, and your public IP is visible.

**Caddy** — the entire config, certificate included:

```
panel.example.com {
    reverse_proxy 10.0.0.5:8080
}
```

**nginx** + certbot:

```nginx
server {
    listen 443 ssl;
    server_name panel.example.com;

    location / {
        proxy_pass http://10.0.0.5:8080;
        proxy_http_version 1.1;
        # the console is a websocket — without these it connects then goes dead
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        # an idle console is normal traffic, so don't time it out
        proxy_read_timeout 3600s;
    }
}
```

```bash
sudo certbot --nginx -d panel.example.com
```

⚠️ **The websocket headers are the part people miss.** The live console is a
websocket connection, and a proxy that doesn't forward `Upgrade` and
`Connection` will show the console open and then go silent forever. Same for
any proxy, including Traefik — make sure websockets are enabled and the read
timeout is generous.

### Option E — Tailscale / WireGuard (private network)

Put Tailscale on the panel host and on every device you want to admin from,
then browse to the panel's Tailscale IP (or MagicDNS name) on port `8080`.
Nothing is on the public internet, there's no DNS record or certificate to
manage, and it works from anywhere you have the VPN. WireGuard does the same
job if you'd rather run it yourself. Best when the panel is for you and a
couple of trusted people rather than the whole internet.

### Option A — one command (recommended)

You need a domain whose DNS is already on Cloudflare, plus three values:

| Value | Where to get it | Example |
|---|---|---|
| API token | Cloudflare dashboard → My Profile → API Tokens (zone edit permission) | `cfat_...` |
| Account ID | dashboard → right sidebar (scroll down) | 32-hex |
| Your domain | a zone in that account | `panel.example.com` |

Then run the matching script for your OS — nothing else to install:

**Linux / macOS / WSL** (bash):

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/MrKnuckls/kgpanel/main/deploy/kgpanel-cloudflare.sh) \
  --domain panel.example.com \
  --cf-token "$CLOUDFLARE_API_TOKEN" \
  --cf-account YOUR_ACCOUNT_ID
```

**Windows** (native PowerShell — no WSL, no bash needed):

```powershell
powershell -ExecutionPolicy Bypass -File kgpanel-cloudflare.ps1 `
  -Domain panel.example.com -CfToken $env:CF_TOKEN -CfAccount YOUR_ACCOUNT_ID
```

Optional flags (both scripts):

| Flag (bash / PowerShell) | Meaning |
|---|---|
| `--backend` / `-Backend` | where the panel actually is (default `http://localhost:8080`; use the panel's host:port when panel and tunnel aren't on the same box) |
| `--access` / `-Access` | gate the panel behind a Cloudflare email login — repeat for several emails |
| `--dry-run` / `-DryRun` | check credentials + zone + tunnel without changing anything |
| `--tunnel` / `-Tunnel` | name of the tunnel to use/create (default `kgpanel`) |

What it does, step by step:

1. verifies your API token
2. finds your Cloudflare zone from the domain
3. creates a Cloudflare Tunnel (or reuses one with the same name)
4. adds the DNS record — `panel.example.com` → tunnel, **proxied** (orange cloud)
5. programmes the tunnel ingress: `panel.example.com → your backend` (404 catch-all last)
6. (`--access`) adds a Cloudflare Access app so only your email(s) can open the panel
7. installs and runs cloudflared — as a Docker container, or a boot-started
   service (systemd on Linux, Scheduled Task on Windows)
8. verifies `https://panel.example.com` answers

From then on, open `https://panel.example.com` — padlock and all.

### Option B — manual (dashboard, any OS, no scripts)

If you'd rather click than script:

1. **Cloudflare dashboard → Zero Trust → Networks → Tunnels → Create a
   tunnel** (cloudflared type) — name it and copy the token it shows.
2. In the tunnel's **Public Hostname** tab, add `panel.example.com` → service
   `HTTP` → `localhost:8080` (or your panel's host:port).
3. Run the cloudflared install one-liner the wizard shows for your OS (Linux,
   macOS, Windows — even Windows Service mode). It connects the tunnel
   outbound, so **no router config is needed**.
4. DNS is automatic for in-dashboard tunnels (the CNAME is added for you).
   Make sure it shows **Proxy status: Proxied** — that's the SSL part.
5. (Optional lock-down) Zero Trust → Access → Applications → Add an app →
   pick your panel domain → add a policy like *Allow: specific email* → save.
   Everyone else gets a Cloudflare login challenge before the panel loads.

**That's the whole SSL story**: since the tunnel runs behind Cloudflare's
proxy, Cloudflare terminates TLS and issues/renews the certificate itself.
You never touch certs, ports, or the router for the panel's HTTPS.

### Verify

```bash
curl -sI https://panel.example.com | head -3
```
Expect `HTTP/2 200` (or `302/307` → the panel's login redirect — still fine).
If the Access gate is on you'll see `401`/`403` from Cloudflare — expected.

### Decommissioning

```bash
# bash — removes the tunnel + DNS record (keeps cloudflared installed)
bash deploy/kgpanel-cloudflare.sh --domain panel.example.com \
  --cf-token "$TOKEN" --cf-account "$ACCT" --uninstall
```
Or in the dashboard: Zero Trust → Tunnels → your tunnel → … → Delete, and
delete the DNS record on the domain's DNS page.

---

## 13. Securing it (beyond the tunnel)

- Whichever route you chose in section 12, the panel is the only thing exposed —
  keep it that way. Options A, C and E never publish a port at all.
- Run wings on a host that is **only reachable from your panel** (a private
  network / VLAN). Game servers are a common attack surface — keep them
  isolated from everything else.
- Rotate `KGPANEL_SECRET` and wing tokens by re-creating the node entry if a
  machine is ever compromised.

---

## 14. Backups & lifecycle

The panel's state lives entirely in the files under `--data`:

- `users.json`, `nodes.json`, `eggs.json`, `servers.json`, `audit.json`

Backing up = copying that directory (do it after stopping the panel, or just
copy — writes are atomic rename-replace). Restore = same directory back.

---

## 15. Troubleshooting

| Symptom | Fix |
|---|---|
| Panel says `secret is required` | Pass `--secret` or set `KGPANEL_SECRET` |
| Wings: `docker: executable file not found` | install the docker CLI on the node |
| Status shows `unreachable` | panel can't reach `http://wings-host:8081` — check firewall/port 8081 |
| Status shows `missing` | the server's container doesn't exist yet — cast a power signal (start) so wings creates it |
| Console says disconnected | wings is down, or the server container is stopped |
| Setup page gone / login rejected | an admin already exists — use those credentials |
| `Invalid login` on GitLab gut-check | that's GitLab, not KGPanel 😄 — see your repo's README |

---

## 16. Windows .exe notes

The Windows binaries are real native executables — no WSL, no emulation. Both
panel and wings run as console processes under Windows.

- **panel**: works out of the box (JSON data dir, embedded web UI)
- **wings**: requires **Docker Desktop** running, with `docker` on PATH —
  wings controls the same Docker Engine your containers run on
- To run as a service on Windows, use NSSM:

```bat
nssm install KGPanel "C:\kgpanel\kgpanel-windows-amd64.exe" --listen :8080 --data C:\kgpanel\data --secret YOUR_SECRET
nssm start KGPanel
```

---

## Production checklist (v1 status)

- [x] Auth with signed 30-day tokens, bcrypt password hashes
- [x] Audit trail (logins, power, CRUD)
- [x] Evidence-based status (wings reports real container state)
- [x] Isolated containers with memory + CPU caps
- [ ] File manager (v2)
- [ ] Backups & restore (v2)
- [ ] Install scripts per egg (v2)
