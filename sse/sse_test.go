package sse

import (
	"context"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"go.k6.io/k6/js/modulestest"
	"go.k6.io/k6/lib"
)

// streamServer serves an event stream from handle; quit ends every handler
// before the server closes, so no test waits on a held stream.
func streamServer(t *testing.T, tls bool, handle func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{})) *httptest.Server {
	t.Helper()
	quit := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(200)
		f := w.(http.Flusher)
		f.Flush()
		handle(w, r, f.Flush, quit)
	})
	var srv *httptest.Server
	if tls {
		srv = httptest.NewTLSServer(h)
	} else {
		srv = httptest.NewServer(h)
	}
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(quit) })
	return srv
}

func hold(r *http.Request, quit <-chan struct{}) {
	select {
	case <-r.Context().Done():
	case <-quit:
	}
}

// newVU is a VU in VU code with k6/x/rystic/sse as the global `sse`, `block(ms)`
// to hold the event loop in a synchronous call, and tr as k6's transport.
func newVU(t *testing.T, tr http.RoundTripper) *modulestest.Runtime {
	t.Helper()
	rt := modulestest.NewRuntime(t)
	mod := new(RootModule).NewModuleInstance(rt.VU)
	js := rt.VU.Runtime()
	if err := js.Set("sse", mod.Exports().Default); err != nil {
		t.Fatal(err)
	}
	if err := js.Set("block", func(ms int64) { time.Sleep(time.Duration(ms) * time.Millisecond) }); err != nil {
		t.Fatal(err)
	}
	if tr == nil {
		tr = http.DefaultTransport.(*http.Transport).Clone()
	}
	rt.MoveToVUContext(&lib.State{Transport: tr})
	return rt
}

// runAsync runs js as the body of an async function and returns what it
// returned, or "ERR <message>" for what it threw.
func runAsync(t *testing.T, rt *modulestest.Runtime, js string) string {
	t.Helper()
	_, err := rt.RunOnEventLoop(`globalThis.__out = undefined;
		(async () => {` + js + `})().then((v) => { globalThis.__out = String(v) }, (e) => { globalThis.__out = "ERR " + (e && e.message || e) });`)
	if err != nil {
		t.Fatalf("%s: %v", js, err)
	}
	return rt.VU.Runtime().Get("__out").String()
}

// The reader runs on its own goroutine, so events arrive while the VU is
// parked in a synchronous call (as in http.post) and next() then resolves.
func TestEventsArriveWhileTheVUIsBlocked(t *testing.T) {
	srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) {
		time.Sleep(100 * time.Millisecond)
		fmt.Fprint(w, "data: during\n\n")
		flush()
		hold(r, quit)
	})
	rt := newVU(t, nil)
	got := runAsync(t, rt, `const s = sse.open("`+srv.URL+`");
		const t0 = Date.now(); const p = s.next(5000); block(600); const t1 = Date.now();
		const ev = await p; s.close();
		return [ev.data, ev.event, ev.atMs >= t0 && ev.atMs < t1].join("|");`)
	if got != "during|message|true" {
		t.Errorf("got %q", got)
	}
}

func TestOpenSendsTheStreamHeaders(t *testing.T) {
	var got http.Header
	srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) {
		got = r.Header.Clone()
		fmt.Fprint(w, "data: x\n\n")
		flush()
		hold(r, quit)
	})
	rt := newVU(t, nil)
	runAsync(t, rt, `const s = sse.open("`+srv.URL+`", {headers: {authorization: "Bearer abc"}, lastEventId: "9"});
		await s.next(5000); s.close();`)
	for k, v := range map[string]string{"Accept": "text/event-stream", "Cache-Control": "no-cache", "Authorization": "Bearer abc", "Last-Event-Id": "9"} {
		if got.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, got.Get(k), v)
		}
	}
}

func TestOpenRefusesAnAnswerThatIsNotAStream(t *testing.T) {
	for _, tc := range []struct {
		status int
		ctype  string
		want   string
	}{
		{500, "text/event-stream", "answered 500"},
		{204, "text/event-stream", "answered 204"},
		{200, "text/html", `answered 200 with "text/html"`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", tc.ctype)
			w.WriteHeader(tc.status)
		}))
		t.Cleanup(srv.Close)
		got := runAsync(t, newVU(t, nil), `sse.open("`+srv.URL+`")`)
		if !strings.HasPrefix(got, "ERR ") || !strings.Contains(got, tc.want) {
			t.Errorf("%d %s: got %q, want %q", tc.status, tc.ctype, got, tc.want)
		}
	}
}

