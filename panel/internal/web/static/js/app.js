const API = "/api";
let token = localStorage.getItem("kg_token") || "";
// fall back to the auth cookie if localStorage has none (covers sessions
// established purely via cookie, e.g. after check() sync on the login page).
if (!token) {
  const m = document.cookie.match(/(?:^|; )kg_token=([^;]+)/);
  if (m) token = decodeURIComponent(m[1]);
}
let currentServer = null;
let ws = null;
let cron = null;
let currentPath = "/";
// whoami: {username, admin, subuser, servers:[{id,permission}...]}; myPerm is
// the caller's permission on the currently open server ("admin" for owners).
let me = null;
let myPerm = "admin";
const $ = (id) => document.getElementById(id);

const PERM_RANK = { view: 1, control: 2, admin: 3 };
function hasPerm(min) { return (PERM_RANK[myPerm] || 0) >= (PERM_RANK[min] || 0); }

/* ---------- helpers ---------- */
function authHeaders(extra) {
  return Object.assign({ Authorization: "Bearer " + token }, extra || {});
}
async function jfetch(url, opts) {
  const r = await fetch(API + url, Object.assign({ headers: authHeaders({ "Content-Type": "application/json" }) }, opts || {}));
  if (r.status === 401) { localStorage.removeItem("kg_token"); document.cookie = "kg_token=; path=/; Max-Age=0"; location.href = "/login.html"; }
  if (!r.ok) { let m = "request failed"; try { m = (await r.json()).error || m; } catch (e) {} throw new Error(m); }
  return r.json();
}

function badgen(state) {
  state = state || "unknown";
  const cls = ["running", "stopped", "starting"].includes(state) ? state : "";
  return `<span class="badge ${cls}"><span class="dot"></span>${state}</span>`;
}
function fmtSize(b) {
  if (b == null) return "—";
  if (b < 1024) return b + " B";
  if (b < 1024 * 1024) return (b / 1024).toFixed(1) + " KB";
  return (b / 1024 / 1024).toFixed(1) + " MB";
}
function esc(s) { return String(s == null ? "" : s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c])); }

/* ---------- views ---------- */
function showDash() { $("viewDash").style.display = "block"; $("viewDetail").style.display = "none"; currentServer = null; consoleDaemon = false; clearTimeout(consoleTimer); stopMetrics(); if (ws) { try { ws.close(); } catch (e) {} ws = null; } refresh(); }
function showDetail(id) {
  currentServer = id; $("viewDash").style.display = "none"; $("viewDetail").style.display = "block";
  resPage = 1; resView = "paged";
  document.querySelectorAll(".side-item").forEach((x) => x.classList.toggle("active", x.dataset.id === id));
  // resolve this caller's permission on this server and gate the UI
  myPerm = "admin";
  if (me && me.subuser) {
    const hit = (me.servers || []).find((s) => s.id === id);
    myPerm = (hit && hit.permission) || "none";
  }
  applyPermUI();
  $("dName").textContent = id; refreshStatus(); connectConsole(); loadFiles(); loadSchedules(); loadBackups(); loadDatabases(); loadBootReport();
  loadNetwork(); loadStartup(); loadUsers(); loadActivity(); loadSettings(); loadResources();
  // clear stale metrics from the previously-viewed server so nothing lingers
  ["mCpuNow","mMemNow","mNetNow","mDiskNow"].forEach((k) => { const el = $(k); if (el) el.textContent = "…"; });
  ["mCpuSvg","mMemSvg","mNetSvg","mDiskSvg"].forEach((k) => { const el = $(k); if (el) el.innerHTML = ""; });
  startMetrics();
}

// show/hide power buttons + tabs according to myPerm (view < control < admin)
function applyPermUI() {
  const canControl = hasPerm("control");
  const canAdmin = hasPerm("admin");
  document.querySelectorAll("[data-power]").forEach((b) => (b.style.display = canControl ? "" : "none"));
  const showTab = (name, on) => {
    const b = document.querySelector('.dtab[data-tab="' + name + '"]');
    if (b) b.style.display = on ? "" : "none";
  };
  showTab("users", canAdmin);
  showTab("settings", canControl);
  showTab("databases", canControl);
  showTab("schedules", canControl);
  showTab("backups", canControl);
  // settings-tab cards + header action buttons carry data-perm
  // (details=admin, sftp/danger/repair/reinstall=control, delete=admin)
  document.querySelectorAll("#dtab-settings [data-perm], .detail-head [data-perm]").forEach((c) => {
    c.style.display = hasPerm(c.dataset.perm) ? "" : "none";
  });
  // hide the console command bar for view-only users
  const ti = document.querySelector(".term-input");
  if (ti) ti.style.display = canControl ? "" : "none";
}
$("backBtn").addEventListener("click", showDash);

/* ---------- metrics (live resource sparklines) ---------- */
let metricsTimer = null;
function startMetrics() {
  if (metricsTimer) clearInterval(metricsTimer);
  loadMetrics();
  metricsTimer = setInterval(loadMetrics, 5000);
}
function stopMetrics() { if (metricsTimer) { clearInterval(metricsTimer); metricsTimer = null; } }
function sparkLine(svg, values, max) {
  const w = 120, h = 36, pad = 2;
  if (!values || values.length < 2) { svg.innerHTML = ""; return; }
  max = max || Math.max(...values, 1);
  const pts = values.map((v, i) => {
    const x = pad + (i * (w - 2 * pad)) / (values.length - 1);
    const y = h - pad - (v / max) * (h - 2 * pad);
    return `${x.toFixed(1)},${y.toFixed(1)}`;
  }).join(" ");
  svg.innerHTML = `<polyline points="${pts}"/>`;
}
function fmtNet(bps) {
  if (!bps || isNaN(bps) || bps < 0) return "—";
  if (bps >= 1048576) return (bps / 1048576).toFixed(1) + " MB/s";
  if (bps >= 1024) return (bps / 1024).toFixed(1) + " KB/s";
  return Math.round(bps) + " B/s";
}
function fmtBytes(b) {
  if (!b) return "—";
  if (b >= 1099511627776) return (b / 1099511627776).toFixed(1) + " TB";
  if (b >= 1073741824) return (b / 1073741824).toFixed(1) + " GB";
  if (b >= 1048576) return (b / 1048576).toFixed(1) + " MB";
  return (b / 1024).toFixed(0) + " KB";
}
async function loadMetrics() {
  if (!currentServer) return;
  try {
    const d = await jfetch("/servers/" + currentServer + "/metrics");
    const s = d.samples || [];
    const cpu = s.map((x) => x.cpu_percent || 0);
    const mem = s.map((x) => (x.mem_limit_mb ? (x.mem_used_mb / x.mem_limit_mb) * 100 : 0));
    const net = s.map((x) => (x.net_rx_bps || 0) + (x.net_tx_bps || 0));
    const disk = s.map((x) => x.disk_bytes || 0);
    sparkLine($("mCpuSvg"), cpu, 100);
    sparkLine($("mMemSvg"), mem, 100);
    sparkLine($("mNetSvg"), net);
    sparkLine($("mDiskSvg"), disk);
    const last = s[s.length - 1];
    if (last) {
      $("mCpuNow").textContent = last.cpu_percent.toFixed(1) + "%";
      $("mMemNow").textContent = (last.mem_limit_mb ? last.mem_used_mb.toFixed(0) + " / " + last.mem_limit_mb.toFixed(0) + " MB" : last.mem_used_mb.toFixed(0) + " MB");
      $("mNetNow").textContent = fmtNet(last.net_rx_bps) + " ↓ / " + fmtNet(last.net_tx_bps) + " ↑";
      $("mDiskNow").textContent = last.disk_total_bytes ? `${fmtBytes(last.disk_bytes)} / ${fmtBytes(last.disk_total_bytes)}` : fmtBytes(last.disk_bytes);
    }
  } catch (e) { /* wings may be starting; next tick retries */ }
}

