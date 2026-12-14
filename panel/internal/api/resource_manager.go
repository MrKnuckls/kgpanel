package api

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"kgpanel/panel/internal/store"
)

// The kg_resources bridge is a small FiveM resource the panel installs into a
// game server: it answers on the game's HTTP port with the live resource list
// and start/stop/restart commands. It exists because wings creates game
// containers without stdin (OpenStdin=false), so the panel has no way to type
// a console command into a running server — the console tab can show output but
// cannot send input.
//
// Nothing here assumes a particular framework or folder layout:
//   - the resource list comes from the running server's own registry, so it
//     covers every resource regardless of how the server is set up;
//   - the resources folder is discovered by walking the server's file tree, so
//     bare installs (resources/) and txAdmin profiles (txData/<profile>/
//     resources) both work, as do category folders (resources/[local]/...);
//   - the HTTP port is found by probing the server's own port allocations, so
//     a non-standard FXServer port works without configuration.
//
//go:embed bridge/fxmanifest.lua bridge/server.lua
var bridgeFS embed.FS

// bridgeVersion is the version of the bridge this panel ships. It is read out of
// the embedded manifest so there is one place to bump rather than a constant
// that drifts from the Lua.
var bridgeVersion = func() string {
	b, err := bridgeFS.ReadFile("bridge/fxmanifest.lua")
	if err != nil {
		return ""
	}
	// Anchor to the start of the line: an unanchored `version` also matches
	// `fx_version 'cerulean'` on the line above.
	m := regexp.MustCompile(`(?m)^\s*version\s+'([^']+)'`).FindSubmatch(b)
	if m == nil {
		return ""
	}
	return string(m[1])
}()

const (
	resBridgeName  = "kg_resources"
	resTokenFile   = "token.txt"
	resDefaultPort = 30120 // FXServer's conventional game/HTTP port
	// resMaxListCalls caps file-tree listings during discovery so a huge or
	// weird tree can't turn a page load into hundreds of node round-trips.
	resMaxListCalls = 60
	// resMaxWalkDepth is how deep to look for a folder named "resources":
	// 3 covers txData/<profile>/resources and server-data/resources.
	resMaxWalkDepth = 3
)

var (
	resMu         sync.Mutex
	resTokenCache = map[string]string{}
	resPortCache  = map[string]int{}
	// resRootCache remembers the resource folders a server turned out to have,
	// so the UI can tell "bridge not installed yet" apart from "not an FXServer"
	// without walking the tree a second time.
	resRootCache = map[string][]string{}
)

// ---------- file-tree discovery ----------

func resEntryName(e map[string]interface{}) string {
	if v, ok := e["name"].(string); ok {
		return v
	}
	return ""
}

func resEntryIsDir(e map[string]interface{}) bool {
	v, _ := e["dir"].(bool)
	return v
}

// resRootTier ranks a resource root by how likely it is to be the one FXServer
// actually loads. txAdmin profiles win: when a server runs under txAdmin it
// loads resources from txData/<profile>/resources and ignores a top-level
// resources/ folder, which is why those must sort ahead of it even though both
// exist on disk. Then other nested layouts (server-data/resources), then a
// plain resources/ at the server root.
func resRootTier(r string) int {
	switch {
	case strings.HasPrefix(r, "txData/") && strings.Count(r, "/") == 2:
		return 0
	case strings.Contains(r, "/"):
		return 1
	default:
		return 2
	}
}

// resSkipDirs are folders never worth walking into while looking for resources.
var resSkipDirs = map[string]bool{
	"cache": true, "logs": true, "node_modules": true, "__pycache__": true,
	".git": true, "temp": true, "tmp": true, "backups": true,
}