func TestOpenEndsAtItsTimeout(t *testing.T) {
	quit := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hold(r, quit) }))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(quit) })
	got := runAsync(t, newVU(t, nil), `sse.open("`+srv.URL+`", {timeoutMs: 100})`)
	if !strings.Contains(got, "no answer within 100ms") {
		t.Errorf("got %q", got)
	}
}

func TestOpenRunsOnlyInVUCode(t *testing.T) {
	rt := modulestest.NewRuntime(t)
	if err := rt.VU.Runtime().Set("sse", new(RootModule).NewModuleInstance(rt.VU).Exports().Default); err != nil {
		t.Fatal(err)
	}
	got := runAsync(t, rt, `sse.open("http://127.0.0.1:9/")`)
	if !strings.Contains(got, "VU code") {
		t.Errorf("got %q", got)
	}
}

func TestNextNeedsAWaitAndRejectsAfterIt(t *testing.T) {
	srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) { hold(r, quit) })
	rt := newVU(t, nil)
	if got := runAsync(t, rt, `const s = sse.open("`+srv.URL+`"); try { s.next() } finally { s.close() }`); !strings.Contains(got, "next(timeoutMs) needs a wait") {
		t.Errorf("no wait: %q", got)
	}
	if got := runAsync(t, rt, `const s = sse.open("`+srv.URL+`"); try { await s.next(100) } finally { s.close() }`); !strings.Contains(got, "no event within 100ms") {
		t.Errorf("wait: %q", got)
	}
}

func TestAnEndedStreamRejectsOnceItsBufferIsRead(t *testing.T) {
	srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) {
		fmt.Fprint(w, "data: a\n\ndata: b\n\n")
	})
	got := runAsync(t, newVU(t, nil), `const s = sse.open("`+srv.URL+`");
		const a = await s.next(5000); const b = await s.next(5000);
		let end; try { await s.next(5000) } catch (e) { end = e.message }
		return [a.data, b.data, end].join("|");`)
	if !strings.HasPrefix(got, "a|b|sse ") || !strings.HasSuffix(got, ": the stream ended") {
		t.Errorf("got %q", got)
	}
}

func TestCloseRejectsAPendingNextAtOnce(t *testing.T) {
	srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) { hold(r, quit) })
	start := time.Now()
	got := runAsync(t, newVU(t, nil), `const s = sse.open("`+srv.URL+`"); const p = s.next(30000); s.close(); await p;`)
	if !strings.HasSuffix(got, ": closed") {
		t.Errorf("got %q", got)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %v", took)
	}
}

func TestPollDrainsTheBufferWithoutWaiting(t *testing.T) {
	srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) {
		fmt.Fprint(w, "id: 1\ndata: a\n\nid: 2\nevent: paid\ndata: b\n\ndata: c\n\n")
		flush()
		hold(r, quit)
	})
	got := runAsync(t, newVU(t, nil), `const s = sse.open("`+srv.URL+`");
		const first = await s.next(5000); block(300);
		const rest = s.poll(); const none = s.poll(); s.close();
		return [first.data, Array.isArray(rest), rest.map((e) => e.id + e.event + e.data).join(","), none.length].join("|");`)
	if got != "a|true|2paidb,2messagec|0" {
		t.Errorf("got %q", got)
	}
}

// proxyServer stands in for a copy's gateway: it answers an absolute-URI
// request for the app's host with an event naming the URL it was asked for.
func proxyServer(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) {
		mu.Lock()
		seen = append(seen, r.URL.String())
		mu.Unlock()
		fmt.Fprintf(w, "data: via %s\n\n", r.URL.String())
		flush()
		hold(r, quit)
	})
	return srv, &seen
}

// With no option, a stream takes k6's own transport, so the proxy and TLS
// settings the runner gives k6/http route it through the copy's gateway too.
func TestAStreamTakesTheVUsTransport(t *testing.T) {
	gw, _ := proxyServer(t)
	u, _ := url.Parse(gw.URL)
	rt := newVU(t, &http.Transport{Proxy: http.ProxyURL(u)})
	got := runAsync(t, rt, `const s = sse.open("http://shop.copy1.test/api/events"); const ev = await s.next(5000); s.close(); return ev.data;`)
	if got != "via http://shop.copy1.test/api/events" {
		t.Errorf("got %q", got)
	}
}

