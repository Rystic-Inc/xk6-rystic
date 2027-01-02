package rystic

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Rystic-Inc/xk6-rystic/sse"
	"go.k6.io/k6/js/modulestest"
)

type wireCall struct {
	Verb string
	Args string
}

// fakeBridge records each call and answers it from answer, or with a null result.
type fakeBridge struct {
	mu     sync.Mutex
	calls  []wireCall
	answer func(verb string) (int, string)
}

func (f *fakeBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	verb := strings.TrimPrefix(r.URL.Path, "/v1/")
	f.mu.Lock()
	f.calls = append(f.calls, wireCall{verb, string(raw)})
	f.mu.Unlock()
	status, body := 200, `{"result":null}`
	if f.answer != nil {
		status, body = f.answer(verb)
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func (f *fakeBridge) took() []wireCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]wireCall(nil), f.calls...)
}

// newVU is a VU with k6/x/rystic as the global `rystic`, its bridge at fb.
func newVU(t *testing.T, fb http.Handler, extra map[string]string) *modulestest.Runtime {
	t.Helper()
	env := map[string]string{}
	if fb != nil {
		srv := httptest.NewServer(fb)
		t.Cleanup(srv.Close)
		env["RYSTIC_BRIDGE"], env["RYSTIC_BRIDGE_TOKEN"] = srv.URL, "tok"
	}
	for k, v := range extra {
		env[k] = v
	}
	rt := modulestest.NewRuntime(t)
	rt.VU.InitEnvField.LookupEnv = lookupFrom(env)
	mod := new(RootModule).NewModuleInstance(rt.VU)
	if err := rt.VU.Runtime().Set("rystic", mod.Exports().Default); err != nil {
		t.Fatal(err)
	}
	return rt
}

func run(t *testing.T, rt *modulestest.Runtime, js string) string {
	t.Helper()
	v, err := rt.RunOnEventLoop(js)
	if err != nil {
		t.Fatalf("%s: %v", js, err)
	}
	return v.String()
}

// Every verb is one POST to /v1/<verb> whose body is its named arguments.
func TestEachVerbSendsItsDocumentedRequest(t *testing.T) {
	for _, tc := range []struct{ js, verb, args string }{
		{`rystic.reset()`, "reset", `{}`},
		{`rystic.snapshot("paid")`, "snapshot", `{"name":"paid"}`},
		{`rystic.restore("paid")`, "restore", `{"name":"paid"}`},
		{`rystic.arm("stripe", "fail", {endpoint: "POST /v1/refunds", refusal: {status: 502}})`, "arm",
			`{"simulator":"stripe","control":"fail","value":{"endpoint":"POST /v1/refunds","refusal":{"status":502}}}`},
		{`rystic.off("stripe", "fail")`, "off", `{"simulator":"stripe","control":"fail"}`},
		{`rystic.armed("stripe")`, "armed", `{"simulator":"stripe"}`},
		{`rystic.armed()`, "armed", `{"simulator":""}`},
		{`rystic.mark("stripe", "branch")`, "mark", `{"simulator":"stripe","name":"branch"}`},
		{`rystic.diff("stripe", "branch")`, "diff", `{"simulator":"stripe","since":"branch"}`},
		{`rystic.diff("stripe")`, "diff", `{"simulator":"stripe","since":""}`},
		{`rystic.calls("stripe", {tail: 5, writes: true})`, "calls", `{"simulator":"stripe","query":{"tail":5,"writes":true}}`},
		{`rystic.calls("stripe")`, "calls", `{"simulator":"stripe"}`},
		{`rystic.settle("stripe", {quiet_ms: 200})`, "settle", `{"simulator":"stripe","query":{"quiet_ms":200}}`},
		{`rystic.barrierWait("stripe", "hold-a", 5000)`, "barrierWait", `{"simulator":"stripe","name":"hold-a","timeout_ms":5000}`},
		{`rystic.barriers("stripe")`, "barriers", `{"simulator":"stripe"}`},
		{`rystic.clock("", {advance_seconds: 3600})`, "clock", `{"simulator":"","set":{"advance_seconds":3600}}`},
		{`rystic.deliver("stripe", {again: true})`, "deliver", `{"simulator":"stripe","ask":{"again":true}}`},
		{`rystic.received("hooks")`, "received", `{"name":"hooks"}`},
		{`rystic.sql("db", "SELECT body FROM notes")`, "sql", `{"service":"db","statement":"SELECT body FROM notes"}`},
		{`rystic.answer("hooks", [500, 200])`, "answer", `{"name":"hooks","statuses":[500,200]}`},
		{`rystic.answer("hooks", 503, {every: true, body: null})`, "answer", `{"name":"hooks","statuses":[503],"every":true}`},
		{`rystic.answer("cards", [202], {body: {ok: true}, path: "/card"})`, "answer", `{"name":"cards","statuses":[202],"body":{"ok":true},"path":"/card"}`},
		{`rystic.answer("cards", [200], {body: ""})`, "answer", `{"name":"cards","statuses":[200],"body":""}`},
		{`rystic.answer("hooks", [503], {headers: {"Retry-After": "30"}})`, "answer", `{"name":"hooks","statuses":[503],"headers":{"Retry-After":"30"}}`},
		{`rystic.registerTree({branch_points: [{name: "a", parent: null}], branches: [{path: "a › b", at: "a"}]})`, "registerTree",
			`{"branch_points":[{"name":"a","parent":null}],"branches":[{"at":"a","path":"a › b"}]}`},
		{`rystic.nextBranch()`, "nextBranch", `{}`},
		{`rystic.branchPointBegin("a")`, "branchPointBegin", `{"name":"a"}`},
		{`rystic.branchPointEnd("a", {ok: false, error: "boom", ms: 12})`, "branchPointEnd", `{"error":"boom","ms":12,"name":"a","ok":false}`},
		{`rystic.branchBegin("a › b")`, "branchBegin", `{"path":"a › b"}`},
		{`rystic.branchEnd("a › b", {status: "passed", ms: 3, steps: ["pay"]})`, "branchEnd", `{"ms":3,"path":"a › b","status":"passed","steps":["pay"]}`},
	} {
		fb := &fakeBridge{}
		run(t, newVU(t, fb, nil), tc.js)
		got := fb.took()
		if len(got) != 1 || got[0].Verb != tc.verb || got[0].Args != tc.args {
			t.Errorf("%s:\n got %+v\nwant [{%s %s}]", tc.js, got, tc.verb, tc.args)
		}
	}
}

