// Package k6test runs journeys on a built k6-rystic binary against a fake
// runner: the bridge's server half as the runner keeps it (a dry run, a queue,
// each copy's snapshots, a ledger), and a fake app with a barrier, an event
// stream and browser pages. K6_RYSTIC_BIN names the binary (build.sh builds
// it); without it the tests skip unless RYSTIC_REQUIRE_K6=1.
package k6test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func k6Bin(t *testing.T) string {
	t.Helper()
	bin := os.Getenv("K6_RYSTIC_BIN")
	if bin == "" {
		if os.Getenv("RYSTIC_REQUIRE_K6") == "1" {
			t.Fatal("RYSTIC_REQUIRE_K6=1 but K6_RYSTIC_BIN is not set")
		}
		t.Skip("K6_RYSTIC_BIN is not set: tools/xk6-rystic/build.sh builds k6-rystic")
	}
	abs, err := filepath.Abs(bin)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

// call is one bridge request as the fake runner took it.
type call struct {
	Verb string
	Args map[string]any
}

// runner is the fake runner: it answers the bridge verbs the way the runner's
// contract says, and keeps what a test asserts.
type runner struct {
	t     *testing.T
	app   *app
	token string

	mu        sync.Mutex
	answers   map[string]any // a verb's answer in place of the contract's
	armed     []map[string]any
	stop      int   // the code a worker may stop with: 108 (test.abort) or 110 (test.fail)
	exits     []int // each k6 run's exit code
	calls     []call
	tree      map[string]any
	queue     []string
	snapped   map[string]bool
	timeouts  map[string]float64
	ledger    map[string]map[string]any
	openAtEnd map[string]int
}

func newRunner(t *testing.T, a *app) (*runner, string) {
	r := &runner{t: t, app: a, token: "bridge-token", snapped: map[string]bool{}, timeouts: map[string]float64{},
		ledger: map[string]map[string]any{}, openAtEnd: map[string]int{}}
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return r, srv.URL
}

func (r *runner) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost || req.Header.Get("Authorization") != "Bearer "+r.token {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"unauthorized"}`)
		return
	}
	var args map[string]any
	if err := json.NewDecoder(req.Body).Decode(&args); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	verb := strings.TrimPrefix(req.URL.Path, "/v1/")
	r.mu.Lock()
	r.calls = append(r.calls, call{verb, args})
	r.mu.Unlock()
	result, status, msg := r.answer(verb, args)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if status != http.StatusOK {
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"result": result})
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

// refusal is an answer the fake runner refuses with a 500 and this message.
type refusal string

func (r *runner) answer(verb string, args map[string]any) (any, int, string) {
	r.mu.Lock()
	given, ok := r.answers[verb]
	r.mu.Unlock()
	if refused, isRefusal := given.(refusal); ok && isRefusal {
		return nil, http.StatusInternalServerError, string(refused)
	}
	if ok {
		return given, 200, ""
	}
	switch verb {
	case "context":
		return map[string]any{"copy": 0, "apps": map[string]string{"app": r.app.url}, "browser_apps": map[string]string{"app": r.app.url}}, 200, ""
	case "registerTree":
		r.mu.Lock()
		r.tree = args
		for _, b := range args["branches"].([]any) {
			bm := b.(map[string]any)
			r.queue = append(r.queue, str(bm, "path"))
			if ms, ok := bm["timeout_ms"].(float64); ok {
				r.timeouts[str(bm, "path")] = ms
			}
		}
		r.mu.Unlock()
		return nil, 200, ""
	case "nextBranch":
		r.mu.Lock()
		defer r.mu.Unlock()
		if len(r.queue) == 0 {
			return nil, 200, ""
		}
		next := r.queue[0]
		r.queue = r.queue[1:]
		return map[string]any{"path": next}, 200, ""
	case "branchPointBegin":
		r.mu.Lock()
		defer r.mu.Unlock()
		return map[string]any{"run": !r.snapped[str(args, "name")], "timeout_ms": nil}, 200, ""
	case "branchPointEnd":
		if ok, _ := args["ok"].(bool); ok {
			r.mu.Lock()
			r.snapped[str(args, "name")] = true
			r.mu.Unlock()
		}
		return nil, 200, ""
	case "branchBegin":
		r.mu.Lock()
		defer r.mu.Unlock()
		if ms, ok := r.timeouts[str(args, "path")]; ok {
			return map[string]any{"timeout_ms": ms}, 200, ""
		}
		return map[string]any{"timeout_ms": nil}, 200, ""
	case "branchEnd":
		r.app.releaseAll()
		open := r.app.waitClosed(5 * time.Second)
		r.mu.Lock()
		r.ledger[str(args, "path")] = args
		r.openAtEnd[str(args, "path")] = open
		r.mu.Unlock()
		return nil, 200, ""
	case "mark":
		return nil, 200, ""
	case "arm":
		v, _ := args["value"].(map[string]any)
		if c := str(args, "control"); c != "barrier" {
			r.mu.Lock()
			r.armed = append(r.armed, map[string]any{"simulator": str(args, "simulator"), "control": c, "class": "fault"})
			r.mu.Unlock()
			return nil, 200, ""
		}
		if rel := str(v, "release"); rel != "" {
			if err := r.app.release(rel); err != nil {
				return nil, 409, err.Error()
			}
			return nil, 200, ""
		}
		r.app.arm(str(v, "name"), str(v, "endpoint"))
		return map[string]any{"name": str(v, "name"), "state": "armed"}, 200, ""
	case "armed":
		r.mu.Lock()
		defer r.mu.Unlock()
		out := []map[string]any{}
		for _, c := range r.armed {
			if sim := str(args, "simulator"); sim == "" || c["simulator"] == sim {
				out = append(out, c)
			}
		}
		return out, 200, ""
	case "off":
		r.mu.Lock()
		defer r.mu.Unlock()
		r.armed = slices.DeleteFunc(r.armed, func(c map[string]any) bool {
			return c["simulator"] == str(args, "simulator") && c["control"] == str(args, "control")
		})
		return nil, 200, ""
	case "diff":
		return map[string]any{"since": str(args, "since"), "epoch": 1, "added": []any{}, "modified": []any{}, "deleted": []any{}, "counts": map[string]int{}}, 200, ""
	case "barrierWait":
		ms, _ := args["timeout_ms"].(float64)
		return map[string]any{"name": str(args, "name"), "state": r.app.waitHeld(str(args, "name"), time.Duration(ms)*time.Millisecond)}, 200, ""
	}
	return nil, 404, "the fake runner has no verb " + verb
}

// verbs is every call of one verb, in order.
func (r *runner) verbs(verb string) []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []map[string]any
	for _, c := range r.calls {
		if c.Verb == verb {
			out = append(out, c.Args)
		}
	}
	return out
}

// marks is the name of every mark a journey set, in order: a journey marks
// what its bodies ran so a test can see what ran and what did not.
func (r *runner) marks() []string {
	var out []string
	for _, a := range r.verbs("mark") {
		out = append(out, str(a, "name"))
	}
	return out
}

// browserArgs is the caller's K6_BROWSER_ARGS with no-sandbox added and no
// empty flag, which Chromium would read as the end of its switches. (RYS-10561)
func browserArgs(caller string) string {
	var args []string
	for _, a := range strings.Split(caller, ",") {
		if a = strings.TrimSpace(a); a != "" {
			args = append(args, a)
		}
	}
	return strings.Join(append(args, "no-sandbox"), ",")
}

// k6 runs one k6 process as the runner starts a worker: beyond the system's
// own environment, only the bridge, its token and a headless Chromium. That
// Chromium runs without its sandbox, which needs the user namespaces a
// runner's AppArmor may deny. (RYS-10561)
func (r *runner) k6(t *testing.T, bridge, script string, env ...string) string {
	t.Helper()
	cmd := exec.Command(k6Bin(t), "run", "--quiet", "--summary-mode=disabled", "--no-usage-report", "--address", "", script)
	cmd.Dir = "testdata"
	cmd.Env = append(os.Environ(), "RYSTIC_BRIDGE="+bridge, "RYSTIC_BRIDGE_TOKEN="+r.token, "K6_BROWSER_HEADLESS=true", "K6_BROWSER_ARGS="+browserArgs(os.Getenv("K6_BROWSER_ARGS")))
	cmd.Env = append(cmd.Env, env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		code := cmd.ProcessState.ExitCode()
		r.mu.Lock()
		r.exits = append(r.exits, code)
		stop := r.stop
		r.mu.Unlock()
		// A worker stops on purpose with k6's 108 (test.abort, a timed-out
		// branch) or 110 (test.fail); only a test that sets r.stop expects one.
		if err != nil && (code == 0 || code != stop) {
			t.Fatalf("k6 run %s: %v\n%s", script, err, out.String())
		}
	case <-time.After(3 * time.Minute):
		_ = cmd.Process.Kill()
		t.Fatalf("k6 run %s did not end\n%s", script, out.String())
	}
	return out.String()
}

// app is the journey's app: POST /checkout (which a barrier can hold),
// POST /emit (an event on every open stream), GET /events (the stream),
// GET /page (a page that holds /alive open while it lives), GET /health,
// and a simulator's OAuth consent page at /authorize, whose choice, or a
// response_type other than code, sends the browser to /oauth/callback,
// which counts the requests it reaches.
type app struct {
	url string

	mu        sync.Mutex
	subs      map[chan string]bool
	barriers  map[string]*barrier
	alive     int
	orders    int
	callbacks int
}

type barrier struct {
	endpoint string
	state    string
	held     chan struct{}
	released chan struct{}
}

// signInConsent is a consent screen that asks for an email first: a visitor
// signs in, then allows one of their organizations or switches account.
func signInConsent(w io.Writer, q url.Values, r *http.Request) {
	form := fmt.Sprintf(`<form method="post" action="/signin-consent"><input type="hidden" name="redirect_uri" value="%s">`, html.EscapeString(q.Get("redirect_uri")))
	who, err := r.Cookie("consent")
	if err != nil {
		if p := q.Get("problem"); p != "" {
			fmt.Fprintf(w, `<p role="alert">%s</p>`, html.EscapeString(p))
		}
		fmt.Fprintf(w, `<main>%s<input type="email" name="email" required><button name="action" value="sign_in">Continue</button></form></main>`, form)
		return
	}
	fmt.Fprintf(w, `<main><p>Signed in as <strong>%s</strong></p>%s<select name="organization_id"><option value="org_1" selected>Acme</option><option value="org_2">Birch</option></select>
<button name="action" value="allow">Allow</button><button name="action" value="deny">Deny</button><button name="action" value="switch">Use another account</button></form></main>`, html.EscapeString(who.Value), form)
}

func newApp(t *testing.T) *app {
	a := &app{subs: map[chan string]bool{}, barriers: map[string]*barrier{}}
	quit := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") })
	mux.HandleFunc("POST /emit", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		a.broadcast(string(body))
		if d, err := time.ParseDuration(r.URL.Query().Get("hold")); err == nil {
			time.Sleep(d)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /checkout", func(w http.ResponseWriter, r *http.Request) {
		if b := a.claim("POST /checkout"); b != nil {
			close(b.held)
			select {
			case <-b.released:
			case <-r.Context().Done():
				return
			case <-quit:
				return
			}
		}
		a.mu.Lock()
		a.orders++
		n := a.orders
		a.mu.Unlock()
		a.broadcast(fmt.Sprintf(`{"kind":"checkout","order":%d}`, n))
		w.Header().Set("Location", fmt.Sprintf("/orders/%d", n))
		w.WriteHeader(http.StatusSeeOther)
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		ch := make(chan string, 16)
		a.mu.Lock()
		a.subs[ch] = true
		a.mu.Unlock()
		defer func() { a.mu.Lock(); delete(a.subs, ch); a.mu.Unlock() }()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		for {
			select {
			case msg := <-ch:
				fmt.Fprintf(w, "data: %s\n\n", msg)
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
				return
			case <-quit:
				return
			}
		}
	})
	mux.HandleFunc("GET /page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<!doctype html><title>shop</title><p id="status">ready</p>
<button id="emit" onclick="fetch('/emit',{method:'POST',body:JSON.stringify({kind:'clicked'})}).then(()=>{document.getElementById('status').textContent='sent'})">emit</button>
<script>fetch('/alive')</script>`)
	})
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("response_type") != "code" {
			http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"error": {"unsupported_response_type"}, "state": {q.Get("state")}}.Encode(), http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<!doctype html><title>Sign in</title><form method="post" action="/authorize">
