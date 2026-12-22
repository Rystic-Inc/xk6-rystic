package k6test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// runTree runs a journey as the runner does: a dry run that registers its
// tree, then workers until the queue is empty, a new worker after each one
// that stopped early. It returns how many workers ran.
func runTree(t *testing.T, r *runner, bridge, script string, prepend ...string) int {
	t.Helper()
	r.k6(t, bridge, script, "RYSTIC_LIST_ONLY=1")
	if r.tree == nil {
		t.Fatalf("the dry run of %s registered no tree", script)
	}
	r.mu.Lock()
	r.queue = append(prepend, r.queue...)
	r.mu.Unlock()
	workers := 0
	for {
		r.mu.Lock()
		left := len(r.queue)
		r.mu.Unlock()
		if left == 0 {
			return workers
		}
		if workers++; workers > 5 {
			t.Fatalf("%d branches still queued after 5 workers", left)
		}
		r.k6(t, bridge, script)
	}
}

func (r *runner) verdict(t *testing.T, path string) map[string]any {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.ledger[path]
	if !ok {
		t.Fatalf("no verdict for %q; the ledger has %v", path, jsonOf(t, r.ledger))
	}
	return v
}

func TestTheDryRunRegistersTheTreeAndRunsNoBody(t *testing.T) {
	a := newApp(t)
	r, bridge := newRunner(t, a)
	r.k6(t, bridge, "tree.spec.ts", "RYSTIC_LIST_ONLY=1")
	want := `{"branch_points":[{"name":"signed-in","parent":null},{"name":"cart-full","parent":"signed-in"},` +
		`{"name":"checkout-open","parent":"cart-full"},{"name":"broken-prefix","parent":"signed-in"}],` +
		`"branches":[{"at":null,"path":"home","timeout_ms":null},` +
		`{"at":"signed-in","path":"signed-in › profile","timeout_ms":null},` +
		`{"at":"cart-full","path":"signed-in › cart-full › remove item","timeout_ms":null},` +
		`{"at":"checkout-open","path":"signed-in › cart-full › checkout-open › pay","timeout_ms":null},` +
		`{"at":"signed-in","path":"signed-in › halts at the first failed expect","timeout_ms":null},` +
		`{"at":"checkout-open","path":"signed-in › cart-full › checkout-open › leaves a page open and fails","timeout_ms":null},` +
		`{"at":"signed-in","path":"signed-in › hangs","timeout_ms":1500},` +
		`{"at":"broken-prefix","path":"signed-in › broken-prefix › never runs","timeout_ms":null}]}`
	if got := jsonOf(t, r.tree); got != want {
		t.Errorf("registered tree:\n got %s\nwant %s", got, want)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.calls) != 1 || r.calls[0].Verb != "registerTree" {
		t.Errorf("a dry run makes one call, registerTree; it made %v", jsonOf(t, r.calls))
	}
}