/* ---------- topbar (whoami) ---------- */
async function refresh() {
  try {
    me = await jfetch("/me");
    $("whoami").textContent = me.username + (me.admin ? " · admin" : "");
    const verEl = document.querySelector(".side-title .ver");
    if (verEl && me.version) verEl.textContent = me.version;
    const isSub = !!me.subuser;
    // subusers don't manage nodes/eggs/updates or create servers
    $("adminBtn").style.display = isSub ? "none" : "";
    $("newServer").style.display = isSub ? "none" : "";
  } catch (e) {}
  try {
    const d = await jfetch("/servers");
    // sidebar + grid: hide offline servers when the toggle is on
    const hideOff = localStorage.getItem("kg_hideOffline") === "1";
    const vis = hideOff ? d.servers.filter((s) => (s.state || "offline") !== "offline") : d.servers;
    $("hideOffWrap").style.display = d.servers.some((s) => (s.state || "") === "offline") ? "" : "none";
    // sidebar list
    $("serverList").innerHTML = vis.map((s) => `
      <button class="side-item ${s.state || ""}" data-id="${s.id}">
        <span class="dot"></span>${esc(s.name)}
      </button>`).join("") || `<div class="muted" style="font-size:12px;padding:8px 10px">no servers yet</div>`;
    $("serverList").querySelectorAll(".side-item").forEach((b) => b.addEventListener("click", () => showDetail(b.dataset.id)));
    // grid cards
    const grid = $("serverGrid");
    grid.innerHTML = vis.map((s) => `
      <div class="server-card ${s.state || ""}" data-id="${s.id}">
        <div class="row"><span class="sname grow">${esc(s.name)}</span>${badgen(s.state)}</div>
        <div class="smeta">${esc(s.egg_name || "?")} · ${esc(s.node_name || "?")} · ${s.memory_mb}MB</div>
        <div class="smeta mono">${(s.ports || []).map(esc).join(", ")}</div>
      </div>`).join("");
    $("empty").style.display = d.servers.length ? "none" : "block";
    grid.querySelectorAll(".server-card").forEach((c) => c.addEventListener("click", () => showDetail(c.dataset.id)));
  } catch (e) { console.error(e); }
}

/* ---------- power / detail ---------- */
function setBadge(state) {
  const b = $("dBadge");
  b.className = "badge " + (["running", "stopped", "starting"].includes(state) ? state : "");
  $("dState").textContent = state;
}
async function refreshStatus() {
  if (!currentServer) return;
  try {
    const d = await jfetch("/servers/" + currentServer + "/status");
    setBadge(d.state);
    const dd = await jfetch("/servers");
    const sv = dd.servers.find((x) => x.id === currentServer);
    if (sv) { $("dName").textContent = sv.name; $("dMeta").textContent = `${sv.memory_mb}MB · ${sv.cpu_percent}%`; $("dDesc").textContent = sv.description || ""; }
    showConnect(sv);
  } catch (e) { $("dState").textContent = "unreachable"; }
}

/* ---------- startup summary (txAdmin-style, read from the boot output) ---------- */
function fmtBoot(sec) {
  if (!sec || sec <= 0) return "";
  if (sec < 90) return "took " + sec.toFixed(1) + "s";
  return "took " + Math.floor(sec / 60) + "m " + Math.round(sec % 60) + "s";
}
async function loadBootReport() {
  if (!currentServer) return;
  const set = (id, v) => ($(id).textContent = v);
  try {
    const d = await jfetch("/servers/" + currentServer + "/startup");
    set("suState", d.state || "unknown");
    $("suState").className = "badge " + (["running", "stopped", "starting"].includes(d.state) ? d.state : "");
    set("suTime", fmtBoot(d.boot_seconds));

    // The database line is the whole point — say which it is, plainly.
    const db = d.database || "not seen";
    const dbEl = $("suDb");
    dbEl.textContent = db === "established" ? "connected" : db === "failed" ? "FAILED" : "not seen";
    dbEl.className = "startup-v " + (db === "established" ? "ok" : db === "failed" ? "bad" : "muted");
    $("suDbMsg").textContent = d.database_msg || (db === "not seen" ? "this boot printed no database line" : "");

    set("suRes", String(d.resources_started || 0));
    const failed = d.failed_resources || [];
    $("suResSub").textContent = failed.length ? failed.length + " failed: " + failed.join(", ") : "";

    const errs = d.errors || [], warns = d.warnings || [];
    const probEl = $("suProb");
    probEl.textContent = errs.length ? errs.length + " error" + (errs.length === 1 ? "" : "s")
      : warns.length ? warns.length + " warning" + (warns.length === 1 ? "" : "s") : "none";
    probEl.className = "startup-v " + (errs.length ? "bad" : warns.length ? "warn" : "ok");
    $("suProbSub").textContent = "read " + (d.scanned || 0) + " lines";

    const all = errs.map((e) => "ERR   " + e).concat(warns.map((w) => "warn  " + w));
    $("suDetail").style.display = all.length ? "" : "none";
    $("suLines").textContent = all.join("\n");
  } catch (e) {
    set("suState", "unreachable");
    $("suState").className = "badge";
    $("suDbMsg").textContent = e.message;
  }
}
$("suRefresh").addEventListener("click", loadBootReport);
// A boot takes minutes, so re-read a few times after a power action rather
// than making you press check repeatedly.
function scheduleBootChecks() {
  [3000, 10000, 25000, 50000, 90000].forEach((t) => setTimeout(loadBootReport, t));
}