<input type="hidden" name="redirect_uri" value="%s"><input type="hidden" name="state" value="%s">
<button type="submit" name="user" value="bob@example.com">Bob</button><button type="submit" name="user" value="ann@example.com">Ann</button></form>`,
			html.EscapeString(q.Get("redirect_uri")), html.EscapeString(q.Get("state")))
	})
	mux.HandleFunc("POST /authorize", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		user := strings.ToLower(r.Form.Get("user"))
		if user != "ann" && user != "bob" && user != "ann@example.com" && user != "bob@example.com" {
			http.Error(w, "no such user", http.StatusBadRequest)
			return
		}
		to := r.Form.Get("redirect_uri") + "?" + url.Values{"code": {"code-" + user}, "state": {r.Form.Get("state")}}.Encode()
		http.Redirect(w, r, to, http.StatusFound)
	})
	mux.HandleFunc("GET /people", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<!doctype html><title>People</title><table><tr><td>ann</td><td><button onclick="this.textContent='Removed'">Remove</button></td></tr>
<tr><td>annie</td><td><button>Remove</button></td></tr></table><p role="status">Two   people</p><script>const status = "Two people"</script>`)
	})
	mux.HandleFunc("GET /install", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<main><form method="post"><select name="user"><option value="U1">Ann</option></select><button name="action" value="allow">Allow</button></form></main>`)
	})
	mux.HandleFunc("GET /verify", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"link":"http://%s/verify?token=t-1","path":"/verify"}`, r.Host)
	})
	mux.HandleFunc("GET /signin-consent", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		signInConsent(w, r.URL.Query(), r)
	})
	mux.HandleFunc("POST /signin-consent", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		back := url.Values{"redirect_uri": {r.Form.Get("redirect_uri")}}
		switch r.Form.Get("action") {
		case "sign_in":
			if r.Form.Get("email") == "nobody@example.com" {
				back.Set("problem", "Enter a valid email address")
			} else {
				http.SetCookie(w, &http.Cookie{Name: "consent", Value: r.Form.Get("email"), Path: "/"})
			}
		case "switch":
			http.SetCookie(w, &http.Cookie{Name: "consent", Path: "/", MaxAge: -1})
		case "allow":
			who, _ := r.Cookie("consent")
			http.Redirect(w, r, r.Form.Get("redirect_uri")+"?"+url.Values{"code": {who.Value + "/" + r.Form.Get("organization_id")}}.Encode(), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/signin-consent?"+back.Encode(), http.StatusSeeOther)
	})
	mux.HandleFunc("GET /oauth/callback", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.callbacks++
		a.mu.Unlock()
		_, _ = io.WriteString(w, "reached")
	})
	mux.HandleFunc("GET /alive", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.alive++
		a.mu.Unlock()
		defer func() { a.mu.Lock(); a.alive--; a.mu.Unlock() }()
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-quit:
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(quit) })
	a.url = srv.URL
	return a
}

