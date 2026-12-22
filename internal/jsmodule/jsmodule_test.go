package jsmodule

import (
	"strings"
	"testing"

	"github.com/grafana/sobek"
)

func TestScriptBindsImportsAndReturnsExports(t *testing.T) {
	src := "// head\n" +
		"import { browser } from 'k6/browser';\n" +
		"import exec from 'k6/execution';\n" +
		"export const options = { a: 1 };\n" +
		"export class AssertionError extends Error {}\n" +
		"export function branch() { return exec; }\n" +
		"export async function run() { return browser; }\n"
	got, specs, err := script(src)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(got, "\n") < strings.Count(src, "\n") {
		t.Errorf("the script has fewer lines than the source, so stacks name the wrong lines:\n%s", got)
	}
	lines := strings.Split(got, "\n")
	if want := `const { browser } = __module("k6/browser");`; lines[1] != want {
		t.Errorf("line 2 = %q, want %q", lines[1], want)
	}
	if want := `const exec = __default("k6/execution");`; lines[2] != want {
		t.Errorf("line 3 = %q, want %q", lines[2], want)
	}
	if strings.Join(specs, ",") != "k6/browser,k6/execution" {
		t.Errorf("specs = %v", specs)
	}
	if !strings.Contains(got, "return { options, AssertionError, branch, run };") {
		t.Errorf("the script returns no exports:\n%s", got)
	}
	if _, err := sobek.Compile("file:///k6/x/rystic/x.js", got, true); err != nil {
		t.Errorf("the script does not compile: %v", err)
	}
}

func TestScriptRefusesAFormItCannotBind(t *testing.T) {
	for _, src := range []string{
		"import * as http from 'k6/http';\n",
		"import './side.js';\n",
		"export { run as default };\n",
		"export default function () {}\n",
		"import { a } from \"k6/http\";\n",
		"import { a as b } from 'k6/http';\n",
		"export let x = 1;\n",
	} {
		if _, _, err := script(src); err == nil {
			t.Errorf("script(%q) took a form it cannot bind", src)
		}
	}
}

// Run hands a module the imports it names, a namespace object's default to
// a default import, and returns its exports.
func TestRunBindsTheImportsItIsGiven(t *testing.T) {
	m, err := Compile("file:///k6/x/rystic/x.js", "import a from 'a';\nimport { b } from 'b';\nexport function sum() { return a.n + b; }\n")
	if err != nil {
		t.Fatal(err)
	}
	rt := sobek.New()
	ns := rt.NewObject()
	_ = ns.Set("__esModule", true)
	_ = ns.Set("default", map[string]any{"n": 2})
	mods := map[string]sobek.Value{"a": ns, "b": rt.ToValue(map[string]any{"b": 3})}
	out, err := Run(rt, m.Program(), func(spec string) sobek.Value { return mods[spec] })
	if err != nil {
		t.Fatal(err)
	}
	sum, _ := sobek.AssertFunction(out.Get("sum"))
	v, err := sum(sobek.Undefined())
	if err != nil || v.ToInteger() != 5 {
		t.Fatalf("sum() = %v, %v; want 5", v, err)
	}
}

// A module that cannot load says which module it is.
func TestALoadErrorNamesTheModule(t *testing.T) {
	m, err := Compile("file:///k6/x/rystic/x.js", "import a from 'a';\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.run(sobek.New()); err == nil || !strings.Contains(err.Error(), "file:///k6/x/rystic/x.js") {
		t.Errorf("run without require = %v, want an error naming the module", err)
	}
}
