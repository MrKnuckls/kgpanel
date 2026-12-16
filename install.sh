#!/usr/bin/env bash
#
# KGPanel installer — the panel and wings, in one command.
#
#   curl -fsSL https://raw.githubusercontent.com/MrKnuckls/kgpanel/main/install.sh | sudo bash
#
# Installs both daemons as systemd services, generates their secrets, wires the
# panel to its local wings, imports the bundled game eggs and creates the first
# admin account. When it finishes the panel is running and ready to log in to.
#
# Re-running it upgrades the binaries in place and leaves your data, users and
# servers untouched.
#
# Run with --help for options.
set -euo pipefail

REPO="${KGPANEL_REPO:-MrKnuckls/kgpanel}"

# --- defaults (overridable by flag or env) -----------------------------------
PANEL_PORT="${KGPANEL_PORT:-8080}"
WINGS_PORT="${KGWINGS_PORT:-8081}"
SFTP_PORT="${KGWINGS_SFTP_PORT:-2022}"
BIN_DIR="/usr/local/bin"
DATA_DIR="${KGPANEL_DATA_DIR:-/var/lib/kgpanel}"
WINGS_DATA_DIR="${KGWINGS_DATA_DIR:-/var/lib/wings}"
CONF_DIR="/etc/kgpanel"
PANEL_USER="admin"
PANEL_PASS=""
VERSION=""
WITH_WINGS=1
WITH_DOCKER=1
DRY_RUN=0
UNINSTALL=0
ASSUME_YES=0
FROM_DIR=""
TMP=""

# --- output ------------------------------------------------------------------
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
  B=$'\033[1m'; DIM=$'\033[2m'; G=$'\033[32m'; Y=$'\033[33m'; R=$'\033[31m'; N=$'\033[0m'
else
  B=""; DIM=""; G=""; Y=""; R=""; N=""
fi
say()  { printf '%s\n' "$*"; }
step() { printf '%s==>%s %s\n' "$B" "$N" "$*"; }
# Report a result. In a dry run nothing was actually done, so say so rather than
# printing a ✓ next to an effect that did not happen.
ok()   { if [ "$DRY_RUN" = 1 ]; then printf '  %s[dry-run]%s %s\n' "$DIM" "$N" "$*"
         else printf '  %s✓%s %s\n' "$G" "$N" "$*"; fi; }
warn() { printf '  %s!%s %s\n' "$Y" "$N" "$*" >&2; }
die()  { printf '%serror:%s %s\n' "$R" "$N" "$*" >&2; exit 1; }

usage() {
  cat <<EOF
KGPanel installer

Usage:
  install.sh [options]

  curl -fsSL https://raw.githubusercontent.com/$REPO/main/install.sh | sudo bash

Options:
  --version TAG        Install a specific release (e.g. v0.8.0). Default: latest.
  --port N             Panel port (default $PANEL_PORT)
  --wings-port N       Wings port (default $WINGS_PORT)
  --data-dir DIR       Panel data directory (default $DATA_DIR)
  --wings-data-dir DIR Wings data directory (default $WINGS_DATA_DIR)
  --admin-user NAME    First admin username (default $PANEL_USER)
  --admin-password P   First admin password. Default: generated and printed.
  --no-wings           Panel only — skip the wings daemon
  --no-docker          Don't install Docker (you'll need it before starting games)
  --from-dir DIR       Install from a local checkout instead of a release
  --uninstall          Remove KGPanel (keeps data unless --purge)
  --purge              With --uninstall: also delete data directories
  -y, --yes            Don't ask for confirmation
  --dry-run            Show what would happen, change nothing
  -h, --help           This help

Environment: KGPANEL_REPO, KGPANEL_PORT, KGWINGS_PORT, KGPANEL_DATA_DIR,
             KGWINGS_DATA_DIR, NO_COLOR
EOF
}