func TestTheProxyOptionRoutesOneStream(t *testing.T) {
	gw, _ := proxyServer(t)
	got := runAsync(t, newVU(t, nil), `const s = sse.open("http://shop.copy1.test/api/events", {proxy: "`+gw.URL+`"});
		const ev = await s.next(5000); s.close(); return ev.data;`)
	if got != "via http://shop.copy1.test/api/events" {
		t.Errorf("got %q", got)
	}
	if got := runAsync(t, newVU(t, nil), `sse.open("http://x.test/", {proxy: "gateway:3128"})`); !strings.Contains(got, "proxy") {
		t.Errorf("a proxy that is no URL: %q", got)
	}
}

func TestTheCAOptionTrustsTheGatewaysCertificate(t *testing.T) {
	srv := streamServer(t, true, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) {
		fmt.Fprint(w, "data: secure\n\n")
		flush()
		hold(r, quit)
	})
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if got := runAsync(t, newVU(t, nil), `sse.open("`+srv.URL+`")`); !strings.Contains(got, "certificate") {
		t.Errorf("without the CA: %q", got)
	}
	got := runAsync(t, newVU(t, nil), `const s = sse.open("`+srv.URL+`", {ca: `+fmt.Sprintf("%q", ca)+`});
		const ev = await s.next(5000); s.close(); return ev.data;`)
	if got != "secure" {
		t.Errorf("with the CA: %q", got)
	}
	if got := runAsync(t, newVU(t, nil), `sse.open("`+srv.URL+`", {ca: "not a certificate"})`); !strings.Contains(got, "no PEM certificate") {
		t.Errorf("a bad CA: %q", got)
	}
}

// reconnectServer ends its first stream after one event and an id; a second
// connection gets reply, and its Last-Event-ID is recorded.
func reconnectServer(t *testing.T, second func(w http.ResponseWriter)) (*httptest.Server, *string) {
	t.Helper()
	quit := make(chan struct{})
	var mu sync.Mutex
	n := 0
	var lastID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		first := n == 1
		if !first {
			lastID = r.Header.Get("Last-Event-ID")
		}
		mu.Unlock()
		if first {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "retry: 20\nid: 1\ndata: first\n\n")
			return
		}
		second(w)
		w.(http.Flusher).Flush()
		hold(r, quit)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(quit) })
	return srv, &lastID
}

func TestReconnectResumesFromTheLastEventID(t *testing.T) {
	srv, lastID := reconnectServer(t, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "id: 2\ndata: second\n\n")
	})
	got := runAsync(t, newVU(t, nil), `const s = sse.open("`+srv.URL+`", {reconnect: true});
		const a = await s.next(5000); const b = await s.next(5000); s.close();
		return [a.data, a.id, b.data, b.id].join("|");`)
	if got != "first|1|second|2" || *lastID != "1" {
		t.Errorf("got %q, Last-Event-ID %q", got, *lastID)
	}
}

// A connection dropped inside an event resumes from the last event the
// stream dispatched, so the server sends the cut-off event again.
func TestReconnectAfterADropMidEventResumesFromTheLastDispatchedEvent(t *testing.T) {
	quit := make(chan struct{})
	var mu sync.Mutex
	var n int
	var resumed string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		mu.Lock()
		n++
		first := n == 1
		if !first {
			resumed = r.Header.Get("Last-Event-ID")
		}
		mu.Unlock()
		if first {
			fmt.Fprint(w, "retry: 20\nid: 1\ndata: one\n\nid: 2\ndata: tw")
			return
		}
		fmt.Fprint(w, "id: 2\ndata: two\n\n")
		w.(http.Flusher).Flush()
		hold(r, quit)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(quit) })
	got := runAsync(t, newVU(t, nil), `const s = sse.open("`+srv.URL+`", {reconnect: true});
		const a = await s.next(5000); const b = await s.next(5000); s.close();
		return [a.data, a.id, b.data, b.id].join("|");`)
	mu.Lock()
	defer mu.Unlock()
	if got != "one|1|two|2" || resumed != "1" {
		t.Errorf("got %q, Last-Event-ID %q", got, resumed)
	}
}