// A result reaches the script as JSON.parse would build it: native arrays and
// objects in the bridge's key order.
func TestResultsArePlainJavaScriptValues(t *testing.T) {
	body := `{"result":{"since":"branch","added":[{"family":"checkout_session","key":"cs_1"}],"modified":[],"deleted":[],"counts":{"added":1}}}`
	fb := &fakeBridge{answer: func(string) (int, string) { return 200, body }}
	rt := newVU(t, fb, nil)
	got := run(t, rt, `const d = rystic.diff("stripe", "branch");
		[JSON.stringify(d), Array.isArray(d.added), d.added[0].family, Object.keys(d).join(","), {...d}.counts.added].join("|")`)
	want := `{"since":"branch","added":[{"family":"checkout_session","key":"cs_1"}],"modified":[],"deleted":[],"counts":{"added":1}}|true|checkout_session|since,added,modified,deleted,counts|1`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := run(t, newVU(t, &fakeBridge{}, nil), `String(rystic.reset())`); got != "null" {
		t.Errorf("a verb with no result returns %q, want null", got)
	}
}

func TestARefusalThrowsAnErrorTheScriptCanCatch(t *testing.T) {
	fb := &fakeBridge{answer: func(string) (int, string) { return 409, `{"error":"a call is held at barrier hold-a"}` }}
	got := run(t, newVU(t, fb, nil), `let m = "no throw"; try { rystic.arm("stripe", "barrier", {name: "hold-a"}) } catch (e) { m = e.message } m`)
	if got != "rystic.arm: a call is held at barrier hold-a (bridge answered 409)" {
		t.Errorf("got %q", got)
	}
}

func TestContextHelpersAskTheBridgeOnce(t *testing.T) {
	fb := &fakeBridge{answer: func(string) (int, string) {
		return 200, `{"result":{"copy":1,"apps":{"shop":"http://shop.copy1.internal:3000"},"browser_apps":{"shop":"https://shop.test"}}}`
	}}
	rt := newVU(t, fb, nil)
	got := run(t, rt, `[rystic.copyIndex(), rystic.apps().shop, rystic.browserApps().shop, rystic.copyIndex()].join("|")`)
	if got != "1|http://shop.copy1.internal:3000|https://shop.test|1" {
		t.Errorf("got %q", got)
	}
	if calls := fb.took(); len(calls) != 1 || calls[0].Verb != "context" {
		t.Errorf("bridge calls = %+v, want one context call", calls)
	}
}

func TestAContextTheBridgeRefusedIsAskedAgain(t *testing.T) {
	n := 0
	fb := &fakeBridge{answer: func(string) (int, string) {
		if n++; n == 1 {
			return 503, `{"error":"starting"}`
		}
		return 200, `{"result":{"copy":2,"apps":{},"browser_apps":{}}}`
	}}
	rt := newVU(t, fb, nil)
	if got := run(t, rt, `let m; try { rystic.copyIndex() } catch (e) { m = e.message } m`); !strings.Contains(got, "starting") {
		t.Errorf("first: %q", got)
	}
	if got := run(t, rt, `rystic.copyIndex()`); got != "2" {
		t.Errorf("second: %q", got)
	}
}

