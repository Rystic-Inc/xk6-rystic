package rystic

import (
	"os"
	"strings"
	"testing"
)

// TestThirdPartyNoticesMatchGoMod holds THIRD-PARTY-NOTICES.txt to the exact
// k6 version pinned in go.mod and the AGPL-3.0 source offer (RYS-11987).
func TestThirdPartyNoticesMatchGoMod(t *testing.T) {
	gomod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	var k6Ver string
	for _, line := range strings.Split(string(gomod), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "go.k6.io/k6" {
			k6Ver = f[1]
			break
		}
	}
	if k6Ver == "" {
		t.Fatal("go.mod does not pin go.k6.io/k6")
	}
	raw, err := os.ReadFile("THIRD-PARTY-NOTICES.txt")
	if err != nil {
		t.Fatalf("reading THIRD-PARTY-NOTICES.txt: %v", err)
	}
	text := string(raw)
	for _, want := range []string{
		"AGPL-3.0",
		"go.k6.io/k6 " + k6Ver,
		"https://github.com/Rystic-Inc/xk6-rystic",
		"https://github.com/grafana/k6",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("THIRD-PARTY-NOTICES.txt missing %q", want)
		}
	}
}