/* connection address = node host + first published port */
function showConnect(sv) {
  const box = $("connectBox");
  const addr = $("connectAddr");
  let nodeHost = (sv.node_url || "").replace(/^https?:\/\//, "").replace(/\/.*$/, "");
  if (nodeHost.includes(":")) nodeHost = nodeHost.split(":")[0]; // strip wings port (8081)
  const ports = (sv.ports || []);
  // ports look like "8211/udp" (container port). Take the numeric part for the join address.
  const first = ports[0] ? (ports[0].match(/^(\d+)/) || [])[1] || "" : "";
  const proto = ports[0] && ports[0].includes("/udp") ? " (udp)" : "";
  if (!nodeHost || !first) { box.style.display = "none"; return; }
  addr.textContent = `${nodeHost}:${first}${proto ? " " + proto : ""}`;
  box.title = "join address for this server (host:port)";
  box.style.display = "flex";
}
$("copyAddr").addEventListener("click", () => {
  const a = $("connectAddr").textContent.trim();
  navigator.clipboard && navigator.clipboard.writeText(a).then(() => {
    const b = $("copyAddr"); const old = b.textContent; b.textContent = "copied!";
    setTimeout(() => (b.textContent = old), 1200);
  }).catch(() => {});
});
// A power action is a request, not a result — and the failure mode that bites
// is a silent one, where the button reports success and nothing happens. So
// watch the state afterwards and say what actually occurred.
function setPwrHint(msg) {
  const el = $("pwrHint");
  if (el) el.textContent = msg || "";
}

async function confirmPower(signal, want) {
  for (let i = 0; i < 12; i++) {
    await new Promise((r) => setTimeout(r, 2500));
    if (!currentServer) return;
    let st;
    try {
      st = (await jfetch("/servers/" + currentServer + "/status")).state;
    } catch (e) {
      continue;
    }
    setBadge(st);
    if (st === want) {
      setPwrHint(signal + " → " + st);
      setTimeout(() => setPwrHint(""), 6000);
      return;
    }
  }
  setPwrHint(signal + " was accepted but the server is still " + $("dState").textContent);
}

document.querySelectorAll("[data-power]").forEach((b) => b.addEventListener("click", async () => {
  const signal = b.dataset.power;
  const want = signal === "start" || signal === "restart" ? "running" : "stopped";
  try {
    setBadge("starting"); // immediate visual feedback while the action runs
    setPwrHint(signal + "…");
    await jfetch("/servers/" + currentServer + "/power", { method: "POST", body: JSON.stringify({ signal }) });
    setTimeout(refreshStatus, 1500);
    // the power action tore down the old log stream — reconnect the console
    // after a beat so start/restart output actually shows up.
    setTimeout(connectConsole, 2500);
    // a boot takes minutes; keep the summary honest without making you click
    scheduleBootChecks();
    confirmPower(signal, want);
  } catch (e) { setPwrHint(""); alert(e.message); }
}));
document.querySelectorAll(".dtab").forEach((b) => b.addEventListener("click", () => {
  document.querySelectorAll(".dtab").forEach((x) => x.classList.remove("active"));
  b.classList.add("active");
  document.querySelectorAll(".dtab-pane").forEach((x) => (x.style.display = "none"));
  $("dtab-" + b.dataset.tab).style.display = "block";
  if (b.dataset.tab === "files") loadFiles();
  if (b.dataset.tab === "console") loadBootReport();
  if (b.dataset.tab === "resources") loadResources();
  if (b.dataset.tab === "schedules") loadSchedules();
  if (b.dataset.tab === "backups") loadBackups();
  if (b.dataset.tab === "settings") loadSettings();
  if (b.dataset.tab === "databases") loadDatabases();
  if (b.dataset.tab === "users") loadUsers();
  if (b.dataset.tab === "network") loadNetwork();
  if (b.dataset.tab === "startup") loadStartup();
  if (b.dataset.tab === "activity") loadActivity();
}));

/* ---------- console ---------- */
// FXServer colours its output and sets the terminal title. Both arrive as
// literal escape text and render as "[38;5;73m" / "]0;(0) ..." noise, so strip
// them before display. Handles OSC (ESC ] ... BEL or ESC \) and CSI (ESC [ ...).
const ANSI_RE = /\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b\[[0-9;?]*[a-zA-Z]/g;

// The console is meant to be live continuously. A game server can sit quiet for
// minutes and any proxy in the path can drop an idle socket, so this reconnects
// on its own, forever, with a capped backoff — instead of the old behaviour,
// which gave up after five tries and left a dead panel you had to refresh by
// hand.
let consoleTimer = null;
let consoleTries = 0;
let consoleDaemon = false; // true while a server is open: keep the stream up

function consoleStatus(msg, cls) {
  $("console").innerHTML = `<div class="term-line ${cls || "muted"}">${msg}</div>`;
}

function scheduleConsoleReconnect() {
  clearTimeout(consoleTimer);
  if (!consoleDaemon || !currentServer) return;
  consoleTries = Math.min(consoleTries + 1, 6);
  const delay = Math.min(1000 * Math.pow(2, consoleTries - 1), 10000); // 1s → 10s
  consoleStatus("console disconnected — reconnecting…");
  consoleTimer = setTimeout(() => { if (consoleDaemon && currentServer) connectConsole(); }, delay);
}

function connectConsole() {
  clearTimeout(consoleTimer);
  consoleDaemon = true;
  if (ws) { try { ws.close(); } catch (e) {} ws = null; }
  if (!currentServer) return;
  consoleStatus("connecting…");
  const box = $("console");
  let sock;
  try {
    sock = new WebSocket((location.protocol === "https:" ? "wss://" : "ws://") + location.host + API + "/console/" + currentServer + "?token=" + encodeURIComponent(token));
  } catch (e) { scheduleConsoleReconnect(); return; }
  ws = sock;
  // Frames carry no line guarantee: the panel proxies the stream through an
  // 8KB copy buffer, so one log line can arrive split across several frames.
  // Buffer and split on newlines here instead of treating a frame as a line —
  // otherwise an escape sequence gets cut in half and survives the strip.
  let carry = "";
  const emit = (text) => {
    const line = document.createElement("div");
    line.className = "term-line";
    line.textContent = text.replace(ANSI_RE, "");
    box.appendChild(line);
    while (box.childElementCount > 3000) box.removeChild(box.firstChild);
  };
  sock.onopen = () => { consoleTries = 0; box.innerHTML = ""; carry = ""; };
  sock.onmessage = (ev) => {
    const raw = ev.data == null ? "" : String(ev.data);
    // The panel sends an empty frame every 20s to keep the socket alive
    // through idle proxies. It is not output — never let it reach the terminal.
    if (raw === "") return;
    carry += raw;
    const parts = carry.split("\n");
    carry = parts.pop(); // whatever is left is an incomplete line
    parts.forEach(emit);
    // A server that never emits a newline must not grow this without bound.
    if (carry.length > 262144) { emit(carry); carry = ""; }
    box.scrollTop = box.scrollHeight;
  };
  sock.onclose = () => {
    // Only the current socket may schedule a reconnect — a deliberate
    // replacement closes the old one and must not race the new one.
    if (ws !== sock) return;
    ws = null;
    scheduleConsoleReconnect();
  };
  // onclose always follows onerror, so let it own the retry.
  sock.onerror = () => {};
}

// Timers are throttled in a background tab, so a socket that dropped while you
// were away can sit dead for a while. Come back to the tab and reconnect now.
document.addEventListener("visibilitychange", () => {
  if (document.visibilityState !== "visible") return;
  if (!consoleDaemon || !currentServer) return;
  if (!ws || ws.readyState > 1) connectConsole();
});
$("cmd").addEventListener("keydown", (e) => {
  if (e.key === "Enter" && e.target.value.trim() && ws && ws.readyState === 1) {
    ws.send(e.target.value + "\n"); e.target.value = "";
  }
});

/* ---------- files ---------- */
// Path of `name` inside the folder we are currently browsing.
function relPath(name) { return (currentPath === "/" ? "" : currentPath) + "/" + name; }

// A real download click. window.location dumped you on a raw JSON error page
// whenever the request failed; an anchor keeps you on the panel either way,
// and Content-Disposition still names the saved file.
function grabDownload(url) {
  const a = document.createElement("a");
  a.href = url;
  a.rel = "noopener";
  document.body.appendChild(a);
  a.click();
  a.remove();
}

async function loadFiles() {
  try {
    const d = await jfetch("/servers/" + currentServer + "/files?path=" + encodeURIComponent(currentPath));
    $("filePath").textContent = d.path || "/";
    $("fileTable").querySelector("tbody").innerHTML = d.entries.map((f) => `
      <tr>
        <td><span class="fname ${f.dir ? "dir" : ""}" data-fname="${esc(f.name)}" ${f.dir ? `data-dir="${esc(f.name)}"` : ""}>
          <span class="ico">${f.dir ? "📁" : "📄"}</span>${esc(f.name)}
        </span></td>
        <td class="mono muted">${f.dir ? "—" : fmtSize(f.size)}</td>
        <td class="mono muted">${f.modified ? new Date(f.modified).toLocaleString() : "—"}</td>
        <td class="factions">
          ${f.dir
            ? `<button class="fdl" data-zip="${esc(f.name)}" title="download this folder as a .zip">⬇ zip</button>`
            : `<button class="fdl" data-dl="${esc(f.name)}" title="download this file">⬇ download</button>`}
          <button class="fdel" data-del="${esc(f.name)}" title="delete">✕</button>
        </td>
      </tr>`).join("");
    $("fileTable").querySelectorAll("[data-dir]").forEach((e) => e.addEventListener("click", () => { currentPath = (currentPath === "/" ? "" : currentPath) + "/" + e.dataset.dir; loadFiles(); }));
    $("fileTable").querySelectorAll("[data-dl]").forEach((e) => e.addEventListener("click", () => grabDownload(API + "/servers/" + currentServer + "/files/download?path=" + encodeURIComponent(relPath(e.dataset.dl)) + "&token=" + encodeURIComponent(token))));
    $("fileTable").querySelectorAll("[data-zip]").forEach((e) => e.addEventListener("click", () => grabDownload(API + "/servers/" + currentServer + "/files/archive?path=" + encodeURIComponent(relPath(e.dataset.zip)) + "&token=" + encodeURIComponent(token))));
    $("fileTable").querySelectorAll(".fname:not(.dir)").forEach((e) => e.addEventListener("click", () => { if (hasPerm("control")) openEditor(e.dataset.fname); }));
    $("fileTable").querySelectorAll("[data-del]").forEach((e) => e.addEventListener("click", async () => { if (!confirm("delete " + e.dataset.del + "?")) return; try { await jfetch("/servers/" + currentServer + "/files/delete", { method: "POST", body: JSON.stringify({ path: (currentPath === "/" ? "" : currentPath) + "/" + e.dataset.del }) }); loadFiles(); } catch (err) { alert(err.message); } }));
  } catch (e) { $("fileTable").querySelector("tbody").innerHTML = `<tr><td class="muted">${esc(e.message)}</td></tr>`; }
}
$("fUp").addEventListener("click", () => {
  const p = currentPath.split("/").slice(0, -1).join("/") || "/";
  currentPath = p; loadFiles();
});
$("fZip").addEventListener("click", () => grabDownload(API + "/servers/" + currentServer + "/files/archive?path=" + encodeURIComponent(currentPath) + "&token=" + encodeURIComponent(token)));
$("fMkdir").addEventListener("click", async () => {
  const name = prompt("folder name"); if (!name) return;
  try { await jfetch("/servers/" + currentServer + "/files/mkdir", { method: "POST", body: JSON.stringify({ path: (currentPath === "/" ? "" : currentPath) + "/" + name }) }); loadFiles(); } catch (e) { alert(e.message); }
});
$("fUpload").addEventListener("click", () => $("fFile").click());
$("fFile").addEventListener("change", async (ev) => {
  const files = [...ev.target.files]; ev.target.value = "";
  for (const f of files) {
    const fd = new FormData();
    fd.append("file", f);
    const r = await fetch(API + "/servers/" + currentServer + "/files/upload?path=" + encodeURIComponent(currentPath), { method: "POST", headers: authHeaders({}), body: fd });
    if (!r.ok) { const j = await r.json().catch(() => ({})); alert("upload failed: " + (j.error || r.status)); return; }
  }
  loadFiles();
});

/* ---------- file editor ---------- */
let editPath = null;
function openEditor(name) {
  editPath = (currentPath === "/" ? "" : currentPath) + "/" + name;
  $("feditPath").textContent = editPath;
  $("feditMsg").textContent = "loading…";
  $("fedit").style.display = "flex";
  fetch(API + "/servers/" + currentServer + "/files/read?path=" + encodeURIComponent(editPath), { headers: authHeaders({}) })
    .then(async (r) => { if (!r.ok) throw new Error((await r.json().catch(() => ({}))).error || r.status); return r.text(); })
    .then((t) => { $("feditText").value = t; $("feditMsg").textContent = ""; })
    .catch((e) => { $("feditMsg").textContent = "failed — " + e.message; });
}
$("feditClose").addEventListener("click", () => { $("fedit").style.display = "none"; });
$("feditSave").addEventListener("click", async () => {
  if (!editPath) return;
  $("feditMsg").textContent = "saving…";
  try {
    await jfetch("/servers/" + currentServer + "/files/save", { method: "POST", body: JSON.stringify({ path: editPath, content: $("feditText").value }) });
    $("feditMsg").textContent = "saved ✓ — takes effect on next restart if the server reads it at boot";
  } catch (e) { $("feditMsg").textContent = "failed — " + e.message; }
});
$("fedit").addEventListener("click", (ev) => { if (ev.target === $("fedit")) $("fedit").style.display = "none"; });

/* ---------- schedules ---------- */
async function loadSchedules() {
  try {
    const d = await jfetch("/servers/" + currentServer + "/schedules");
    $("scheduleTable").querySelector("tbody").innerHTML = d.schedules.map((s) => `
      <tr>
        <td>${esc(s.name)}</td>
        <td class="mono">${esc(s.cron)}</td>
        <td>${esc(s.action)}</td>
        <td class="mono muted">${s.last_run ? new Date(s.last_run).toLocaleString() : "never"}</td>
        <td style="text-align:right"><button class="fdel" data-del="${s.id}">✕</button></td>
      </tr>`).join("");
    $("scheduleTable").querySelectorAll("[data-del]").forEach((e) => e.addEventListener("click", async () => { try { await jfetch("/servers/" + currentServer + "/schedules/" + e.dataset.del + "/delete", { method: "POST" }); loadSchedules(); } catch (err) { alert(err.message); } }));
  } catch (e) { $("scheduleTable").querySelector("tbody").innerHTML = `<tr><td class="muted">${esc(e.message)}</td></tr>`; }
}
$("sAdd").addEventListener("click", async () => {
  try {
    await jfetch("/servers/" + currentServer + "/schedules/create", {
      method: "POST",
      body: JSON.stringify({ name: $("sName").value.trim(), cron: $("sCron").value.trim(), action: $("sAction").value }),
    });
    $("sName").value = ""; $("sCron").value = ""; loadSchedules();
  } catch (e) { alert(e.message); }
});

/* ---------- backups ---------- */
async function loadBackups() {
  try {
    const d = await jfetch("/servers/" + currentServer + "/backups");
    $("backupTable").querySelector("tbody").innerHTML = d.backups.map((b) => `
      <tr>
        <td class="mono">${esc(b.name)}</td>
        <td class="mono muted">${fmtSize(b.size)}</td>
        <td class="mono muted">${new Date(b.created).toLocaleString()}</td>
        <td style="text-align:right">
          <button class="fdl" data-dl="${esc(b.name)}">⬇</button>
          <button class="fdl" data-restore="${esc(b.name)}" title="restore">↺</button>
          <button class="fdel" data-del="${esc(b.name)}">✕</button>
        </td>
      </tr>`).join("");
    $("backupTable").querySelectorAll("[data-dl]").forEach((e) => e.addEventListener("click", () => { window.location = API + "/servers/" + currentServer + "/backups/download?name=" + encodeURIComponent(e.dataset.dl) + "&token=" + encodeURIComponent(token); }));
    $("backupTable").querySelectorAll("[data-restore]").forEach((e) => e.addEventListener("click", async () => { if (!confirm("restore " + e.dataset.restore + "? this overwrites current files.")) return; try { await jfetch("/servers/" + currentServer + "/backups/restore", { method: "POST", body: JSON.stringify({ name: e.dataset.restore }) }); alert("restore triggered"); } catch (err) { alert(err.message); } }));
    $("backupTable").querySelectorAll("[data-del]").forEach((e) => e.addEventListener("click", async () => { if (!confirm("delete " + e.dataset.del + "?")) return; try { await jfetch("/servers/" + currentServer + "/backups/delete", { method: "POST", body: JSON.stringify({ name: e.dataset.del }) }); loadBackups(); } catch (err) { alert(err.message); } }));
  } catch (e) { $("backupTable").querySelector("tbody").innerHTML = `<tr><td class="muted">${esc(e.message)}</td></tr>`; }
}
$("bCreate").addEventListener("click", async () => {
  try { await jfetch("/servers/" + currentServer + "/backups/create", { method: "POST" }); $("bHint").textContent = "backup created (may take a moment)"; loadBackups(); } catch (e) { $("bHint").textContent = "failed: " + e.message; }
});

/* ---------- databases ---------- */
async function loadDatabases() {
  const empty = $("dbEmpty");
  try {
    const [svd, eggd] = await Promise.all([jfetch("/servers"), jfetch("/eggs")]);
    const sv = svd.servers.find((x) => x.id === currentServer);
    const egg = sv && eggd.eggs.find((e) => e.id === sv.egg_id);
    empty.style.display = "block";
    if (egg && egg.db) {
      const net = egg.network || "kggames-net";
      empty.innerHTML = `<p style="font-size:13px">this egg uses a shared MariaDB on <b>${esc(net)}</b>.</p>
        <p class="muted" style="font-size:12px;margin-top:8px">a per-server database is created automatically on the first start. your game connects with the <code>KG_DB_*</code> env vars (host <code>db</code>, port 3306, per-server DB + user + password).</p>`;
    } else {
      empty.innerHTML = `<p style="font-size:13px">this egg needs no database.</p>
        <p class="muted" style="font-size:12px;margin-top:8px">toggle <b>needs a database</b> on its egg in <b>startup</b> or <b>settings</b> to get a shared MariaDB database on the node.</p>`;
    }
  } catch (e) { empty.style.display = "block"; empty.textContent = e.message; }
}

/* ---------- users (subusers) ---------- */
async function loadUsers() {
  const body = $("userTable").querySelector("tbody");
  try {
    const d = await jfetch("/servers/" + currentServer + "/users");
    const rows = (d.users || []);
    $("uPass").value = "";
    body.innerHTML = rows.length ? rows.map((u) => `
      <tr>
        <td>${esc(u.username)}</td>
        <td><span class="badge">${esc(u.permission)}</span></td>
        <td style="text-align:right"><button class="fdel" data-del="${esc(u.id)}">✕</button></td>
      </tr>`).join("") : `<tr><td class="muted" colspan="3">no subusers yet — add one above. the server owner always has full access.</td></tr>`;
    body.querySelectorAll("[data-del]").forEach((e) => e.addEventListener("click", async () => {
      if (!confirm("remove this user?")) return;
      try { await jfetch("/servers/" + currentServer + "/users/" + e.dataset.del + "/delete", { method: "POST" }); loadUsers(); } catch (err) { alert(err.message); }
    }));
  } catch (e) { body.innerHTML = `<tr><td class="muted">${esc(e.message)}</td></tr>`; }
}
$("uAdd").addEventListener("click", async () => {
  const name = $("uName").value.trim(), perm = $("uPerm").value;
  if (!name) { alert("enter a username"); return; }
  try { await jfetch("/servers/" + currentServer + "/users/create", { method: "POST", body: JSON.stringify({ username: name, password: $("uPass").value, permission: perm }) }); $("uName").value = ""; $("uPass").value = ""; loadUsers(); } catch (e) { alert(e.message); }
});

/* ---------- network (allocations) ---------- */
async function loadNetwork() {
  try {
    const dd = await jfetch("/servers");
    const sv = dd.servers.find((x) => x.id === currentServer);
    if (!sv) return;
    const allocs = (sv.ports || []).map((p) => {
      const m = p.match(/^(?:([^:]+):)?(\d+)\/(udp|tcp)?$/);
      if (!m) return [p, "—"];
      return [`${m[1] || m[2]}:${m[2]}/${m[3] || "tcp"}`, `container port ${m[2]} (${m[3] || "tcp"})`];
    });
    $("netInfo").innerHTML = [
      ["node", sv.node_name], ["node url", sv.node_url],
      ...allocs.map(([a, note]) => [a, note]),
    ].map(([k, v]) => `<div class="info-item"><div class="k">${k}</div><div class="v">${esc(v || "—")}</div></div>`).join("");
  } catch (e) { $("netInfo").textContent = e.message; }
}

/* ---------- startup ---------- */
let startupEggId = null, startupEgg = null;
async function loadStartup() {
  try {
    const [svd, eggd] = await Promise.all([jfetch("/servers"), jfetch("/eggs")]);
    const sv = svd.servers.find((x) => x.id === currentServer);
    const egg = sv && eggd.eggs.find((e) => e.id === sv.egg_id);
    if (!egg) return;
    startupEggId = egg.id; startupEgg = egg;
    $("stImage").value = egg.image || "";
    $("stStartup").value = egg.startup || "";
    $("stStop").value = egg.stop_command || "";
    $("stVars").value = (egg.variables || []).join(",");
    $("stMsg").textContent = "";
  } catch (e) { $("stMsg").textContent = e.message; }
}
$("stSave").addEventListener("click", async () => {
  try {
    if (!startupEgg) return loadStartup();
    $("stMsg").textContent = "saving…";
    await jfetch("/eggs/update", {
      method: "POST",
      body: JSON.stringify({
        id: startupEggId,
        name: startupEgg.name || "",
        description: startupEgg.description || "",
        image: $("stImage").value.trim(),
        startup: $("stStartup").value.trim(),
        stop_command: $("stStop").value.trim(),
        variables: $("stVars").value.split(",").map((s) => s.trim()).filter(Boolean),
        ports: startupEgg.ports || [],
        network: startupEgg.network || "",
        db: !!startupEgg.db,
      }),
    });
    $("stMsg").textContent = "saved — applies on next start.";
  } catch (e) { $("stMsg").textContent = "failed: " + e.message; }
});

/* ---------- activity ---------- */
async function loadActivity() {
  const body = $("activityTable").querySelector("tbody");
  try {
    const d = await jfetch("/servers/" + currentServer + "/activity?limit=50");
    body.innerHTML = (d.activity || []).length ? d.activity.map((a) => `
      <tr>
        <td class="mono muted">${new Date(a.time).toLocaleString()}</td>
        <td>${esc(a.actor)}</td>
        <td>${esc(a.action)}</td>
        <td class="mono">${esc(a.detail || "")}</td>
      </tr>`).join("") : `<tr><td class="muted" colspan="4">no activity yet.</td></tr>`;
  } catch (e) { body.innerHTML = `<tr><td class="muted">${esc(e.message)}</td></tr>`; }
}

/* ---------- settings (server + egg) ---------- */
let currentEggId = null;
let currentEggVars = [];
async function loadSettings() {
  try {
    const [svd, eggd] = await Promise.all([jfetch("/servers"), jfetch("/eggs")]);
    const sv = svd.servers.find((x) => x.id === currentServer);
    if (!sv) return;
    $("setMem").value = sv.memory_mb;
    $("setCpu").value = sv.cpu_percent;
    $("setDisk").value = sv.disk_gb || 0;
    $("setEnv").value = Object.entries(sv.env || {}).map(([k, v]) => k + "=" + v).join("\n");
    // dedicated input per egg variable (e.g. LICENSE) so they're easy to spot
    const varsBox = $("setVars");
    varsBox.innerHTML = "";
    currentEggVars = [];
    const eggv = eggd.eggs.find((e) => e.id === sv.egg_id);
    if (eggv && (eggv.variables || []).length) {
      currentEggVars = eggv.variables;
      for (const v of eggv.variables) {
        const wrap = document.createElement("label");
        wrap.style.cssText = "display:block";
        wrap.textContent = v + " ";
        const inp = document.createElement("input");
        inp.id = "setVar_" + v;
        inp.value = (sv.env || {})[v] || "";
        if (/pass|secret|key|token/i.test(v)) inp.type = "password";
        wrap.appendChild(inp);
        varsBox.appendChild(wrap);
      }
    }
    $("setName").value = sv.name || "";
    $("setDesc").value = sv.description || "";
    $("detailMsg").textContent = "";
    // display just the container port (8211:8211/udp -> 8211/udp) so the field
    // reads cleanly; save normalizes it back to the explicit map form.
    $("setPorts").value = (sv.ports || []).map((p) => p.replace(/^.*?:/, "")).join(",");
    const egg = eggd.eggs.find((e) => e.id === sv.egg_id);
    if (egg) {
      currentEggId = egg.id;
      $("setEggName").value = egg.name;
      $("setEggImage").value = egg.image;
      $("setEggStartup").value = egg.startup;
      $("setEggStop").value = egg.stop_command || "";
      $("setEggPorts").value = (egg.ports || []).map((p) => p.replace(/^.*?:/, "")).join(",");
      $("setEggVars").value = (egg.variables || []).join(",");
      $("setEggDb").checked = !!egg.db;
      $("setEggNet").value = egg.network || "";
    }
    $("setMsg").textContent = "";
    // show DB info line on the server detail too
    const dbLine = $("dbInfo");
    if (dbLine) {
      dbLine.style.display = egg && egg.db ? "block" : "none";
      dbLine.textContent = egg && egg.db
        ? "Database: mariadb on " + (egg.network || "kggames-net") + " — KG_DB_* env vars injected on start"
        : "";
    }
  } catch (e) { $("setMsg").textContent = e.message; }
}
$("setSave").addEventListener("click", async () => {
  try {
    $("setMsg").textContent = "saving & rebuilding…";
    await jfetch("/servers/" + currentServer + "/settings", {
      method: "POST",
      body: JSON.stringify({
        memory_mb: parseInt($("setMem").value, 10) || undefined,
        cpu_percent: parseInt($("setCpu").value, 10),
        disk_gb: parseInt($("setDisk").value, 10) || 0,
        env: (() => {
          const o = {};
          $("setEnv").value.split("\n").map(s => s.trim()).filter(s => s && s.includes("=")).forEach(s => { const i = s.indexOf("="); o[s.slice(0, i).trim()] = s.slice(i + 1); });
          for (const v of currentEggVars) { const el = $("setVar_" + v); if (el && el.value.trim() !== "") o[v] = el.value; }
          return o;
        })(),
        ports: $("setPorts").value.split(",").map((s) => s.trim()).filter(Boolean),
      }),
    });
    $("setMsg").textContent = "saved — rebuilding container…";
    setTimeout(() => { $("setMsg").textContent = "done."; refreshStatus(); loadSettings(); }, 4000);
  } catch (e) { $("setMsg").textContent = "failed: " + e.message; }
});
$("setReload").addEventListener("click", loadSettings);
$("setEggSave").addEventListener("click", async () => {
  try {
    $("setEggMsg").textContent = "saving egg…";
    await jfetch("/eggs/update", {
      method: "POST",
      body: JSON.stringify({
        id: currentEggId,
        name: $("setEggName").value.trim(),
        image: $("setEggImage").value.trim(),
        startup: $("setEggStartup").value.trim(),
        stop_command: $("setEggStop").value.trim(),
        ports: $("setEggPorts").value.split(",").map((s) => s.trim()).filter(Boolean),
        variables: $("setEggVars").value.split(",").map((s) => s.trim()).filter(Boolean),
        db: $("setEggDb").checked,
        network: $("setEggNet").value.trim(),
      }),
    });
    $("setEggMsg").textContent = "egg saved.";
  } catch (e) { $("setEggMsg").textContent = "failed: " + e.message; }
});

/* ---------- settings: server details / sftp / danger zone ---------- */
async function loadSftp() {
  const msg = $("sftpMsg");
  try {
    msg.textContent = "loading…";
    const d = await jfetch("/servers/" + currentServer + "/sftp");
    $("sftpHost").value = d.host;
    $("sftpPort").value = d.port;
    $("sftpUser").value = d.username;
    $("sftpPass").value = d.password;
    msg.textContent = "copy the values into your SFTP client (FileZilla/WinSCP).";
  } catch (e) { msg.textContent = "failed: " + e.message; }
}
$("detailSave").addEventListener("click", async () => {
  const msg = $("detailMsg");
  const name = $("setName").value.trim(), desc = $("setDesc").value.trim();
  if (!name && !desc) { msg.textContent = "nothing to change."; return; }
  try {
    msg.textContent = "saving…";
    await jfetch("/servers/" + currentServer + "/details", {
      method: "POST",
      body: JSON.stringify({ name, description: desc }),
    });
    msg.textContent = "details saved.";
    refreshStatus();
  } catch (e) { msg.textContent = "failed: " + e.message; }
});
async function dangerAction(wipe) {
  if (!confirm(wipe
    ? "REINSTALL " + currentServer + "?\n\nThis DELETES the container AND wipes ALL files — your saves and config are gone. A fresh copy is installed from the egg. This cannot be undone."
    : "Repair " + currentServer + "?\n\nThe docker container is rebuilt from the egg. ALL files and saves are KEPT. Use this if the container is broken or won't start.")) return;
  const msg = $("dangerMsg");
  try {
    msg.textContent = wipe ? "reinstalling…" : "repairing…";
    await jfetch("/servers/" + currentServer + "/reinstall", {
      method: "POST",
      body: JSON.stringify({ wipe_files: wipe }),
    });
    msg.textContent = (wipe ? "reinstall started. files wiped — reinstall runs on next start." : "repair started. container rebuilt — start the server when ready.");
  } catch (e) { msg.textContent = "failed: " + e.message; }
}
$("repairBtn").addEventListener("click", () => dangerAction(false));
$("reinstallBtn").addEventListener("click", () => dangerAction(true));
$("delServerBtn").addEventListener("click", async () => {
  const name = currentServer;
  const msg = $("dangerMsg");
  if (!confirm("DELETE SERVER " + name + "?\n\nThis PERMANENTLY removes the server: container, ALL files, saves, config, and its database (if it has one). This cannot be undone.")) return;
  const p = prompt("Type the server name '" + name + "' to confirm deletion:");
  if (p !== name) { msg.textContent = "name didn't match — nothing deleted."; return; }
  try {
    msg.textContent = "deleting…";
    await jfetch("/servers/" + currentServer + "/delete", { method: "DELETE" });
    msg.textContent = "server deleted.";
    showDash();
    refresh();
  } catch (e) { msg.textContent = "delete failed: " + e.message; }
});

/* ---------- header action buttons (SFTP / details / repair / reinstall) ---------- */
function openModal(id) { $(id).style.display = "flex"; }
function closeModal(id) { $(id).style.display = "none"; }
$("hdSftp").addEventListener("click", async () => {
  openModal("sftpModal");
  try {
    const d = await jfetch("/servers/" + currentServer + "/sftp");
    $("mSftpHost").value = d.host;
    $("mSftpPort").value = d.port;
    $("mSftpUser").value = d.username;
    $("mSftpPass").value = d.password;
  } catch (e) {
    $("mSftpPass").value = "failed: " + e.message;
  }
});
$("mSftpClose").addEventListener("click", () => closeModal("sftpModal"));
$("mSftpCopy").addEventListener("click", () => {
  const txt = ["host: " + $("mSftpHost").value, "port: " + $("mSftpPort").value,
    "username: " + $("mSftpUser").value, "password: " + $("mSftpPass").value].join("\n");
  navigator.clipboard.writeText(txt).then(() => {
    $("mSftpCopy").textContent = "copied ✓";
    setTimeout(() => ($("mSftpCopy").textContent = "copy all"), 1500);
  });
});
// clicking the dark backdrop closes the modal
["sftpModal", "detailsModal"].forEach((id) => {
  $(id).addEventListener("click", (e) => { if (e.target === $(id)) $(id).style.display = "none"; });
});
$("hdDetails").addEventListener("click", async () => {
  openModal("detailsModal");
  $("mDetailsMsg").textContent = "";
  try {
    const d = await jfetch("/servers");
    const sv = d.servers.find((x) => x.id === currentServer);
    // prefill rather than overwrite if user already typed something
    if (!$("mName").value) $("mName").value = sv ? (sv.name || "") : "";
    if (!$("mDesc").value) $("mDesc").value = sv ? (sv.description || "") : "";
  } catch (e) { $("mDetailsMsg").textContent = e.message; }
});
$("mDetailsCancel").addEventListener("click", () => closeModal("detailsModal"));
$("mDetailsSave").addEventListener("click", async () => {
  const msg = $("mDetailsMsg");
  const name = $("mName").value.trim(), desc = $("mDesc").value.trim();
  if (!name && !desc) { msg.textContent = "nothing to change."; return; }
  try {
    msg.textContent = "saving…";
    await jfetch("/servers/" + currentServer + "/details", {
      method: "POST",
      body: JSON.stringify({ name, description: desc }),
    });
    msg.textContent = "saved ✓";
    closeModal("detailsModal");
    refreshStatus();
  } catch (e) { msg.textContent = "failed: " + e.message; }
});
$("hdRepair").addEventListener("click", () => dangerAction(false));
$("hdReinstall").addEventListener("click", () => dangerAction(true));

/* ---------- create modal ---------- */
async function openCreate() {
  const [eggs, nodes] = await Promise.all([jfetch("/eggs"), jfetch("/nodes")]);
  $("cEgg").innerHTML = eggs.eggs.map((e) => `<option value="${e.id}">${esc(e.name)}</option>`).join("");
  $("cNode").innerHTML = nodes.nodes.map((n) => `<option value="${n.id}">${esc(n.name)}</option>`).join("");
  $("create").style.display = "flex";
}
$("newServer").addEventListener("click", openCreate);
$("cCancel").addEventListener("click", () => ($("create").style.display = "none"));
$("createForm").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  try {
    await jfetch("/servers/create", {
      method: "POST",
      body: JSON.stringify({
        name: $("cName").value.trim(), egg_id: $("cEgg").value, node_id: $("cNode").value,
        memory_mb: parseInt($("cMem").value, 10), cpu_percent: parseInt($("cCpu").value, 10) || 100,
        ports: $("cPorts").value.split(",").map((s) => s.trim()).filter(Boolean),
      }),
    });
    $("create").style.display = "none"; refresh();
  } catch (e) { alert(e.message); }
});