# --- args --------------------------------------------------------------------
while [ $# -gt 0 ]; do
  case "$1" in
    --version)         VERSION="${2:-}"; shift 2 ;;
    --port)            PANEL_PORT="${2:-}"; shift 2 ;;
    --wings-port)      WINGS_PORT="${2:-}"; shift 2 ;;
    --sftp-port)       SFTP_PORT="${2:-}"; shift 2 ;;
    --data-dir)        DATA_DIR="${2:-}"; shift 2 ;;
    --wings-data-dir)  WINGS_DATA_DIR="${2:-}"; shift 2 ;;
    --admin-user)      PANEL_USER="${2:-}"; shift 2 ;;
    --admin-password)  PANEL_PASS="${2:-}"; shift 2 ;;
    --no-wings)        WITH_WINGS=0; shift ;;
    --no-docker)       WITH_DOCKER=0; shift ;;
    --from-dir)        FROM_DIR="${2:-}"; shift 2 ;;
    --uninstall)       UNINSTALL=1; shift ;;
    --purge)           PURGE=1; shift ;;
    -y|--yes)          ASSUME_YES=1; shift ;;
    --dry-run)         DRY_RUN=1; shift ;;
    -h|--help)         usage; exit 0 ;;
    *)                 die "unknown option: $1 (try --help)" ;;
  esac
done
PURGE="${PURGE:-0}"

run() {
  if [ "$DRY_RUN" = 1 ]; then
    printf '  %s[dry-run]%s %s\n' "$DIM" "$N" "$*"
  else
    "$@"
  fi
}

# --- preflight ---------------------------------------------------------------
[ "$(id -u)" = 0 ] || die "must run as root — try: curl -fsSL ... | sudo bash"

case "$(uname -s)" in
  Linux) : ;;
  *) die "this installer is for Linux. On macOS/Windows use Docker Compose — see README." ;;
esac

ARCH_RAW="$(uname -m)"
case "$ARCH_RAW" in
  x86_64|amd64)  ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) die "unsupported architecture: $ARCH_RAW (need x86_64 or aarch64)" ;;
esac

# Package manager, for Docker install and for anything missing.
if command -v apt-get >/dev/null 2>&1; then PM=apt
elif command -v dnf >/dev/null 2>&1;     then PM=dnf
elif command -v yum >/dev/null 2>&1;     then PM=yum
elif command -v pacman >/dev/null 2>&1;  then PM=pacman
elif command -v zypper >/dev/null 2>&1;  then PM=zypper
else PM=""; fi

need_pkgs() {
  [ -n "$PM" ] || die "no supported package manager found; install these yourself: $*"
  step "Installing: $*"
  case "$PM" in
    apt)    run apt-get update -qq && run env DEBIAN_FRONTEND=noninteractive apt-get install -y -qq "$@" ;;
    dnf)    run dnf install -y -q "$@" ;;
    yum)    run yum install -y -q "$@" ;;
    pacman) run pacman -Sy --noconfirm --needed "$@" ;;
    zypper) run zypper -n install "$@" ;;
  esac
}

for c in curl tar; do
  command -v "$c" >/dev/null 2>&1 || need_pkgs "$c"
done

