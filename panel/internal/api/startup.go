package api

import (
	"net/http"
	"regexp"
	"strings"
	"time"

	"kgpanel/panel/internal/wingsclient"
)

// startupSummary is a txAdmin-style read of a server's boot, derived from the
// console output the container just produced.
//
// The point is the database line. FXServer prints whether it reached MariaDB
// and nothing in the panel surfaced it, so "did my database come up?" was
// answered by scrolling the console by hand.
type startupSummary struct {
	State string `json:"state"` // docker's view: running|starting|stopped|missing

	// Database is one of: established | failed | not seen.
	// "not seen" is the honest answer when the boot produced no database line
	// at all — an empty result is not the same as a failure.
	Database    string `json:"database"`
	DatabaseMsg string `json:"database_msg"`

	Started     int      `json:"resources_started"`
	Failed      []string `json:"failed_resources"`
	Errors      []string `json:"errors"`
	Warnings    []string `json:"warnings"`
	BootSeconds float64  `json:"boot_seconds"`
	Scanned     int      `json:"scanned"`
}

// FXServer log lines carry a "[   script:oxmysql]" style tag; the tag is how we
// tell a line about the database from a line that merely mentions one.
//
// FXServer also colours its output, and the escapes sit BEFORE the tag, so a
// line really reads "\x1b[38;5;83m[   resources] \x1b[0m\x1b[97mStarted
// resource monitor". Anything anchored with ^ fails until they are stripped.
var (
	reANSI    = regexp.MustCompile("\x1b\\[[0-9;]*[a-zA-Z]")
	reStarted = regexp.MustCompile(`^Started resource (\S+)`)
	reFailed  = regexp.MustCompile(`(?i)^(?:Failed to start resource|Couldn't start resource|Could not start resource)\s*:?\s*(\S+)`)
	// An error must be a real word, not a fragment of an identifier. A bare
	// substring test counts "x-sentry-error" — an HTTP header NAME — as a
	// failure, which is how a client dumping response headers got reported as
	// "1 error" on a perfectly healthy server.
	reErrWord = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_.-])(?:error|fatal|exception|traceback)s?(?:[^a-z0-9_.-]|$)`)
	// One line per HTTP response header, as some clients dump them:
	// "< access-control-expose-headers: x-sentry-error,...". Never app output.
	reHeaderDump = regexp.MustCompile(`^<\s*[a-z][a-z0-9-]*:`)
)

// stripANSI removes terminal colour escapes so the server's own text can be
// matched. The panel shows plain text anyway.
func stripANSI(s string) string { return reANSI.ReplaceAllString(s, "") }

// bootSlack is how far before docker's recorded start time a log line may sit
// and still belong to this boot. docker timestamps its own lines, so the only
// discrepancy should be sub-second clock rounding.
const bootSlack = 2 * time.Second

// bootLines returns the log lines belonging to the container's current boot.
// docker's StartedAt is the boundary; if it is unknown the whole tail is used,
// which is what happens for a container docker has no record of.
func bootLines(lines []wingsclient.LogLine, started time.Time) []wingsclient.LogLine {
	if started.IsZero() || len(lines) == 0 {
		return lines
	}
	cut := started.Add(-bootSlack)
	i := 0
	for ; i < len(lines); i++ {
		t := lines[i].Time
		if t.IsZero() || !t.Before(cut) {
			break
		}
	}
	return lines[i:]
}

// Words that decide the database verdict. Checked worst-first: a line that says
// both "connection" and "refused" is a failure.
var dbBadWords = []string{
	"access denied for user",
	"failed to connect",
	"can't connect to mysql",
	"cannot connect to mysql",
	"database connection failed",
	"econnrefused",
	"connection refused",
	"etimedout",
	"unknown database",
	"no such host",
	"getaddrinfo",
}

var dbOKWords = []string{
	"database server connection established",
	"connection established",
	"successfully connected",
	"connected to database",
	"database connected",
}

// dbTags are log tags that mean "this line is about the database". Used to
// scope the verdict so a resource called database-utils can't decide it.
var dbTags = []string{"oxmysql", "mysql", "mysql-async", "ghmatti", "mongoose", "sequelize", "typeorm", "database"}

// summariseBoot turns raw container output into the summary. Only the current
// boot is considered — a tail taken from a long-running container holds every
// earlier boot too, and counting resources across all of them is just wrong.
func summariseBoot(lines []wingsclient.LogLine, started time.Time, state string) startupSummary {
	s := startupSummary{
		State:    state,
		Database: "not seen",
		Failed:   []string{},
		Errors:   []string{},
		Warnings: []string{},
	}
	boot := bootLines(lines, started)
	s.Scanned = len(boot)

	seenErr := map[string]bool{}
	seenWarn := map[string]bool{}
	// Time the boot actually finished: the last line that reported progress.
	// Measuring to the tail's final line instead would report uptime, which is
	// hours on a server that has been up a while.
	var lastEvent time.Time

	for _, ln := range boot {
		tag, text := splitLogTag(stripANSI(ln.Text))
		if text == "" {
			continue
		}
		low := strings.ToLower(text)
		tagLow := strings.ToLower(tag)

		if m := reStarted.FindStringSubmatch(text); m != nil {
			s.Started++
			lastEvent = ln.Time
		}
		if m := reFailed.FindStringSubmatch(text); m != nil {
			s.Failed = append(s.Failed, m[1])
		}

		// Database verdict — an explicit failure sticks, even if a line before
		// it looked like success (a connection that came up and then dropped).
		if isDBLine(low, tagLow) {
			switch {
			case containsAny(low, dbBadWords):
				s.Database, s.DatabaseMsg = "failed", text
				lastEvent = ln.Time
			case s.Database != "failed" && containsAny(low, dbOKWords):
				s.Database, s.DatabaseMsg = "established", text
				lastEvent = ln.Time
			}
		}

		if isNoise(low) {
			continue
		}
		if reErrWord.MatchString(text) {
			if !seenErr[text] && len(s.Errors) < 25 {
				seenErr[text] = true
				s.Errors = append(s.Errors, text)
			}
		} else if strings.Contains(low, "warn") {
			if !seenWarn[text] && len(s.Warnings) < 25 {
				seenWarn[text] = true
				s.Warnings = append(s.Warnings, text)
			}
		}
	}

	if !lastEvent.IsZero() && !boot[0].Time.IsZero() {
		s.BootSeconds = lastEvent.Sub(boot[0].Time).Seconds()
	}
	return s
}

// isDBLine reports whether a line is talking about the database connection.
func isDBLine(low, tagLow string) bool {
	for _, t := range dbTags {
		if strings.Contains(tagLow, t) {
			return true
		}
	}
	return strings.Contains(low, "database") || strings.Contains(low, "mysqld") || strings.Contains(low, "mariadb")
}

// isNoise drops lines that match warning/error keywords but are just chatter,
// so the summary stays worth reading.
func isNoise(low string) bool {
	switch {
	case reHeaderDump.MatchString(low):
		return true
	case strings.Contains(low, "server notice"),
		strings.Contains(low, "an update is available"),
		strings.Contains(low, "newer stable version is available"),
		strings.Contains(low, "has moved to the cfx portal"),
		strings.Contains(low, "read more:"),
		strings.Contains(low, "if these are left blank"):
		return true
	}
	return false
}

func containsAny(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// splitLogTag separates a "[   script:oxmysql]" prefix from the message.
func splitLogTag(s string) (tag, rest string) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") {
		return "", s
	}
	i := strings.Index(s, "]")
	if i < 0 {
		return "", s
	}
	return strings.TrimSpace(s[1:i]), strings.TrimSpace(s[i+1:])
}

// handleStartup reports what a server's last boot actually did.
func (s *Server) handleStartup(w http.ResponseWriter, r *http.Request) {
	sv, n, ok := s.getServerNode(w, r)
	if !ok {
		return
	}
	lines, started, err := s.wings.Logs(n, sv.ID, 2000)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	state := "unknown"
	if st, err := s.wings.StatusQuick(n, sv.ID); err == nil {
		state = st
	}
	writeJSON(w, http.StatusOK, summariseBoot(lines, started, state))
}
