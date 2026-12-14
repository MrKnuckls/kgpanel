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
	slugs := map[string]string{
		"palworld":    "c979a3685d651f69",
		"arma":        "2c732bdb002df78b",
		"knucklscity": "e9b30021efab3772",
	}
	// games the site lists but no longer hosts stay explicitly offline
	out := map[string]interface{}{
		"dayz": map[string]interface{}{"online": false, "state": "offline", "game": "DayZ"},
		"vein": map[string]interface{}{"online": false, "state": "offline", "game": "VEIN"},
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
			"host":   "104.230.82.0",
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
		entry["players"] = probePlayers(slug)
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
			pl := probePlayers(slug)
			st["players"] = pl
			st["players_online"] = len(pl)
		}
		out[slug] = st
	}
	writeJSON(w, http.StatusOK, out)
}

// probePlayers returns the live player list for games that expose one.
// PalWorld: REST API on 127.0.0.1:8212 (admin:dominic). FiveM: players.json on 30120.
func probePlayers(slug string) []map[string]interface{} {
	var url, user, pass string
	switch slug {
	case "palworld":
		url, user, pass = "http://127.0.0.1:8212/v1/api/players", "admin", "dominic"
	case "knucklscity":
		url = "http://127.0.0.1:30120/players.json"
	case "arma":
		return armaRconPlayers()
	default:
		return nil
	}
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil
	}
	if user != "" {
		req.SetBasicAuth(user, pass)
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
	// FiveM players.json is a bare array; PalWorld REST wraps it: {"players": [...]}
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
		// FiveM players.json carries identifiers; expose the license (QBCore key)
		if ids, ok := p["identifiers"].([]interface{}); ok {
			for _, idv := range ids {
				if s, ok := idv.(string); ok && strings.HasPrefix(s, "license:") {
					e["license"] = strings.TrimPrefix(s, "license:")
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
func armaRconPlayers() []map[string]interface{} {
	pw := armaRconPassword()
	if pw == "" {
		return nil
	}
	conn, err := net.DialTimeout("udp", "127.0.0.1:2303", 3*time.Second)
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
func armaRconPassword() string {
	b, err := os.ReadFile("/var/lib/wings/servers/2c732bdb002df78b/files/config.json")
	if err != nil {
		return ""
	}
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
	if json.Unmarshal(b, &cfg) != nil {
		return ""
	}
	if cfg.Rcon.Password != "" {
		return cfg.Rcon.Password
	}
	return cfg.Game.Rcon.Password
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
