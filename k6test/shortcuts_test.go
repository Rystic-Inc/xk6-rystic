package k6test

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// lineOf is the 1-based line of the first line of path holding text.
func lineOf(t *testing.T, path, text string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, text) {
			return i + 1
		}
	}
	t.Fatalf("%s has no line with %q", path, text)
	return 0
}

// The shortcuts load beside tree.js in k6-rystic, use its expect and the
// journey's k6/http, reach the bridge as the verbs they stand for, and
// approve a consent page in Chromium without letting the browser reach the
// app's callback. (RYS-11663)
func TestTheShortcutsRunInAJourney(t *testing.T) {
	a := newApp(t)
	r, bridge := newRunner(t, a)
	if workers := runTree(t, r, bridge, "shortcuts.spec.ts"); workers != 1 {
		t.Errorf("%d workers ran the branches, want 1: a consent that fails ends its branch, not its worker", workers)
	}

	v := r.verdict(t, "a console request")
	if str(v, "status") != "passed" {
		t.Fatalf("a console request: %s", jsonOf(t, v))
	}
	first := v["trace"].(map[string]any)["assertions"].([]any)[0].(map[string]any)
	line := lineOf(t, "testdata/shortcuts.spec.ts", "new Console().request(")
	subject, _ := first["subject"].(map[string]any)
	if str(first, "matcher") != "toBe" || !strings.Contains(str(first, "at"), "shortcuts.spec.ts:"+strconv.Itoa(line)+":") ||
		subject["live"] != true || !strings.Contains(jsonOf(t, subject["sources"]), "http.status") {
		t.Errorf("the request's status expect, which should name the journey's line %d and the live status read: %s", line, jsonOf(t, first))
	}

	v = r.verdict(t, "a console request the app refuses")
	if str(v, "status") != "failed" || str(v, "error") != "GET /health status: expected 200 to be 201" {
		t.Errorf("a refused request: %s", jsonOf(t, v))
	}

	if v = r.verdict(t, "faults and records"); str(v, "status") != "passed" {
		t.Errorf("faults and records: %s", jsonOf(t, v))
	}
	var arms []string
	for _, c := range r.verbs("arm") {
		arms = append(arms, jsonOf(t, c))
	}
	want := []string{
		`{"control":"fail","simulator":"mail","value":{"endpoint":"POST /send","refusal":{"body_text":"\u003ch1\u003eBad Gateway\u003c/h1\u003e","content_type":"text/html; charset=utf-8","status":502}}}`,
		`{"control":"fail","simulator":"mail","value":{"endpoint":"GET /inbox","mode":"hang","phase":"after_handler"}}`,
	}
	if strings.Join(arms, "\n") != strings.Join(want, "\n") {
		t.Errorf("arms:\n%s\nwant:\n%s", strings.Join(arms, "\n"), strings.Join(want, "\n"))
	}
	if got := jsonOf(t, r.verbs("diff")); got != `[{"simulator":"mail","since":"branch"}]` {
		t.Errorf("diffs: %s", got)
	}
	if got := jsonOf(t, r.verbs("off")); got != `[{"control":"fail","simulator":"mail"}]` {
		t.Errorf("offs: %s", got)
	}

	for _, path := range []string{"a consent page", "a consent page by label in the browser", "a consent page that sends the browser straight back"} {
		if v = r.verdict(t, path); str(v, "status") != "passed" {
			t.Errorf("%s: %s", path, jsonOf(t, v))
		}
	}
	v = r.verdict(t, "a consent page that refuses the user")
	if str(v, "status") != "failed" || !strings.Contains(str(v, "error"), "choosing nobody sent the browser to ") || !strings.Contains(str(v, "error"), "/authorize (400), not the callback") {
		t.Errorf("a refused consent: %s", jsonOf(t, v))
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.callbacks != 0 {
		t.Errorf("the browser reached the app's callback %d times; the journey hands the query to the app itself", a.callbacks)
	}
}