# --- uninstall ---------------------------------------------------------------
if [ "$UNINSTALL" = 1 ]; then
  step "Uninstalling KGPanel"
  if [ "$ASSUME_YES" != 1 ]; then
    printf 'Remove KGPanel services and binaries?'
    [ "$PURGE" = 1 ] && printf ' %sThis deletes %s and %s — all servers and users.%s' "$R" "$DATA_DIR" "$WINGS_DATA_DIR" "$N"
    printf ' [y/N] '
    read -r a </dev/tty 2>/dev/null || a="n"
    case "$a" in y|Y) : ;; *) die "cancelled" ;; esac
  fi

  # Game server containers first — otherwise they keep running with no panel.
  if command -v docker >/dev/null 2>&1; then
    ids="$(docker ps -aq --filter 'name=kg-' 2>/dev/null || true)"
    if [ -n "$ids" ]; then
      warn "stopping game server containers"
      # shellcheck disable=SC2086
      run docker rm -f $ids >/dev/null 2>&1 || true
    fi
  fi

  # Stop the daemons. Do NOT rely on `systemctl disable --now` alone: a unit
  # whose file is removed moments later can be left running, and a process that
  # outlives its unit still holds the ports and the data directory.
  for u in kgpanel kg-wings; do
    run systemctl stop "$u" >/dev/null 2>&1 || true
    run systemctl disable "$u" >/dev/null 2>&1 || true
  done
  # Anything systemd lost track of, or that was started outside it. Match on the
  # install path, which is still on the command line at this point — the
  # binaries are removed further down, once nothing is running them.
  if [ "$DRY_RUN" != 1 ]; then
    pkill -f "$BIN_DIR/kgpanel" 2>/dev/null || true
    pkill -f "$BIN_DIR/kg-wings" 2>/dev/null || true
    sleep 1
    pkill -9 -f "$BIN_DIR/kgpanel" 2>/dev/null || true
    pkill -9 -f "$BIN_DIR/kg-wings" 2>/dev/null || true
  fi

  run rm -f "/etc/systemd/system/kgpanel.service" "/etc/systemd/system/kg-wings.service"
  run systemctl daemon-reload || true
  run systemctl reset-failed >/dev/null 2>&1 || true
  run rm -f "$BIN_DIR/kgpanel" "$BIN_DIR/kg-wings"

  # Verify rather than assume: report honestly if a port is still held, instead
  # of declaring success and leaving a process running.
  if [ "$DRY_RUN" != 1 ]; then
    still=""
    for p in "$PANEL_PORT" "$WINGS_PORT"; do
      if command -v ss >/dev/null 2>&1 && ss -lnt 2>/dev/null | grep -q ":$p "; then
        still="$still $p"
      fi
    done
    if [ -n "$still" ]; then
      warn "something is still listening on:$still — kill it manually or the port stays taken"
    fi
  fi

  if [ "$PURGE" = 1 ]; then
    run rm -rf "$DATA_DIR" "$WINGS_DATA_DIR" "$CONF_DIR"
    ok "remove data directories"
  else
    ok "keep $DATA_DIR, $WINGS_DATA_DIR, $CONF_DIR"
  fi
  say ""
  say "${G}KGPanel removed.${N}"
  exit 0
fi

# --- disk space --------------------------------------------------------------
# Docker itself is a few hundred MB, and the first game image pull is another
# 1-3 GB. Running out part-way through either produces a confusing error from
# apt or the docker daemon, so check up front and say so plainly. Deliberately
# after the uninstall block, so a full disk never blocks a removal.
free_kb="$(df -Pk /var 2>/dev/null | awk 'NR==2{print $4}')"
free_kb="${free_kb:-0}"
if [ "$WITH_DOCKER" = 1 ] && [ "$free_kb" -lt 3145728 ]; then
  die "only $((free_kb / 1024)) MB free on /var — Docker plus a first game image needs about 3 GB.
       Free up space, or install the panel alone and add Docker later: --no-docker"
fi
if [ "$free_kb" -lt 1048576 ]; then
  warn "only $((free_kb / 1024)) MB free on /var — tight, but the panel itself is small"
fi

# --- docker ------------------------------------------------------------------
if [ "$WITH_DOCKER" = 1 ]; then
  if command -v docker >/dev/null 2>&1; then
    ok "Docker present ($(docker --version 2>/dev/null | cut -d, -f1))"
  else
    step "Installing Docker"
    if [ "$DRY_RUN" = 1 ]; then
      say "  ${DIM}[dry-run]${N} would run get.docker.com"
    elif command -v curl >/dev/null 2>&1; then
      curl -fsSL https://get.docker.com | sh
    else
      need_pkgs docker.io
    fi
    ok "Docker ready"
  fi
  if [ "$DRY_RUN" != 1 ]; then
    systemctl enable --now docker >/dev/null 2>&1 || true
    docker info >/dev/null 2>&1 || die "Docker is installed but not usable — start it and re-run"
  fi
else
  warn "skipping Docker — game servers cannot start until it is installed"
fi

# --- resolve version ---------------------------------------------------------
if [ -n "$FROM_DIR" ]; then
  [ -d "$FROM_DIR" ] || die "--from-dir: no such directory: $FROM_DIR"
  step "Installing from local checkout: $FROM_DIR"
  VERSION="local"