// resResourceRoots finds every directory FXServer loads resources from, by
// walking the server's file tree breadth-first to a bounded depth. Layouts vary
// a lot — a bare install uses <root>/resources, an fxserver-data layout uses
// server-data/resources, and txAdmin profiles use txData/<profile>/resources
// (often several profiles side by side) — so this looks for the folder by name
// rather than assuming a path.
func (s *Server) resResourceRoots(n *store.Node, id string) []string {
	var roots []string
	seen := map[string]bool{}
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			roots = append(roots, p)
		}
	}
	type dirItem struct {
		path  string
		depth int
	}
	queue := []dirItem{{path: "", depth: 0}}
	calls := 0
	for len(queue) > 0 && calls < resMaxListCalls {
		cur := queue[0]
		queue = queue[1:]
		ents, _, err := s.wings.FilesList(n, id, cur.path)
		if err != nil {
			continue
		}
		calls++
		for _, e := range ents {
			if !resEntryIsDir(e) {
				continue
			}
			name := resEntryName(e)
			if strings.HasPrefix(name, ".") || resSkipDirs[name] {
				continue
			}
			child := name
			if cur.path != "" {
				child = cur.path + "/" + name
			}
			if name == "resources" {
				add(child) // a resource root; its parent is the server/profile dir
				continue
			}
			if cur.depth+1 < resMaxWalkDepth {
				queue = append(queue, dirItem{path: child, depth: cur.depth + 1})
			}
		}
	}
	sort.SliceStable(roots, func(i, j int) bool { return resRootTier(roots[i]) < resRootTier(roots[j]) })
	resMu.Lock()
	resRootCache[id] = roots
	resMu.Unlock()
	return roots
}

// resBridges returns every kg_resources folder on the server, so an existing
// install is found wherever it was put — directly under resources/, or inside a
// category folder like resources/[local]/kg_resources.
func (s *Server) resBridges(n *store.Node, id string) []string {
	var out []string
	calls := 0
	for _, root := range s.resResourceRoots(n, id) {
		if calls >= resMaxListCalls {
			break
		}
		ents, _, err := s.wings.FilesList(n, id, root)
		if err != nil {
			continue
		}
		calls++
		for _, e := range ents {
			if !resEntryIsDir(e) {
				continue
			}
			name := resEntryName(e)
			if name == resBridgeName {
				out = append(out, root+"/"+resBridgeName)
				continue
			}
			if calls >= resMaxListCalls || strings.HasPrefix(name, ".") {
				continue
			}
			sub, _, err := s.wings.FilesList(n, id, root+"/"+name)
			if err != nil {
				continue
			}
			calls++
			for _, se := range sub {
				if resEntryIsDir(se) && resEntryName(se) == resBridgeName {
					out = append(out, root+"/"+name+"/"+resBridgeName)
				}
			}
		}
	}
	return out
}

// resToken returns the bridge token for a server, reading token.txt through the
// node's file API the first time and caching it per server.
func (s *Server) resToken(n *store.Node, id string, refresh bool) (string, error) {
	if !refresh {
		resMu.Lock()
		cached := resTokenCache[id]
		resMu.Unlock()
		if cached != "" {
			return cached, nil
		}
	}
	var lastErr error
	for _, dir := range s.resBridges(n, id) {
		b, err := s.wings.FilesRead(n, id, dir+"/"+resTokenFile)
		if err != nil {
			lastErr = err
			continue
		}
		tok := strings.TrimSpace(string(b))
		if tok == "" {
			lastErr = fmt.Errorf("%s/%s is empty", dir, resTokenFile)
			continue
		}
		resMu.Lock()
		resTokenCache[id] = tok
		resMu.Unlock()
		return tok, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no %s folder found in this server", resBridgeName)
	}
	return "", fmt.Errorf("resource manager not installed (%v)", lastErr)
}

// ---------- endpoint resolution ----------

// resSplitAlloc parses one allocation ("host:container/proto" or
// "container/proto") and returns the container port for the given protocol.
func resSplitAlloc(alloc, proto string) (int, bool) {
	suffix := "/" + proto
	if !strings.HasSuffix(alloc, suffix) {
		return 0, false
	}
	spec := strings.TrimSuffix(alloc, suffix)
	cont := spec
	if i := strings.LastIndex(spec, ":"); i >= 0 {
		cont = spec[i+1:]
	}
	c, err := strconv.Atoi(cont)
	if err != nil {
		return 0, false
	}
	return c, true
}