/* ---------- admin ---------- */
document.querySelectorAll(".tabs li").forEach((t) => t.addEventListener("click", () => {
  document.querySelectorAll(".tabs li").forEach((x) => x.classList.remove("active"));
  t.classList.add("active");
  document.querySelectorAll(".tab").forEach((x) => (x.style.display = "none"));
  $("tab-" + t.dataset.tab).style.display = "block";
}));
async function loadNodes() {
  const d = await jfetch("/nodes");
  $("nodeTable").querySelector("tbody").innerHTML = d.nodes.map((n) => `<tr><td>${esc(n.name)}</td><td class="mono">${esc(n.url)}</td><td>${n.online ? "yes" : "no"}</td></tr>`).join("");
}
$("nodeForm").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  try {
    await jfetch("/nodes/create", { method: "POST", body: JSON.stringify({ name: $("nName").value.trim(), url: $("nUrl").value.trim(), token: $("nToken").value.trim() }) });
    $("nName").value = $("nUrl").value = $("nToken").value = ""; loadNodes();
  } catch (e) { alert(e.message); }
});
async function loadEggs() {
  const d = await jfetch("/eggs");
  $("eggTable").querySelector("tbody").innerHTML = d.eggs.map((e) => `<tr><td>${esc(e.name)}</td><td class="mono">${esc(e.image)}</td><td>${e.db ? "🗄 DB" : ""}</td><td class="mono">${esc(e.startup)}</td></tr>`).join("");
}
$("eggForm").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  try {
    await jfetch("/eggs/create", { method: "POST", body: JSON.stringify({ name: $("eName").value.trim(), image: $("eImage").value.trim(), startup: $("eStartup").value.trim(), stop_command: $("eStop").value.trim(), ports: $("ePorts").value.split(",").map((s) => s.trim()).filter(Boolean), variables: $("eVars").value.split(",").map((s) => s.trim().replace(/[{}]/g, "")).filter(Boolean), db: $("eDb").checked, network: $("eNet").value.trim() }) });
    $("eName").value = $("eImage").value = $("eStartup").value = ""; loadEggs();
  } catch (e) { alert(e.message); }
});
async function loadAudit() {
  const d = await jfetch("/audit?limit=50");
  $("auditTable").querySelector("tbody").innerHTML = d.audit.map((a) => `<tr><td class="mono">${new Date(a.time).toLocaleString()}</td><td>${esc(a.actor)}</td><td>${esc(a.action)}</td><td class="mono">${esc(a.target)}</td></tr>`).join("");
}
$("adminBtn").addEventListener("click", () => { $("admin").style.display = "flex"; loadNodes(); loadEggs(); loadAudit(); loadUpdates(); });
let updPoll = null;
async function loadUpdates() {
  const el = $("updStatus"); el.textContent = "checking…";
  let checkTxt = "";
  try {
    const d = await jfetch("/update/check");
    const cur = d.current.replace(/^v/, ""), lat = d.latest.replace(/^v/, "");
    checkTxt = d.update_needed ? `update available: v${cur} → v${lat}` : `up to date — current v${cur} · latest release v${lat}`;
    setUpdAutoBtn(d.auto_update);
  } catch (e) { checkTxt = "feed unreachable — " + e.message; }
  try {
    const st = await jfetch("/update/status");
    if (st.mode === "wings-docker") {
      if (st.running) {
        el.textContent = "updating via wings… building + swapping the panel container (this takes a minute or two)";
        pollUpdateStatus();
        return;
      } else if (st.last_ok) {
        el.textContent = checkTxt + " — last update: ok" + (st.last_tag ? " (v" + st.last_tag.replace(/^v/, "") + ")" : "") + " — panel restarted on the new image";
        return;
      } else if (st.last_error) {
        el.textContent = checkTxt + " — last update failed: " + st.last_error;
        return;
      }
    }
  } catch (e) { /* bare-metal: no wings status */ }
  el.textContent = checkTxt;
}