// A dry run registers a branch's NOT POSSIBLE declaration with its tree,
// and refuses one with no reason before registering anything. (RYS-11711)
func TestTheDryRunRegistersADeclaration(t *testing.T) {
	a := newApp(t)
	r, bridge := newRunner(t, a)
	r.k6(t, bridge, "declared.spec.ts", "RYSTIC_LIST_ONLY=1")
	want := `{"branch_points":[],"branches":[{"at":null,"path":"runs","timeout_ms":null},` +
		`{"at":null,"not_possible":{"lacks":"a Google OIDC signing key","why":"the app verifies each push against Google's keys"},"path":"push","timeout_ms":null}]}`
	if got := jsonOf(t, r.tree); got != want {
		t.Errorf("registered tree:\n got %s\nwant %s", got, want)
	}

	r, bridge = newRunner(t, a)
	r.stop = 107
	out := r.k6(t, bridge, "undeclared.spec.ts", "RYSTIC_LIST_ONLY=1")
	if !strings.Contains(out, "branch push: notPossible.why must be a non-empty string") {
		t.Errorf("the dry run did not refuse a declaration with no reason:\n%s", out)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tree != nil {
		t.Errorf("a refused declaration registered %s", jsonOf(t, r.tree))
	}
}

func TestATreeRunsTheBranchesTheQueueGives(t *testing.T) {
	a := newApp(t)
	r, bridge := newRunner(t, a)
	r.stop = 108
	workers := runTree(t, r, bridge, "tree.spec.ts", "ghost")
	if workers != 2 {
		t.Errorf("%d workers ran; want 2: the timed-out branch stops the first", workers)
	}
	r.mu.Lock()
	exits := jsonOf(t, r.exits)
	r.mu.Unlock()
	if exits != "[0,108,0]" {
		t.Errorf("exit codes %s, want the dry run's 0, the timed-out worker's abort and 0", exits)
	}

	for path, want := range map[string]string{
		"ghost":               "failed",
		"home":                "passed",
		"signed-in › profile": "passed",
		"signed-in › cart-full › remove item":                                  "passed",
		"signed-in › cart-full › checkout-open › pay":                          "passed",
		"signed-in › halts at the first failed expect":                         "failed",
		"signed-in › cart-full › checkout-open › leaves a page open and fails": "failed",
		"signed-in › hangs":                      "timedOut",
		"signed-in › broken-prefix › never runs": "failed",
	} {
		if v := r.verdict(t, path); v["status"] != want {
			t.Errorf("%s: %s, want %s: %v", path, v["status"], want, jsonOf(t, v))
		}
	}

	if e := str(r.verdict(t, "ghost"), "error"); !strings.Contains(e, "branch ghost is not declared in this script") {
		t.Errorf("ghost: %q", e)
	}
	halt := r.verdict(t, "signed-in › halts at the first failed expect")
	if str(halt, "error") != "status: expected 200 to be 201" || jsonOf(t, halt["steps"]) != `["step 1"]` || !strings.Contains(str(halt, "stack"), "tree.spec.ts:") {
		t.Errorf("the failed expect: %v", jsonOf(t, halt))
	}
	if e := str(r.verdict(t, "signed-in › hangs"), "error"); e != "branch signed-in › hangs: no result within 1500ms" {
		t.Errorf("hangs: %q", e)
	}
	if e := str(r.verdict(t, "signed-in › broken-prefix › never runs"), "error"); e != "branch point broken-prefix failed: the seed has no products" {
		t.Errorf("after the broken prefix: %q", e)
	}
	if got := jsonOf(t, r.verdict(t, "signed-in › cart-full › checkout-open › pay")["steps"]); got != `["open checkout","pay"]` {
		t.Errorf("pay steps: %s", got)
	}

	// Each prefix ran once across both workers: the second asked the runner,
	// which had its snapshot. Nothing after a failure ran.
	marks := r.marks()
	for _, m := range []string{"prefix:signed-in", "prefix:cart-full", "prefix:checkout-open", "prefix:broken-prefix"} {
		if n := countOf(marks, m); n != 1 {
			t.Errorf("%s ran %d times; marks %v", m, n, marks)
		}
	}
	for _, m := range []string{"body:step-2", "body:after-broken-prefix"} {
		if slices.Contains(marks, m) {
			t.Errorf("%s ran", m)
		}
	}

	// Each branch asks for its prefixes root first, its whole chain each time:
	// the runner, not the worker, knows which are built.
	var begins []string
	for _, a := range r.verbs("branchPointBegin") {
		begins = append(begins, str(a, "name"))
	}
	wantBegins := "signed-in | signed-in,cart-full | signed-in,cart-full,checkout-open | signed-in | " +
		"signed-in,cart-full,checkout-open | signed-in | signed-in,broken-prefix"
	if got := strings.Join(begins, ","); got != strings.ReplaceAll(wantBegins, " | ", ",") {
		t.Errorf("branch points asked:\n got %s\nwant %s", got, wantBegins)
	}
	var broken map[string]any
	for _, e := range r.verbs("branchPointEnd") {
		if str(e, "name") == "broken-prefix" {
			broken = e
		}
	}
	if broken["ok"] != false || str(broken, "error") != "the seed has no products" {
		t.Errorf("broken-prefix's end: %v", jsonOf(t, broken))
	}

	// Every branch closed the browser contexts it opened before it reported,
	// whether it passed, failed or timed out.
	r.mu.Lock()
	defer r.mu.Unlock()
	for path, open := range r.openAtEnd {
		if open != 0 {
			t.Errorf("%s: %d pages still open when it reported", path, open)
		}
	}
}

func countOf(xs []string, x string) int {
	n := 0
	for _, y := range xs {
		if y == x {
			n++
		}
	}
	return n
}

// One VU holds a call at a barrier, reads an event stream and drives a
// browser, alone and all at once, without any of them blocking the others.
func TestOneVUHoldsABarrierReadsAStreamAndDrivesABrowser(t *testing.T) {
	a := newApp(t)
	r, bridge := newRunner(t, a)
	runTree(t, r, bridge, "async.spec.ts")
	for _, path := range []string{"barrier race", "sse while the VU is blocked", "sse during a browser step", "barrier, stream and browser together"} {
		if v := r.verdict(t, path); v["status"] != "passed" {
			t.Errorf("%s: %v", path, jsonOf(t, v))
		}
	}
}

// A journey calls the methods of the request and response a page waited
// for, which k6 hands over as its own Go objects, and each call files its
// read like any other browser object's; a property it deletes from a page
// is gone. (RYS-11503)
func TestAJourneyReadsTheRequestAndResponseAPageWaitedFor(t *testing.T) {
	a := newApp(t)
	r, bridge := newRunner(t, a)
	runTree(t, r, bridge, "requests.spec.ts")
	if v := r.verdict(t, "a property the journey deleted from a page"); v["status"] != "passed" {
		t.Errorf("a property the journey deleted from a page: %v", jsonOf(t, v))
	}
	for path, want := range map[string][]string{
		"a request the page sent":  {"dom.method", "dom.url"},
		"a response the page took": {"dom.status", "dom.method"},
	} {
		v := r.verdict(t, path)
		if v["status"] != "passed" {
			t.Errorf("%s: %v", path, jsonOf(t, v))
			continue
		}
		var got []string
		trace, _ := v["trace"].(map[string]any)
		assertions, _ := trace["assertions"].([]any)
		for _, x := range assertions {
			subject, _ := x.(map[string]any)["subject"].(map[string]any)
			sources, _ := subject["sources"].([]any)
			got = append(got, fmt.Sprint(sources...))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: its expects read %q, want %q", path, got, want)
		}
	}
}

// A queue answer without a branch path is the runner's fault, never an empty
// queue: the worker stops, saying what it was given, and runs nothing.
func TestAWorkerRefusesABranchWithoutAPath(t *testing.T) {
	a := newApp(t)
	r, bridge := newRunner(t, a)
	r.mu.Lock()
	r.answers = map[string]any{"nextBranch": map[string]any{"branch": "home"}}
	r.stop = 110
	r.mu.Unlock()
	out := r.k6(t, bridge, "tree.spec.ts")
	if !strings.Contains(out, `rystic.nextBranch answered {\"branch\":\"home\"}, not { path: a non-empty string } or null`) {
		t.Errorf("the worker did not name the answer it refused:\n%s", out)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if exits := jsonOf(t, r.exits); exits != "[110]" {
		t.Errorf("exit codes %s, want k6's failed-test code, 110", exits)
	}
	for _, c := range r.calls {
		if c.Verb != "nextBranch" {
			t.Errorf("the worker went on to %s after a branch without a path", c.Verb)
		}
	}
}

// A worker stops for a body past its deadline even when the runner refuses
// its end report: it never goes on to the next branch while the body runs.
func TestARefusedEndReportStillStopsATimedOutWorker(t *testing.T) {
	for _, tc := range []struct {
		refused string
		queue   []string
		answers map[string]any
	}{
		{"branchPointEnd", []string{"slow prefix › leaf", "next"}, map[string]any{"branchPointBegin": map[string]any{"run": true, "timeout_ms": 500}}},
		{"branchEnd", []string{"outlives", "next"}, map[string]any{"branchBegin": map[string]any{"timeout_ms": 500}}},
	} {
		t.Run(tc.refused, func(t *testing.T) {
			a := newApp(t)
			r, bridge := newRunner(t, a)
			r.mu.Lock()
			r.answers = tc.answers
			r.answers[tc.refused] = refusal("the runner is down")
			r.queue = tc.queue
			r.stop = 108
			r.mu.Unlock()
			out := r.k6(t, bridge, "stops.spec.ts")
			if tc.refused == "branchPointEnd" {
				if v := r.verdict(t, "slow prefix › leaf"); v["status"] != "timedOut" {
					t.Errorf("the leaf's verdict %v, want timedOut", jsonOf(t, v))
				}
			}
			if marks := r.marks(); len(marks) > 0 {
				t.Errorf("marks %v after the worker stopped\n%s", marks, out)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			if exits := jsonOf(t, r.exits); exits != "[108]" {
				t.Errorf("exit codes %s, want the timed-out worker's abort, 108\n%s", exits, out)
			}
		})
	}
}

// A body past its deadline never reaches the runner again, even when it wakes
// while the worker closes its pages, in the deadline's own millisecond too.
// Each run of the second body is a fresh race at that millisecond.
func TestATimedOutBodyDoesNotReachTheRunnerDuringCleanup(t *testing.T) {
	for _, tc := range []struct {
		path    string
		timeout int
		runs    int
	}{
		{"resumes while its pages close", 3000, 1},
		{"calls the runner as its pages close", 200, 3},
	} {
		for i := 0; i < tc.runs; i++ {
			a := newApp(t)
			r, bridge := newRunner(t, a)
			r.mu.Lock()
			r.answers = map[string]any{"branchBegin": map[string]any{"timeout_ms": tc.timeout}}
			r.queue = []string{tc.path}
			r.stop = 108
			r.mu.Unlock()
			out := r.k6(t, bridge, "stops.spec.ts")
			if v := r.verdict(t, tc.path); v["status"] != "timedOut" {
				t.Errorf("%s, run %d: verdict %v, want timedOut", tc.path, i, jsonOf(t, v))
			}
			if !strings.Contains(out, "fenced: rystic.mark: the body is past its deadline") {
				t.Errorf("%s, run %d: the body never called the runner past its deadline\n%s", tc.path, i, out)
			}
			if marks := r.marks(); len(marks) > 0 {
				t.Errorf("%s, run %d: marks %v after the deadline\n%s", tc.path, i, marks, out)
			}
			r.mu.Lock()
			if exits := jsonOf(t, r.exits); exits != "[108]" {
				t.Errorf("%s, run %d: exit codes %s, want 108", tc.path, i, exits)
			}
			r.mu.Unlock()
		}
	}
}

// A body whose call to the runner throws at its deadline timed out: the
// module and tree.js read the deadline on one clock, so the body is never
// failed with the module's refusal. Each run is a fresh race at the boundary.
func TestABodySpinningIntoItsDeadlineTimesOut(t *testing.T) {
	for i := 0; i < 3; i++ {
		a := newApp(t)
		r, bridge := newRunner(t, a)
		r.mu.Lock()
		r.answers = map[string]any{"branchBegin": map[string]any{"timeout_ms": 50}}
		r.queue = []string{"spins into its deadline"}
		r.stop = 108
		r.mu.Unlock()
		out := r.k6(t, bridge, "stops.spec.ts")
		if v := r.verdict(t, "spins into its deadline"); v["status"] != "timedOut" {
			t.Fatalf("run %d: verdict %v, want timedOut\n%s", i, jsonOf(t, v), out)
		}
	}
}

// A body or branch point that throws any value (null, one with no string form
// or that throws on being read, a TimeoutError of its own) fails, and the
// worker goes on to the next branch.
func TestABranchThatThrowsAnOddValueFails(t *testing.T) {
	a := newApp(t)
	r, bridge := newRunner(t, a)
	want := map[string]string{
		"throws a bare object":                           "{}",
		"throws a cyclic bare object":                    `{"self":"[Circular]"}`,
		"throws a bare object holding a bigint":          "[object Object]",
		"throws an error whose stack has no string form": "boom",
		"throws a value whose stack getter throws":       "m",
		"throws a trapping proxy":                        "a thrown value with no string form",
		"throws its own TimeoutError":                    "my own wait gave up",
		"null prefix › leaf":                             "branch point null prefix failed: null",
		"null rejection prefix › leaf":                   "branch point null rejection prefix failed: null",
		"trapping proxy prefix › leaf":                   "branch point trapping proxy prefix failed: a thrown value with no string form",
	}
	r.mu.Lock()
	for path := range want {
		r.queue = append(r.queue, path)
	}
	r.queue = append(r.queue, "next")
	r.mu.Unlock()
	r.k6(t, bridge, "stops.spec.ts")
	for path, msg := range want {
		if v := r.verdict(t, path); v["status"] != "failed" || str(v, "error") != msg {
			t.Errorf("%s: %v, want failed with %q", path, jsonOf(t, v), msg)
		}
	}
	for _, end := range r.verbs("branchPointEnd") {
		if end["ok"] != false {
			t.Errorf("branch point %s reported %v, want ok false", str(end, "name"), jsonOf(t, end))
		}
	}
	if marks := r.marks(); !slices.Equal(marks, []string{"next ran"}) {
		t.Errorf("marks %v, want the next branch's", marks)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if exits := jsonOf(t, r.exits); exits != "[0]" {
		t.Errorf("exit codes %s, want 0", exits)
	}
}

// A begin answer missing its run flag or deadline, or with either ill-typed,
// fails the branch before any body runs: it is never read as "skip the
// prefix" or "no deadline".
func TestAMalformedBeginAnswerFailsTheBranch(t *testing.T) {
	for _, tc := range []struct {
		branch, verb string
		answer       any
	}{
		{"signed-in › profile", "branchPointBegin", nil},
		{"signed-in › profile", "branchPointBegin", map[string]any{}},
		{"signed-in › profile", "branchPointBegin", map[string]any{"run": "false", "timeout_ms": nil}},
		{"signed-in › profile", "branchPointBegin", map[string]any{"run": true}},
		{"home", "branchBegin", map[string]any{}},
		{"home", "branchBegin", map[string]any{"timeout_ms": 0}},
		{"home", "branchBegin", map[string]any{"timeout_ms": "soon"}},
	} {
		a := newApp(t)
		r, bridge := newRunner(t, a)
		r.mu.Lock()
		r.answers = map[string]any{tc.verb: tc.answer}
		r.queue = []string{tc.branch}
		r.mu.Unlock()
		r.k6(t, bridge, "tree.spec.ts")
		v := r.verdict(t, tc.branch)
		want := "rystic." + tc.verb + " answered " + jsonOf(t, tc.answer) + ", not "
		if v["status"] != "failed" || !strings.HasPrefix(str(v, "error"), want) {
			t.Errorf("%s answering %s: %v, want a failure starting %q", tc.verb, jsonOf(t, tc.answer), jsonOf(t, v), want)
		}
		for _, m := range r.marks() {
			if strings.HasPrefix(m, "body:") || strings.HasPrefix(m, "prefix:") {
				t.Errorf("%s answering %s: %s ran", tc.verb, jsonOf(t, tc.answer), m)
			}
		}
	}
}

// A branch past its deadline is timedOut even when a synchronous call held
// the event loop past it, and its worker stops at once: nothing the body left
// running reaches the runner after the verdict.
func TestABranchPastItsDeadlineStopsItsWorker(t *testing.T) {
	a := newApp(t)
	r, bridge := newRunner(t, a)
	r.stop = 108
	if workers := runTree(t, r, bridge, "deadline.spec.ts"); workers != 3 {
		t.Errorf("%d workers ran; want 3, one per timed-out branch", workers)
	}
	for path, ms := range map[string]int{"blocks past its deadline": 500, "outlives its deadline": 500, "blocks, then waits past its deadline": 2000} {
		v := r.verdict(t, path)
		if v["status"] != "timedOut" || str(v, "error") != fmt.Sprintf("branch %s: no result within %dms", path, ms) {
			t.Errorf("%s: %v", path, jsonOf(t, v))
		}
	}
	// The deadline counts from the body's start, its synchronous part
	// included, and gives the body all of it.
	if took, ok := r.verdict(t, "blocks, then waits past its deadline")["ms"].(float64); !ok || took < 2000 || took > 2700 {
		t.Errorf("a 2000ms deadline ended the branch after %vms", r.verdict(t, "blocks, then waits past its deadline")["ms"])
	}
	if v := r.verdict(t, "blocks, then passes in time"); v["status"] != "passed" {
		t.Errorf("blocks, then passes in time: %v", jsonOf(t, v))
	}
	if marks := r.marks(); slices.Contains(marks, "after the deadline") {
		t.Errorf("the body ran on after its verdict: marks %v", marks)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if exits := jsonOf(t, r.exits); exits != "[0,108,108,108]" {
		t.Errorf("exit codes %s, want the dry run's 0 and each timed-out worker's abort", exits)
	}
}

// A deadline longer than a timer holds is still a deadline, never one that
// fires at once.
func TestADeadlineLongerThanATimerHoldsDoesNotFireAtOnce(t *testing.T) {
	a := newApp(t)
	r, bridge := newRunner(t, a)
	r.mu.Lock()
	r.answers = map[string]any{"branchBegin": map[string]any{"timeout_ms": 1e13}}
	r.queue = []string{"waits, then passes"}
	r.mu.Unlock()
	r.k6(t, bridge, "stops.spec.ts")
	if v := r.verdict(t, "waits, then passes"); v["status"] != "passed" {
		t.Errorf("waits, then passes: %v", jsonOf(t, v))
	}
}

// expect's matchers, negated or not, fail on a value they cannot judge, and
// toEqual compares maps, sets and bytes by content.
func TestExpectJudgesEveryShape(t *testing.T) {
	a := newApp(t)
	r, bridge := newRunner(t, a)
	out := r.k6(t, bridge, "expect.test.js")
	if !strings.Contains(out, "expect table: 0 wrong of ") {
		t.Errorf("the expect table:\n%s", out)
	}
}

// A page a body routed closes with the body, so its worker goes on to the
// next branch and ends: k6 holds the VU's event loop open for a routed
// page until the page closes, whatever closes its context. (RYS-11663)
func TestARoutedPageEndsWithItsBody(t *testing.T) {
	a := newApp(t)
	r, bridge := newRunner(t, a)
	if workers := runTree(t, r, bridge, "routes.spec.ts"); workers != 1 {
		t.Errorf("%d workers ran the branches, want 1", workers)
	}
	for _, path := range []string{"a routed page", "a routed page in a context", "a routed page whose context the body closed"} {
		if v := r.verdict(t, path); v["status"] != "passed" {
			t.Errorf("%s: %v", path, jsonOf(t, v))
		}
	}
}
