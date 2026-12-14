package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	nhooyr "golang.org/x/net/websocket"

	"kgpanel/panel/internal/auth"
	"kgpanel/panel/internal/web"
	"kgpanel/panel/internal/wingsclient"
)

func decodeJSON(r *http.Request, dst interface{}) error {
	return json.NewDecoder(r.Body).Decode(dst)
}

// Handler builds the full mux: API under /api, embedded UI under /, with
// auth middleware on everything under /api except setup + login.
func (s *Server) Handler(ui http.Handler) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/setup", s.handleSetup)
	mux.HandleFunc("/api/setup/status", s.handleSetupStatus)
	mux.HandleFunc("/api/login", s.handleLogin)

	// protected API
	mux.Handle("/api/me", s.auth(http.HandlerFunc(s.handleMe)))
	mux.Handle("/api/account/password", s.auth(http.HandlerFunc(s.handlePassword)))
	mux.Handle("/api/public/status", http.HandlerFunc(s.handlePublicStatus))
	mux.Handle("/api/nodes", s.auth(http.HandlerFunc(s.handleNodes)))
	mux.Handle("/api/nodes/create", s.auth(http.HandlerFunc(s.handleCreateNode)))
	mux.Handle("/api/nodes/{id}/storage", s.auth(http.HandlerFunc(s.handleNodeStorage)))
	mux.Handle("/api/eggs", s.auth(http.HandlerFunc(s.handleEggs)))
	mux.Handle("/api/eggs/create", s.auth(http.HandlerFunc(s.handleCreateEgg)))
	mux.Handle("/api/eggs/update", s.auth(http.HandlerFunc(s.handleUpdateEgg)))
	mux.Handle("/api/servers", s.auth(http.HandlerFunc(s.handleServers)))
	mux.Handle("/api/servers/create", s.auth(http.HandlerFunc(s.handleCreateServer)))
	mux.Handle("/api/servers/{id}/power", s.auth(s.perm("control", http.HandlerFunc(s.handlePower))))
	mux.Handle("/api/servers/{id}/startup", s.auth(s.perm("view", http.HandlerFunc(s.handleStartup))))
	mux.Handle("/api/servers/{id}/settings", s.auth(s.perm("admin", http.HandlerFunc(s.handleServerSettings))))
	mux.Handle("/api/servers/{id}/disk", s.auth(s.perm("view", http.HandlerFunc(s.handleServerDisk))))
	mux.Handle("/api/servers/{id}/status", s.auth(s.perm("view", http.HandlerFunc(s.handleStatus))))
	mux.Handle("/api/servers/{id}/metrics", s.auth(s.perm("view", http.HandlerFunc(s.handleMetrics))))
	mux.Handle("/api/servers/{id}/files", s.auth(s.perm("view", http.HandlerFunc(s.handleFilesList))))
	mux.Handle("/api/servers/{id}/files/upload", s.auth(s.perm("control", http.HandlerFunc(s.handleFilesUpload))))
	mux.Handle("/api/servers/{id}/files/mkdir", s.auth(s.perm("control", http.HandlerFunc(s.handleFilesMkdir))))
	mux.Handle("/api/servers/{id}/files/delete", s.auth(s.perm("control", http.HandlerFunc(s.handleFilesDelete))))
	mux.Handle("/api/servers/{id}/files/download", s.auth(s.perm("view", http.HandlerFunc(s.handleFilesDownload))))
	mux.Handle("/api/servers/{id}/files/archive", s.auth(s.perm("view", http.HandlerFunc(s.handleFilesArchive))))
	mux.Handle("/api/servers/{id}/files/read", s.auth(s.perm("view", http.HandlerFunc(s.handleFilesRead))))
	mux.Handle("/api/servers/{id}/files/save", s.auth(s.perm("control", http.HandlerFunc(s.handleFilesSave))))
	mux.Handle("/api/servers/{id}/backups", s.auth(s.perm("view", http.HandlerFunc(s.handleBackupsList))))
	mux.Handle("/api/servers/{id}/backups/create", s.auth(s.perm("control", http.HandlerFunc(s.handleBackupsCreate))))
	mux.Handle("/api/servers/{id}/backups/delete", s.auth(s.perm("control", http.HandlerFunc(s.handleBackupsDelete))))
	mux.Handle("/api/servers/{id}/backups/restore", s.auth(s.perm("control", http.HandlerFunc(s.handleBackupsRestore))))
	mux.Handle("/api/servers/{id}/backups/download", s.auth(s.perm("view", http.HandlerFunc(s.handleBackupsDownload))))
	mux.Handle("/api/servers/{id}/resources", s.auth(s.perm("view", http.HandlerFunc(s.handleResourcesList))))
	mux.Handle("/api/servers/{id}/resources/action", s.auth(s.perm("control", http.HandlerFunc(s.handleResourcesAction))))
	mux.Handle("/api/servers/{id}/resources/install", s.auth(s.perm("control", http.HandlerFunc(s.handleResourcesInstall))))
	mux.Handle("/api/servers/{id}/schedules", s.auth(s.perm("view", http.HandlerFunc(s.handleSchedulesList))))
	mux.Handle("/api/servers/{id}/schedules/create", s.auth(s.perm("control", http.HandlerFunc(s.handleSchedulesCreate))))
	mux.Handle("/api/servers/{id}/schedules/{sid}/delete", s.auth(s.perm("control", http.HandlerFunc(s.handleSchedulesDelete))))
	mux.Handle("/api/servers/{id}/activity", s.auth(s.perm("view", http.HandlerFunc(s.handleServerActivity))))
	mux.Handle("/api/servers/{id}/users", s.auth(s.perm("admin", http.HandlerFunc(s.handleSubUsers))))
	mux.Handle("/api/servers/{id}/users/create", s.auth(s.perm("admin", http.HandlerFunc(s.handleSubUserCreate))))
	mux.Handle("/api/servers/{id}/users/{sid}/delete", s.auth(s.perm("admin", http.HandlerFunc(s.handleSubUserDelete))))
	mux.Handle("/api/servers/{id}/sftp", s.auth(s.perm("control", http.HandlerFunc(s.handleServerSFTP))))
	mux.Handle("/api/servers/{id}/details", s.auth(s.perm("admin", http.HandlerFunc(s.handleServerDetails))))
	mux.Handle("/api/servers/{id}/reinstall", s.auth(s.perm("control", http.HandlerFunc(s.handleServerReinstall))))
	mux.Handle("/api/servers/{id}/delete", s.auth(s.perm("admin", http.HandlerFunc(s.handleServerDelete))))
	mux.Handle("/api/audit", s.auth(http.HandlerFunc(s.handleAudit)))
	mux.Handle("/api/update/check", s.auth(http.HandlerFunc(s.handleUpdateCheck)))
	mux.Handle("/api/update/status", s.auth(http.HandlerFunc(s.handleUpdateStatus)))
	mux.Handle("/api/update/auto", s.auth(http.HandlerFunc(s.handleUpdateAuto)))
	mux.Handle("/api/update", s.auth(http.HandlerFunc(s.handleUpdate)))
	mux.Handle("/api/rollback", s.auth(http.HandlerFunc(s.handleRollback)))

	// websocket console proxy: browser -> panel -> wings
	mux.Handle("/api/console/{id}", s.auth(nhooyr.Handler(s.handleConsoleProxy)))

	// UI: gate the root — show the login/setup page until authenticated, then
	// the dashboard. The embedded FileServer (ui) serves everything else.
	mux.Handle("/", s.gateUI(ui))
	return logRequests(mux)
}

