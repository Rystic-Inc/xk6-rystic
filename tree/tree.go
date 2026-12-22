// Package tree is the k6 extension k6/x/rystic/tree: tree.js, the branch-tree
// runtime a journey imports, which k6-rystic serves itself through
// internal/jsmodule.
package tree

import (
	_ "embed"

	"go.k6.io/k6/js/modules"

	"github.com/Rystic-Inc/xk6-rystic/internal/jsmodule"
)

//go:embed tree.js
var source string

// sourceName is tree.js's name in a stack; tree.js's callSite reads a frame
// of a file:// path as a file's, its own folder's as k6-rystic's.
const sourceName = "file:///k6/x/rystic/tree.js"

func init() {
	modules.Register("k6/x/rystic/tree", jsmodule.Must(sourceName, source))
}
