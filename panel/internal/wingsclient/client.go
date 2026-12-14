// package wingsclient is the panel's HTTP client for talking to wings daemons.
// Each call carries the node's shared token in the X-KG-Token header.
package wingsclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"kgpanel/panel/internal/store"
)

type Client struct {
	http *http.Client
}

func New() *Client {
	return &Client{http: &http.Client{Timeout: 90 * time.Second}}
}

func urlQuery(s string) string { return url.QueryEscape(s) }

// ServerConfig pushes the container spec to wings so it can (re)create the
// container on start. Returns an error if wings rejects the spec.
type ServerSpec struct {
	Image      string            `json:"image"`
	Startup    string            `json:"startup"`
	StopCmd    string            `json:"stop_command"`
	Env        map[string]string `json:"env"`
	Ports      []string          `json:"ports"`
	MemoryMB   int               `json:"memory_mb"`
	CPUPercent int               `json:"cpu_percent"`
	DiskGB     int               `json:"disk_gb,omitempty"` // soft quota: 0 = unlimited
	Network    string            `json:"network,omitempty"`
	DB         bool              `json:"db,omitempty"`
	// SFTPPassword is the per-server SFTP password wings stores with the spec
	// and checks at SSH login (username = serverID).
	SFTPPassword string `json:"sftp_password,omitempty"`
	Recreate     bool   `json:"recreate,omitempty"`
}

func (c *Client) ServerConfig(n *store.Node, serverID string, sp ServerSpec) error {
	body, _ := json.Marshal(sp)
	resp, err := c.do(n, http.MethodPost, "/v1/servers/"+serverID+"/config", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

// Power tells a node's wings to start/stop/restart/kill a server container.
func (c *Client) Power(n *store.Node, serverID, signal string) error {
	body, _ := json.Marshal(map[string]string{"signal": signal})
	req, err := http.NewRequest(http.MethodPost, n.URL+"/v1/servers/"+serverID+"/power", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-KG-Token", n.Token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("wings unreachable: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("wings %s: %s", resp.Status, string(b))
	}
	return nil
}

// Status asks wings what the container is actually doing.
func (c *Client) Status(n *store.Node, serverID string) (string, error) {
	return c.status(context.Background(), n, serverID)
}

// StatusQuick is Status with a short deadline, for list views. The shared
// client allows 90s, which is fine for a power action but would leave the
// dashboard hanging whenever a node is down, so listings use this instead and
// fall back to "offline" when it doesn't answer in time.
func (c *Client) StatusQuick(n *store.Node, serverID string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	return c.status(ctx, n, serverID)
}

func (c *Client) status(ctx context.Context, n *store.Node, serverID string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.URL+"/v1/servers/"+serverID+"/status", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-KG-Token", n.Token)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("wings unreachable: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("wings %s: %s", resp.Status, string(b))
	}
	var out struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return "", fmt.Errorf("bad wings response: %w", err)
	}
	return out.State, nil
}

// ConsoleURL returns the ws:// url for a server's live console stream.
func (c *Client) ConsoleURL(n *store.Node, serverID string) string {
	base := n.URL
	if len(base) >= 5 && base[:5] == "https" {
		return "wss" + base[5:] + "/v1/servers/" + serverID + "/console"
	}
	return "ws" + base[4:] + "/v1/servers/" + serverID + "/console"
}