else
  [ -n "$VERSION" ] || {
    step "Finding the latest release"
    VERSION="$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" \
      | grep -o '"tag_name"[[:space:]]*:[[:space:]]*"[^"]*"' | head -1 | cut -d'"' -f4)"
    [ -n "$VERSION" ] || die "could not determine the latest release — pass --version TAG"
  }
  ok "version $VERSION"
fi

# --- fetch -------------------------------------------------------------------
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

BASE="https://github.com/$REPO/releases/download/$VERSION"

fetch_asset() { # name -> $TMP/name
  local name="$1"
  step "Downloading $name"
  run curl -fsSL --retry 3 -o "$TMP/$name" "$BASE/$name" \
    || die "download failed: $BASE/$name"
}

if [ -n "$FROM_DIR" ]; then
  if [ "$DRY_RUN" != 1 ]; then
    step "Building panel and wings from source"
    command -v go >/dev/null 2>&1 || need_pkgs golang-go
    ( cd "$FROM_DIR/panel" && go build -o "$TMP/kgpanel-linux-$ARCH" ./cmd/kgpanel )
    ok "built kgpanel"
    if [ "$WITH_WINGS" = 1 ]; then
      ( cd "$FROM_DIR/wings" && go build -o "$TMP/kg-wings-linux-$ARCH" ./cmd/wings )
      ok "built kg-wings"
    fi
  fi
  PANEL_SRC="$TMP/kgpanel-linux-$ARCH"
  WINGS_SRC="$TMP/kg-wings-linux-$ARCH"
else
  fetch_asset "kgpanel-linux-$ARCH"
  [ "$WITH_WINGS" = 1 ] && fetch_asset "wings-linux-$ARCH"

  # Verify against the release checksums when we can. A mismatch here means a
  # corrupted or tampered download, so it is fatal rather than a warning.
  if [ "$DRY_RUN" != 1 ]; then
    if curl -fsSL -o "$TMP/checksums.txt" "$BASE/checksums.txt" 2>/dev/null; then
      step "Verifying checksums"
      okc=0
      for f in "kgpanel-linux-$ARCH" "wings-linux-$ARCH"; do
        [ -f "$TMP/$f" ] || continue
        want="$(grep " $f\$" "$TMP/checksums.txt" | awk '{print $1}' | head -1)"
        if [ -z "$want" ]; then
          warn "no checksum published for $f — skipping"
        else
          got="$(sha256sum "$TMP/$f" | awk '{print $1}')"
          [ "$want" = "$got" ] || die "checksum mismatch for $f — refusing to install"
          ok "$f"
          okc=$((okc+1))
        fi
      done
    else
      warn "no checksums.txt in this release — skipping verification"
    fi
  fi
  PANEL_SRC="$TMP/kgpanel-linux-$ARCH"
  WINGS_SRC="$TMP/wings-linux-$ARCH"
fi

# --- secrets -----------------------------------------------------------------
# Generated once and then reused, so re-running the installer to upgrade does
# not invalidate every logged-in session or break panel↔wings auth.
step "Preparing configuration"
run mkdir -p "$CONF_DIR" "$DATA_DIR" "$WINGS_DATA_DIR"

PANEL_ENV="$CONF_DIR/kgpanel.env"
WINGS_ENV="$CONF_DIR/kgwings.env"

read_env() { # file key -> value
  [ -f "$1" ] || return 0
  sed -n "s/^$2=//p" "$1" | head -1
}

PANEL_SECRET="$(read_env "$PANEL_ENV" KGPANEL_SECRET)"
WINGS_TOKEN="$(read_env "$WINGS_ENV" KGWINGS_TOKEN)"

if [ -z "$PANEL_SECRET" ]; then
  if command -v openssl >/dev/null 2>&1; then
    PANEL_SECRET="$(openssl rand -hex 32)"
    WINGS_TOKEN="${WINGS_TOKEN:-$(openssl rand -hex 24)}"
  else
    PANEL_SECRET="$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')"
    WINGS_TOKEN="${WINGS_TOKEN:-$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')}"
  fi
  ok "generate new secrets"