func TestReconnectStopsWhenTheServerRefuses(t *testing.T) {
	srv, _ := reconnectServer(t, func(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) })
	got := runAsync(t, newVU(t, nil), `const s = sse.open("`+srv.URL+`", {reconnect: true});
		const a = await s.next(5000); let end; try { await s.next(5000) } catch (e) { end = e.message } s.close();
		return a.data + "|" + end;`)
	if !strings.HasPrefix(got, "first|sse ") || !strings.Contains(got, "answered 204") {
		t.Errorf("got %q", got)
	}
}

func TestWithoutReconnectAClosedStreamStaysClosed(t *testing.T) {
	srv, _ := reconnectServer(t, func(w http.ResponseWriter) { t.Error("reconnected without reconnect: true") })
	got := runAsync(t, newVU(t, nil), `const s = sse.open("`+srv.URL+`");
		await s.next(5000); let end; try { await s.next(5000) } catch (e) { end = e.message } return end;`)
	if !strings.HasSuffix(got, ": the stream ended") {
		t.Errorf("got %q", got)
	}
}

func abcServer(t *testing.T, end bool) *httptest.Server {
	return streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) {
		fmt.Fprint(w, "data: a\n\ndata: b\n\ndata: c\n\n")
		flush()
		if !end {
			hold(r, quit)
		}
	})
}

func TestReadUntilStopsAtTheFirstEventThatMatches(t *testing.T) {
	srv := abcServer(t, false)
	got := runAsync(t, newVU(t, nil), `const evs = await sse.readUntil("`+srv.URL+`", {timeoutMs: 5000, until: (ev) => ev.data === "b"});
		return evs.map((e) => e.data).join(",");`)
	if got != "a,b" {
		t.Errorf("got %q", got)
	}
}

func TestReadUntilStopsAtACount(t *testing.T) {
	srv := abcServer(t, false)
	got := runAsync(t, newVU(t, nil), `return (await sse.readUntil("`+srv.URL+`", {timeoutMs: 5000, count: 2})).map((e) => e.data).join(",");`)
	if got != "a,b" {
		t.Errorf("got %q", got)
	}
}

func TestReadUntilWithNoConditionReadsToTheEnd(t *testing.T) {
	srv := abcServer(t, true)
	got := runAsync(t, newVU(t, nil), `return (await sse.readUntil("`+srv.URL+`", {timeoutMs: 5000})).map((e) => e.data).join(",");`)
	if got != "a,b,c" {
		t.Errorf("got %q", got)
	}
}

func TestReadUntilRejects(t *testing.T) {
	held, ended := abcServer(t, false), abcServer(t, true)
	refused := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(refused.Close)
	for _, tc := range []struct{ name, js, want string }{
		{"at its timeout", `await sse.readUntil("` + held.URL + `", {timeoutMs: 200, until: () => false})`, "no matching event within 200ms (3 events read)"},
		{"when the stream ends first", `await sse.readUntil("` + ended.URL + `", {timeoutMs: 5000, count: 4})`, "the stream ended after 3 events"},
		{"with what until threw", `await sse.readUntil("` + held.URL + `", {timeoutMs: 5000, until: () => { throw new Error("bad predicate") }})`, "bad predicate"},
		{"without a timeout", `await sse.readUntil("` + held.URL + `", {count: 1})`, "readUntil needs timeoutMs"},
		{"with an until that is no function", `await sse.readUntil("` + held.URL + `", {timeoutMs: 100, until: "b"})`, "until must be a function"},
		{"when the server refuses the stream", `await sse.readUntil("` + refused.URL + `", {timeoutMs: 1000}).catch((e) => { throw new Error("rejected: " + e.message) })`, "rejected: sse " + refused.URL + ": the server answered 404"},
	} {
		if got := runAsync(t, newVU(t, nil), tc.js); !strings.HasPrefix(got, "ERR ") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// What until throws reaches the script as itself, so an expect inside it
// fails with its own class and message.
func TestReadUntilRejectsWithWhatUntilThrewItself(t *testing.T) {
	srv := abcServer(t, false)
	got := runAsync(t, newVU(t, nil), `class Halt extends Error {}
		try { await sse.readUntil("`+srv.URL+`", {timeoutMs: 5000, until: () => { throw new Halt("no") }}); return "resolved"; }
		catch (e) { return [e instanceof Halt, e.message].join("|"); }`)
	if got != "true|no" {
		t.Errorf("got %q", got)
	}
}

// Pending next() calls are served in the order they were made.
func TestPendingNextCallsAreServedInOrder(t *testing.T) {
	srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) {
		time.Sleep(20 * time.Millisecond)
		fmt.Fprint(w, "data: 1\n\ndata: 2\n\n")
		flush()
		hold(r, quit)
	})
	rt := newVU(t, nil)
	for i := 0; i < 50; i++ {
		got := runAsync(t, rt, `const s = sse.open("`+srv.URL+`");
			const evs = await Promise.all([s.next(5000), s.next(5000)]); s.close();
			return evs.map((e) => e.data).join("");`)
		if got != "12" {
			t.Fatalf("run %d: got %q, want 12", i, got)
		}
	}
}

