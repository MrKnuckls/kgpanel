package api

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"kgpanel/panel/internal/store"
	"kgpanel/panel/internal/wingsclient"
)

// Live states for the dashboard and sidebar. A list refresh asks every server
// in parallel, so the results are cached briefly: the sidebar, the grid and any
// rapid navigation all reuse one round of node calls.
var (
	serverStateMu    sync.Mutex
	serverStateCache = map[string]serverStateEntry{}
)

type serverStateEntry struct {
	state string
	at    time.Time
}

const serverStateTTL = 5 * time.Second

// liveState reports what a server's node says it is doing, falling back to
// "offline" when the node can't be reached in time.
func (s *Server) liveState(sv *store.Server) string {
	serverStateMu.Lock()
	if e, ok := serverStateCache[sv.ID]; ok && time.Since(e.at) < serverStateTTL {
		serverStateMu.Unlock()
		return e.state
	}
	serverStateMu.Unlock()

	state := "offline"
	if n := s.st.GetNode(sv.NodeID); n != nil {
		if st, err := s.wings.StatusQuick(n, sv.ID); err == nil && st != "" {
			state = st
		}
	}
	serverStateMu.Lock()
	serverStateCache[sv.ID] = serverStateEntry{state: state, at: time.Now()}
	serverStateMu.Unlock()
	return state
}

// handleNodes lists nodes. The wings token is masked on the wire — on a COPY,
// never on the stored node: ListNodes returns pointers into the store, so
// masking in place destroys the real token and every later wings call 401s
// until the panel restarts.
func (s *Server) handleNodes(w http.ResponseWriter, r *http.Request) {
	nodes := s.st.ListNodes()
	out := make([]store.Node, 0, len(nodes))
	for _, n := range nodes {
		c := *n
		if c.Token != "" {
			c.Token = "••••••••"
		}
		out = append(out, c)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"nodes": out})
}

func (s *Server) handleCreateNode(w http.ResponseWriter, r *http.Request) {
	var in store.Node
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	if in.Name == "" || in.URL == "" || in.Token == "" {
		writeErr(w, http.StatusBadRequest, "name, url and token required")
		return
	}
	if !strings.HasPrefix(in.URL, "http://") && !strings.HasPrefix(in.URL, "https://") {
		writeErr(w, http.StatusBadRequest, "url must start with http(s)://")
		return
	}
	if err := s.st.CreateNode(&in); err != nil {
		writeErr(w, http.StatusInternalServerError, "store failed")
		return
	}
	s.st.Audit(userFromRequest(r), "node_create", in.Name, in.URL)
	writeJSON(w, http.StatusCreated, map[string]interface{}{"id": in.ID})
}

