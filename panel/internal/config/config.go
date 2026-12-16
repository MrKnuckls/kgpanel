package config

import (
	"flag"
	"os"
)

// Config holds panel runtime settings. Every value can be set via flag or env
// var (env wins), so the same binary runs under docker-compose and bare.
type Config struct {
	Listen    string
	Data      string
	Secret    string
	UpdateURL string
	// SiteFeed configures the optional public status feed a website can poll.
	// It is JSON; see siteFeed in internal/api for the shape. Empty is fine —
	// the feed then reports this panel's own servers with no site-specific
	// detail (no pinned slugs, no player probes, no advertised host).
	SiteFeed string

	// Bootstrap* drive first-run setup from the environment so an automated
	// install comes up fully wired (admin created, local node registered)
	// instead of stopping at the web wizard. All optional; see
	// internal/bootstrap. Only ever acts when no users exist.
	BootstrapUser      string
	BootstrapPassword  string
	BootstrapNodeName  string
	BootstrapNodeURL   string
	BootstrapNodeToken string
}

// Load reads flags and environment, env overrides flag defaults.
func Load() Config {
	c := Config{}
	flag.StringVar(&c.Listen, "listen", ":8080", "HTTP listen address")
	flag.StringVar(&c.Data, "data", "./data", "data directory (json stores)")
	flag.StringVar(&c.Secret, "secret", "", "token signing secret (REQUIRED)")
	flag.StringVar(&c.UpdateURL, "update-url", "", "release feed for self-update (default: GitHub latest)")
	flag.StringVar(&c.SiteFeed, "site-feed", "", "JSON config for the public status feed (optional)")
	flag.Parse()

	if v := os.Getenv("KGPANEL_LISTEN"); v != "" {
		c.Listen = v
	}
	if v := os.Getenv("KGPANEL_DATA"); v != "" {
		c.Data = v
	}
	if v := os.Getenv("KGPANEL_SECRET"); v != "" {
		c.Secret = v
	}
	if v := os.Getenv("KGPANEL_UPDATE_URL"); v != "" {
		c.UpdateURL = v
	}
	if v := os.Getenv("KGPANEL_SITE_FEED"); v != "" {
		c.SiteFeed = v
	}
	if v := os.Getenv("KGPANEL_BOOTSTRAP_USER"); v != "" {
		c.BootstrapUser = v
	}
	if v := os.Getenv("KGPANEL_BOOTSTRAP_PASSWORD"); v != "" {
		c.BootstrapPassword = v
	}
	if v := os.Getenv("KGPANEL_BOOTSTRAP_NODE_NAME"); v != "" {
		c.BootstrapNodeName = v
	}
	if v := os.Getenv("KGPANEL_BOOTSTRAP_NODE_URL"); v != "" {
		c.BootstrapNodeURL = v
	}
	if v := os.Getenv("KGPANEL_BOOTSTRAP_NODE_TOKEN"); v != "" {
		c.BootstrapNodeToken = v
	}
	return c
}
