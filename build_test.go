package rystic

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGo stands in for go: it answers build.sh's queries and, for `go run`
// (xk6), records its arguments and where the --with directory resolves.
const fakeGo = `#!/usr/bin/env bash
set -eu
case "$1" in
  list) case "$*" in *-f*) echo v1.8.3 ;; *) echo github.com/Rystic-Inc/xk6-rystic ;; esac ;;
  env) case "$2" in GOOS|GOHOSTOS) echo linux ;; *) echo amd64 ;; esac ;;
  run)
    printf '%s\n' "$@" > "$FAKE_GO_LOG"
    for a in "$@"; do case "$a" in *=/*) (cd "${a#*=}" && pwd -P) > "$FAKE_GO_LOG.resolved" ;; esac; done
    out=; prev=; for a in "$@"; do [ "$prev" = --output ] && out=$a; prev=$a; done
    printf '#!/bin/sh\n' > "$out"; chmod +x "$out" ;;
  *) echo "fake go: $*" >&2; exit 1 ;;
esac
`

// TestBuildHandsXk6APathNoCheckoutChanges holds build.sh to a module directory
// that is the same on every checkout, since Go records it in the binary's
// build information and so in the verifier release's digest (RYS-11094).
func TestBuildHandsXk6APathNoCheckoutChanges(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	var withs []string
	for range 2 {
		checkout := t.TempDir()
		for _, f := range []string{"build.sh", "go.mod"} {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(checkout, f), b, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "go"), []byte(fakeGo), 0o755); err != nil {
			t.Fatal(err)
		}
		log := filepath.Join(t.TempDir(), "go-run")
		cmd := exec.Command("bash", filepath.Join(checkout, "build.sh"), filepath.Join(t.TempDir(), "k6-rystic"))
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "FAKE_GO_LOG="+log)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build.sh: %v\n%s", err, out)
		}
		args, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		var with string
		for _, a := range strings.Split(string(args), "\n") {
			if strings.HasPrefix(a, "github.com/Rystic-Inc/xk6-rystic=") {
				with = strings.TrimPrefix(a, "github.com/Rystic-Inc/xk6-rystic=")
			}
		}
		if with == "" || strings.Contains(with, checkout) {
			t.Fatalf("xk6 --with names %q, want a directory outside the checkout %s", with, checkout)
		}
		resolved, err := os.ReadFile(log + ".resolved")
		if err != nil {
			t.Fatal(err)
		}
		real, _ := filepath.EvalSymlinks(checkout)
		if got := strings.TrimSpace(string(resolved)); got != real {
			t.Fatalf("--with %s led to %s during the build, want the checkout %s", with, got, real)
		}
		withs = append(withs, with)
	}
	if withs[0] != withs[1] {
		t.Fatalf("two checkouts handed xk6 %q and %q, want one path", withs[0], withs[1])
	}
}