function setUpdAutoBtn(on) {
  const b = $("updAuto");
  if (!b) return;
  b.textContent = "auto update: " + (on ? "on" : "off");
  b.style.borderColor = on ? "rgba(57,211,83,.9)" : "rgba(57,211,83,.5)";
  b.style.background = on ? "rgba(57,211,83,.15)" : "";
  b.style.color = on ? "var(--green,#39d353)" : "var(--green,#39d353)";
}
async function pollUpdateStatus() {
  clearInterval(updPoll);
  updPoll = setInterval(async () => {
    try {
      const st = await jfetch("/update/status");
      if (!st.running) {
        clearInterval(updPoll);
        const el = $("updStatus");
        el.textContent = st.last_ok ? "update finished ✓ — panel restarted on the new image" : "update failed: " + (st.last_error || "unknown error");
        loadUpdates();
      } else {
        $("updStatus").textContent = "updating via wings… " + (st.last_tag ? "v" + st.last_tag.replace(/^v/, "") : "") + " (this can take a couple minutes)";
      }
    } catch (e) { /* panel may be restarting — keep polling */ }
  }, 4000);
}
$("updCheck").addEventListener("click", loadUpdates);
$("updAuto").addEventListener("click", async () => {
  const on = $("updAuto").textContent.trim().endsWith(": on");
  const el = $("updStatus"); el.textContent = on ? "turning auto update off…" : "turning auto update on…";
  try {
    const d = await jfetch("/update/auto", { method: "POST", body: JSON.stringify({ auto_update: !on }) });
    setUpdAutoBtn(d.auto_update);
    el.textContent = d.auto_update ? "auto update: on — the panel checks every 30 min and applies new releases itself" : "auto update: off — manual mode (you click check/apply)";
  } catch (e) { el.textContent = "auto update toggle failed — " + e.message; }
});
$("updApply").addEventListener("click", async () => {
  if (!confirm("apply the update? wings will download the release, rebuild the panel image, and recreate the panel container — the panel restarts and you may briefly lose this page.")) return;
  const el = $("updStatus"); el.textContent = "starting update — waiting for wings…";
  try {
    const d = await jfetch("/update", { method: "POST" });
    el.textContent = d.mode === "wings-docker" ? "update started via wings ✓" : (d.message || "done");
    pollUpdateStatus();
  } catch (e) { el.textContent = "update failed — " + e.message; }
});
$("updRollback").addEventListener("click", async () => {
  if (!confirm("roll back to the previous panel image? the container is recreated from the -previous snapshot taken before the last update.")) return;
  const el = $("updStatus"); el.textContent = "rolling back — swapping container…";
  try {
    await jfetch("/rollback", { method: "POST" });
    el.textContent = "rollback started ✓ — panel will restart on the previous image";
  } catch (e) { el.textContent = "rollback failed — " + e.message; }
});
$("logout").addEventListener("click", () => { localStorage.removeItem("kg_token"); document.cookie = "kg_token=; path=/; Max-Age=0"; location.href = "/login.html"; });

