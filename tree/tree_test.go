package tree

import (
	"strings"
	"testing"

	"github.com/Rystic-Inc/xk6-rystic/internal/jsmodule"
)

func TestTreeJSCompiles(t *testing.T) {
	m, err := jsmodule.Compile(sourceName, source)
	if err != nil {
		t.Fatalf("tree.js does not compile as k6/x/rystic/tree: %v", err)
	}
	want := "k6/browser,k6/crypto,k6/execution,k6/http,k6/websockets,k6/x/rystic,k6/x/rystic/sse,k6/x/rystic/web"
	if got := strings.Join(m.Imports(), ","); got != want {
		t.Errorf("tree.js imports %v, want %s", got, want)
	}
}
