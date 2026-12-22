// Package sse is the k6 extension k6/x/rystic/sse, a server-sent events client
// that never parks the VU. open() returns once the server has answered the
// stream's headers; a goroutine then reads events into a buffer while the VU
// goes on with HTTP calls, browser steps or bridge verbs. next() is a promise
// settled on the VU's event loop, poll() drains the buffer without waiting,
// and readUntil() reads one stream until a condition holds.
//
// A stream takes k6's own HTTP transport, so the proxy, TLS and hosts
// settings k6/http has route it the same way; the proxy and ca options route
// one stream differently.
package sse

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/grafana/sobek"
	"go.k6.io/k6/js/modules"
)

// defaultOpenTimeout bounds open() when the script sets no timeoutMs: k6/http's
// own default request timeout.
const defaultOpenTimeout = 60 * time.Second

// defaultRetry is the wait before a reconnection when the server sent no
// retry field: Chromium's EventSource default, which the stream stands in for.
const defaultRetry = 3 * time.Second

var (
	errEnded  = errors.New("the stream ended")
	errClosed = errors.New("closed")
	errVUDone = errors.New("the VU stopped")
)

// timeoutError is a wait for an event that ran out.
type timeoutError struct {
	url  string
	wait time.Duration
}

func (e *timeoutError) Error() string {
	return fmt.Sprintf("sse %s: no event within %v", e.url, e.wait)
}

// millis is n milliseconds, the longest Duration when n is longer.
func millis(n int64) time.Duration {
	switch {
	case n <= 0:
		return 0
	case n > math.MaxInt64/int64(time.Millisecond):
		return math.MaxInt64
	}
	return time.Duration(n) * time.Millisecond
}

func init() {
	modules.Register("k6/x/rystic/sse", new(RootModule))
}

// RootModule is k6/x/rystic/sse as k6 registers it.
type RootModule struct{}

// NewModuleInstance gives each VU its own API.
func (*RootModule) NewModuleInstance(vu modules.VU) modules.Instance {
	return &instance{api: &API{vu: vu}}
}

type instance struct{ api *API }

func (i *instance) Exports() modules.Exports { return modules.Exports{Default: i.api} }

// API is the module's default export. reads are the events, and the arrays
// of them poll and readUntil answer, handed to the script since tree.js last
// took them, so its audit trace knows they came from a live stream, an empty
// array too (RYS-10570, RYS-10844).
type API struct {
	vu      modules.VU
	reads   []sobek.Value
	keeping bool
	capture *Capture
}

// TakeReads is tree.js's: every event and array handed to the script since
// its last call, oldest first. Events are kept only from its first call on, so a
// script that never calls it keeps none (RYS-10570).
func (a *API) TakeReads() []sobek.Value {
	out := append([]sobek.Value{}, a.reads...)
	a.reads, a.keeping = nil, true
	return out
}

type options struct {
	headers     map[string]string
	timeout     time.Duration
	timeoutSet  bool
	proxy       *url.URL
	ca          []byte
	lastEventID string
	reconnect   bool
	retry       time.Duration
	until       sobek.Callable
	count       int64
}

func present(v sobek.Value) bool {
	return v != nil && !sobek.IsUndefined(v) && !sobek.IsNull(v)
}

func parseOptions(rt *sobek.Runtime, v sobek.Value) (options, error) {
	o := options{timeout: defaultOpenTimeout, retry: defaultRetry}
	if !present(v) {
		return o, nil
	}
	obj := v.ToObject(rt)
	if h := obj.Get("headers"); present(h) {
		ho := h.ToObject(rt)
		o.headers = map[string]string{}
		for _, k := range ho.Keys() {
			o.headers[k] = ho.Get(k).String()
		}
	}
	if t := obj.Get("timeoutMs"); present(t) {
		if t.ToInteger() <= 0 {
			return o, errors.New("sse: timeoutMs must be a positive number of milliseconds")
		}
		o.timeout, o.timeoutSet = millis(t.ToInteger()), true
	}
	if p := obj.Get("proxy"); present(p) {
		u, err := url.Parse(p.String())
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return o, fmt.Errorf("sse: proxy %q is not an http or https URL", p.String())
		}
		o.proxy = u
	}
	if c := obj.Get("ca"); present(c) {
		o.ca = []byte(c.String())
	}
	if id := obj.Get("lastEventId"); present(id) {
		o.lastEventID = id.String()
	}
	o.reconnect = obj.Get("reconnect") != nil && obj.Get("reconnect").ToBoolean()
	if r := obj.Get("retryMs"); present(r) {
		if r.ToInteger() < 0 {
			return o, errors.New("sse: retryMs must not be negative")
		}
		o.retry = millis(r.ToInteger())
	}
	if u := obj.Get("until"); present(u) {
		fn, ok := sobek.AssertFunction(u)
		if !ok {
			return o, errors.New("sse: until must be a function")
		}
		o.until = fn
	}
	if c := obj.Get("count"); present(c) {
		if c.ToInteger() <= 0 {
			return o, errors.New("sse: count must be a positive number")
		}
		o.count = c.ToInteger()
	}
	return o, nil
}

