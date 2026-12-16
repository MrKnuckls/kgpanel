// Package eggs carries the game eggs that ship with the panel.
//
// They are embedded rather than read from disk so a single binary is enough to
// stand up a usable panel: first-run setup imports them, and the operator can
// then create a server without importing anything by hand.
//
// To ship another egg, drop its JSON in this directory. It is picked up
// automatically — there is no list to keep in sync.
package eggs

import (
	"embed"
	"io/fs"
	"sort"
)

//go:embed *.json
var embedded embed.FS

// Raw is one bundled egg document.
type Raw struct {
	// Name is the source filename, e.g. "minecraft-paper.json". Useful in
	// error messages; it is not the egg's name in the panel.
	Name string
	Data []byte
}

// Files returns every bundled egg, ordered by filename so first-run setup is
// deterministic (the order eggs appear in the panel should not change between
// installs).
func Files() ([]Raw, error) {
	names, err := fs.Glob(embedded, "*.json")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	out := make([]Raw, 0, len(names))
	for _, n := range names {
		b, err := embedded.ReadFile(n)
		if err != nil {
			return nil, err
		}
		out = append(out, Raw{Name: n, Data: b})
	}
	return out, nil
}
