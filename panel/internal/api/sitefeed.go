package api

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// siteFeed is the operator-supplied configuration for the optional public
// status feed (GET /api/public/status).
//
// That endpoint exists so a website can show live server state without talking
// to wings or holding a panel token. Everything about it is deployment-specific
// — which server id maps to which site slug, where a game exposes its player
// list, what public host to advertise — so it is configured rather than
// compiled in. With no configuration the feed still reports every server,
// slugged from its name, and simply omits player lists.
//
// Set KGPANEL_SITE_FEED to JSON:
//
//	{
//	  "host": "203.0.113.10",
//	  "slugs":   {"palworld": "<server-id>", "arma": "<server-id>"},
//	  "offline": {"dayz": "DayZ"},
//	  "probes":  {"palworld": {"url": "http://127.0.0.1:8212/v1/api/players",
//	                           "user": "admin", "pass": "..."}},
//	  "rcon":    {"arma": {"addr": "127.0.0.1:2303",
//	                       "config": "/var/lib/wings/servers/<id>/files/config.json"}}
//	}
//
// Prefer "config" over "pass" for RCON: the password is then read out of the
// game's own config file and never has to be duplicated into the panel's
// environment.
type siteFeed struct {
	// Host is advertised to the website as the connect address players use.
	// It is only ever echoed back; the panel makes no request to it.
	Host string `json:"host"`
	// Slugs pins a site slug to a server id, for stable URLs that survive the
	// server being recreated. Unlisted servers are slugged from their name.
	Slugs map[string]string `json:"slugs"`
	// Offline lists games the site shows but this panel does not host, so they
	// render as deliberately offline instead of vanishing from the page.
	Offline map[string]string `json:"offline"`
	// Probes maps a slug to an HTTP endpoint serving a player list.
	Probes map[string]probeConfig `json:"probes"`
	// RCON maps a slug to a Source RCON console, as Arma Reforger exposes.
	RCON map[string]rconConfig `json:"rcon"`
}

// probeConfig is an HTTP player-list endpoint. PalWorld exposes one at
// /v1/api/players behind basic auth; FiveM serves a bare array at
// /players.json with no auth (leave user and pass empty).
type probeConfig struct {
	URL  string `json:"url"`
	User string `json:"user"`
	Pass string `json:"pass"`
}

// rconConfig is a Source RCON console. Set either Config (a server config.json
// to read the password from) or Pass (the password itself); Config wins.
type rconConfig struct {
	Addr   string `json:"addr"`
	Config string `json:"config"`
	Pass   string `json:"pass"`
}

// parseSiteFeed decodes KGPANEL_SITE_FEED. Empty is valid and yields an empty
// feed, which is the right default: the feed then describes whatever servers
// this panel actually has, with no site-specific detail baked in.
//
// A value starting with "@" is a path to a file holding the JSON. Prefer that
// in a systemd unit or anywhere else with its own quoting rules — it keeps the
// braces and quotes out of ExecStart, and lets the file be root-only, which is
// what you want when it carries an API password.
func parseSiteFeed(raw string) (siteFeed, error) {
	f := siteFeed{}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return f, nil
	}
	if strings.HasPrefix(raw, "@") {
		b, err := os.ReadFile(strings.TrimPrefix(raw, "@"))
		if err != nil {
			return f, fmt.Errorf("KGPANEL_SITE_FEED: %w", err)
		}
		raw = string(b)
	}
	if err := json.Unmarshal([]byte(raw), &f); err != nil {
		return f, fmt.Errorf("KGPANEL_SITE_FEED is not valid JSON: %w", err)
	}
	return f, nil
}