// client is k6's transport, or a clone of it with the stream's own proxy or
// CA, and the VU's cookie jar, as k6/http has.
func (a *API) client(o options) (*http.Client, func(), error) {
	state := a.vu.State()
	if state == nil || state.Transport == nil {
		return nil, nil, errors.New("sse: open and readUntil run in VU code, not in the init context")
	}
	var jar http.CookieJar
	if state.CookieJar != nil {
		jar = state.CookieJar
	}
	if o.proxy == nil && len(o.ca) == 0 {
		return &http.Client{Transport: state.Transport, Jar: jar}, func() {}, nil
	}
	base, ok := state.Transport.(*http.Transport)
	if !ok {
		return nil, nil, fmt.Errorf("sse: proxy and ca need k6's own HTTP transport, not %T", state.Transport)
	}
	tr := base.Clone()
	if o.proxy != nil {
		tr.Proxy = http.ProxyURL(o.proxy)
	}
	if len(o.ca) > 0 {
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(o.ca) {
			return nil, nil, errors.New("sse: ca holds no PEM certificate")
		}
		cfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if tr.TLSClientConfig != nil {
			cfg = tr.TLSClientConfig.Clone()
		}
		cfg.RootCAs = pool
		tr.TLSClientConfig = cfg
	}
	return &http.Client{Transport: tr, Jar: jar}, tr.CloseIdleConnections, nil
}

// Stream is one open event stream.
type Stream struct {
	vu      modules.VU
	api     *API
	capture *Capture
	stream  int
	url     string
	client  *http.Client
	release func()
	opts    options
	ctx     context.Context
	cancel  context.CancelFunc

	mu       sync.Mutex
	buf      []Event // events no reader has taken; empty while readers wait
	readers  []*read // pending reads, served in the order they were made
	err      error
	closed   bool
	deadline time.Time     // when set, an event arriving later ends the stream
	within   time.Duration // the wait deadline ends
}

// result is what a read is served: an event, or why the stream stopped.
type result struct {
	ev  Event
	err error
}

// read is one read of the stream. It is served once, under the stream's lock,
// and settles on the VU's event loop, whose queue keeps the order reads were
// served in, so reads settle in the order they were made (RYS-10561).
type read struct {
	enqueue func(func() error)
	settle  func(result) error
	timer   *time.Timer
}

func (r *read) serve(res result) {
	if r.timer != nil {
		r.timer.Stop()
	}
	r.enqueue(func() error { return r.settle(res) })
}

// open connects within o.timeout and starts the reader; the stream lives
// until Close, the end of ctx, or its end without reconnect.
func (a *API) open(ctx context.Context, rawURL string, o options) (*Stream, error) {
	client, release, err := a.client(o)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &Stream{vu: a.vu, api: a, url: rawURL, client: client, release: release, opts: o, ctx: ctx, cancel: cancel}
	res, done, err := s.connect(o.lastEventID)
	if err != nil {
		cancel()
		release()
		return nil, fmt.Errorf("sse %s: %w", rawURL, err)
	}
	if c := a.capture; c != nil {
		if o.reconnect || o.proxy != nil || len(o.ca) > 0 || o.lastEventID != "" || res.Request.Response != nil {
			c.Lost = true
		}
		c.opened++
		s.capture, s.stream = c, c.opened
		s.observe("open", res.Request.URL.String(), 0, nil)
	}
	go s.run(res, done)
	return s, nil
}