// DiskUsage asks wings how much disk the server's files use + the quota.
func (c *Client) DiskUsage(n *store.Node, serverID string) (int64, int, error) {
	req, err := http.NewRequest(http.MethodGet, n.URL+"/v1/servers/"+serverID+"/disk", nil)
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("X-KG-Token", n.Token)
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, 0, fmt.Errorf("wings unreachable: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if resp.StatusCode >= 300 {
		return 0, 0, fmt.Errorf("wings %s: %s", resp.Status, string(b))
	}
	var out struct {
		UsedBytes int64 `json:"used_bytes"`
		DiskGB    int   `json:"disk_gb"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return 0, 0, fmt.Errorf("bad wings response: %w", err)
	}
	return out.UsedBytes, out.DiskGB, nil
}

// PanelUpdate asks the node's wings to rebuild + recreate the panel container
// from the release source for the given tag (empty = latest). The call returns
// once wings acknowledges; the build+swap runs on wings in the background
// (the panel container itself goes down and comes back on the new image).
func (c *Client) PanelUpdate(n *store.Node, tag string) error {
	body, _ := json.Marshal(map[string]string{"tag": tag})
	req, err := http.NewRequest(http.MethodPost, n.URL+"/v1/panel/update", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-KG-Token", n.Token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("wings unreachable: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("wings %s: %s", resp.Status, string(b))
	}
	return nil
}

// PanelRollback asks wings to recreate the panel container from the
// <image>-previous snapshot taken before the last update.
func (c *Client) PanelRollback(n *store.Node) error {
	req, err := http.NewRequest(http.MethodPost, n.URL+"/v1/panel/rollback", nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-KG-Token", n.Token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("wings unreachable: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("wings %s: %s", resp.Status, string(b))
	}
	return nil
}

// PanelUpdateStatus asks wings whether a panel update is running and the
// outcome of the last one — lets the UI show progress and errors.
func (c *Client) PanelUpdateStatus(n *store.Node) (running, ok bool, tag, errMsg string, err error) {
	req, err := http.NewRequest(http.MethodGet, n.URL+"/v1/panel/update/status", nil)
	if err != nil {
		return false, false, "", "", err
	}
	req.Header.Set("X-KG-Token", n.Token)
	resp, err := c.http.Do(req)
	if err != nil {
		return false, false, "", "", fmt.Errorf("wings unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return false, false, "", "", fmt.Errorf("wings %s", resp.Status)
	}
	var out struct {
		Running bool   `json:"running"`
		LastOK  bool   `json:"last_ok"`
		LastErr string `json:"last_error"`
		LastTag string `json:"last_tag"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return false, false, "", "", fmt.Errorf("bad wings response: %w", err)
	}
	return out.Running, out.LastOK, out.LastTag, out.LastErr, nil
}

// do performs an authenticated request to a wings endpoint and returns the
// raw response for streaming (must be closed by caller).
func (c *Client) do(n *store.Node, method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequest(method, n.URL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-KG-Token", n.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("wings unreachable: %w", err)
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("wings %s: %s", resp.Status, string(b))
	}
	return resp, nil
}

// FilesList lists a server's file directory on wings.
func (c *Client) FilesList(n *store.Node, serverID, path string) ([]map[string]interface{}, string, error) {
	resp, err := c.do(n, http.MethodGet, "/v1/servers/"+serverID+"/files?path="+urlQuery(path), nil)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	var out struct {
		Path    string                   `json:"path"`
		Entries []map[string]interface{} `json:"entries"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, "", err
	}
	return out.Entries, out.Path, nil
}

// FilesUpload proxies a multipart upload to wings.
func (c *Client) FilesUpload(n *store.Node, serverID, path string, r io.Reader, ct string) error {
	req, err := http.NewRequest(http.MethodPost, n.URL+"/v1/servers/"+serverID+"/files/upload?path="+urlQuery(path), r)
	if err != nil {
		return err
	}
	req.Header.Set("X-KG-Token", n.Token)
	req.Header.Set("Content-Type", ct)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("wings unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("wings %s: %s", resp.Status, string(b))
	}
	return nil
}

// FilesAction sends a JSON action (mkdir/delete) to wings.
func (c *Client) FilesAction(n *store.Node, serverID, action string, path string) error {
	body, _ := json.Marshal(map[string]string{"path": path})
	resp, err := c.do(n, http.MethodPost, "/v1/servers/"+serverID+"/files/"+action, bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

// FilesDownload proxies a file download from wings (caller closes body).
func (c *Client) FilesDownload(n *store.Node, serverID, path string) (*http.Response, error) {
	return c.do(n, http.MethodGet, "/v1/servers/"+serverID+"/files/download?path="+urlQuery(path), nil)
}

// FilesArchive opens a zip stream of a directory (or a single file) on wings.
func (c *Client) FilesArchive(n *store.Node, serverID, path string) (*http.Response, error) {
	return c.do(n, http.MethodGet, "/v1/servers/"+serverID+"/files/archive?path="+urlQuery(path), nil)
}

// LogLine mirrors wings' log line: the text plus when docker recorded it.
type LogLine struct {
	Time time.Time `json:"time"`
	Text string    `json:"text"`
}

// Logs fetches recent container output, oldest first, for the startup summary,
// along with when the container last started (zero when docker could not say).
func (c *Client) Logs(n *store.Node, serverID string, tail int) ([]LogLine, time.Time, error) {
	resp, err := c.do(n, http.MethodGet, fmt.Sprintf("/v1/servers/%s/logs?tail=%d", serverID, tail), nil)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer resp.Body.Close()
	var out struct {
		Lines     []LogLine `json:"lines"`
		StartedAt string    `json:"started_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, time.Time{}, err
	}
	var started time.Time
	if out.StartedAt != "" {
		if t, perr := time.Parse(time.RFC3339Nano, out.StartedAt); perr == nil {
			started = t
		}
	}
	return out.Lines, started, nil
}