// A context answer missing the copy index or an app map is refused, never
// read as copy 0 or no apps.
func TestAMalformedContextIsRefused(t *testing.T) {
	for _, body := range []string{
		`{"result":{"apps":{},"browser_apps":{}}}`,
		`{"result":{"copy":"1","apps":{},"browser_apps":{}}}`,
		`{"result":{"copy":1,"browser_apps":{}}}`,
		`{"result":{"copy":1,"apps":[],"browser_apps":{}}}`,
		`{"result":{"copy":1,"apps":{}}}`,
		`{"result":null}`,
	} {
		fb := &fakeBridge{answer: func(string) (int, string) { return 200, body }}
		got := run(t, newVU(t, fb, nil), `let m = "no throw"; try { rystic.copyIndex() } catch (e) { m = e.message } m`)
		if !strings.HasPrefix(got, "rystic.context: the bridge answered no ") {
			t.Errorf("%s: got %q", body, got)
		}
	}
}

// Importing the module never fails; a verb run without a bridge says why.
func TestAVerbWithoutABridgeNamesTheRunner(t *testing.T) {
	got := run(t, newVU(t, nil, nil), `let m; try { rystic.nextBranch() } catch (e) { m = e.message } m`)
	if !strings.Contains(got, "RYSTIC_BRIDGE and RYSTIC_BRIDGE_TOKEN must be set") {
		t.Errorf("got %q", got)
	}
}

// barrierWait and settle ask the bridge to wait, so the wait is added to their
// deadline, settle's timeout_ms as a number, a string or a list of one as the
// runner serves it; any other verb keeps the plain one. (RYS-11054)
func TestWaitingVerbsGetTheirWaitOnTop(t *testing.T) {
	fb := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"state": "holding"}})
	})
	rt := newVU(t, fb, map[string]string{"RYSTIC_BRIDGE_TIMEOUT": "100ms"})
	if got := run(t, rt, `rystic.barrierWait("stripe", "hold-a", 2000).state`); got != "holding" {
		t.Errorf("barrierWait: %q", got)
	}
	for _, ms := range []string{`2000`, `"2000"`, `[2000]`} {
		if got := run(t, rt, `String(rystic.settle("stripe", {timeout_ms: `+ms+`}).state)`); got != "holding" {
			t.Errorf("settle with timeout_ms %s: %q", ms, got)
		}
	}
	got := run(t, rt, `let m; try { rystic.barriers("stripe") } catch (e) { m = e.message } m`)
	if !strings.Contains(got, "no answer from the bridge within 100ms") {
		t.Errorf("barriers: %q", got)
	}
}