// gameHostPort maps a container port to the host port it is published on.
func gameHostPort(sv *store.Server, container int, proto string) (int, bool) {
	suffix := "/" + proto
	for _, p := range sv.Ports {
		if !strings.HasSuffix(p, suffix) {
			continue
		}
		spec := strings.TrimSuffix(p, suffix)
		host, cont := spec, spec
		if i := strings.LastIndex(spec, ":"); i >= 0 {
			host, cont = spec[:i], spec[i+1:]
		}
		c, err := strconv.Atoi(cont)
		if err != nil || c != container {
			continue
		}
		h, err := strconv.Atoi(host)
		if err != nil {
			continue
		}
		return h, true
	}
	return 0, false
}

// resCandidatePorts lists the container ports worth probing for FXServer's HTTP
// listener: the conventional 30120 first (so the common case is one probe),
// then every other TCP allocation the server has.
func resCandidatePorts(sv *store.Server) []int {
	var ports []int
	seen := map[int]bool{}
	for _, p := range sv.Ports {
		if c, ok := resSplitAlloc(p, "tcp"); ok && !seen[c] {
			seen[c] = true
			ports = append(ports, c)
		}
	}
	ordered := make([]int, 0, len(ports))
	for _, p := range ports {
		if p == resDefaultPort {
			ordered = append(ordered, p)
		}
	}
	for _, p := range ports {
		if p != resDefaultPort {
			ordered = append(ordered, p)
		}
	}
	return ordered
}

var resProbeHTTP = &http.Client{Timeout: 4 * time.Second}

// resProbeResult describes what happened when we knocked on a port.
type resProbeResult int

const (
	resProbeNo           resProbeResult = iota // nothing there, or not the bridge
	resProbeUnauthorized                       // the bridge answered but rejected our token
	resProbeOK                                 // the bridge answered and accepted our token
)

// resProbe knocks on a host port and reports whether the bridge is there.
// The read budget is generous on purpose: a server with a few hundred resources
// produces a large list, and the "ok" marker can land past a small window.
func resProbe(host string, port int, token string) resProbeResult {
	u := fmt.Sprintf("http://%s:%d/%s/list?token=%s", host, port, resBridgeName, url.QueryEscape(token))
	resp, err := resProbeHTTP.Get(u)
	if err != nil {
		return resProbeNo
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	s := string(b)
	if strings.Contains(s, "unauthorized") {
		return resProbeUnauthorized
	}
	if strings.Contains(s, `"ok":true`) {
		return resProbeOK
	}
	return resProbeNo
}

// resEndpoint resolves the host + published port the bridge is reachable on,
// caching the answer per server. Probing the server's own allocations is what
// lets a non-standard FXServer port work without any configuration.
func (s *Server) resEndpoint(n *store.Node, sv *store.Server, refresh bool) (string, int, error) {
	host := nodeHost(n.URL)
	if !refresh {
		resMu.Lock()
		cached := resPortCache[sv.ID]
		resMu.Unlock()
		if cached != 0 {
			return host, cached, nil
		}
	}
	tok, err := s.resToken(n, sv.ID, refresh)
	if err != nil {
		return "", 0, err
	}
	sawUnauthorized := false
	for _, cont := range resCandidatePorts(sv) {
		hp, ok := gameHostPort(sv, cont, "tcp")
		if !ok {
			continue
		}
		switch resProbe(host, hp, tok) {
		case resProbeOK:
			resMu.Lock()
			resPortCache[sv.ID] = hp
			resMu.Unlock()
			return host, hp, nil
		case resProbeUnauthorized:
			sawUnauthorized = true
		}
	}
	if sawUnauthorized {
		return "", 0, fmt.Errorf("the resource manager answered but rejected the panel's token — reinstall it from this tab to regenerate token.txt")
	}
	return "", 0, fmt.Errorf("resource manager did not answer on any allocated port — is the server running?")
}

var resHTTP = &http.Client{Timeout: 10 * time.Second}

// resGet performs a GET against the bridge resource on the game port.
func resGet(host string, port int, path string, q url.Values) ([]byte, error) {
	u := fmt.Sprintf("http://%s:%d/%s%s?%s", host, port, resBridgeName, path, q.Encode())
	resp, err := resHTTP.Get(u)
	if err != nil {
		return nil, fmt.Errorf("resource manager unreachable: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("resource manager %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	return b, nil
}

// resCall resolves the endpoint and token, then performs a bridge call. The
// token is injected here so no caller can forget it, and everything is
// re-resolved once if the cached values have gone stale (e.g. the server was
// recreated, moved port, or had its token regenerated).
func (s *Server) resCall(n *store.Node, sv *store.Server, path string, q url.Values) ([]byte, error) {
	if q == nil {
		q = url.Values{}
	}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		refresh := attempt == 1
		host, port, err := s.resEndpoint(n, sv, refresh)
		if err != nil {
			lastErr = err
			continue
		}
		tok, err := s.resToken(n, sv.ID, refresh)
		if err != nil {
			lastErr = err
			continue
		}
		qq := url.Values{}
		for k, v := range q {
			qq[k] = v
		}
		qq.Set("token", tok)
		body, err := resGet(host, port, path, qq)
		if err == nil {
			return body, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("resource manager unreachable")
	}
	return nil, lastErr
}

// resUnavailable reports a soft failure to the UI. The resources tab is shown
// for every server; one without the bridge renders an explanatory empty state
// (with an install button when the server looks like an FXServer) rather than
// an error banner.
func resUnavailable(w http.ResponseWriter, reason string, installable bool) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":          true,
		"available":   false,
		"installed":   false,
		"installable": installable,
		"error":       reason,
	})
}