// Pending next() calls settle in the order they were made, so each sees the
// events in the order they came and a race takes the first.
func TestPendingNextCallsSettleInOrder(t *testing.T) {
	srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) {
		time.Sleep(20 * time.Millisecond)
		fmt.Fprint(w, "data: 1\n\ndata: 2\n\ndata: 3\n\ndata: 4\n\n")
		flush()
		hold(r, quit)
	})
	rt := newVU(t, nil)
	for i := 0; i < 50; i++ {
		got := runAsync(t, rt, `const s = sse.open("`+srv.URL+`"); const order = [];
			const first = await Promise.race([s.next(5000), s.next(5000)]);
			await Promise.all([s.next(5000), s.next(5000)].map((p) => p.then((e) => order.push(e.data))));
			s.close(); return first.data + "|" + order.join("");`)
		if got != "1|34" {
			t.Fatalf("run %d: got %q, want 1|34", i, got)
		}
	}
}

// A stream that floods readUntil still ends it at timeoutMs, and the VU's
// event loop stays free for its timers meanwhile.
func TestReadUntilEndsAtItsTimeoutUnderAFlood(t *testing.T) {
	srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) {
		// The flood stops on its own, so a readUntil that ignores its timeout
		// fails the test instead of filling the memory.
		for stop := time.Now().Add(2 * time.Second); time.Now().Before(stop); {
			select {
			case <-r.Context().Done():
				return
			case <-quit:
				return
			default:
			}
			fmt.Fprint(w, strings.Repeat("data: x\n\n", 200))
			flush()
		}
	})
	start := time.Now()
	got := runAsync(t, newVU(t, nil), `let timerAt = 0; const t0 = Date.now(); setTimeout(() => { timerAt = Date.now() - t0 }, 100);
		let m; try { await sse.readUntil("`+srv.URL+`", {timeoutMs: 300, until: () => false}) } catch (e) { m = e.message }
		return [m.includes("no matching event within 300ms"), timerAt > 0 && timerAt < 250].join("|");`)
	if got != "true|true" {
		t.Errorf("got %q", got)
	}
	if took := time.Since(start); took > 700*time.Millisecond {
		t.Errorf("took %v", took)
	}
}

// A VU held past readUntil's timeoutMs finds it timed out: the clock
// decides, whatever arrived or ended in time meanwhile.
func TestReadUntilHeldPastItsTimeoutRejects(t *testing.T) {
	for name, tc := range map[string]struct {
		body  string
		until string
		ends  time.Duration // when the server ends the stream; 0 holds it open
	}{
		"a match in time":     {"event: done\ndata: a\n\n", `until: (e) => e.event === "done"`, 0},
		"an end in time":      {"data: a\n\n", "", 50 * time.Millisecond},
		"an end past timeout": {"data: a\n\n", "", 400 * time.Millisecond},
		"no match, late end":  {"data: a\n\n", "until: () => false", 400 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) {
				time.Sleep(50 * time.Millisecond)
				fmt.Fprint(w, tc.body)
				flush()
				if tc.ends == 0 {
					hold(r, quit)
				}
				time.Sleep(tc.ends - 50*time.Millisecond)
			})
			got := runAsync(t, newVU(t, nil), `const p = sse.readUntil("`+srv.URL+`", {timeoutMs: 300, `+tc.until+`}); block(500);
				return (await p).map((e) => e.data).join(",");`)
			if !strings.Contains(got, "readUntil: no matching event within 300ms") {
				t.Errorf("got %q, want the timeout", got)
			}
		})
	}
}

