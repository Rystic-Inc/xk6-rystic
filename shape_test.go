package rystic

import (
	"os"
	"strings"
	"testing"

	"github.com/grafana/sobek"
)

// Structural fingerprints preserve property presence without evaluating accessors.
func TestReadFingerprintPreservesPropertyShape(t *testing.T) {
	source, err := os.ReadFile("tree/tree.js")
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(source), "function canonical(v, ident = () => undefined) {")
	if !ok {
		t.Fatal("missing canonical function")
	}
	body, _, ok = strings.Cut(body, "\n// fileObject")
	if !ok {
		t.Fatal("missing canonical boundary")
	}
	rt := sobek.New()
	if _, err := rt.RunString("const stringify = JSON.stringify; function canonical(v, ident = () => undefined) {" + body); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, expr string }{
		{"stable key order", `canonical({a: 1, b: 2}) === canonical({b: 2, a: 1})`},
		{"undefined property presence", `canonical({a: undefined}) !== canonical({})`},
		{"array named property", `canonical(Object.assign([1], {label: "one"})) !== canonical([1])`},
		{"enumerability", `canonical({label: "one"}) !== canonical(Object.defineProperty({}, "label", {value: "one"}))`},
		{"prototype", `canonical({label: "one"}) !== canonical(Object.assign(Object.create(null), {label: "one"}))`},
		{"array hole", `canonical(Array(1)) !== canonical([undefined])`},
		{"nonenumerable property", `canonical(Object.defineProperty({}, "label", {value: "one"})) !== canonical({})`},
		{"identity", `(() => {const a = {}, b = {}; const id = (x) => (x === a ? 1 : x === b ? 2 : undefined); return canonical([a], id) === canonical([a], id) && canonical([a], id) !== canonical([b], id) && canonical([{}]) === canonical([{}])})()`},
		{"accessor not invoked", `(() => {let calls = 0; const value = {get label() {calls++; return "one"}}; try {canonical(value)} catch (_) {} return calls === 0})()`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := rt.RunString(tc.expr)
			if err != nil || !got.ToBoolean() {
				t.Fatalf("fingerprint contract: %v, %v", got, err)
			}
		})
	}
}

func TestTreeBytesToBase64(t *testing.T) {
	source, err := os.ReadFile("tree/tree.js")
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(source), "const DIAG_DOM_MAX")
	if !ok {
		t.Fatal("missing DIAG_DOM_MAX")
	}
	body, _, ok = strings.Cut(body, "\n// scope is")
	if !ok {
		t.Fatal("missing scope boundary")
	}
	rt := sobek.New()
	if _, err := rt.RunString("const DIAG_DOM_MAX" + body); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, expr, want string }{
		{"png header bytes", `bytesToBase64(new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10]))`, "iVBORw0KGgo="},
		{"unpadded 3 bytes", `bytesToBase64(new Uint8Array([102, 111, 111]))`, "Zm9v"},
		{"1-byte padding", `bytesToBase64(new Uint8Array([102]))`, "Zg=="},
		{"2-byte padding", `bytesToBase64(new Uint8Array([102, 111]))`, "Zm8="},
		{"empty returns empty", `bytesToBase64(new Uint8Array([]))`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := rt.RunString(tc.expr)
			if err != nil {
				t.Fatalf("%v", err)
			}
			if got.String() != tc.want {
				t.Fatalf("got %q, want %q", got.String(), tc.want)
			}
		})
	}
}

