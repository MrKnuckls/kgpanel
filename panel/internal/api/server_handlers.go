package api

import (
	"encoding/json"
	"hash/crc32"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// handleAudit returns the most recent audit entries (default 50).
func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	n := 50
	if q := r.URL.Query().Get("limit"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 && v <= 500 {
			n = v
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"audit": s.st.RecentAudit(n)})
}

// handlePower forwards a power signal to the server's node wings and audits it.
func (s *Server) handlePower(w http.ResponseWriter, r *http.Request) {
	serverID := r.PathValue("id")
	sv := s.st.GetServer(serverID)
	if sv == nil {
		writeErr(w, http.StatusNotFound, "server not found")
		return
	}
	var in struct {
		Signal string `json:"signal"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	switch in.Signal {
	case "start", "stop", "restart", "kill":
	default:
		writeErr(w, http.StatusBadRequest, "signal must be start|stop|restart|kill")
		return
	}
	n := s.st.GetNode(sv.NodeID)
	if n == nil {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	if err := s.wings.Power(n, serverID, in.Signal); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.st.Audit(userFromRequest(r), "power_"+in.Signal, serverID, sv.Name)
	writeJSON(w, http.StatusOK, map[string]string{"state": "sent"})
}

// handlePublicStatus — no-auth JSON of live server states for the website.
// GET /api/public/status → {"palworld":{online,state,...}, ...}
func (s *Server) handlePublicStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	slugs := s.feed.Slugs
	// games the site lists but this panel does not host stay explicitly
	// offline, so they render as offline rather than vanishing from the page
	out := map[string]interface{}{}
	for slug, game := range s.feed.Offline {
		out[slug] = map[string]interface{}{"online": false, "state": "offline", "game": game}
	}
	// full server list so the website can auto-card any panel server
	servers := []map[string]interface{}{}
	rev := map[string]string{} // serverID -> canonical slug
	for slug, id := range slugs {
		rev[id] = slug
	}
	for _, sv := range s.st.ListServers() {
		slug := sv.ID
		if s2, ok := rev[sv.ID]; ok {
			slug = s2
		} else {
			slug = slugify(sv.Name)
		}
		entry := map[string]interface{}{
			"id":     sv.ID,
			"name":   sv.Name,
			"slug":   slug,
			"online": false,
			"state":  "offline",
			"ports":  sv.Ports,
			"host":   s.feed.Host,
			"memory": sv.MemoryMB,
			"disk":   sv.DiskGB,
		}
		if n := s.st.GetNode(sv.NodeID); n != nil {
			if state, err := s.wings.Status(n, sv.ID); err == nil {
				entry["online"] = state == "running"
				entry["state"] = state
			}
			if samples, err := s.wings.Metrics(n, sv.ID); err == nil && len(samples) > 0 {
				last := samples[len(samples)-1]
				entry["cpu"] = last.CPUPercent
				entry["ram"] = last.MemUsedMB * 1024 * 1024
			}
		}
		entry["players"] = s.probePlayers(slug)
		servers = append(servers, entry)
	}
	out["servers"] = servers
	for slug, id := range slugs {
		sv := s.st.GetServer(id)
		if sv == nil {
			continue
		}
		n := s.st.GetNode(sv.NodeID)
		st := map[string]interface{}{"online": false, "state": "offline", "game": sv.Name}
		if n != nil {
			if state, err := s.wings.Status(n, id); err == nil {
				st["online"] = state == "running"
				st["state"] = state
			}
			if samples, err := s.wings.Metrics(n, id); err == nil && len(samples) > 0 {
				last := samples[len(samples)-1]
				st["cpu"] = last.CPUPercent
				st["ram"] = last.MemUsedMB * 1024 * 1024
				st["ram_limit"] = last.MemLimitMB * 1024 * 1024
				st["disk"] = last.DiskBytes
				if sv.DiskGB > 0 {
					st["disk_limit"] = sv.DiskGB * 1 << 30
				}
			}
			pl := s.probePlayers(slug)
			st["players"] = pl
			st["players_online"] = len(pl)
		}
		out[slug] = st
	}
	writeJSON(w, http.StatusOK, out)
}

// probePlayers returns the live player list for a slug, using whatever endpoint
// is configured for it under "probes" (or "rcon") in KGPANEL_SITE_FEED. A slug
// with nothing configured — every slug, on a default install — reports no
// players, so the feed never invents data it cannot fetch.
func (s *Server) probePlayers(slug string) []map[string]interface{} {
	if rc, ok := s.feed.RCON[slug]; ok {
		return armaRconPlayers(rc)
	}
	pc, ok := s.feed.Probes[slug]
	if !ok || pc.URL == "" {
		return nil
	}
	req, err := http.NewRequest("GET", pc.URL, nil)
	if err != nil {
		return nil
	}
	if pc.User != "" {
		req.SetBasicAuth(pc.User, pc.Pass)
	}
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}
	var raw []map[string]interface{}
	// PalWorld wraps the list as {"players": [...]}; FiveM serves a bare array.
	var obj struct {
		Players []map[string]interface{} `json:"players"`
	}
	if err := json.Unmarshal(body, &obj); err == nil && obj.Players != nil {
		raw = obj.Players
	} else if err := json.Unmarshal(body, &raw); err != nil {
		return nil
	}
	out := []map[string]interface{}{}
	for _, p := range raw {
		e := map[string]interface{}{"name": p["name"]}
		if v, ok := p["level"]; ok {
			e["level"] = v
		}
		if v, ok := p["ping"]; ok {
			e["ping"] = v
		}
		// FiveM's players.json carries identifiers; expose the license, which
		// is the key QBCore stores characters under.
		if ids, ok := p["identifiers"].([]interface{}); ok {
			for _, idv := range ids {
				if sv, ok := idv.(string); ok && strings.HasPrefix(sv, "license:") {
					e["license"] = strings.TrimPrefix(sv, "license:")
					break
				}
			}
		}
		out = append(out, e)
	}
	return out
}

// armaRconPlayers talks Arma Reforger's RCON (UDP, BattlEye RCon v2) on
// 127.0.0.1:2303 and parses the "players" command output.
func armaRconPlayers(rc rconConfig) []map[string]interface{} {
	pw := armaRconPassword(rc)
	if pw == "" {
		return nil
	}
	addr := rc.Addr
	if addr == "" {
		addr = "127.0.0.1:2303"
	}
	conn, err := net.DialTimeout("udp", addr, 3*time.Second)
	if err != nil {
		return nil
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(4 * time.Second))
	pkt := func(payload []byte) []byte {
		body := append([]byte{0xFF}, payload...)
		c := crc32.ChecksumIEEE(body)
		out := []byte{'B', 'E', byte(c), byte(c >> 8), byte(c >> 16), byte(c >> 24)}
		return append(out, body...)
	}
	// login: 0x00 | password
	conn.Write(pkt(append([]byte{0x00}, pw...)))
	buf := make([]byte, 8192)
	// wait for login ack 0x00|0x01
	ok := false
	for i := 0; i < 5; i++ {
		n, err := conn.Read(buf)
		if err != nil || n < 9 || buf[0] != 'B' {
			break
		}
		if buf[7] == 0x00 {
			ok = buf[8] == 0x01
			break
		}
	}
	if !ok {
		return nil
	}
	// command: 0x01 | seq(0) | "#players" — the server only honors seq 0 here
	cmd := append([]byte{0x01, 0x00}, []byte("#players")...)
	conn.Write(pkt(cmd))
	var text string
	for i := 0; i < 20; i++ {
		n, err := conn.Read(buf)
		if err != nil {
			break
		}
		if n < 8 || buf[0] != 'B' {
			continue
		}
		switch buf[7] {
		case 0x01: // command accepted
		case 0x02: // console message — ack it (0x02 | seq)
			conn.Write(pkt([]byte{0x02, buf[8]}))
			text += string(buf[9:n])
			if strings.Contains(text, "Players on server") {
				i = 99 // done
			}
		}
	}
	// free the client slot immediately — otherwise it holds it for 45s and
	// repeated probes get "Client List is full"
	conn.Write(pkt([]byte{0x01, 0x01, '@', 'l', 'o', 'g', 'o', 'u', 't'}))
	// parse: "Players on server:\n[#] ; [uid] ; [name]" per line
	out := []map[string]interface{}{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(line, "Players on server") {
			continue
		}
		parts := strings.Split(line, ";")
		if len(parts) < 3 {
			continue
		}
		trim := func(s string) string { return strings.Trim(strings.TrimSpace(s), "[]") }
		out = append(out, map[string]interface{}{
			"name": trim(parts[2]),
			"ping": nil,
		})
	}
	return out
}

// armaRconPassword reads the RCON password from Reforger's server config.
// armaRconPassword resolves the RCON password for one configured console. It
// prefers "config" — a path to the game's own server config.json — so the
// password is never duplicated into the panel's environment, and falls back to
// "pass" for setups that would rather set it directly.
func armaRconPassword(rc rconConfig) string {
	if rc.Config != "" {
		b, err := os.ReadFile(rc.Config)
		if err == nil {
			var cfg struct {
				Rcon struct {
					Password string `json:"password"`
				} `json:"rcon"`
				Game struct {
					Rcon struct {
						Password string `json:"password"`
					} `json:"rcon"`
				} `json:"game"`
			}
			if json.Unmarshal(b, &cfg) == nil {
				if cfg.Rcon.Password != "" {
					return cfg.Rcon.Password
				}
				if cfg.Game.Rcon.Password != "" {
					return cfg.Game.Rcon.Password
				}
			}
		}
	}
	return rc.Pass
}

// handleStatus asks wings for the real container state (evidence-based).
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	serverID := r.PathValue("id")
	sv := s.st.GetServer(serverID)
	if sv == nil {
		writeErr(w, http.StatusNotFound, "server not found")
		return
	}
	n := s.st.GetNode(sv.NodeID)
	if n == nil {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	state, err := s.wings.Status(n, serverID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": serverID, "state": state})
}

// handleMetrics proxies the node's rolling resource history for a server.
func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	serverID := r.PathValue("id")
	sv := s.st.GetServer(serverID)
	if sv == nil {
		writeErr(w, http.StatusNotFound, "server not found")
		return
	}
	n := s.st.GetNode(sv.NodeID)
	if n == nil {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	samples, err := s.wings.Metrics(n, serverID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	// override the advertised disk total with node capacity ONLY for servers
	// without their own quota; quota'd servers keep their per-server limit
	if n.StorageGB > 0 && sv.DiskGB == 0 {
		tot := uint64(n.StorageGB) * 1 << 30
		for i := range samples {
			samples[i].DiskTotalBytes = tot
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"id": serverID, "samples": samples})
}

// slugify turns a server name into a URL-safe slug for the website.
func slugify(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		}
	}
	return b.String()
}