// Past the deadline tree.js gives a body, on the clock Date.now reads, its
// verbs throw without reaching the bridge, so a body fenced off reads the
// deadline as passed too. tree.js's own verbs still go, and the deadline holds
// until tree.js lifts or replaces it.
func TestABodyPastItsDeadlineCannotReachTheBridge(t *testing.T) {
	fb := &fakeBridge{}
	rt := newVU(t, fb, nil)
	got := run(t, rt, `
const at = Date.now() + 20;
rystic.deadline(at);
rystic.mark("app", "in time");
let m = "";
for (let i = 0; i < 1e6 && m === ""; i++) {
  try { rystic.mark("app", "spin") } catch (e) { m = (Date.now() > at) + " " + e.message }
}
rystic.branchEnd("b", {status: "timedOut"});
try { rystic.mark("app", "after the end") } catch (e) { m += " | " + e.message }
rystic.deadline(1e300);
rystic.mark("app", "far off");
rystic.deadline(null);
rystic.mark("app", "lifted");
m`)
	fence := "rystic.mark: the body is past its deadline"
	if !strings.HasPrefix(got, "true "+fence) || !strings.Contains(got, " | "+fence) {
		t.Errorf("the fence: %q", got)
	}
	var verbs []string
	for _, c := range fb.took() {
		verbs = append(verbs, c.Verb+" "+c.Args)
	}
	joined := strings.Join(verbs, "\n")
	for _, want := range []string{`"in time"`, "branchEnd", `"far off"`, `"lifted"`} {
		if !strings.Contains(joined, want) {
			t.Errorf("the bridge never took %s:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, `"after the end"`) {
		t.Errorf("the bridge took a mark past the deadline:\n%s", joined)
	}
}

// A deadline is a number of epoch milliseconds, or null to lift it; any
// other argument throws and leaves the fence as it was.
func TestADeadlineRefusesWhatIsNotANumber(t *testing.T) {
	for _, arg := range []string{"", "undefined", `"soon"`, "NaN", "-1", "-Infinity", "true", "5n", "new Date(0)"} {
		fb := &fakeBridge{}
		rt := newVU(t, fb, nil)
		got := run(t, rt, `rystic.deadline(Date.now() - 1000);
let m = "no throw";
try { rystic.deadline(`+arg+`) } catch (e) { m = e.message }
try { rystic.mark("app", "late") } catch (e) { m += " | " + e.message }
m`)
		if !strings.HasPrefix(got, "rystic.deadline: takes a number of epoch milliseconds, or null | rystic.mark: the body is past its deadline") {
			t.Errorf("deadline(%s): %q", arg, got)
		}
		if calls := fb.took(); len(calls) > 0 {
			t.Errorf("deadline(%s): the bridge took %v", arg, calls)
		}
	}
}

// An answer the bridge could not carry as the receiver reads it throws
// before it reaches the bridge, naming what it takes; a whole number out of
// a status's range reaches it, for compose answer to refuse. (RYS-10819)
func TestAnswerRefusesWhatItCannotSend(t *testing.T) {
	for _, js := range []string{
		`rystic.answer("hooks", [])`,
		`rystic.answer("hooks")`,
		`rystic.answer("hooks", ["500"])`,
		`rystic.answer("hooks", 500.5)`,
		`rystic.answer("hooks", 1e300)`,
		`rystic.answer("hooks", [500], {bodyJson: "{}"})`,
		`rystic.answer("hooks", [500], {path: 7})`,
		`rystic.answer("hooks", [500], {every: "yes"})`,
		`rystic.answer("hooks", [503], {headers: {"Retry-After": 30}})`,
		`rystic.answer("hooks", [503], {headers: "Retry-After: 30"})`,
		`rystic.answer("hooks", [503], {headers: [["Retry-After", "30"]]})`,
	} {
		fb := &fakeBridge{}
		got := run(t, newVU(t, fb, nil), `let m = "no throw"; try { `+js+` } catch (e) { m = e.message } m`)
		if !strings.HasPrefix(got, "rystic.answer: ") || len(fb.took()) > 0 {
			t.Errorf("%s threw %q and sent %+v; want a refusal that reaches no bridge", js, got, fb.took())
		}
	}
	fb := &fakeBridge{}
	run(t, newVU(t, fb, nil), `try { rystic.answer("hooks", Math.pow(10, 7)) } catch (e) {}`)
	if calls := fb.took(); len(calls) != 1 || !strings.Contains(calls[0].Args, `"statuses":[10000000]`) {
		t.Errorf("answer(1e7) sent %+v; want the whole number, for compose answer to refuse", calls)
	}
}

// Each world read (diff, calls, received, barrierWait, barriers) is logged
// as the very value the script got, for tree.js's audit trace; takeReads
// hands them over once, and a verb that reads no world logs nothing.
// (RYS-10570, RYS-11015)
func TestWorldReadsAreLoggedForTreeJS(t *testing.T) {
	fb := &fakeBridge{answer: func(verb string) (int, string) {
		switch verb {
		case "diff":
			return 200, `{"result":{"added":[{"key":"cs_1"}]}}`
		case "calls":
			return 200, `{"result":{"calls":[]}}`
		case "received":
			return 200, `{"result":[{"method":"POST","path":"/hook","status":200}]}`
		case "barrierWait":
			return 200, `{"result":{"name":"hold-a","state":"holding"}}`
		case "barriers":
			return 200, `{"result":{"barriers":[{"name":"hold-a","state":"holding"}]}}`
		case "sql":
			return 200, `{"result":[{"body":"gift wrap"}]}`
		case "reset", "answer":
			return 200, `{"result":null}`
		}
		return 400, `{"error":"refused"}`
	}}
	rt := newVU(t, fb, nil)
	got := run(t, rt, `rystic.diff("stripe", "before");
		const kept = rystic.takeReads().length;
		const d = rystic.diff("stripe", "branch");
		rystic.reset();
		rystic.answer("hooks", [500]);
		const c = rystic.calls("stripe");
		const r = rystic.received("hooks");
		const w = rystic.barrierWait("stripe", "hold-a", 2000);
		const b = rystic.barriers("stripe");
		const s = rystic.sql("db", "SELECT body FROM notes");
		try { rystic.armed("stripe"); } catch (e) {}
		const reads = rystic.takeReads();
		[kept, reads.map((x) => x.source).join(","), reads[0].value === d, reads[1].value === c, reads[2].value === r,
		 reads[3].value === w, reads[4].value === b, reads[5].value === s, rystic.takeReads().length].join("|")`)
	if want := "0|rystic.diff,rystic.calls,rystic.received,rystic.barrierWait,rystic.barriers,rystic.sql|true|true|true|true|true|true|0"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// receivedBridge answers each received call with the next of lists, the last
// one standing, and any other verb with null.
func receivedBridge(lists ...string) *fakeBridge {
	n := 0
	return &fakeBridge{answer: func(verb string) (int, string) {
		if verb != "received" {
			return 200, `{"result":null}`
		}
		i := min(n, len(lists)-1)
		n++
		if strings.HasPrefix(lists[i], "!") {
			return 502, `{"error":"` + lists[i][1:] + `"}`
		}
		return 200, `{"result":` + lists[i] + `}`
	}}
}

func pollFast(t *testing.T) {
	was := pollInterval
	pollInterval = 5 * time.Millisecond
	t.Cleanup(func() { pollInterval = was })
}

// With a wait, received asks the receiver again until its list holds a
// request until accepts, and only the list it returns is a read tree.js
// gets. (RYS-10925)
func TestReceivedWaitsUntilTheReceiverHoldsIt(t *testing.T) {
	pollFast(t)
	up := `{"method":"POST","path":"/","body":"{\"status\":\"up\"}","status":200}`
	down := `{"method":"POST","path":"/","body":"{\"status\":\"down\"}","status":200}`
	fb := receivedBridge(`[]`, `[`+up+`]`, `[`+up+`,`+down+`]`)
	rt := newVU(t, fb, nil)
	got := run(t, rt, `rystic.takeReads();
		const r = rystic.received("hooks", {timeoutMs: 5000, until: (q) => JSON.parse(q.body).status === "down"});
		const reads = rystic.takeReads();
		[r.length, reads.length === 1 && reads[0].source === "rystic.received" && reads[0].value === r].join("|")`)
	calls := fb.took()
	if got != "2|true" || len(calls) != 3 {
		t.Errorf("got %q after %d calls, want 2|true after 3", got, len(calls))
	}
	for _, c := range calls {
		if c.Verb != "received" || c.Args != `{"name":"hooks"}` {
			t.Errorf("sent %+v, want received {\"name\":\"hooks\"}", c)
		}
	}
}

// until gets each request's index too, so a journey can wait past the
// requests its branch point left. (RYS-10925)
func TestReceivedUntilGetsEachRequestsIndex(t *testing.T) {
	pollFast(t)
	down := `{"method":"POST","path":"/","body":"down","status":200}`
	fb := receivedBridge(`[`+down+`]`, `[`+down+`]`, `[`+down+`,`+down+`]`)
	got := run(t, newVU(t, fb, nil), `const before = rystic.received("hooks").length;
		rystic.received("hooks", {timeoutMs: 5000, until: (r, i) => i >= before && r.body === "down"}).length`)
	if calls := fb.took(); got != "2" || len(calls) != 3 {
		t.Errorf("got %q after %d calls, want 2 after 3", got, len(calls))
	}
}

// A waiting received throws past timeoutMs, saying what the receiver took,
// and on what until throws, a promise until answers, a refusal or an answer
// that is no list; it files no read when it throws. (RYS-10925)
func TestAWaitingReceivedThrowsWhenItCannotEnd(t *testing.T) {
	pollFast(t)
	one := `[{"method":"POST","path":"/","body":"x","status":200}]`
	for _, tc := range []struct {
		lists []string
		until string
		want  string
		late  bool
	}{
		{[]string{one}, `(r) => r.body === "y"`, `rystic.received: none of the 1 requests the receiver took under "hooks" within 60ms is one until accepts`, true},
		{[]string{one}, `(r) => { throw new TypeError("bad " + r.body) }`, `TypeError: bad x`, false},
		{[]string{one}, `async (r) => r.body === "y"`, `rystic.received: until answered [object Promise], not true or false`, false},
		{[]string{one}, `(r) => r.body`, `rystic.received: until answered x, not true or false`, false},
		{[]string{one}, `(r) => undefined`, `rystic.received: until answered undefined, not true or false`, false},
		{[]string{`[]`, `!the copy is gone`}, `(r) => true`, `rystic.received: the copy is gone`, false},
		{[]string{`{"method":"POST"}`}, `(r) => true`, `rystic.received: the bridge answered no list`, false},
	} {
		fb := receivedBridge(tc.lists...)
		rt := newVU(t, fb, nil)
		began := time.Now()
		got := run(t, rt, `rystic.takeReads(); let m = "no throw";
			try { rystic.received("hooks", {timeoutMs: 60, until: `+tc.until+`}) } catch (e) { m = String(e) }
			m + "|" + rystic.takeReads().length`)
		if !strings.Contains(got, tc.want) || !strings.HasSuffix(got, "|0") {
			t.Errorf("until %s threw %q, want %q and no read", tc.until, got, tc.want)
		}
		if tc.late && time.Since(began) < 60*time.Millisecond {
			t.Errorf("until %s threw after %v, before its timeoutMs", tc.until, time.Since(began))
		}
	}
}

// A wait received cannot keep throws before it reaches the bridge, naming
// what it takes. (RYS-10925)
func TestReceivedRefusesAWaitItCannotKeep(t *testing.T) {
	for _, js := range []string{
		`rystic.received("hooks", {until: (r) => true})`,
		`rystic.received("hooks", {timeoutMs: 0, until: (r) => true})`,
		`rystic.received("hooks", {timeoutMs: true, until: (r) => true})`,
		`rystic.received("hooks", {timeoutMs: "5000", until: (r) => true})`,
		`rystic.received("hooks", {timeoutMs: Infinity, until: (r) => true})`,
		`rystic.received("hooks", {timeoutMs: 1e15, until: (r) => true})`,
		`rystic.received("hooks", {timeoutMs: 1e15 + 0.5, until: (r) => true})`,
		`rystic.received("hooks", {timeoutMs: 1000})`,
		`rystic.received("hooks", {timeoutMs: 1000, until: undefined})`,
		`rystic.received("hooks", {timeoutMs: 1000, until: "down"})`,
		`rystic.received("hooks", {timeoutMs: 1000, until: (r) => true, count: 1})`,
		`rystic.received("hooks", null)`,
		`rystic.received("hooks", 5000)`,
	} {
		fb := &fakeBridge{}
		got := run(t, newVU(t, fb, nil), `let m = "no throw"; try { `+js+` } catch (e) { m = e.message } m`)
		if !strings.HasPrefix(got, "rystic.received: ") || len(fb.took()) > 0 {
			t.Errorf("%s threw %q and sent %+v; want a refusal that reaches no bridge", js, got, fb.took())
		}
	}
}

// A waiting received cannot accept a bridge answer after its own deadline.
func TestReceivedRejectsAnAnswerAfterItsWait(t *testing.T) {
	fb := &fakeBridge{answer: func(string) (int, string) {
		time.Sleep(100 * time.Millisecond)
		return 200, `{"result":[{"method":"POST","path":"/","body":"down","status":200}]}`
	}}
	rt := newVU(t, fb, nil)
	got := run(t, rt, `rystic.takeReads(); let result = "accepted";
  try { rystic.received("hooks", {timeoutMs: 20, until: () => true}); }
  catch (e) { result = String(e).includes("within 20ms") ? "refused" : String(e); }
  result + "|" + rystic.takeReads().length`)
	if got != "refused|0" {
		t.Fatalf("late answer: %s, want refusal and no read", got)
	}
}

// sqlBridge answers each sql call with the next of lists, the last one
// standing, and any other verb with null.
func sqlBridge(lists ...string) *fakeBridge {
	n := 0
	return &fakeBridge{answer: func(verb string) (int, string) {
		if verb != "sql" {
			return 200, `{"result":null}`
		}
		i := min(n, len(lists)-1)
		n++
		if strings.HasPrefix(lists[i], "!") {
			return 502, `{"error":"` + lists[i][1:] + `"}`
		}
		return 200, `{"result":` + lists[i] + `}`
	}}
}

// With a wait, sql runs the statement again, intervalMs apart, until it
// returns a row, or one until accepts, given each row and its index; only
// the rows it returns are a read tree.js gets. (RYS-11429)
func TestSQLPollsUntilARowIsThere(t *testing.T) {
	pollFast(t)
	for _, tc := range []struct {
		lists []string
		wait  string
		want  string
		calls int
	}{
		{[]string{`[]`, `[]`, `[{"body":"x"}]`}, `{tries: 5}`, "1|true", 3},
		{[]string{`[{"body":"x"}]`, `[{"body":"x"},{"body":"y"}]`}, `{tries: 5, intervalMs: 1, until: (r, i) => i >= 1 && r.body === "y"}`, "2|true", 2},
		{[]string{`[{"body":"x"}]`}, `{tries: 1}`, "1|true", 1},
	} {
		fb := sqlBridge(tc.lists...)
		rt := newVU(t, fb, nil)
		got := run(t, rt, `rystic.takeReads();
			const rows = rystic.sql("db", "SELECT body FROM notes", `+tc.wait+`);
			const reads = rystic.takeReads();
			[rows.length, reads.length === 1 && reads[0].source === "rystic.sql" && reads[0].value === rows].join("|")`)
		calls := fb.took()
		if got != tc.want || len(calls) != tc.calls {
			t.Errorf("%s: got %q after %d calls, want %s after %d", tc.wait, got, len(calls), tc.want, tc.calls)
		}
		for _, c := range calls {
			if c.Verb != "sql" || c.Args != `{"service":"db","statement":"SELECT body FROM notes"}` {
				t.Errorf("sent %+v, want the same sql each try", c)
			}
		}
	}
}

// A polling sql throws after its last try, saying what that try returned,
// and on what until throws, an answer until gives that is not true or
// false, a refusal or an answer that is no list; it files no read when it
// throws, and waits intervalMs between tries. (RYS-11429)
func TestAPollingSQLThrowsWhenItCannotEnd(t *testing.T) {
	one := `[{"body":"x"}]`
	for _, tc := range []struct {
		lists []string
		wait  string
		want  string
		calls int
	}{
		{[]string{`[]`}, `{tries: 3, intervalMs: 30}`, `rystic.sql: the statement returned no row in 3 tries`, 3},
		{[]string{one}, `{tries: 2, intervalMs: 30, until: (r) => r.body === "y"}`, `rystic.sql: none of the 1 rows the statement returned on the last of 2 tries is one until accepts`, 2},
		{[]string{one}, `{tries: 3, until: (r) => { throw new TypeError("bad " + r.body) }}`, `TypeError: bad x`, 1},
		{[]string{one}, `{tries: 3, until: async (r) => r.body === "y"}`, `rystic.sql: until answered [object Promise], not true or false`, 1},
		{[]string{`[]`, `!relation notes does not exist`}, `{tries: 3, intervalMs: 1}`, `rystic.sql: relation notes does not exist`, 2},
		{[]string{`{"body":"x"}`}, `{tries: 3}`, `rystic.sql: the bridge answered no list`, 1},
	} {
		fb := sqlBridge(tc.lists...)
		rt := newVU(t, fb, nil)
		began := time.Now()
		got := run(t, rt, `rystic.takeReads(); let m = "no throw";
			try { rystic.sql("db", "SELECT body FROM notes", `+tc.wait+`) } catch (e) { m = String(e) }
			m + "|" + rystic.takeReads().length`)
		if !strings.Contains(got, tc.want) || !strings.HasSuffix(got, "|0") || len(fb.took()) != tc.calls {
			t.Errorf("%s threw %q after %d calls, want %q and no read after %d", tc.wait, got, len(fb.took()), tc.want, tc.calls)
		}
		if tc.calls == 3 && strings.Contains(tc.wait, "intervalMs: 30") && time.Since(began) < 60*time.Millisecond {
			t.Errorf("%s threw after %v, before two intervals", tc.wait, time.Since(began))
		}
	}
}

// A wait sql cannot keep throws before it reaches the bridge, naming what
// it takes. (RYS-11429)
func TestSQLRefusesAWaitItCannotKeep(t *testing.T) {
	for _, js := range []string{
		`rystic.sql("db", "SELECT 1", {})`,
		`rystic.sql("db", "SELECT 1", {intervalMs: 500})`,
		`rystic.sql("db", "SELECT 1", {tries: 0})`,
		`rystic.sql("db", "SELECT 1", {tries: 2.5})`,
		`rystic.sql("db", "SELECT 1", {tries: "3"})`,
		`rystic.sql("db", "SELECT 1", {tries: Infinity})`,
		`rystic.sql("db", "SELECT 1", {tries: 3, intervalMs: -1})`,
		`rystic.sql("db", "SELECT 1", {tries: 3, intervalMs: "500"})`,
		`rystic.sql("db", "SELECT 1", {tries: 3, intervalMs: 1e15})`,
		`rystic.sql("db", "SELECT 1", {tries: 3, until: "x"})`,
		`rystic.sql("db", "SELECT 1", {tries: 3, timeoutMs: 1000})`,
		`rystic.sql("db", "SELECT 1", null)`,
		`rystic.sql("db", "SELECT 1", 3)`,
	} {
		fb := &fakeBridge{}
		got := run(t, newVU(t, fb, nil), `let m = "no throw"; try { `+js+` } catch (e) { m = e.message } m`)
		if !strings.HasPrefix(got, "rystic.sql: ") || len(fb.took()) > 0 {
			t.Errorf("%s threw %q and sent %+v; want a refusal that reaches no bridge", js, got, fb.took())
		}
	}
}

// stopApp, startApp and appLog each send one call naming the app's
// service; startApp's env sets a name or, given null, unsets it, and the
// log appLog returns is a read tree.js gets. (RYS-11813)
func TestAppVerbsReachTheBridge(t *testing.T) {
	fb := &fakeBridge{answer: func(verb string) (int, string) {
		if verb == "appLog" {
			return 200, `{"result":"POST /webhooks 401\n"}`
		}
		if verb == "scaleApp" {
			return 200, `{"result":["http://127.0.0.1:19001","http://127.0.0.1:19002"]}`
		}
		return 200, `{"result":null}`
	}}
	rt := newVU(t, fb, nil)
	got := run(t, rt, `rystic.takeReads();
		rystic.stopApp("site");
		rystic.startApp("site", {env: {SECRET: null, MODE: "dark"}});
		rystic.startApp("site");
		const urls = rystic.scaleApp("site", 2);
		const log = rystic.appLog("site", {sinceMs: 1700000000000});
		rystic.appLog("site");
		const reads = rystic.takeReads();
		[log, urls.join(","), reads.length, reads[0].source, reads[0].value === log].join("|")`)
	if want := "POST /webhooks 401\n|http://127.0.0.1:19001,http://127.0.0.1:19002|2|rystic.appLog|true"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	want := []wireCall{
		{"stopApp", `{"service":"site"}`},
		{"startApp", `{"service":"site","env":{"MODE":"dark","SECRET":null}}`},
		{"startApp", `{"service":"site"}`},
		{"scaleApp", `{"service":"site","replicas":2}`},
		{"appLog", `{"service":"site","since_ms":1700000000000}`},
		{"appLog", `{"service":"site"}`},
	}
	calls := fb.took()
	if len(calls) != len(want) {
		t.Fatalf("sent %+v, want %+v", calls, want)
	}
	for i, c := range calls {
		if c.Verb != want[i].Verb || c.Args != want[i].Args {
			t.Errorf("call %d sent %+v, want %+v", i, c, want[i])
		}
	}
}

// An option an app verb cannot send throws before it reaches the bridge.
// (RYS-11813)
func TestAppVerbsRefuseOptionsTheyCannotSend(t *testing.T) {
	for _, js := range []string{
		`rystic.startApp("site", {env: {MODE: 3}})`,
		`rystic.startApp("site", {env: "MODE=dark"})`,
		`rystic.startApp("site", {unset: ["MODE"]})`,
		`rystic.appLog("site", {sinceMs: -1})`,
		`rystic.appLog("site", {sinceMs: 1.5})`,
		`rystic.appLog("site", {sinceMs: "now"})`,
		`rystic.appLog("site", {since: 0})`,
		`rystic.scaleApp("site", 0)`,
		`rystic.scaleApp("site", -1)`,
		`rystic.scaleApp("site", 1.5)`,
		`rystic.scaleApp("site", "2")`,
	} {
		fb := &fakeBridge{answer: func(string) (int, string) { return 200, `{"result":null}` }}
		rt := newVU(t, fb, nil)
		if _, err := rt.RunOnEventLoop(js); err == nil || len(fb.took()) != 0 {
			t.Errorf("%s: err %v after %d calls, want a throw before any", js, err, len(fb.took()))
		}
	}
}

func TestEvidenceActionOnlyOnCapturedReads(t *testing.T) {
	actions := make(chan string, 3)
	rt := newVU(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actions <- r.Header.Get("X-Rystic-Action")
		io.WriteString(w, `{"result":[]}`)
	}), nil)
	_, err := rt.VU.Runtime().RunString(`rystic.sql("db","SELECT 1");rystic.evidenceAction(2);rystic.sql("db","SELECT 1");rystic.evidenceAction(0);rystic.sql("db","SELECT 1")`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"", "2", ""} {
		if got := <-actions; got != want {
			t.Errorf("%q want %q", got, want)
		}
	}
}

func TestBranchStreamReportIsNative(t *testing.T) {
	fb := &fakeBridge{answer: func(verb string) (int, string) {
		if verb == "branchBegin" {
			return 200, `{"result":{"stream_window":"private-canary","capture":true}}`
		}
		return 200, `{"result":null}`
	}}
	rt := newVU(t, fb, nil)
	mod := new(sse.RootModule).NewModuleInstance(rt.VU)
	if err := rt.VU.Runtime().Set("sse", mod.Exports().Default); err != nil {
		t.Fatal(err)
	}
	got := run(t, rt, `const b=rystic.branchBegin("one",sse);rystic.branchEnd("one",{streams:"fake"});JSON.stringify(b)`)
	if strings.Contains(got, "private-canary") {
		t.Error("window escaped")
	}
	var report struct{ Streams struct{ Window string } }
	if err := json.Unmarshal([]byte(fb.took()[1].Args), &report); err != nil || report.Streams.Window != "private-canary" {
		t.Fatal("report not bound to the native window")
	}
}

func TestActorVerbs(t *testing.T) {
	fb := &fakeBridge{answer: func(verb string) (int, string) {
		switch verb {
		case "session":
			return 200, `{"result":"tok_alice"}`
		case "checkout":
			return 200, `{"result":"http://app.test/done"}`
		case "portal":
			return 200, `{"result":"http://app.test/billing"}`
		case "inbox":
			return 200, `{"result":[{"id":"em_1","subject":"Welcome"}]}`
		default:
			return 404, `{"error":"unexpected verb"}`
		}
	}}
	rt := newVU(t, fb, nil)
	got := run(t, rt, `
		rystic.takeReads();
		const tok = rystic.session('clerk', 'alice@example.com', { signUp: true, emailedCode: true });
		const co = rystic.checkout('stripe', 'cs_123', 'alice@example.com');
		const po = rystic.portal('stripe', 'http://billing/1', 'cancel');
		const msgs = rystic.inbox('resend', 'alice@example.com');
		const reads = rystic.takeReads();
		[tok, co, po, msgs.length, msgs[0].subject, reads.map((r) => r.source).join(','), typeof rystic.stampOf(msgs)].join('|')
	`)
	want := "tok_alice|http://app.test/done|http://app.test/billing|1|Welcome|rystic.session,rystic.checkout,rystic.portal,rystic.inbox|string"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	took := fb.took()
	if len(took) != 4 || took[0].Verb != "session" || !strings.Contains(took[0].Args, `"sign_up":true`) || !strings.Contains(took[0].Args, `"emailed_code":true`) {
		t.Fatalf("unexpected bridge calls: %+v", took)
	}
}