// ---------- handlers ----------

// handleResourcesList — GET /api/servers/{id}/resources (view+)
// Live resource list straight from the running server.
func (s *Server) handleResourcesList(w http.ResponseWriter, r *http.Request) {
	sv, n, ok := s.getServerNode(w, r)
	if !ok {
		return
	}
	body, err := s.resCall(n, sv, "/list", url.Values{})
	if err != nil {
		resUnavailable(w, err.Error(), s.resInstallable(n, sv))
		return
	}
	var out map[string]interface{}
	if err := json.Unmarshal(body, &out); err != nil {
		resUnavailable(w, "unreadable response from the resource manager", false)
		return
	}
	out["available"] = true
	out["installed"] = true
	out["bridge_version"] = bridgeVersion
	// A bridge older than the one this panel ships is the failure mode that
	// hurts: the old one answers ok:true while the server denies the command,
	// so the UI reports success and nothing happens. Say so instead.
	if v, _ := out["version"].(string); v != "" && v != bridgeVersion {
		out["bridge_outdated"] = true
	}
	writeJSON(w, http.StatusOK, out)
}

// handleResourcesAction — POST /api/servers/{id}/resources/action (control+)
// {name, action} where action is start|stop|restart.
func (s *Server) handleResourcesAction(w http.ResponseWriter, r *http.Request) {
	sv, n, ok := s.getServerNode(w, r)
	if !ok {
		return
	}
	var in struct {
		Name   string `json:"name"`
		Action string `json:"action"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	in.Action = strings.ToLower(strings.TrimSpace(in.Action))
	switch in.Action {
	case "start", "stop", "restart":
	default:
		writeErr(w, http.StatusBadRequest, "action must be start|stop|restart")
		return
	}
	if strings.TrimSpace(in.Name) == "" {
		writeErr(w, http.StatusBadRequest, "name is required")
		return
	}
	body, err := s.resCall(n, sv, "/action", url.Values{
		"action": {in.Action},
		"name":   {in.Name},
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		Note  string `json:"note"`
		State string `json:"state"`
	}
	_ = json.Unmarshal(body, &out)
	if !out.OK {
		msg := out.Error
		if msg == "" {
			msg = "resource manager rejected the command"
		}
		writeErr(w, http.StatusBadGateway, msg)
		return
	}
	s.st.Audit(userFromRequest(r), "resource_"+in.Action, sv.ID, in.Name)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":     true,
		"action": in.Action,
		"name":   in.Name,
		"state":  out.State,
		"note":   out.Note,
	})
}

// resInstallable reports whether this server looks like something we can install
// the bridge into — i.e. discovery found at least one resources folder.
func (s *Server) resInstallable(n *store.Node, sv *store.Server) bool {
	resMu.Lock()
	roots, ok := resRootCache[sv.ID]
	resMu.Unlock()
	if !ok {
		roots = s.resResourceRoots(n, sv.ID)
	}
	return len(roots) > 0
}

// resNewToken returns a fresh 32-byte hex bridge token.
func resNewToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}

// handleResourcesInstall — POST /api/servers/{id}/resources/install (control+)
// Installs the bridge into the server: writes the resource, generates a token,
// and ensures it in server.cfg (leaving an existing install and its token
// alone). A restart is required for FXServer to load it — the UI does that
// straight after, which is the only step the panel cannot do through the game.
func (s *Server) handleResourcesInstall(w http.ResponseWriter, r *http.Request) {
	sv, n, ok := s.getServerNode(w, r)
	if !ok {
		return
	}
	roots := s.resResourceRoots(n, sv.ID)
	if len(roots) == 0 {
		writeErr(w, http.StatusBadRequest,
			"could not find a resources folder in this server — is it an FXServer (FiveM) server, and has it finished installing?")
		return
	}
	// roots are already ranked by resRootTier (txAdmin profiles first), so walk
	// them in order and take the first that has a readable server.cfg — that
	// proves it is a real FXServer data directory and not a stray folder.
	root, cfgPath := roots[0], "server.cfg"
	for _, cand := range roots {
		parent := ""
		if i := strings.LastIndex(cand, "/"); i >= 0 {
			parent = cand[:i]
		}
		try := "server.cfg"
		if parent != "" {
			try = parent + "/server.cfg"
		}
		if _, err := s.wings.FilesRead(n, sv.ID, try); err == nil {
			root, cfgPath = cand, try
			break
		}
	}

	dir := root + "/" + resBridgeName
	// mkdir is best-effort: it may already exist, which is fine.
	_ = s.wings.FilesAction(n, sv.ID, "mkdir", dir)

	for _, f := range []string{"fxmanifest.lua", "server.lua"} {
		b, err := bridgeFS.ReadFile("bridge/" + f)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "embedded "+f+" missing")
			return
		}
		if err := s.wings.FilesSave(n, sv.ID, dir+"/"+f, string(b)); err != nil {
			writeErr(w, http.StatusBadGateway, "could not write "+f+": "+err.Error())
			return
		}
	}

	// Generate a token only when there isn't one — reinstalling must never
	// invalidate a working install.
	tok := ""
	if b, err := s.wings.FilesRead(n, sv.ID, dir+"/"+resTokenFile); err == nil {
		tok = strings.TrimSpace(string(b))
	}
	if tok == "" {
		tok = resNewToken()
		if err := s.wings.FilesSave(n, sv.ID, dir+"/"+resTokenFile, tok+"\n"); err != nil {
			writeErr(w, http.StatusBadGateway, "could not write "+resTokenFile+": "+err.Error())
			return
		}
	}

	cfgAdded := false
	cfgBody, err := s.wings.FilesRead(n, sv.ID, cfgPath)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "could not read "+cfgPath+": "+err.Error())
		return
	}
	if !strings.Contains(string(cfgBody), resBridgeName) {
		next := strings.TrimRight(string(cfgBody), "\n") +
			"\n\n# KGPanel resource manager bridge (added automatically)\nensure " + resBridgeName + "\n"
		if err := s.wings.FilesSave(n, sv.ID, cfgPath, next); err != nil {
			writeErr(w, http.StatusBadGateway, "could not update "+cfgPath+": "+err.Error())
			return
		}
		cfgAdded = true
	}

	// Drop the caches so the next call rediscovers the freshly written files.
	resMu.Lock()
	delete(resTokenCache, sv.ID)
	delete(resPortCache, sv.ID)
	resMu.Unlock()

	s.st.Audit(userFromRequest(r), "resource_bridge_install", sv.ID, dir)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":               true,
		"dir":              dir,
		"cfg":              cfgPath,
		"cfg_updated":      cfgAdded,
		"restart_required": true,
	})
}