func TestTreeCapturePagePreservesPartialOnTimeout(t *testing.T) {
	source, err := os.ReadFile("tree/tree.js")
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(source), "const DIAG_DOM_MAX")
	if !ok {
		t.Fatal("missing DIAG_DOM_MAX")
	}
	body, _, ok = strings.Cut(body, "\n// MAX_TIMER is")
	if !ok {
		t.Fatal("missing MAX_TIMER boundary")
	}
	rt := sobek.New()
	setup := `
		let nextTimer = null;
		let timersArmed = 0;
		function setTimeout(fn) { timersArmed++; nextTimer = fn; return timersArmed; }
		function clearTimeout() { nextTimer = null; }
		function listening(ws) { return ws; }
		class WebSocket {}
		let mockPage = null;
		const browser = {
			async newContext() {
				return {
					async newPage() { return mockPage; },
					async close() {},
				};
			},
		};
	`
	if _, err := rt.RunString(setup + "const DIAG_DOM_MAX" + body); err != nil {
		t.Fatal(err)
	}

	if _, err := rt.RunString(`
		let partialResult = 'unset';
		let emptyResult = 'unset';
		let noPageResult = 'unset';
		let noPageTimers = -1;
		(async () => {
			const s0 = scope('no-page', []);
			const before = timersArmed;
			noPageResult = await s0.capturePage();
			noPageTimers = timersArmed - before;

			mockPage = {
				url: () => 'http://app.local/checkout',
				content: async () => '<html><body>checkout</body></html>',
				screenshot: () => new Promise(() => {}),
			};
			const s1 = scope('stalled-shot', []);
			await s1.ctx.newPage();
			const p1 = s1.capturePage();
			Promise.resolve().then(() => Promise.resolve().then(() => { if (nextTimer) nextTimer(); }));
			partialResult = await p1;

			mockPage = {
				url: () => { throw new Error('dead'); },
				content: () => new Promise(() => {}),
				screenshot: () => new Promise(() => {}),
			};
			const s2 = scope('all-stalled', []);
			await s2.ctx.newPage();
			const p2 = s2.capturePage();
			Promise.resolve().then(() => { if (nextTimer) nextTimer(); });
			emptyResult = await p2;
		})();
	`); err != nil {
		t.Fatalf("sobek async run: %v", err)
	}
	got, err := rt.RunString(`JSON.stringify({ noPageResult, noPageTimers, partialResult, emptyResult })`)
	if err != nil {
		t.Fatalf("sobek read: %v", err)
	}
	want := `{"noPageResult":null,"noPageTimers":0,"partialResult":{"url":"http://app.local/checkout","dom":"<html><body>checkout</body></html>"},"emptyResult":null}`
	if got.String() != want {
		t.Fatalf("got  %s\nwant %s", got.String(), want)
	}
}

func TestTreeRunBranchCapturesUIBeforeCloseEvenOnPass(t *testing.T) {
	source, err := os.ReadFile("tree/tree.js")
	if err != nil {
		t.Fatal(err)
	}
	_, diagBody, ok := strings.Cut(string(source), "const DIAG_DOM_MAX")
	if !ok {
		t.Fatal("missing DIAG_DOM_MAX")
	}
	diagBody, _, ok = strings.Cut(diagBody, "\n/**\n * The journey's default function.")
	if !ok {
		t.Fatal("missing run() boundary")
	}
	rt := sobek.New()
	setup := `
		const events = [];
		const reported = {};
		const sse = {};
		const branches = new Map();
		const expired = new WeakSet();
		let phase = 0;
		let trace = null;
		function setTimeout(fn) { return 1; }
		function clearTimeout() {}
		function listening(ws) { return ws; }
		class WebSocket {}
		function takeHostReads() {}
		function forget() {}
		function chain() { return []; }
		function show(v) { return JSON.stringify(v); }
		function pastDeadline(m) { const e = new Error(m); expired.add(e); return e; }
		const rystic = {
			deadline() {},
			branchBegin(path, streams) {
				if (streams !== sse) throw new Error('wrong stream module');
				return { timeout_ms: null };
			},
			branchEnd(path, verdict) {
				events.push('branchEnd:' + path);
				reported[path] = verdict;
			},
		};
		const browser = {
			async newContext() {
				let closed = false;
				return {
					async newPage() {
						return {
							isClosed: () => closed,
							url: () => { events.push('url'); return 'http://app.local/done'; },
							content: async () => { events.push('content'); return '<html>ok</html>'; },
							screenshot: async () => { events.push('screenshot'); return new Uint8Array([137, 80, 78, 71]); },
						};
					},
					async close() { closed = true; events.push('close'); },
				};
			},
		};
	`
	if _, err := rt.RunString(setup + "const DIAG_DOM_MAX" + diagBody); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.RunString(`
		branches.set('ui-pass', { path: 'ui-pass', at: null, fn: async (ctx) => { await ctx.newPage(); } });
		branches.set('api-pass', { path: 'api-pass', at: null, fn: async () => {} });
		(async () => {
			await runBranch('ui-pass');
			await runBranch('api-pass');
		})();
	`); err != nil {
		t.Fatalf("sobek async run: %v", err)
	}
	got, err := rt.RunString(`JSON.stringify({
		events,
		uiStatus: reported['ui-pass'].status,
		uiPayload: reported['ui-pass'].ui,
		apiHasUI: Object.prototype.hasOwnProperty.call(reported['api-pass'], 'ui'),
	})`)
	if err != nil {
		t.Fatalf("sobek read: %v", err)
	}
	want := `{"events":["url","content","screenshot","close","branchEnd:ui-pass","branchEnd:api-pass"],"uiStatus":"passed","uiPayload":{"url":"http://app.local/done","dom":"<html>ok</html>","screenshot_base64":"iVBORw=="},"apiHasUI":false}`
	if got.String() != want {
		t.Fatalf("got  %s\nwant %s", got.String(), want)
	}
}