/* ---------- change password (account tab) ---------- */
$("pwForm").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const msg = $("pwMsg");
  if ($("pwNew").value !== $("pwNew2").value) { msg.style.color = "#ff6b6b"; msg.textContent = "new passwords don't match"; return; }
  msg.style.color = "var(--muted,#8b949e)"; msg.textContent = "changing…";
  try {
    await jfetch("/account/password", { method: "POST", body: JSON.stringify({ current: $("pwCur").value, new: $("pwNew").value }) });
    msg.style.color = "var(--green,#39d353)"; msg.textContent = "password changed ✓";
    $("pwCur").value = ""; $("pwNew").value = ""; $("pwNew2").value = "";
  } catch (e) { msg.style.color = "#ff6b6b"; msg.textContent = "failed — " + e.message; }
});
["create", "admin"].forEach((id) => $(id).addEventListener("click", (ev) => { if (ev.target === $(id)) $(id).style.display = "none"; }));
if (!token) location.href = "/login.html";
$("hideOffline").addEventListener("change", (e) => { localStorage.setItem("kg_hideOffline", e.target.checked ? "1" : "0"); refresh(); });
refresh();
setInterval(refresh, 15000);

/* ---------- resources (FiveM resource manager) ---------- */
// Live list from the server's kg_resources bridge (see deploy/kg_resources).
// The tab is shown for every server; non-FiveM servers render an empty state.
let resCache = [];
let resPage = 1;
// Which pill is selected. "paged" is the plain 'resources' view — 25 per page
// with the pager at the bottom. The other pills show every match at once.
let resView = "paged";
const RES_PAGE_SIZE = 25;
function resStateOf(v) { return (v === "started" || v === "stopped") ? v : "all"; }
function syncResPills() {
  document.querySelectorAll("#resState button").forEach((x) => x.classList.toggle("active", x.dataset.view === resView));
}
function resClass(state) {
  if (state === "started") return "running";
  if (state === "starting" || state === "stopping") return "starting";
  return "stopped";
}
function resIsRunning(x) { return resClass(x.state) === "running"; }
function renderResources() {
  const tb = $("resTable").querySelector("tbody");
  const f = ($("resFilter").value || "").toLowerCase();
  const stateF = resStateOf(resView);
  const rows = resCache.filter((x) => {
    if (stateF === "started" && !resIsRunning(x)) return false;
    if (stateF === "stopped" && resIsRunning(x)) return false;
    return (x.name || "").toLowerCase().indexOf(f) !== -1;
  });
  // only the 'resources' pill paginates; the all/started/stopped pills show the
  // whole matching set at once, because a filtered view is already short and
  // hiding its tail behind a page boundary reads as missing resources
  const paged = resView === "paged";
  const pages = Math.max(1, Math.ceil(rows.length / RES_PAGE_SIZE));
  if (resPage > pages) resPage = pages;
  if (resPage < 1) resPage = 1;
  const from = (resPage - 1) * RES_PAGE_SIZE;
  const shown = paged ? rows.slice(from, from + RES_PAGE_SIZE) : rows;
  const canControl = hasPerm("control");
  tb.innerHTML = "";
  shown.forEach((x) => {
    const started = x.state === "started";
    const tr = document.createElement("tr");
    let btns = "";
    if (canControl) {
      btns += started
        ? `<button class="btn small" data-res="${esc(x.name)}" data-act="restart">⟳ restart</button>`
        : `<button class="btn small" data-res="${esc(x.name)}" data-act="start">▶ start</button>`;
      if (started) btns += ` <button class="btn small danger" data-res="${esc(x.name)}" data-act="stop">■ stop</button>`;
    }
    tr.innerHTML = `<td class="mono">${esc(x.name)}</td>` +
      `<td><span class="badge ${resClass(x.state)}"><span class="dot"></span>${esc(x.state)}</span></td>` +
      `<td><div class="row" style="gap:6px;justify-content:flex-end">${btns}</div></td>`;
    tb.appendChild(tr);
  });
  $("resEmpty").style.display = rows.length ? "none" : "block";
  if (!rows.length) {
    $("resEmpty").textContent = resCache.length
      ? "nothing matches that filter" + (stateF === "stopped" ? " — every resource is started." : ".")
      : "no resources reported by the server.";
  }
  // pager only in the paged default view, and only when it actually spans pages
  const multi = paged && rows.length > RES_PAGE_SIZE;
  $("resPager").style.display = multi ? "flex" : "none";
  if (multi) {
    $("resPageInfo").textContent = "showing " + (from + 1) + "–" + (from + shown.length) +
      " of " + rows.length + "  ·  page " + resPage + " / " + pages;
    $("resPrev").disabled = resPage <= 1;
    $("resNext").disabled = resPage >= pages;
  } else {
    $("resPageInfo").textContent = "";
  }
}
async function loadResources() {
  if (!currentServer) return;
  $("resHint").textContent = "loading…";
  try {
    const d = await jfetch("/servers/" + currentServer + "/resources");
    if (!d || !d.available) {
      resCache = [];
      $("resTable").querySelector("tbody").innerHTML = "";
      $("resTable").style.display = "none";
      $("resPager").style.display = "none";
      $("resEmpty").style.display = "block";
      const why = (d && d.error) || "not installed on this server";
      // Offer the one-click install only where it can actually work: the panel
      // found a resources folder (so it's an FXServer) and you can control it.
      const canInstall = d && d.installable && hasPerm("control");
      const msg = canInstall
        ? "The KGPanel resource manager isn't installed on this server yet."
        : "Resource manager unavailable — " + esc(why);
      $("resEmpty").innerHTML = msg +
        (canInstall
          ? '<br><br><button class="btn primary" id="resInstall">⤓ install resource manager</button>' +
            '<div class="muted" style="font-size:12px;margin-top:8px">writes the bridge into this server\'s resources and restarts it — one time, then this fills in.</div>'
          : "");
      $("resHint").textContent = "";
    } else {
      $("resTable").style.display = "";
      resCache = (d.resources || []).slice();
      // An out-of-date bridge reports success for actions the server actually
      // refuses, so say so loudly rather than letting it look like it worked.
      const warn = $("resWarn");
      // Guarded: if the HTML shell is stale it won't have this element, and an
      // unguarded deref here would abort the whole resources tab.
      if (warn && d.bridge_outdated) {
        warn.style.display = "block";
        warn.innerHTML =
          "This server is running bridge <b>v" + esc(d.version || "?") + "</b>; this panel ships <b>v" +
          esc(d.bridge_version || "?") + "</b>. The old one reports success for actions the server rejects, so " +
          "start/stop may appear to do nothing. " +
          (hasPerm("control") ? '<button class="btn small primary" id="resUpgrade">⤓ update bridge</button>' : "");
        const up = $("resUpgrade");
        if (up) up.addEventListener("click", resInstall);
      } else if (warn) {
        warn.style.display = "none";
        warn.innerHTML = "";
      }
      const nRun = resCache.filter(resIsRunning).length;
      // counts on the filter pills so you can see what's stopped at a glance;
      // the plain 'resources' pill has no count, it's the paged view
      document.querySelectorAll("#resState button").forEach((b) => {
        const v = b.dataset.view;
        if (v !== "paged") {
          const n = v === "all" ? resCache.length : v === "started" ? nRun : resCache.length - nRun;
          b.textContent = v + " (" + n + ")";
        }
      });
      syncResPills();
      $("resHint").textContent = nRun + " / " + resCache.length + " started";
      renderResources();
    }
  } catch (e) {
    $("resHint").textContent = "error: " + e.message;
  }
}
async function resAction(name, action) {
  if (action === "stop" && !confirm('Stop resource "' + name + '"?')) return;
  $("resHint").textContent = action + " → " + name + "…";
  try {
    await jfetch("/servers/" + currentServer + "/resources/action", {
      method: "POST",
      body: JSON.stringify({ name: name, action: action }),
    });
    setTimeout(loadResources, 1200);
  } catch (e) {
    $("resHint").textContent = "failed — " + e.message;
    alert(e.message);
  }
}
$("resTable").querySelector("tbody").addEventListener("click", (ev) => {
  const b = ev.target.closest("button[data-res]");
  if (b) resAction(b.dataset.res, b.dataset.act);
});
// One-click bridge install: write it, then restart so FXServer loads it. The
// panel then polls until the resource list comes back.
async function resInstall() {
  const who = $("dName").textContent || currentServer;
  if (!confirm('Install the KGPanel resource manager on "' + who + '"?\n\n' +
    "This writes the kg_resources bridge into the server's resources folder, " +
    "adds `ensure kg_resources` to server.cfg, and restarts the server to load it.")) return;
  $("resHint").textContent = "installing…";
  try {
    const d = await jfetch("/servers/" + currentServer + "/resources/install", { method: "POST" });
    $("resHint").textContent = "installed to " + d.dir + " — restarting the server…";
    await jfetch("/servers/" + currentServer + "/power", { method: "POST", body: JSON.stringify({ signal: "restart" }) });
    let tries = 0;
    const iv = setInterval(async () => {
      tries++;
      await loadResources();
      if (resCache.length || tries >= 15) {
        clearInterval(iv);
        if (!resCache.length) $("resHint").textContent = "installed, but the server hasn't reported resources yet — it may still be booting.";
      }
    }, 8000);
  } catch (e) {
    $("resHint").textContent = "install failed — " + e.message;
    alert(e.message);
  }
}
$("resEmpty").addEventListener("click", (ev) => {
  if (ev.target.closest("#resInstall")) resInstall();
});
// ⟳ refresh = re-pull the list from the server and drop back to the plain view
$("resRefresh").addEventListener("click", () => {
  resView = "paged"; resPage = 1;
  syncResPills();
  loadResources();
});
// the name box filters within whichever pill is selected
$("resFilter").addEventListener("input", () => { resPage = 1; renderResources(); });
$("resState").addEventListener("click", (ev) => {
  const b = ev.target.closest("button[data-view]");
  if (!b) return;
  resView = b.dataset.view;
  resPage = 1;
  syncResPills();
  renderResources();
});
$("resPrev").addEventListener("click", () => { if (resPage > 1) { resPage--; renderResources(); } });
$("resNext").addEventListener("click", () => { resPage++; renderResources(); });

// Read by the ES5 guard in index.html: proves app.js parsed and wired up.
window.__kgReady = true;