func (s *Stream) connect(lastID string) (*http.Response, func(), error) {
	ctx, cancel := context.WithCancel(s.ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	for k, v := range s.opts.headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	timer := time.AfterFunc(s.opts.timeout, cancel)
	res, err := s.client.Do(req)
	if !timer.Stop() {
		if err == nil {
			res.Body.Close()
		}
		cancel()
		return nil, nil, fmt.Errorf("no answer within %v", s.opts.timeout)
	}
	if err != nil {
		cancel()
		return nil, nil, err
	}
	ctype, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || ctype != "text/event-stream" {
		res.Body.Close()
		cancel()
		if res.StatusCode != http.StatusOK {
			return nil, nil, fmt.Errorf("the server answered %d, not a stream", res.StatusCode)
		}
		return nil, nil, fmt.Errorf("the server answered 200 with %q, not text/event-stream", res.Header.Get("Content-Type"))
	}
	return res, cancel, nil
}

// run reads events into the buffer, reconnecting after the server's retry
// when the stream asked for it, until the stream ends.
func (s *Stream) run(res *http.Response, done func()) {
	defer s.release()
	lastID, retry := s.opts.lastEventID, s.opts.retry
	for {
		d := newDecoder(res.Body, lastID)
		var err error
		for {
			var ev Event
			if ev, err = d.next(); err != nil {
				break
			}
			ev.At = time.Now()
			s.push(ev)
		}
		res.Body.Close()
		done()
		lastID = d.lastID
		if d.retrySet {
			retry = d.retry
		}
		if s.ctx.Err() != nil || !s.opts.reconnect {
			s.end(err)
			return
		}
		select {
		case <-time.After(retry):
		case <-s.ctx.Done():
			s.end(s.ctx.Err())
			return
		}
		if res, done, err = s.connect(lastID); err != nil {
			s.end(err)
			return
		}
	}
}

// push hands an event to the read waiting longest, or buffers it. An event
// past the stream's deadline ends the stream instead, since nothing read
// after it counts.
func (s *Stream) push(ev Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.deadline.IsZero() && ev.At.After(s.deadline) {
		s.stop(&timeoutError{s.url, s.within})
		s.cancel()
		return
	}
	if len(s.readers) > 0 {
		r := s.readers[0]
		s.readers = s.readers[1:]
		r.serve(result{ev: ev})
		return
	}
	s.buf = append(s.buf, ev)
}

// end records why the stream stopped (closed by the script, the VU's end, the
// server's end, or a read or reconnection error) and tells every pending read.
func (s *Stream) end(cause error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop(cause)
}

// stop is end with s.mu held; a stream stops once, for its first cause.
func (s *Stream) stop(cause error) {
	if s.err != nil {
		return
	}
	switch {
	case s.closed:
		cause = errClosed
	case s.ctx.Err() != nil:
		cause = errVUDone
	case cause == nil || errors.Is(cause, io.EOF):
		cause = errEnded
	}
	s.err = fmt.Errorf("sse %s: %w", s.url, cause)
	for _, r := range s.readers {
		r.serve(result{err: s.err})
	}
	s.readers = nil
}

// read serves settle a buffered event, or the stream's end once the buffer is
// read, at once; otherwise it queues the read behind those already waiting
// until an event, the stream's end, or wait runs out.
func (s *Stream) read(wait time.Duration, settle func(result) error) {
	r := &read{enqueue: s.vu.RegisterCallback(), settle: settle}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case len(s.buf) > 0:
		ev := s.buf[0]
		s.buf = s.buf[1:]
		r.serve(result{ev: ev})
		return
	case s.err != nil:
		r.serve(result{err: s.err})
		return
	}
	s.readers = append(s.readers, r)
	r.timer = time.AfterFunc(wait, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if i := slices.Index(s.readers, r); i >= 0 {
			s.readers = slices.Delete(s.readers, i, i+1)
			r.serve(result{err: &timeoutError{s.url, wait}})
		}
	})
}

// handed is ev as the script gets it, logged for tree.js; it runs on the
// VU's event loop.
func (s *Stream) handed(ev Event) sobek.Value {
	v := eventValue(s.vu.Runtime(), ev)
	s.observe("event", ev.Data, 0, v)
	s.api.keep(v)
	return v
}

// handedAll is the array of events as the script gets it, logged for tree.js.
func (s *Stream) handedAll(events []any) sobek.Value {
	v := s.vu.Runtime().NewArray(events...)
	s.observe("poll", "", len(events), v)
	s.api.keep(v)
	return v
}

func (a *API) keep(v sobek.Value) {
	if a.keeping {
		Stamp(a.vu.Runtime(), v)
		a.reads = append(a.reads, v)
	}
}

func eventValue(rt *sobek.Runtime, ev Event) sobek.Value {
	o := rt.NewObject()
	_ = o.Set("id", ev.ID)
	_ = o.Set("event", ev.Type)
	_ = o.Set("data", ev.Data)
	_ = o.Set("atMs", ev.At.UnixMilli())
	return o
}

// Open connects to url and returns once the server has answered with a 200
// text/event-stream; events read after that wait in the stream's buffer.
func (a *API) Open(rawURL string, opts sobek.Value) (*Stream, error) {
	o, err := parseOptions(a.vu.Runtime(), opts)
	if err != nil {
		return nil, err
	}
	s, err := a.open(a.vu.Context(), rawURL, o)
	if err != nil && a.capture != nil {
		a.capture.Lost = true
	}
	return s, err
}

