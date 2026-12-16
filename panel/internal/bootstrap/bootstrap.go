// Package bootstrap performs first-run setup from the environment, so a scripted
// install comes up fully wired instead of asking the operator to click through
// the web wizard.
//
// It is deliberately conservative: it only ever acts when the panel has NO users
// at all, so it can never overwrite or clobber a working install, and re-running
// the installer is a no-op rather than a reset.
//
// Nothing here is required. Leave the environment unset and the panel starts
// empty, with the web wizard at "/" handling first-run setup exactly as before.
package bootstrap

import (
	"encoding/json"
	"fmt"
	"log"
	"time"

	"kgpanel/panel/internal/auth"
	"kgpanel/panel/internal/eggs"
	"kgpanel/panel/internal/store"
)

// Config is the subset of panel configuration that first-run setup needs.
// Every field maps to a KGPANEL_BOOTSTRAP_* environment variable.
type Config struct {
	// Username and Password create the first admin. Defaults to "admin" if the
	// username is blank; the password has no default and must be >= 8 chars.
	Username string
	Password string
	// NodeName, NodeURL and NodeToken register the local wings daemon as this
	// panel's first node. NodeToken normally equals the wings shared secret.
	// Omit NodeURL to skip node registration entirely.
	NodeName  string
	NodeURL   string
	NodeToken string
}

// Run imports the bundled eggs, then creates the first admin user and, if
// configured, the local node.
//
// It returns nil without creating anything when no username or password was
// supplied (the web wizard handles that instead), or when users already exist.
// Egg seeding is independent of both and happens on any first run, since a
// panel with no eggs cannot create a server.
func Run(st *store.Store, c Config) error {
	if err := seedEggs(st); err != nil {
		return err
	}
	if c.Username == "" && c.Password == "" {
		return nil
	}
	if n := st.UserCount(); n > 0 {
		log.Printf("bootstrap: %d user(s) already present, leaving setup alone", n)
		return nil
	}
	if c.Username == "" {
		c.Username = "admin"
	}
	if len(c.Password) < 8 {
		return fmt.Errorf("KGPANEL_BOOTSTRAP_PASSWORD must be at least 8 characters")
	}

	hash, err := auth.HashPassword(c.Password)
	if err != nil {
		return fmt.Errorf("hash admin password: %w", err)
	}
	u := &store.User{
		Username:     c.Username,
		PasswordHash: hash,
		Admin:        true,
		CreatedAt:    time.Now(),
	}
	if err := st.CreateUser(u); err != nil {
		return fmt.Errorf("create admin user: %w", err)
	}
	st.Audit(c.Username, "setup", "panel", "bootstrap admin created from environment")
	log.Printf("bootstrap: created admin user %q", c.Username)

	if c.NodeURL == "" {
		return nil
	}
	if c.NodeToken == "" {
		return fmt.Errorf("KGPANEL_BOOTSTRAP_NODE_URL is set but KGPANEL_BOOTSTRAP_NODE_TOKEN is empty")
	}
	name := c.NodeName
	if name == "" {
		name = "local"
	}
	n := &store.Node{Name: name, URL: c.NodeURL, Token: c.NodeToken}
	if err := st.CreateNode(n); err != nil {
		return fmt.Errorf("create node: %w", err)
	}
	st.Audit(c.Username, "node_create", name, c.NodeURL)
	log.Printf("bootstrap: registered node %q at %s", name, c.NodeURL)
	return nil
}

// seedEggs imports the eggs bundled into the binary, but only when the panel
// has none. An operator who deleted the ones they don't want, or imported their
// own, must not have them reappear on the next restart — so this runs once, on
// the first start of a fresh install, and never again.
func seedEggs(st *store.Store) error {
	if len(st.ListEggs()) > 0 {
		return nil
	}
	raws, err := eggs.Files()
	if err != nil {
		return fmt.Errorf("read bundled eggs: %w", err)
	}
	added := 0
	for _, r := range raws {
		var e store.Egg
		if err := json.Unmarshal(r.Data, &e); err != nil {
			// A malformed bundled egg is a packaging bug, not user error —
			// fail loudly rather than silently shipping a panel missing games.
			return fmt.Errorf("bundled egg %s is not valid JSON: %w", r.Name, err)
		}
		if e.Name == "" {
			return fmt.Errorf("bundled egg %s has no name", r.Name)
		}
		if err := st.CreateEgg(&e); err != nil {
			return fmt.Errorf("import bundled egg %s: %w", r.Name, err)
		}
		added++
	}
	if added > 0 {
		log.Printf("bootstrap: imported %d bundled egg(s)", added)
	}
	return nil
}
