package rystic

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const thisModule = "github.com/Rystic-Inc/xk6-rystic"

// allowedImports is everything the module's own source may import besides the
// standard library and itself: k6, its JavaScript engine, and testify for tests.
var allowedImports = []string{"go.k6.io/k6/", "github.com/grafana/sobek", "github.com/stretchr/testify/"}

// privateName matches a module or package of Rystic's private repository.
var privateName = regexp.MustCompile(`(?i)(^|/)rystic-sim(/|$)`)

func goTool(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=readonly")
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, ee.Stderr)
		}
		t.Fatalf("go %s: %v", strings.Join(args, " "), err)
	}
	return string(out)
}

// privateLines returns each line that names Rystic's private repository.
func privateLines(out string) []string {
	var bad []string
	for _, line := range strings.Split(out, "\n") {
		for _, field := range strings.Fields(line) {
			if privateName.MatchString(field) {
				bad = append(bad, line)
				break
			}
		}
	}
	return bad
}

// outsideReplaces returns each replace directive in go.mod whose target is a
// directory outside the module, which could bring private code in unnamed.
func outsideReplaces(gomod string) []string {
	var bad []string
	inBlock := false
	for _, line := range strings.Split(gomod, "\n") {
		line = strings.TrimSpace(strings.SplitN(line, "//", 2)[0])
		switch {
		case line == "replace (":
			inBlock = true
			continue
		case inBlock && line == ")":
			inBlock = false
			continue
		case strings.HasPrefix(line, "replace "):
			line = strings.TrimPrefix(line, "replace ")
		case !inBlock:
			continue
		}
		if _, target, ok := strings.Cut(line, "=>"); ok {
			target = strings.Fields(target)[0]
			if strings.HasPrefix(target, ".") || filepath.IsAbs(target) {
				if rel := filepath.Clean(target); rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
					bad = append(bad, line)
				}
			}
		}
	}
	return bad
}

// The k6 binary this module builds into is AGPL-3.0, so nothing it links may
// come from Rystic's private repository: no package, no module in the build
// list, and no replace that could point at either.
func TestTheBuildLinksNothingPrivate(t *testing.T) {
	deps := goTool(t, "list", "-deps", "-test", "-f", "{{.ImportPath}} {{with .Module}}{{.Path}}{{end}}", "./...")
	if !strings.Contains(deps, "go.k6.io/k6/js/modules") {
		t.Fatalf("go list -deps did not list k6, so it checked nothing:\n%s", deps)
	}
	if bad := privateLines(deps); len(bad) > 0 {
		t.Errorf("packages from the private repository:\n%s", strings.Join(bad, "\n"))
	}
	if bad := privateLines(goTool(t, "list", "-m", "all")); len(bad) > 0 {
		t.Errorf("modules from the private repository:\n%s", strings.Join(bad, "\n"))
	}
	gomod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if bad := privateLines(string(gomod)); len(bad) > 0 {
		t.Errorf("go.mod names the private repository:\n%s", strings.Join(bad, "\n"))
	}
	if bad := outsideReplaces(string(gomod)); len(bad) > 0 {
		t.Errorf("go.mod replaces a module with a directory outside this one:\n%s", strings.Join(bad, "\n"))
	}
}

// The module's own files import only the standard library, itself and
// allowedImports, so no harness client can be linked in under another name.
func TestTheSourceImportsOnlyK6AndItself(t *testing.T) {
	n := 0
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != "." && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		n++
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if !importAllowed(p) {
				t.Errorf("%s imports %s", path, p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n < 4 {
		t.Fatalf("walked %d Go files, so the walk checked nothing", n)
	}
}

func importAllowed(p string) bool {
	if first, _, _ := strings.Cut(p, "/"); !strings.Contains(first, ".") {
		return true // the standard library
	}
	if p == thisModule || strings.HasPrefix(p, thisModule+"/") {
		return true
	}
	for _, prefix := range allowedImports {
		if p == strings.TrimSuffix(prefix, "/") || strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

// The checks above must fail on the imports they exist to refuse.
func TestTheBoundaryChecksRefuseAPrivateImport(t *testing.T) {
	if bad := privateLines("go.k6.io/k6/js/modules go.k6.io/k6\ngithub.com/rystic/rystic-sim/ingest/controls/client github.com/rystic/rystic-sim\n"); len(bad) != 1 {
		t.Errorf("privateLines missed the client: %v", bad)
	}
	if bad := privateLines("github.com/Rystic-Inc/rystic-sim v0.0.0 => ../../\n"); len(bad) != 1 {
		t.Errorf("privateLines missed a renamed module: %v", bad)
	}
	gomod := "module x\n\nreplace github.com/a/b => ../../ingest\n\nreplace (\n\tgithub.com/c/d => ./vendored/d\n\tgithub.com/e/f v1.0.0 => /abs/f\n\tgithub.com/g/h => github.com/g/h2 v1.0.0\n)\n"
	if bad := outsideReplaces(gomod); len(bad) != 2 {
		t.Errorf("outsideReplaces = %v, want the ../../ingest and /abs/f lines", bad)
	}
	for _, p := range []string{"github.com/rystic/rystic-sim/ingest/controls/client", "github.com/Rystic-Inc/shipyard/harness", "golang.org/x/net/http2"} {
		if importAllowed(p) {
			t.Errorf("importAllowed(%q) = true", p)
		}
	}
	for _, p := range []string{"net/http", "go.k6.io/k6/js/modules", "github.com/grafana/sobek", thisModule + "/sse"} {
		if !importAllowed(p) {
			t.Errorf("importAllowed(%q) = false", p)
		}
	}
}