func (a *app) broadcast(msg string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for ch := range a.subs {
		select {
		case ch <- msg:
		default:
		}
	}
}

func (a *app) arm(name, endpoint string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.barriers[name] = &barrier{endpoint: endpoint, state: "armed", held: make(chan struct{}), released: make(chan struct{})}
}

// claim holds the first call to an endpoint an armed barrier names.
func (a *app) claim(endpoint string) *barrier {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, b := range a.barriers {
		if b.endpoint == endpoint && b.state == "armed" {
			b.state = "holding"
			return b
		}
	}
	return nil
}

func (a *app) release(name string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	b := a.barriers[name]
	if b == nil || b.state != "holding" {
		return fmt.Errorf("barrier %s is not holding a call", name)
	}
	b.state = "released"
	close(b.released)
	return nil
}

// releaseAll lets every held call go, as the runner does when a branch ends.
func (a *app) releaseAll() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, b := range a.barriers {
		if b.state == "holding" {
			b.state = "released"
			close(b.released)
		}
	}
}

func (a *app) waitHeld(name string, wait time.Duration) string {
	a.mu.Lock()
	b := a.barriers[name]
	a.mu.Unlock()
	if b == nil {
		return "unknown"
	}
	select {
	case <-b.held:
	case <-time.After(wait):
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return b.state
}

// waitClosed is how many pages still hold /alive once they have had up to
// wait to close.
func (a *app) waitClosed(wait time.Duration) int {
	end := time.Now().Add(wait)
	for {
		a.mu.Lock()
		n := a.alive
		a.mu.Unlock()
		if n == 0 || time.Now().After(end) {
			return n
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The harness adds no-sandbox to a caller's browser flags and never passes
// k6 an empty one, which Chromium reads as the end of its switches.
func TestBrowserArgsAddNoSandboxWithoutAnEmptyFlag(t *testing.T) {
	for in, want := range map[string]string{
		"":               "no-sandbox",
		" , ":            "no-sandbox",
		"mute-audio":     "mute-audio,no-sandbox",
		"mute-audio,":    "mute-audio,no-sandbox",
		",mute-audio, ,": "mute-audio,no-sandbox",
		"no-sandbox":     "no-sandbox,no-sandbox",
	} {
		if got := browserArgs(in); got != want {
			t.Errorf("browserArgs(%q) = %q, want %q", in, got, want)
		}
	}
}
