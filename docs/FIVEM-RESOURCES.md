# FiveM resource manager

Start, stop and restart individual resources on a running FiveM (FXServer) server, from the panel.

![the resources tab](img/screenshot-resources.png)

---

## 1. Why this exists

Every panel in this class — Pterodactyl, Pelican, and KGPanel itself — runs each game server in a
container the panel can start, stop and read logs from. What they cannot do is **type a command into
a running server**: the container is created without stdin, so the console is read-only.

For most games that is fine. For FiveM it is not: a resource crash, a stuck map, or a script you just
edited all need `ensure <name>` / `stop <name>` / `restart <name>` against the live server, and doing
that normally means a restart of the whole server — kicking every player — or opening txAdmin.

So KGPanel installs a ~5 KB Lua resource (`kg_resources`) into your server. It answers on the game's
own HTTP port and exposes the live resource list plus start/stop/restart. The panel calls it over the
node's network; the player-facing port is untouched.

## 2. How it compares

| | resource list | start / stop / restart | weather in core |
|---|---|---|---|
| **KGPanel v1** | ✅ live, from the server | ✅ per resource, one click | ✅ already there |
| Pterodactyl | ❌ | ❌ | — (third-party addon exists on the market) |
| Pelican | ❌ | ❌ | — ("plugins can add features Pelican doesn't have by default") |
| txAdmin | ✅ | ✅ | bundled with FXServer, separate from your panel |

Pterodactyl and Pelican both leave this to plugins. If you run txAdmin you already have a version of
it — but in a second web app, on a separate login, next to the panel rather than inside it.

## 3. Install it — the button

You need **`control`** permission on the server (admin, or a subuser with control).

<details open>
<summary><b>Step 1 — open the server's <code>resources</code> tab</b></summary>

Pick your FiveM server in the sidebar, then click **resources** in the tab list on the right.

If the bridge is not installed yet you get this:

![install prompt](img/screenshot-resources-install.png)

</details>

<details open>
<summary><b>Step 2 — click <code>⤓ install resource manager</code></b></summary>

Confirm the prompt. The panel then:

1. finds your server's resources folder,
2. writes `kg_resources/fxmanifest.lua` and `kg_resources/server.lua` into it,
3. generates a random 64-character `token.txt` next to them,
4. appends `ensure kg_resources` to `server.cfg` (only if it is not already there),
5. restarts the server so FXServer loads it.

That is the whole install. The tab fills in on its own — usually within 30 seconds of the restart.

</details>

<details open>
<summary><b>Step 3 — you're done</b></summary>

![installed](img/screenshot-resources.png)

Re-running the install is safe and idempotent: it keeps your existing token and never adds a second
`ensure` line.

</details>

### What it will not do

- It only appears on **FiveM servers**. On anything else the tab says the manager is unavailable
  rather than offering a button that cannot work.
- It will not overwrite a hand-made install — if `kg_resources` is already on the server, the panel
  uses it and reads its existing token.

## 4. Install it — by hand

Prefer to see what you are putting on your box? Copy the two files from
[`panel/internal/api/bridge/`](../panel/internal/api/bridge/) into
`<server>/resources/kg_resources/`, add a `token.txt` beside them containing a long random string,
and put `ensure kg_resources` in `server.cfg`. Restart once. The panel reads the same `token.txt`
through the node's file API, so the two can never disagree.

```bash
# on the node, from the server's data directory
mkdir -p resources/kg_resources
cp fxmanifest.lua server.lua resources/kg_resources/
head -c 32 /dev/urandom | xxd -p -c 64 > resources/kg_resources/token.txt
echo 'ensure kg_resources' >> server.cfg
```

Keep `token.txt` out of version control — it is what stops anyone who can reach the game port from
issuing commands to your server.

## 5. Using it

The row above the table is the whole control surface:

| Control | What it does |
|---|---|
| **⟳ refresh** | re-reads the list from the server |
| **resources** | the paged view — 25 per page, with `page 1 / 5` at the bottom |
| **all (101)** | every resource the server knows about, no paging |
| **started (85)** | only running resources |
| **stopped (16)** | only stopped/crashed resources — the fastest way to find what broke |
| **filter by name…** | narrows whichever view you are in |

Every row has **↻ restart** and **■ stop** (or **▶ start** for a stopped resource). The counts on the
pills are live.

| `all` — everything at once | `started` — only what's up | `stopped` — just what's down |
|---|---|---|
| ![all](img/screenshot-resources-all.png) | ![started](img/screenshot-resources-started.png) | ![stopped](img/screenshot-resources-stopped.png) |

Actions are written to the panel's audit log with the resource name, so you can see who bounced what.

## 6. How it finds things (and why it works on your server)

Two things vary between FiveM installs, and the panel configures neither by looking at yours:

**The resources folder.** Bare installs keep resources in `resources/`. txAdmin-managed servers keep
them in `txData/<profile>/resources/` — and *also* have a `resources/` folder that FXServer ignores.
The panel walks the file tree to a bounded depth looking for folders called `resources`, ranks txAdmin
profiles first (because that is what the server actually loads), and confirms the one it picked by
checking the `server.cfg` next to it. Category folders like `resources/[local]/kg_resources` are
found too.

**The game port.** FXServer answers its HTTP resource routes on the port from `endpoint_add_tcp`,
which is 30120 by default but does not have to be. Rather than assume, the panel probes the server's
own port allocations — 30120 first, so the common case costs one request — and remembers which one
answered. Point your server at a non-standard port and it still works, with nothing to set.

The resource list itself never involves the filesystem: it comes from `GetResourceByFindIndex` on the
running server, so it is the server's own view of itself, whatever framework you run.

## 7. Security

- Every bridge route requires the token from `token.txt`. No token, no response — requests without it
  get `{"ok":false,"error":"unauthorized"}`.
- The panel reads that token through the node's file API and injects it server-side: it is never sent
  to the browser, and never appears in a panel API response.
- Resource names are restricted to the characters FiveM itself allows, so a name cannot smuggle a
  command into `ExecuteCommand`.
- The panel only ever sends `ensure`, `stop` or `restart` — never arbitrary console input.

If you would rather the game port were not reachable at all, keep the panel and node on a private
network and expose only the ports your players need. The manager talks to `host:port` of the node, so
it works over a LAN or a private interface with no extra configuration.

## 8. Troubleshooting

| Symptom | Cause and fix |
|---|---|
| Tab says *"isn't installed on this server yet"* | Normal before you install. Click the button. |
| *"did not answer on any allocated port"* | The server is stopped, or still booting after a restart. Start it and hit ⟳. |
| *"answered but rejected the panel's token"* | `token.txt` and the panel disagree — usually a hand-edited install. Re-run the installer; it regenerates the token and restarts. |
| *"could not find a resources folder"* | Not an FXServer container, or it has not finished installing. |
| Install ran but the tab stays empty | FXServer had not finished booting. The panel polls for ~2 minutes; hit ⟳ after it comes up. |
| A resource restarts but immediately stops again | That is your resource failing, not the manager — check the console tab for its error. |

## 9. Uninstall

Stop the server, delete `<profile>/resources/kg_resources/`, and remove the `ensure kg_resources`
line from `server.cfg`. Nothing else in the panel depends on it; the tab simply goes back to offering
the install button.