// gateUI wraps the static file server so / and /index.html only render the
// dashboard for authenticated users; everyone else gets login.html (which is
// also the first-run setup wizard). Other static assets (/css, /js, /img,
// /login.html) pass straight through so the login page can load.
func (s *Server) gateUI(ui http.Handler) http.Handler {
	index := web.Page("index.html")
	login := web.Page("login.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/index", "/index.html":
			page := login
			if s.authenticated(r) {
				page = index
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache") // shell must revalidate: the ?v= busts on css/js are how clients pick up new UI
			_, _ = w.Write(page)
			return
		default:
			ui.ServeHTTP(w, r)
		}
	})
}

func (s *Server) authenticated(r *http.Request) bool {
	tok := auth.Bearer(r)
	if tok == "" {
		tok = r.URL.Query().Get("token")
	}
	if tok == "" {
		if c, err := r.Cookie("kg_token"); err == nil {
			tok = c.Value
		}
	}
	_, err := auth.Verify(s.secret, tok)
	return err == nil
}

// auth middleware verifies the bearer token and stamps the user id header
// that handlers read via userFromRequest.
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := auth.Bearer(r)
		if tok == "" && r.Method == http.MethodGet {
			// allow ?token= for websocket handshakes that cannot set headers
			tok = r.URL.Query().Get("token")
		}
		uid, err := auth.Verify(s.secret, tok)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		r.Header.Set("X-KG-User", uid)
		next.ServeHTTP(w, r)
	})
}