// handleNodeStorage sets a node's advertised disk capacity.
// POST /api/nodes/{id}/storage {"storage_gb": 1000} (admin)
func (s *Server) handleNodeStorage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		StorageGB int `json:"storage_gb"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	if in.StorageGB < 0 {
		writeErr(w, http.StatusBadRequest, "storage_gb must be >= 0")
		return
	}
	if err := s.st.UpdateNodeStorage(r.PathValue("id"), in.StorageGB); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	s.st.Audit(userFromRequest(r), "node_storage", r.PathValue("id"), fmt.Sprintf("%d GB", in.StorageGB))
	writeJSON(w, http.StatusOK, map[string]string{"ok": "true"})
}

// handleEggs lists, handleCreateEgg adds an egg template.
func (s *Server) handleEggs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{"eggs": s.st.ListEggs()})
}

func (s *Server) handleCreateEgg(w http.ResponseWriter, r *http.Request) {
	var in store.Egg
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	if in.Name == "" || in.Image == "" || in.Startup == "" {
		writeErr(w, http.StatusBadRequest, "name, image and startup required")
		return
	}
	if err := s.st.CreateEgg(&in); err != nil {
		writeErr(w, http.StatusInternalServerError, "store failed")
		return
	}
	s.st.Audit(userFromRequest(r), "egg_create", in.Name, "")
	writeJSON(w, http.StatusCreated, map[string]interface{}{"id": in.ID})
}

// handleServers lists servers; join node/egg names for the UI.
// Subusers only see the servers they have access to.
func (s *Server) handleServers(w http.ResponseWriter, r *http.Request) {
	servers := s.st.ListServers()
	type row struct {
		*store.Server
		NodeName string `json:"node_name"`
		NodeURL  string `json:"node_url"`
		EggName  string `json:"egg_name"`
		State    string `json:"state"`
	}
	uid := userFromRequest(r)
	isSub := strings.HasPrefix(uid, "sub:")
	uname := ""
	if isSub {
		uname = strings.TrimPrefix(uid, "sub:")
	}
	rows := make([]row, 0, len(servers))
	for _, sv := range servers {
		if isSub && s.st.SubUserPerm(sv.ID, uname) == "" {
			continue
		}
		// never ship credential material in listings; /sftp is the only
		// endpoint that reveals it (and it's permission-gated)
		copy := *sv
		copy.SFTPPassword = ""
		rw := row{Server: &copy}
		if n := s.st.GetNode(sv.NodeID); n != nil {
			rw.NodeName = n.Name
			rw.NodeURL = n.URL
		}
		if e := s.st.GetEgg(sv.EggID); e != nil {
			rw.EggName = e.Name
		}
		rows = append(rows, rw)
	}
	// Ask each node for its server's state in parallel — sequentially, one slow
	// node would hold up the whole dashboard.
	var wg sync.WaitGroup
	for i := range rows {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rows[i].State = s.liveState(rows[i].Server)
		}(i)
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]interface{}{"servers": rows})
}

func (s *Server) handleCreateServer(w http.ResponseWriter, r *http.Request) {
	var in store.Server
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	if in.Name == "" || in.NodeID == "" || in.EggID == "" {
		writeErr(w, http.StatusBadRequest, "name, node and egg required")
		return
	}
	if in.MemoryMB <= 0 {
		writeErr(w, http.StatusBadRequest, "memory_mb required")
		return
	}
	in.OwnerID = userFromRequest(r)
	in.Ports = normalizePorts(in.Ports)
	if err := s.st.CreateServer(&in); err != nil {
		writeErr(w, http.StatusInternalServerError, "store failed")
		return
	}
	// push the container spec to wings so it can create the container on start
	// generate the SFTP password NOW (files are being created) so wings has it
	// from day one — the /sftp details endpoint then just reads it back
	pw, pwErr := s.st.EnsureSFTPPassword(in.ID)
	if pwErr != nil {
		log.Printf("sftp password gen %s: %v", in.ID, pwErr)
	}
	in.SFTPPassword = pw
	_ = pwErr
	s.pushServerConfig(&in, false)
	s.st.Audit(in.OwnerID, "server_create", in.ID, in.Name)
	writeJSON(w, http.StatusCreated, map[string]interface{}{"id": in.ID})
}

// pushServerConfig resolves the server's egg + node and pushes the container
// spec to wings. Failures are logged, not fatal — a wings that's briefly down
// must not block server creation (the spec is re-pushed on start as a fallback).
// recreate forces wings to rebuild the container (for port/limit/image changes).
func (s *Server) pushServerConfig(sv *store.Server, recreate bool) {
	egg := s.st.GetEgg(sv.EggID)
	if egg == nil {
		return
	}
	n := s.st.GetNode(sv.NodeID)
	if n == nil {
		return
	}
	sp := wingsclient.ServerSpec{
		Image:        egg.Image,
		Startup:      egg.Startup,
		StopCmd:      egg.StopCommand,
		Env:          sv.Env,
		Ports:        sv.Ports,
		MemoryMB:     sv.MemoryMB,
		CPUPercent:   sv.CPUPercent,
		DiskGB:       sv.DiskGB,
		Network:      egg.Network,
		DB:           egg.DB,
		SFTPPassword: sv.SFTPPassword,
		Recreate:     recreate,
	}
	if err := s.wings.ServerConfig(n, sv.ID, sp); err != nil {
		log.Printf("pushServerConfig %s: %v", sv.Name, err)
	}
}

// normalizePorts turns bare "8211/udp" entries into the explicit
// "8211:8211/udp" host-map form docker expects. A bare "8211/udp" would make
// docker publish a RANDOM host port (e.g. 32819), which breaks the fixed
// connect address. Strings already containing ":" are left alone, but a bare
// "8211/udp" must become "8211:8211/udp" (port:port/proto) — NOT "8211/udp:8211/udp".
func normalizePorts(in []string) []string {
	out := make([]string, 0, len(in))
	for _, p := range in {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.Contains(p, ":") {
			out = append(out, p)
			continue
		}
		proto := ""
		if i := strings.LastIndex(p, "/"); i >= 0 {
			proto = p[i:]
			p = p[:i]
		}
		out = append(out, p+":"+p+proto)
	}
	return out
}

// handleServerDisk reports the server's disk usage + limit.
// GET /api/servers/{id}/disk (view+)
func (s *Server) handleServerDisk(w http.ResponseWriter, r *http.Request) {
	sv := s.st.GetServer(r.PathValue("id"))
	if sv == nil {
		writeErr(w, http.StatusNotFound, "server not found")
		return
	}
	n := s.st.GetNode(sv.NodeID)
	if n == nil {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	used, limit, err := s.wings.DiskUsage(n, sv.ID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"used_bytes": used, "disk_gb": limit})
}

// handleServerSettings updates a server's own settings (memory, cpu, ports, env)
// and pushes the new spec to wings with recreate so the running container picks
// up port/limit changes.
func (s *Server) handleServerSettings(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// pointers distinguish "not sent" from 0 — a ports-only save must not zero
	// memory or cpu.
	var in struct {
		MemoryMB   *int              `json:"memory_mb"`
		CPUPercent *int              `json:"cpu_percent"`
		DiskGB     *int              `json:"disk_gb"`
		Ports      []string          `json:"ports"`
		Env        map[string]string `json:"env"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	if err := s.st.UpdateServer(id, func(sv *store.Server) {
		if in.MemoryMB != nil && *in.MemoryMB > 0 {
			sv.MemoryMB = *in.MemoryMB
		}
		if in.CPUPercent != nil && *in.CPUPercent >= 0 {
			sv.CPUPercent = *in.CPUPercent
		}
		if in.DiskGB != nil && *in.DiskGB >= 0 {
			sv.DiskGB = *in.DiskGB
		}
		if in.Ports != nil {
			sv.Ports = normalizePorts(in.Ports)
		}
		if in.Env != nil {
			sv.Env = in.Env
		}
	}); err != nil {
		writeErr(w, http.StatusNotFound, "server not found")
		return
	}
	sv := s.st.GetServer(id)
	s.pushServerConfig(sv, true)
	s.st.Audit(userFromRequest(r), "server_settings", sv.Name, "memory/cpu/ports/env updated")
	writeJSON(w, http.StatusOK, map[string]string{"ok": "true"})
}