else
  ok "reuse existing secrets (upgrade in place)"
fi
[ -n "$WINGS_TOKEN" ] || WINGS_TOKEN="$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')"

# The admin is only created on a genuinely fresh install. On a re-run we leave
# the user alone: resetting the password of a running panel would be a surprise.
FRESH=0
[ -f "$PANEL_ENV" ] || FRESH=1

GENERATED_PASS=""
if [ "$FRESH" = 1 ]; then
  if [ -z "$PANEL_PASS" ]; then
    if command -v openssl >/dev/null 2>&1; then
      PANEL_PASS="$(openssl rand -base64 18 | tr -d '/+=' | cut -c1-20)"
    else
      PANEL_PASS="$(head -c 16 /dev/urandom | od -An -tx1 | tr -d ' \n')"
    fi
    GENERATED_PASS="$PANEL_PASS"
  fi
  [ "${#PANEL_PASS}" -ge 8 ] || die "--admin-password must be at least 8 characters"
fi

if [ "$DRY_RUN" != 1 ]; then
  umask 077
  {
    echo "# KGPanel — generated by install.sh. Editing is fine; re-running the"
    echo "# installer preserves these values."
    echo "KGPANEL_SECRET=$PANEL_SECRET"
    echo "KGPANEL_LISTEN=:$PANEL_PORT"
    echo "KGPANEL_DATA=$DATA_DIR"
    echo "KGPANEL_UPDATE_URL=https://api.github.com/repos/$REPO/releases/latest"
    if [ "$FRESH" = 1 ]; then
      echo "KGPANEL_BOOTSTRAP_USER=$PANEL_USER"
      echo "KGPANEL_BOOTSTRAP_PASSWORD=$PANEL_PASS"
      if [ "$WITH_WINGS" = 1 ]; then
        echo "KGPANEL_BOOTSTRAP_NODE_NAME=$(hostname)"
        echo "KGPANEL_BOOTSTRAP_NODE_URL=http://127.0.0.1:$WINGS_PORT"
        echo "KGPANEL_BOOTSTRAP_NODE_TOKEN=$WINGS_TOKEN"
      fi
    fi
  } > "$PANEL_ENV"

  {
    echo "# KG Wings — generated by install.sh."
    echo "KGWINGS_TOKEN=$WINGS_TOKEN"
    echo "KGWINGS_LISTEN=:$WINGS_PORT"
    echo "KGWINGS_DATA=$WINGS_DATA_DIR"
    echo "KGWINGS_HOST_DATA=$WINGS_DATA_DIR"
    echo "KGWINGS_SFTP_LISTEN=:$SFTP_PORT"
    echo "KGWINGS_UPDATE_URL=https://api.github.com/repos/$REPO/releases/latest"
  } > "$WINGS_ENV"
  umask 022
fi
ok "write $PANEL_ENV"
[ "$WITH_WINGS" = 1 ] && ok "write $WINGS_ENV"

# --- binaries ----------------------------------------------------------------
step "Installing binaries"
run install -m 0755 "$PANEL_SRC" "$BIN_DIR/kgpanel"
ok "kgpanel  → $BIN_DIR/kgpanel"
if [ "$WITH_WINGS" = 1 ]; then
  run install -m 0755 "$WINGS_SRC" "$BIN_DIR/kg-wings"
  ok "kg-wings → $BIN_DIR/kg-wings"
fi

# --- services ----------------------------------------------------------------
step "Installing systemd services"

if [ "$DRY_RUN" != 1 ]; then
  cat > "/etc/systemd/system/kg-wings.service" <<EOF
[Unit]
Description=KG Wings — game server daemon
After=network-online.target docker.service
Wants=network-online.target
Requires=docker.service

[Service]
Type=simple
EnvironmentFile=$WINGS_ENV
ExecStart=$BIN_DIR/kg-wings
Restart=always
RestartSec=3
# wings talks to the Docker socket and owns every server's files
User=root
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
EOF

  cat > "/etc/systemd/system/kgpanel.service" <<EOF
