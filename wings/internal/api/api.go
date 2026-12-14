package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/websocket"

	"kgpanel/wings/internal/db"
	"kgpanel/wings/internal/docker"
	"kgpanel/wings/internal/files"
	"kgpanel/wings/internal/metrics"
	"kgpanel/wings/internal/srvconfig"
	"kgpanel/wings/internal/update"
	"kgpanel/wings/internal/version"
)

// Handler wires the wings HTTP API. Auth: X-KG-Token header or ?token= query
// must equal the configured shared secret (subtle.ConstantTimeCompare-style).
func Handler(token, dataDir, hostDataDir, updateURL string, reg *metrics.Registry) http.Handler {
	mux := http.NewServeMux()

	// config: POST /v1/servers/{id}/config {image,startup,stop_command,env,ports,memory_mb,cpu_percent,recreate}
	// stores the container spec wings needs to (re)create the container.
	// When recreate is true, wings also rebuilds the existing container so
	// port/limit/image/startup changes take effect immediately.
	mux.HandleFunc("/v1/servers/{id}/config", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpError(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		if !checkAuth(w, r, token) {
			return
		}
		var in struct {
			srvconfig.Spec
			Recreate bool `json:"recreate"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			httpError(w, http.StatusBadRequest, "bad json")
			return
		}
		if err := srvconfig.Save(dataDir, r.PathValue("id"), in.Spec); err != nil {
			httpError(w, http.StatusBadRequest, err.Error())
			return
		}
		if in.Recreate {
			ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
			defer cancel()
			env := in.Spec.Env
			if in.Spec.DB {
				var err error
				env, err = provisionDB(ctx, dataDir, r.PathValue("id"), env)
				if err != nil {
					httpError(w, http.StatusBadGateway, err.Error())
					return
				}
			}
			if err := docker.Recreate(ctx, hostDataDir, r.PathValue("id"), in.Spec.Image, env, in.Spec.Ports, in.Spec.MemoryMB, in.Spec.CPUPercent, in.Spec.Startup, in.Spec.Network); err != nil {
				httpError(w, http.StatusBadGateway, err.Error())
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]string{"ok": "true"})
	})

	// power: POST /v1/servers/{id}/power {signal}
	mux.HandleFunc("/v1/servers/{id}/power", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		id := r.PathValue("id")
		var in struct {
			Signal string `json:"signal"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			httpError(w, http.StatusBadRequest, "bad json")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 180*time.Second)
		defer cancel()
		if in.Signal == "start" {
			// ensure the container exists first (create on first boot / after reboot)
			sp, err := srvconfig.Load(dataDir, id)
			if err != nil {
				httpError(w, http.StatusBadRequest, "server config missing: "+err.Error())
				return
			}
			// disk quota: refuse to start a server that is over its limit
			if sp.DiskGB > 0 {
				if used, uerr := dirSize(filepath.Join(dataDir, "servers", id, "files")); uerr == nil && used > int64(sp.DiskGB)*1<<30 {
					httpError(w, http.StatusBadRequest, fmt.Sprintf(
						"disk quota exceeded: server uses %.1f GB of its %d GB limit — delete files or raise the limit in settings",
						float64(used)/(1<<30), sp.DiskGB))
					return
				}
			}
			env := sp.Env
			if sp.DB {
				var derr error
				env, derr = provisionDB(ctx, dataDir, id, env)
				if derr != nil {
					httpError(w, http.StatusBadGateway, derr.Error())
					return
				}
			}
			if _, err := docker.EnsureExists(ctx, hostDataDir, id, sp.Image, env, sp.Ports, sp.MemoryMB, sp.CPUPercent, sp.Startup, sp.Network); err != nil {
				httpError(w, http.StatusBadGateway, err.Error())
				return
			}
		}
		if err := docker.Power(ctx, id, in.Signal, 15); err != nil {
			httpError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"ok": "true"})
	})

	// disk usage: GET /v1/servers/{id}/disk {used_bytes, disk_gb}
	mux.HandleFunc("/v1/servers/{id}/disk", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		id := r.PathValue("id")
		used, err := dirSize(filepath.Join(dataDir, "servers", id, "files"))
		if err != nil {
			httpError(w, http.StatusInternalServerError, err.Error())
			return
		}
		var limit int
		if sp, serr := srvconfig.Load(dataDir, id); serr == nil {
			limit = sp.DiskGB
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"used_bytes": used, "disk_gb": limit})
	})

	// status: GET /v1/servers/{id}/status
	mux.HandleFunc("/v1/servers/{id}/status", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		id := r.PathValue("id")
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		state, err := docker.Status(ctx, id)
		if err != nil {
			httpError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"id": id, "state": state})
	})

	// metrics: GET /v1/servers/{id}/metrics (rolling history from the sampler)
	mux.HandleFunc("/v1/servers/{id}/metrics", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		id := r.PathValue("id")
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"id":      id,
			"samples": reg.History(id),
		})
	})

	// console: WS /v1/servers/{id}/console (streams container log lines)
	mux.Handle("/v1/servers/{id}/console", websocket.Handler(func(ws *websocket.Conn) {
		if !authorized(ws.Request(), token) {
			_ = ws.Close()
			return
		}
		id := ws.Request().PathValue("id")
		ctx, cancel := context.WithCancel(ws.Request().Context())
		defer cancel()
		// stream logs out; also accept stdin lines and exec them per-line
		go func() {
			defer cancel()
			buf := make([]byte, 4096)
			for {
				n, err := ws.Read(buf)
				if err != nil {
					return
				}
				line := strings.TrimSpace(string(buf[:n]))
				if line == "" {
					continue
				}
				// send input into the container's stdin via sh
				_, _ = docker.ExecCommand(ctx, id, *bytes.NewBufferString(line + "\n"))
			}
		}()
		err := docker.ConsoleLines(ctx, id, func(b []byte) {
			// Send the newline too. The panel proxies this to the browser
			// through an 8KB copy buffer, so a long line can arrive in several
			// websocket frames — the browser re-splits on "\n" rather than
			// trusting frame boundaries, which it cannot see.
			if _, werr := ws.Write(append(b, '\n')); werr != nil {
				cancel()
			}
		})
		if err != nil && err != context.Canceled {
			log.Printf("console %s: %v", id, err)
		}
		_ = ws.Close()
	}))

	// logs: GET /v1/servers/{id}/logs?tail=500 -> recent output, for the
	// panel's post-boot startup summary (console is a live stream; this is a
	// one-shot read of what already happened).
	mux.HandleFunc("/v1/servers/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		if r.Method != http.MethodGet {
			httpError(w, http.StatusMethodNotAllowed, "GET only")
			return
		}
		tail := 500
		if v := r.URL.Query().Get("tail"); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				tail = n
			}
		}
		lines, err := docker.Logs(r.Context(), serverID(r), tail)
		if err != nil {
			httpError(w, http.StatusBadGateway, err.Error())
			return
		}
		// The panel needs the boot boundary to tell this boot's output from the
		// previous one's; a zero time means docker could not say.
		var started string
		if t, serr := docker.StartedAt(r.Context(), serverID(r)); serr == nil {
			started = t.UTC().Format(time.RFC3339Nano)
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"lines": lines, "started_at": started})
	})

	// update: GET /v1/update/check, POST /v1/update (self-update)
	mux.HandleFunc("/v1/update/check", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		st, _ := update.Latest(updateURL)
		writeJSON(w, http.StatusOK, st)
	})

	// panel update/rollback: wings rebuilds + recreates the panel container
	// (wings has the docker socket; the panel container does not).
	mux.HandleFunc("/v1/panel/update", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		handlePanelUpdate(dataDir, hostDataDir, updateURL)(w, r)
	})
	mux.HandleFunc("/v1/panel/rollback", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		handlePanelRollback()(w, r)
	})
	mux.HandleFunc("/v1/panel/update/status", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		handlePanelUpdateStatus()(w, r)
	})
	mux.HandleFunc("/v1/update", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpError(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		if !checkAuth(w, r, token) {
			return
		}
		st, err := update.Apply(updateURL)
		if err != nil {
			httpError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, st)
	})

	// files: list/read/upload/mkdir/delete under <dataDir>/servers/<id>/files
	mux.HandleFunc("/v1/servers/{id}/files", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		handleFilesList(w, r, dataDir)
	})
	mux.HandleFunc("/v1/servers/{id}/files/upload", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		handleFilesUpload(w, r, dataDir)
	})
	mux.HandleFunc("/v1/servers/{id}/files/mkdir", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		handleFilesMkdir(w, r, dataDir)
	})
	mux.HandleFunc("/v1/servers/{id}/files/delete", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		handleFilesDelete(w, r, dataDir)
	})
	mux.HandleFunc("/v1/servers/{id}/files/download", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		handleFilesDownload(w, r, dataDir)
	})
	// archive: GET /v1/servers/{id}/files/archive?path=/dir -> zipped folder
	mux.HandleFunc("/v1/servers/{id}/files/archive", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		if r.Method != http.MethodGet {
			httpError(w, http.StatusMethodNotAllowed, "GET only")
			return
		}
		handleFilesArchive(w, r, dataDir)
	})
	// read: GET /v1/servers/{id}/files/read?path=/a.txt -> raw file body (text editor)
	mux.HandleFunc("/v1/servers/{id}/files/read", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		if r.Method != http.MethodGet {
			httpError(w, http.StatusMethodNotAllowed, "GET only")
			return
		}
		path := r.URL.Query().Get("path")
		f, size, err := files.Read(dataDir, serverID(r), path)
		if err != nil {
			httpError(w, http.StatusBadRequest, err.Error())
			return
		}
		defer f.Close()
		if size > 4<<20 { // 4 MiB cap for the editor
			httpError(w, http.StatusBadRequest, "file too large for the editor (4 MiB max)")
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.Copy(w, f)
	})
	// save: POST /v1/servers/{id}/files/save {path, content} -> overwrite file
	mux.HandleFunc("/v1/servers/{id}/files/save", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		if r.Method != http.MethodPost {
			httpError(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		var in struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&in); err != nil {
			httpError(w, http.StatusBadRequest, "bad json")
			return
		}
		if in.Path == "" {
			httpError(w, http.StatusBadRequest, "path required")
			return
		}
		if err := files.Write(dataDir, serverID(r), in.Path, strings.NewReader(in.Content)); err != nil {
			httpError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"ok": "true"})
	})

	// backups: list/create/download/restore/delete under <dataDir>/servers/<id>/backups
	mux.HandleFunc("/v1/servers/{id}/backups", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		handleBackupsList(w, r, dataDir)
	})
	mux.HandleFunc("/v1/servers/{id}/backups/create", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		handleBackupsCreate(w, r, dataDir)
	})
	mux.HandleFunc("/v1/servers/{id}/backups/download", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		handleBackupsDownload(w, r, dataDir)
	})
	mux.HandleFunc("/v1/servers/{id}/backups/restore", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		handleBackupsRestore(w, r, dataDir)
	})
	mux.HandleFunc("/v1/servers/{id}/backups/delete", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		handleBackupsDelete(w, r, dataDir)
	})
	// import: POST a raw tar.gz body (Pterodactyl/Pelican backup) with
	// ?name=<file.tar.gz>; lands in the backups list, restorable like any other.
	mux.HandleFunc("/v1/servers/{id}/backups/import", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r, token) {
			return
		}
		handleBackupsImport(w, r, dataDir)
	})

	// reinstall: POST /v1/servers/{id}/reinstall {wipe_files:bool}
	// Destroys the container and (optionally) wipes the server's files, then
	// re-creates the container from the stored egg spec. Keep files = the
	// "repair" path (re-validates the install on next start without losing
	// configs/saves); wipe files = a true fresh reinstall.
	mux.HandleFunc("/v1/servers/{id}/reinstall", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpError(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		if !checkAuth(w, r, token) {
			return
		}
		serverID := r.PathValue("id")
		var in struct {
			WipeFiles bool `json:"wipe_files"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		sp, err := srvconfig.Load(dataDir, serverID)
		if err != nil {
			httpError(w, http.StatusNotFound, "no config for server (create it from the panel first)")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 180*time.Second)
		defer cancel()
		// tear down the old container
		_ = docker.Remove(ctx, serverID)
		if in.WipeFiles {
			if err := files.Wipe(dataDir, serverID); err != nil {
				httpError(w, http.StatusBadGateway, err.Error())
				return
			}
		}
		// provision DB (idempotent) then rebuild the container from the spec
		env := sp.Env
		if sp.DB {
			if env, err = provisionDB(ctx, dataDir, serverID, env); err != nil {
				httpError(w, http.StatusBadGateway, err.Error())
				return
			}
		}
		if _, err := docker.EnsureExists(ctx, hostDataDir, serverID, sp.Image, env, sp.Ports, sp.MemoryMB, sp.CPUPercent, sp.Startup, sp.Network); err != nil {
			httpError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"ok": "true", "wipe_files": in.WipeFiles,
		})
	})

	// destroy: permanent server deletion. Removes the container, the server's
	// files + config dir, its database/user if provisioned, and its schedule
	// config is kept server-side in the panel (wings only knows files+db).
	// POST /v1/servers/{id}/destroy
	mux.HandleFunc("/v1/servers/{id}/destroy", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpError(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		if !checkAuth(w, r, token) {
			return
		}
		serverID := r.PathValue("id")
		ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
		defer cancel()
		// read the spec FIRST (files.Destroy removes config.json too)
		sp, err := srvconfig.Load(dataDir, serverID)
		hadDB := err == nil && sp.DB
		_ = docker.Remove(ctx, serverID) // container may already be gone
		if err := files.Destroy(dataDir, serverID); err != nil {
			httpError(w, http.StatusBadGateway, "files: "+err.Error())
			return
		}
		// drop the provisioned DB/user if this server used one (idempotent)
		if hadDB {
			m := db.NewManager(dataDir)
			if derr := m.Drop(ctx, serverID); derr != nil {
				httpError(w, http.StatusBadGateway, "db: "+derr.Error())
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]string{"ok": "true"})
	})

	// health
	mux.HandleFunc("/v1/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "data": dataDir, "version": version.Version})
	})

	return logWrap(mux)
}

// provisionDB ensures the node's shared MariaDB + a per-server database/user,
// then merges the KG_DB_* env vars into the container env. Called whenever a
// server with Spec.DB true is (re)created or started.
// dataDir is the wings-visible data dir (the mount inside the container); it is
// used for file I/O (db-root.txt). HostDataDir is NOT used here — that path only
// exists host-side for docker -v args, and this code runs inside the container.
func provisionDB(ctx context.Context, dataDir, serverID string, env map[string]string) (map[string]string, error) {
	m := db.NewManager(dataDir)
	d, err := m.Provision(ctx, serverID)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for k, v := range env {
		out[k] = v
	}
	for k, v := range m.DBEnv(d) {
		out[k] = v
	}
	return out, nil
}

// dirSize returns the total size in bytes of all regular files under root.
func dirSize(root string) (int64, error) {
	var total int64
	err := filepath.Walk(root, func(_ string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			total += fi.Size()
		}
		return nil
	})
	return total, err
}

func authorized(r *http.Request, token string) bool {
	given := r.Header.Get("X-KG-Token")
	if given == "" {
		given = r.URL.Query().Get("token")
	}
	return token != "" && given == token
}

func checkAuth(w http.ResponseWriter, r *http.Request, token string) bool {
	if !authorized(r, token) {
		httpError(w, http.StatusUnauthorized, "unauthorized")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func httpError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func logWrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}