// handleUpdateEgg edits an existing egg template (image, startup, ports, vars).
func (s *Server) handleUpdateEgg(w http.ResponseWriter, r *http.Request) {
	var in store.Egg
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	id := in.ID
	if id == "" || in.Name == "" || in.Image == "" || in.Startup == "" {
		writeErr(w, http.StatusBadRequest, "id, name, image and startup required")
		return
	}
	if err := s.st.UpdateEgg(id, func(e *store.Egg) {
		e.Name = in.Name
		e.Description = in.Description
		e.Image = in.Image
		e.Startup = in.Startup
		e.StopCommand = in.StopCommand
		e.Variables = in.Variables
		e.Ports = in.Ports
		e.Network = in.Network
		e.DB = in.DB
	}); err != nil {
		writeErr(w, http.StatusNotFound, "egg not found")
		return
	}
	// push the updated spec to every server that uses this egg so the change
	// propagates (recreate=false — port changes to an egg should apply on next
	// start; for immediate effect the user edits server settings).
	for _, sv := range s.st.ListServers() {
		if sv.EggID == id {
			s.pushServerConfig(sv, false)
		}
	}
	s.st.Audit(userFromRequest(r), "egg_update", in.Name, "")
	writeJSON(w, http.StatusOK, map[string]string{"ok": "true"})
}