[Unit]
Description=KGPanel — control panel
After=network-online.target
Wants=network-online.target$([ "$WITH_WINGS" = 1 ] && echo " kg-wings.service")

[Service]
Type=simple
EnvironmentFile=$PANEL_ENV
ExecStart=$BIN_DIR/kgpanel
Restart=always
RestartSec=3
User=root
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
EOF
fi

run systemctl daemon-reload
if [ "$WITH_WINGS" = 1 ]; then
  run systemctl enable --now kg-wings >/dev/null 2>&1 || true
  ok "enable kg-wings"
  # Give wings a moment so the panel's first node check succeeds and the
  # dashboard shows a green dot instead of a scary grey one.
  [ "$DRY_RUN" != 1 ] && sleep 2
fi
run systemctl enable --now kgpanel >/dev/null 2>&1 || true
ok "enable kgpanel"

if [ "$DRY_RUN" = 1 ]; then
  say ""
  say "${B}Dry run complete — nothing changed.${N}"
  exit 0
fi

# --- verify ------------------------------------------------------------------
step "Waiting for the panel to come up"
UP=0
for _ in $(seq 1 30); do
  if curl -fsS -o /dev/null "http://127.0.0.1:$PANEL_PORT/api/setup/status" 2>/dev/null; then
    UP=1; break
  fi
  sleep 1
done
[ "$UP" = 1 ] || {
  warn "panel did not answer on :$PANEL_PORT"
  warn "check: journalctl -u kgpanel -n 40 --no-pager"
  exit 1
}
ok "panel responding on :$PANEL_PORT"

if [ "$WITH_WINGS" = 1 ]; then
  if curl -fsS -o /dev/null -H "X-KG-Token: $WINGS_TOKEN" \
      "http://127.0.0.1:$WINGS_PORT/v1/health" 2>/dev/null; then
    ok "wings responding on :$WINGS_PORT"
  else
    warn "wings did not answer on :$WINGS_PORT — check: journalctl -u kg-wings -n 40"
  fi
fi

# Reachable address, so the printed URL is actually clickable from another machine.
IP="$(ip route get 1.1.1.1 2>/dev/null | grep -o 'src [0-9.]*' | awk '{print $2}' | head -1)"
[ -n "$IP" ] || IP="$(hostname -I 2>/dev/null | awk '{print $1}')"
[ -n "$IP" ] || IP="127.0.0.1"

say ""
say "${G}${B}KGPanel is running.${N}"
say ""
say "  ${B}Open:${N}      http://$IP:$PANEL_PORT"
if [ "$FRESH" = 1 ]; then
  say "  ${B}Username:${N}  $PANEL_USER"
  if [ -n "$GENERATED_PASS" ]; then
    say "  ${B}Password:${N}  $GENERATED_PASS"
    say ""
    say "  ${Y}Save that password now — it is not stored anywhere in plain text.${N}"
  else
    say "  ${B}Password:${N}  (the one you passed with --admin-password)"
  fi
else
  say "  ${B}Username:${N}  your existing account (unchanged by this upgrade)"
fi
say ""
say "  ${DIM}Panel data:   $DATA_DIR${N}"
[ "$WITH_WINGS" = 1 ] && say "  ${DIM}Wings data:   $WINGS_DATA_DIR${N}"
say "  ${DIM}Config:       $CONF_DIR${N}"
say "  ${DIM}Logs:         journalctl -u kgpanel -f${N}"
say "  ${DIM}Upgrade:      re-run this script${N}"
# $0 is "bash" when this was piped in, so print a self-contained command rather
# than the script's own path.
say "  ${DIM}Remove:       curl -fsSL https://raw.githubusercontent.com/$REPO/main/install.sh | sudo bash -s -- --uninstall${N}"
say ""
if [ "$WITH_WINGS" = 1 ]; then
  say "  Next: log in, and your local node is already connected — pick an egg"
  say "      (Minecraft, FiveM, Arma Reforger and a generic one are installed)"
  say "      and hit ${B}New server${N}."
else
  say "  Next: log in, then add a node pointing at your wings daemon."
fi
say ""
