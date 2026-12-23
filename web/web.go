// Package web is the k6 extension k6/x/rystic/web: web.js, the web platform
// parts k6 lacks that tree.js gives every journey, URL and URLSearchParams
// as globals and Playwright's text selectors on every page.
package web

import (
	_ "embed"

	"go.k6.io/k6/js/modules"

	"github.com/Rystic-Inc/xk6-rystic/internal/jsmodule"
)

//go:embed web.js
var source string

// sourceName is web.js's name in a stack, in the folder tree.js's callSite
// skips.
const sourceName = "file:///k6/x/rystic/web.js"

func init() {
	modules.Register("k6/x/rystic/web", jsmodule.Must(sourceName, source))
}