// Next is a promise of the next unread event. It rejects after timeoutMs, or
// once the stream has ended and every buffered event has been read.
func (s *Stream) Next(timeoutMs int64) (*sobek.Promise, error) {
	if timeoutMs <= 0 {
		return nil, errors.New("sse: next(timeoutMs) needs a wait in milliseconds")
	}
	rt := s.vu.Runtime()
	p, resolve, reject := rt.NewPromise()
	s.read(millis(timeoutMs), func(res result) error {
		if res.err != nil {
			var timeout *timeoutError
			if c := s.api.capture; c != nil && (!errors.As(res.err, &timeout) || c != s.capture) {
				c.Lost = true
			}
			return reject(rt.NewGoError(res.err))
		}
		return resolve(s.handed(res.ev))
	})
	return p, nil
}

// Poll drains every buffered event without waiting.
func (s *Stream) Poll() sobek.Value {
	s.mu.Lock()
	// Poll still drains the buffer after disconnect, but it cannot
	// attest that nothing else arrived on a live stream. (RYS-11949)
	if c := s.api.capture; c != nil && (s.err != nil || s.closed) {
		c.Lost = true
	}
	evs := s.buf
	s.buf = nil
	s.mu.Unlock()
	out := make([]any, len(evs))
	for i, ev := range evs {
		out[i] = s.handed(ev)
	}
	return s.handedAll(out)
}

// Close ends the connection; a pending next() rejects once the buffer is read.
func (s *Stream) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancel()
}

// ReadUntil opens url, returns once the server has answered, and settles with
// every event read up to and including the first that until accepts (or the
// count-th). With neither, it reads until the stream ends. It rejects at
// timeoutMs, which covers the connection too, and never throws.
func (a *API) ReadUntil(rawURL string, opts sobek.Value) (*sobek.Promise, error) {
	if a.capture != nil {
		a.capture.Lost = true
	}
	rt := a.vu.Runtime()
	p, resolve, reject := rt.NewPromise()
	o, err := parseOptions(rt, opts)
	if err == nil && !o.timeoutSet {
		err = errors.New("sse: readUntil needs timeoutMs, the most it may wait")
	}
	if err != nil {
		return p, reject(rt.NewGoError(err))
	}
	end := time.Now().Add(o.timeout)
	s, err := a.open(a.vu.Context(), rawURL, o)
	if err != nil {
		return p, reject(rt.NewGoError(err))
	}
	s.mu.Lock()
	s.deadline, s.within = end, o.timeout
	s.mu.Unlock()
	var events []any
	finish := func(f func() error) (bool, error) {
		s.Close()
		return true, f()
	}
	// handle takes one read's result and says whether readUntil has settled.
	handle := func(res result) (bool, error) {
		if res.err != nil {
			if o.until == nil && o.count == 0 && errors.Is(res.err, errEnded) {
				return finish(func() error { return resolve(s.handedAll(events)) })
			}
			return finish(func() error { return reject(rt.NewGoError(readUntilError(s.url, res.err, len(events), o))) })
		}
		v := s.handed(res.ev)
		events = append(events, v)
		done := o.count > 0 && int64(len(events)) >= o.count
		if o.until != nil && !done {
			ok, err := o.until(sobek.Undefined(), v)
			if err != nil {
				return finish(func() error { return reject(thrown(err)) })
			}
			done = ok.ToBoolean()
		}
		if done {
			return finish(func() error { return resolve(s.handedAll(events)) })
		}
		return false, nil
	}
	// One event per turn of the event loop leaves the VU's timers their turns;
	// past timeoutMs the clock decides, as for a branch body (RYS-10561).
	var step func()
	step = func() {
		s.read(time.Until(end), func(res result) error {
			if time.Now().After(end) {
				res = result{err: &timeoutError{s.url, o.timeout}}
			}
			if done, err := handle(res); done || err != nil {
				return err
			}
			step()
			return nil
		})
	}
	step()
	return p, nil
}

// thrown is the value a script function threw, so it reaches the script as
// itself and not wrapped in a Go error.
func thrown(err error) any {
	var ex *sobek.Exception
	if errors.As(err, &ex) {
		return ex.Value()
	}
	return err
}

// readUntilError says why a stream stopped before readUntil's condition held.
func readUntilError(rawURL string, err error, n int, o options) error {
	var te *timeoutError
	switch {
	case errors.As(err, &te):
		return fmt.Errorf("sse %s: readUntil: no matching event within %v (%d events read)", rawURL, o.timeout, n)
	case errors.Is(err, errEnded):
		return fmt.Errorf("sse %s: readUntil: the stream ended after %d events, before the condition held", rawURL, n)
	default:
		return fmt.Errorf("readUntil stopped after %d events: %w", n, err)
	}
}