// A wait too long for a Duration is the longest one, never a timer that
// fires at once.
func TestAWaitPastTheLongestDurationDoesNotWrap(t *testing.T) {
	srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) {
		time.Sleep(100 * time.Millisecond)
		fmt.Fprint(w, "data: late\n\n")
		flush()
		hold(r, quit)
	})
	// 1e13 ms in nanoseconds wraps an int64 to a negative Duration.
	got := runAsync(t, newVU(t, nil), `const s = sse.open("`+srv.URL+`", {timeoutMs: 1e13, retryMs: 1e13});
		const ev = await s.next(1e13); s.close(); return ev.data;`)
	if got != "late" {
		t.Errorf("got %q", got)
	}
}

// When the VU stops, a pending next() rejects at once and says so.
func TestTheVUsEndRejectsAPendingNext(t *testing.T) {
	srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) { hold(r, quit) })
	rt := newVU(t, nil)
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	rt.VU.CtxField = ctx
	if err := rt.VU.Runtime().Set("stopVU", stop); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	got := runAsync(t, rt, `const s = sse.open("`+srv.URL+`"); const p = s.next(30000); stopVU(); await p;`)
	if !strings.HasPrefix(got, "ERR sse ") || !strings.HasSuffix(got, ": the VU stopped") {
		t.Errorf("got %q", got)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %v", took)
	}
}

// A stream sends the VU's cookies, as k6/http does.
func TestAStreamSendsTheVUsCookies(t *testing.T) {
	var got string
	srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) {
		got = r.Header.Get("Cookie")
		fmt.Fprint(w, "data: in\n\n")
		flush()
		hold(r, quit)
	})
	rt := newVU(t, nil)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(srv.URL)
	jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "s1"}})
	rt.VU.StateField.CookieJar = jar
	if out := runAsync(t, rt, `const s = sse.open("`+srv.URL+`"); const ev = await s.next(5000); s.close(); return ev.data;`); out != "in" || got != "session=s1" {
		t.Errorf("got %q, Cookie %q", out, got)
	}
}

// readUntil returns once the stream is open, so an action the script takes
// right after it cannot fire its event before the stream listens.
func TestReadUntilListensBeforeItReturns(t *testing.T) {
	var mu sync.Mutex
	var subs []chan string
	quit := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/act" {
			mu.Lock()
			for _, s := range subs {
				s <- "paid"
			}
			mu.Unlock()
			return
		}
		ch := make(chan string, 1)
		mu.Lock()
		subs = append(subs, ch)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case msg := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", msg)
			w.(http.Flusher).Flush()
			hold(r, quit)
		case <-r.Context().Done():
		case <-quit:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(quit) })
	rt := newVU(t, nil)
	if err := rt.VU.Runtime().Set("act", func() { _, _ = http.Get(srv.URL + "/act") }); err != nil {
		t.Fatal(err)
	}
	got := runAsync(t, rt, `const p = sse.readUntil("`+srv.URL+`/events", {timeoutMs: 5000, count: 1}); act(); return (await p)[0].data;`)
	if got != "paid" {
		t.Errorf("got %q", got)
	}
}

// Every event handed to the script, through next, poll or readUntil, and
// every array poll or readUntil answers, empty too, is logged as the very
// object the script got, for tree.js's audit trace; takeReads hands them over
// once. (RYS-10570, RYS-10844)
func TestHandedEventsAreLoggedForTreeJS(t *testing.T) {
	srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) {
		fmt.Fprint(w, "data: a\n\ndata: b\n\ndata: c\n\n")
		flush()
		hold(r, quit)
	})
	got := runAsync(t, newVU(t, nil), `const unasked = await sse.readUntil("`+srv.URL+`", {timeoutMs: 5000, count: 1});
		const kept = sse.takeReads().length;
		const s = sse.open("`+srv.URL+`");
		const first = await s.next(5000); block(300);
		const rest = s.poll(); const none = s.poll(); s.close();
		const more = await sse.readUntil("`+srv.URL+`", {timeoutMs: 5000, count: 1});
		const reads = sse.takeReads();
		const events = reads.filter((r) => !Array.isArray(r)).map((e) => e.data).join(",");
		return [kept, events, reads[0] === first, reads[1] === rest[0], reads[3] === rest, reads[4] === none,
		 reads[5] === more[0], reads[6] === more, reads.length, sse.takeReads().length].join("|");`)
	if want := "0|a,b,c,a|true|true|true|true|true|true|7|0"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