func TestTreeScopeCloseTimesOutOnWedgedPage(t *testing.T) {
	source, err := os.ReadFile("tree/tree.js")
	if err != nil {
		t.Fatal(err)
	}
	_, diagBody, ok := strings.Cut(string(source), "const DIAG_DOM_MAX")
	if !ok {
		t.Fatal("missing DIAG_DOM_MAX")
	}
	diagBody, _, ok = strings.Cut(diagBody, "\n/**\n * The journey's default function.")
	if !ok {
		t.Fatal("missing run boundary")
	}
	rt := sobek.New()
	setup := `
		const events = [];
		const reported = {};
		const expired = new WeakSet();
		const branches = new Map();
		const points = new Map();
		const sse = {};
		let phase = 0;
		let trace = null;
		let timers = [];
		function setTimeout(fn) { timers.push(fn); return timers.length; }
		function clearTimeout() {}
		function listening(ws) { return ws; }
		class WebSocket {}
		function takeHostReads() {}
		function forget() {}
		function chain() { return []; }
		function show(v) { return JSON.stringify(v); }
		function pastDeadline(m) { const e = new Error(m); expired.add(e); return e; }
		const rystic = {
			deadline() {},
			branchBegin() { return { timeout_ms: null }; },
			branchClosing(path) { events.push('branchClosing:' + path); },
			branchEnd(path, verdict) {
				events.push('branchEnd:' + path);
				reported[path] = verdict;
			},
		};
		const browser = {
			async newContext() {
				return {
					async newPage() {
						return {
							isClosed: () => false,
							url: () => 'http://app.local/hang',
							content: async () => '<html>hang</html>',
							screenshot: async () => new Uint8Array([1, 2, 3]),
							close: () => new Promise(() => {}),
						};
					},
					pages: () => [],
					close: () => new Promise(() => {}),
				};
			},
		};
	`
	if _, err := rt.RunString(setup + "const DIAG_DOM_MAX" + diagBody); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.RunString(`
		branches.set('wedged-close', { path: 'wedged-close', at: null, fn: async (ctx) => { await ctx.newPage(); } });
		let caught = null;
		runBranch('wedged-close').catch((e) => { caught = e; });
	`); err != nil {
		t.Fatalf("sobek async run: %v", err)
	}
	if _, err := rt.RunString(`
		if (timers.length === 0) throw new Error('expected close timeout timer');
		timers[timers.length - 1]();
	`); err != nil {
		t.Fatalf("sobek fire close timer: %v", err)
	}
	got, err := rt.RunString(`JSON.stringify({
		events,
		status: reported['wedged-close']?.status,
		teardownTimedOut: reported['wedged-close']?.teardown_timed_out,
		workerStopped: caught !== null && expired.has(caught),
	})`)
	if err != nil {
		t.Fatalf("sobek read: %v", err)
	}
	want := `{"events":["branchClosing:wedged-close","branchEnd:wedged-close"],"status":"passed","teardownTimedOut":true,"workerStopped":true}`
	if got.String() != want {
		t.Fatalf("got  %s\nwant %s", got.String(), want)
	}
}
