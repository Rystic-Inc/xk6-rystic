// Package jsmodule serves an ES module written in JavaScript as a k6
// extension, so k6-rystic carries it and no journey's repository or checkout
// holds a copy. k6 has no API for an extension written in JavaScript, so each
// VU runs the module as a function: its import lines become bindings to what
// k6's init-context require returns, its exported declarations the module's
// named exports. require hands back the VU's one instance of each module, so
// a module imports the journey's own k6/x/rystic and tree.js.
//
// require resolves from the frame that calls it, and a frame k6 did not load
// panics its resolver; k6 resolves the name file:///- (its stdin script) from
// the working folder, so the one function that calls require is compiled
// under that name. A k6 upgrade that changes this fails the journeys
// of k6test/testdata, which import these modules (RYS-11465).
package jsmodule

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/grafana/sobek"
	"go.k6.io/k6/js/modules"
)

// requireName is k6's name for a script read from stdin, the one name its
// require resolves from without a module of its own.
const requireName = "file:///-"

const loaderSource = `(function (require) { return function (spec) { return require(spec); }; })`

var loader = sobek.MustCompile(requireName, loaderSource, true)

var (
	// An import binds names as they are, and an export is a declaration
	// that never rebinds, so a destructuring const and a return bind them.
	importLine = regexp.MustCompile(`^import (\{ *[\w$]+(?: *, *[\w$]+)* *,? *\}|[A-Za-z_$][\w$]*) from '([^']+)';$`)
	exportDecl = regexp.MustCompile(`^export (?:const|class|function|async function) ([A-Za-z_$][\w$]*)`)
)

// Module is one JavaScript module compiled once for every VU; it is the
// k6 module the extension registers.
type Module struct {
	name    string
	program *sobek.Program
	specs   []string
}

// Compile compiles src under name, the file:// path its stack frames carry.
func Compile(name, src string) (*Module, error) {
	body, specs, err := script(src)
	if err != nil {
		return nil, err
	}
	p, err := sobek.Compile(name, body, true)
	if err != nil {
		return nil, err
	}
	return &Module{name: name, program: p, specs: specs}, nil
}

// Must is Compile that panics, for a module embedded in the binary.
func Must(name, src string) *Module {
	m, err := Compile(name, src)
	if err != nil {
		panic(fmt.Errorf("%s: %w", name, err))
	}
	return m
}

// Imports are the specifiers the module imports, in source order.
func (m *Module) Imports() []string { return append([]string(nil), m.specs...) }

// script is src, an ES module, as a function expression of
// (__module, __default) that returns its exports, line for line, with the
// specifiers it imports. It refuses an import or export it cannot bind.
func script(src string) (string, []string, error) {
	lines := strings.Split(src, "\n")
	var specs, names []string
	for i, line := range lines {
		switch {
		case strings.HasPrefix(line, "import "):
			m := importLine.FindStringSubmatch(line)
			if m == nil {
				return "", nil, fmt.Errorf("line %d: an import other than `import x from '...'` or `import { ... } from '...'`: %s", i+1, line)
			}
			specs = append(specs, m[2])
			if strings.HasPrefix(m[1], "{") {
				lines[i] = fmt.Sprintf("const %s = __module(%q);", m[1], m[2])
			} else {
				lines[i] = fmt.Sprintf("const %s = __default(%q);", m[1], m[2])
			}
		case strings.HasPrefix(line, "export "):
			m := exportDecl.FindStringSubmatch(line)
			if m == nil {
				return "", nil, fmt.Errorf("line %d: an export other than an exported declaration: %s", i+1, line)
			}
			names = append(names, m[1])
			lines[i] = strings.TrimPrefix(line, "export ")
		}
	}
	lines[0] = "(function (__module, __default) { " + lines[0]
	lines = append(lines, "return { "+strings.Join(names, ", ")+" };", "})")
	return strings.Join(lines, "\n"), specs, nil
}

// NewModuleInstance runs the module for one VU, so its state is that VU's
// and the modules it imports are the journey's own instances.
func (m *Module) NewModuleInstance(vu modules.VU) modules.Instance {
	rt := vu.Runtime()
	exports, err := m.run(rt)
	if err != nil {
		panic(rt.NewGoError(err))
	}
	named := make(map[string]any, len(exports.Keys()))
	for _, k := range exports.Keys() {
		named[k] = exports.Get(k)
	}
	return &instance{named: named}
}

func (m *Module) run(rt *sobek.Runtime) (*sobek.Object, error) {
	out, err := m.load(rt)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", m.name, err)
	}
	return out, nil
}

func (m *Module) load(rt *sobek.Runtime) (*sobek.Object, error) {
	req := rt.Get("require")
	if _, ok := sobek.AssertFunction(req); !ok {
		return nil, fmt.Errorf("k6 gives this VU no require")
	}
	makeLoader, err := call(rt, loader)
	if err != nil {
		return nil, err
	}
	load, err := makeLoader(sobek.Undefined(), req)
	if err != nil {
		return nil, err
	}
	loadFn, _ := sobek.AssertFunction(load)
	byName := map[string]sobek.Value{}
	for _, spec := range m.specs {
		v, err := loadFn(sobek.Undefined(), rt.ToValue(spec))
		if err != nil {
			return nil, fmt.Errorf("import %s: %w", spec, err)
		}
		byName[spec] = v
	}
	return Run(rt, m.program, func(spec string) sobek.Value { return byName[spec] })
}

// Run runs a compiled module on rt with load as its imports, and returns its
// exports; a test hands it modules of its own.
func Run(rt *sobek.Runtime, p *sobek.Program, load func(spec string) sobek.Value) (*sobek.Object, error) {
	// require gives a module with named exports as an ES namespace object.
	def := func(spec string) sobek.Value {
		v := load(spec)
		if o, ok := v.(*sobek.Object); ok && o.Get("__esModule") != nil && o.Get("__esModule").ToBoolean() {
			return o.Get("default")
		}
		return v
	}
	body, err := call(rt, p)
	if err != nil {
		return nil, err
	}
	out, err := body(sobek.Undefined(), rt.ToValue(load), rt.ToValue(def))
	if err != nil {
		return nil, err
	}
	return out.ToObject(rt), nil
}

// Program is the module's compiled body, for Run.
func (m *Module) Program() *sobek.Program { return m.program }

// call runs a program that evaluates to a function and returns it.
func call(rt *sobek.Runtime, p *sobek.Program) (sobek.Callable, error) {
	v, err := rt.RunProgram(p)
	if err != nil {
		return nil, err
	}
	f, ok := sobek.AssertFunction(v)
	if !ok {
		return nil, fmt.Errorf("%T is no function", v.Export())
	}
	return f, nil
}

type instance struct{ named map[string]any }

func (i *instance) Exports() modules.Exports { return modules.Exports{Named: i.named} }