// FilesRead reads a file's raw text content from wings (panel editor).
func (c *Client) FilesRead(n *store.Node, serverID, path string) ([]byte, error) {
	resp, err := c.do(n, http.MethodGet, "/v1/servers/"+serverID+"/files/read?path="+urlQuery(path), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

// FilesSave writes text content back to a file on wings (panel editor).
func (c *Client) FilesSave(n *store.Node, serverID, path, content string) error {
	body, _ := json.Marshal(map[string]string{"path": path, "content": content})
	resp, err := c.do(n, http.MethodPost, "/v1/servers/"+serverID+"/files/save", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

// BackupsList lists backups on wings.
func (c *Client) BackupsList(n *store.Node, serverID string) ([]map[string]interface{}, error) {
	resp, err := c.do(n, http.MethodGet, "/v1/servers/"+serverID+"/backups", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out struct {
		Backups []map[string]interface{} `json:"backups"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Backups, nil
}

// Sample mirrors wings' metrics.Sample (CPU/mem/net/disk at a point in time).
type Sample struct {
	CPUPercent     float64 `json:"cpu_percent"`
	MemUsedMB      float64 `json:"mem_used_mb"`
	MemLimitMB     float64 `json:"mem_limit_mb"`
	NetRXBps       float64 `json:"net_rx_bps"`
	NetTXBps       float64 `json:"net_tx_bps"`
	DiskBytes      uint64  `json:"disk_bytes"`
	DiskTotalBytes uint64  `json:"disk_total_bytes"`
	At             int64   `json:"at"`
}

// Metrics returns the rolling resource history wings keeps for a server.
func (c *Client) Metrics(n *store.Node, serverID string) ([]Sample, error) {
	resp, err := c.do(n, http.MethodGet, "/v1/servers/"+serverID+"/metrics", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out struct {
		Samples []Sample `json:"samples"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Samples, nil
}

// BackupCreate triggers a backup on wings.
func (c *Client) BackupCreate(n *store.Node, serverID string) error {
	resp, err := c.do(n, http.MethodPost, "/v1/servers/"+serverID+"/backups/create", bytes.NewReader([]byte("{}")))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

// BackupDownload proxies a backup download (caller closes body).
func (c *Client) BackupDownload(n *store.Node, serverID, name string) (*http.Response, error) {
	return c.do(n, http.MethodGet, "/v1/servers/"+serverID+"/backups/download?name="+urlQuery(name), nil)
}

// BackupAction sends a JSON action (delete/restore) for a backup.
func (c *Client) BackupAction(n *store.Node, serverID, action, name string) error {
	body, _ := json.Marshal(map[string]string{"name": name})
	resp, err := c.do(n, http.MethodPost, "/v1/servers/"+serverID+"/backups/"+action, bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

// Reinstall asks wings to destroy the server's container and recreate it from
// the stored egg spec. wipeFiles=true also clears the server's files dir
// (fresh reinstall); false is the "repair" path — files stay, the container
// is rebuilt and the install re-validates on next start.
func (c *Client) Reinstall(n *store.Node, serverID string, wipeFiles bool) error {
	body, _ := json.Marshal(map[string]bool{"wipe_files": wipeFiles})
	resp, err := c.do(n, http.MethodPost, "/v1/servers/"+serverID+"/reinstall", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

// Destroy permanently deletes the server on wings: container, files+config
// dir, and the provisioned database/user if any. The panel record is removed
// separately store-side.
func (c *Client) Destroy(n *store.Node, serverID string) error {
	resp, err := c.do(n, http.MethodPost, "/v1/servers/"+serverID+"/destroy", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}
