# kg_resources — the FiveM resource-manager bridge

**You do not install this by hand.** The panel writes it for you.

Open a FiveM server in the panel → **resources** tab → **install resource manager**.
The panel copies the bridge into that server's resources folder, generates a
`token.txt`, adds `ensure kg_resources` to `server.cfg`, and restarts the server.

## Where the files actually live

| File | Path in this repo |
|---|---|
| `fxmanifest.lua` | `panel/internal/api/bridge/fxmanifest.lua` |
| `server.lua` | `panel/internal/api/bridge/server.lua` |

They are embedded into the `kgpanel` binary with `go:embed` so the installer
works on a running panel with nothing else checked out. That embedded copy is
the single source of truth — this folder is only here to say so, and to keep
the old path from looking like a second copy to maintain.

## Installing by hand (advanced)

If you would rather not use the button, copy those two files into
`<server>/resources/kg_resources/` (or any category folder inside `resources/`),
create a `token.txt` beside them with a long random string, and add
`ensure kg_resources` to the server's `server.cfg`. The panel reads the same
`token.txt` through the node's file API, so the two can never drift.

Keep `token.txt` out of version control — it is what stops anyone who can reach
the game port from issuing commands.