// perm wraps a handler with a minimum permission check on the server in the
// URL path ({id}). Panel owners pass as admin; subusers need their stored perm.
func (s *Server) perm(min string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.requirePerm(w, r, min) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}

// handleConsoleProxy: browser opens a ws to /api/console/<id>?token=..., we
// open the matching wings console ws and bridge frames both ways.
func (s *Server) handleConsoleProxy(ws *nhooyr.Conn) {
	uid := ws.Request().Header.Get("X-KG-User")
	if uid == "" {
		log.Printf("console %s: closing — no X-KG-User header", ws.Request().URL.Path)
		_ = ws.Close()
		return
	}
	serverID := ws.Request().PathValue("id")
	sv := s.st.GetServer(serverID)
	if sv == nil {
		log.Printf("console %s: closing — unknown server", serverID)
		_ = ws.Close()
		return
	}
	if permRank(s.actorPerm(ws.Request(), serverID)) < permRank("view") {
		log.Printf("console %s: closing — insufficient perm for %s", serverID, uid)
		_ = ws.Close()
		return
	}
	n := s.st.GetNode(sv.NodeID)
	if n == nil {
		log.Printf("console %s: closing — unknown node %s", serverID, sv.NodeID)
		_ = ws.Close()
		return
	}
	// Connect to wings with the node token via query param (wings reads header
	// or query; our proxy passes the node token, never the user token).
	client := wingsclient.New()
	dialURL := client.ConsoleURL(n, serverID) + "?token=" + n.Token
	up, err := nhooyr.Dial(dialURL, "", client.ConsoleURL(n, serverID))
	if err != nil {
		log.Printf("console %s: wings dial failed (%s): %v", serverID, shortenToken(n.Token), err)
		_ = ws.Close()
		return
	}
	defer up.Close()
	// Keepalive. An idle websocket gets dropped by proxies, NAT and Cloudflare,
	// and a quiet game server can emit nothing for minutes — which is exactly
	// when the console must still be live. An empty frame is invisible: the
	// browser ignores zero-length messages, so it never reaches the terminal,
	// but it keeps the path warm in both directions.
	alive := make(chan struct{})
	defer close(alive)
	go func() {
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-alive:
				return
			case <-t.C:
				if _, err := ws.Write([]byte{}); err != nil {
					_ = ws.Close()
					return
				}
				if _, err := up.Write([]byte{}); err != nil {
					return
				}
			}
		}
	}()
	go func() {
		// wings -> browser
		buf := make([]byte, 8192)
		for {
			m, err := up.Read(buf)
			if err != nil {
				_ = ws.Close()
				return
			}
			if _, err := ws.Write(buf[:m]); err != nil {
				return
			}
		}
	}()
	// browser -> wings
	buf := make([]byte, 8192)
	for {
		m, err := ws.Read(buf)
		if err != nil {
			return
		}
		if _, err := up.Write(buf[:m]); err != nil {
			return
		}
	}
}

// shortenToken returns a hash-safe prefix for log correlation: length + SHA-256
// hash prefix. Never logs the token value itself.
func shortenToken(t string) string {
	if t == "" {
		return "len=0"
	}
	sum := sha256.Sum256([]byte(t))
	return fmt.Sprintf("len=%d sha256=%.16x", len(t), sum[:8])
}
