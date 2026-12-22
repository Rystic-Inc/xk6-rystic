// Package shortcuts is the k6 extension k6/x/rystic/shortcuts: shortcuts.js,
// the named calls journeys share (faults, model scripts, mail, records, app
// requests, OAuth consent, seeds), which k6-rystic serves itself through
// internal/jsmodule (RYS-11663).
package shortcuts

import (
	_ "embed"

	"go.k6.io/k6/js/modules"

	"github.com/Rystic-Inc/xk6-rystic/internal/jsmodule"
)

//go:embed shortcuts.js
var source string

// sourceName is shortcuts.js's name in a stack: tree.js's callSite skips
// its folder's frames, so an expect a shortcut runs names the journey's line.
const sourceName = "file:///k6/x/rystic/shortcuts.js"

func init() {
	modules.Register("k6/x/rystic/shortcuts", jsmodule.Must(sourceName, source))
}
