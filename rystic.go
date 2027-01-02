// Package rystic is the k6 extension k6/x/rystic. Each verb a journey calls is
// one JSON request to the loopback bridge the runner serves for this k6
// process: RYSTIC_BRIDGE is its base URL and RYSTIC_BRIDGE_TOKEN its bearer.
// The runner holds every simulator credential and owns snapshots, deadlines
// and the verdict ledger; this module only carries requests and answers.
//
// The module imports nothing but the standard library, k6 and k6's sobek
// runtime, so a k6 binary built with it links no private code. README.md documents the bridge
// protocol and the license boundary.
package rystic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"time"

	"github.com/grafana/sobek"
	"go.k6.io/k6/js/modules"

	// k6/x/rystic/sse, k6/x/rystic/tree and k6/x/rystic/shortcuts are built
	// into every binary that has k6/x/rystic.
	_ "github.com/Rystic-Inc/xk6-rystic/shortcuts"
	"github.com/Rystic-Inc/xk6-rystic/sse"
	_ "github.com/Rystic-Inc/xk6-rystic/tree"
	_ "github.com/Rystic-Inc/xk6-rystic/web"
)

func init() {
	modules.Register("k6/x/rystic", new(RootModule))
}

// RootModule is k6/x/rystic as k6 registers it.
type RootModule struct{}

// NewModuleInstance reads the bridge from the VU's environment. A missing
// bridge is reported by the first verb, so importing the module never fails.
func (*RootModule) NewModuleInstance(vu modules.VU) modules.Instance {
	lookup := os.LookupEnv
	if env := vu.InitEnv(); env != nil && env.LookupEnv != nil {
		lookup = env.LookupEnv
	}
	b, err := newBridge(lookup)
	return &instance{api: &API{vu: vu, bridge: b, bridgeErr: err}}
}

type instance struct{ api *API }

func (i *instance) Exports() modules.Exports { return modules.Exports{Default: i.api} }

// API is the module's default export. Every method runs on the VU's event
// loop and throws the bridge's refusal as a JavaScript error.
type API struct {
	vu        modules.VU
	bridge    *bridge
	bridgeErr error
	copyCtx   *copyContext
	// deadline is the epoch millisecond past which a body is late; fenced
	// says one is set.
	deadline int64
	fenced   bool
	// reads are the world reads (diff, calls, received, barrierWait,
	// barriers, sql, appLog) handed to the script since tree.js last took them, kept
	// once it first asks.
	reads    []Read
	keeping  bool
	position int
	ordinals map[string]int
	streams  *sse.Capture
	objects  *objectWindow
}

// Read is one value a verb read from the world, as the script was handed
// it, so tree.js's audit trace knows the value came from a simulator or the
// receiver (RYS-10570).
type Read struct {
	Ordinal int         `js:"ordinal"`
	Source  string      `js:"source"`
	Value   sobek.Value `js:"value"`
}

// treeVerbs are the verbs tree.js sends around a body. Past the body's
// deadline every other verb throws without reaching the bridge, so a body
// that cannot be cancelled cannot touch the runner either (RYS-10561).
var treeVerbs = map[string]bool{
	"registerTree": true, "nextBranch": true, "branchPointBegin": true,
	"branchPointEnd": true, "branchBegin": true, "branchClosing": true,
	"branchEnd": true,
}

type copyContext struct {
	AppKeys, BrowserKeys []string
	Copy                 int
	Apps                 json.RawMessage
	BrowserApps          json.RawMessage
}

func (a *API) ctx() context.Context {
	if c := a.vu.Context(); c != nil {
		return c
	}
	return context.Background()
}

func (a *API) raw(verb string, args any, wait time.Duration) (json.RawMessage, error) {
	return a.rawContext(a.ctx(), verb, args, wait)
}

func (a *API) rawContext(ctx context.Context, verb string, args any, wait time.Duration) (json.RawMessage, error) {
	if a.bridgeErr != nil {
		return nil, fmt.Errorf("rystic.%s: %w", verb, a.bridgeErr)
	}
	if !treeVerbs[verb] && a.fenced && time.Now().UnixMilli() > a.deadline {
		return nil, fmt.Errorf("rystic.%s: the body is past its deadline, and its worker is stopping", verb)
	}
	if a.ordinals != nil {
		switch verb {
		case "sql", "received", "diff", "calls", "inbox":
			a.position++
			a.ordinals[verb]++
		}
	}
	return a.bridge.call(ctx, verb, args, wait)
}

// EvidenceAction joins this VU's bridge reads to tree.js's current action.
// Zero turns tagging off between windows. (RYS-11934)
func (a *API) EvidenceAction(action uint32) {
	if a.bridge != nil {
		if action == 0 {
			a.ordinals = nil
			a.position = 0
		} else if a.ordinals == nil {
			a.ordinals = map[string]int{}
		}
		a.bridge.action = action
	}
}

// EvidencePosition counts bridge reads including intermediate polls,
// not just the answers returned to the worker. (RYS-11934)
func (a *API) EvidencePosition() int { return a.position }

// Deadline is tree.js's: past the epoch millisecond at, read on the clock
// Date.now reads, every verb but tree.js's own throws, so a body the module
// fences off reads its deadline as passed too. null lifts it; tree.js sets it
// as each body starts (RYS-10561).
func (a *API) Deadline(at sobek.Value) error {
	if at != nil && sobek.IsNull(at) {
		a.fenced = false
		return nil
	}
	ms := math.NaN()
	switch v := exported(at).(type) {
	case int64:
		ms = float64(v)
	case float64:
		ms = v
	}
	if !(ms >= 0) {
		return errors.New("rystic.deadline: takes a number of epoch milliseconds, or null")
	}
	a.fenced = ms < math.MaxInt64
	if a.fenced {
		a.deadline = int64(ms)
	}
	return nil
}

// exported is v's Go value; nil for a missing argument.
func exported(v sobek.Value) any {
	if v == nil {
		return nil
	}
	return v.Export()
}

// do runs one verb and hands its result to the script as JSON.parse builds it.
func (a *API) do(verb string, args any, wait time.Duration) (sobek.Value, error) {
	raw, err := a.raw(verb, args, wait)
	if err != nil {
		return nil, err
	}
	return a.parse(raw)
}

// world runs a verb that reads the world and logs what it handed back.
func (a *API) world(verb string, args any, wait time.Duration) (sobek.Value, error) {
	v, err := a.do(verb, args, wait)
	if err == nil && a.keeping {
		sse.Stamp(a.vu.Runtime(), v)
		a.reads = append(a.reads, Read{a.ordinals[verb], "rystic." + verb, v})
	}
	return v, err
}

// StampOf is tree.js's: the JSON a read had when this module or k6/x/rystic/sse
// handed it to the script, or undefined for none (RYS-10914).
func (a *API) StampOf(v sobek.Value) sobek.Value {
	return sse.StampOf(v)
}

// TakeReads is tree.js's: every world read since its last call, oldest
// first. Reads are kept only from its first call on, so a script that never
// calls it keeps none (RYS-10570).
func (a *API) TakeReads() []Read {
	out := append([]Read{}, a.reads...)
	a.reads, a.keeping = nil, true
	return out
}

func (a *API) parse(raw json.RawMessage) (sobek.Value, error) {
	rt := a.vu.Runtime()
	parse, ok := sobek.AssertFunction(rt.Get("JSON").ToObject(rt).Get("parse"))
	if !ok {
		return nil, errors.New("rystic: the runtime has no JSON.parse")
	}
	return parse(sobek.Undefined(), rt.ToValue(string(raw)))
}

type simArgs struct {
	Simulator string `json:"simulator"`
}

type named struct {
	Name string `json:"name"`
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

// Reset puts every simulator and app store of this copy back to boot.
func (a *API) Reset() (sobek.Value, error) { return a.do("reset", nil, 0) }

// Snapshot takes a named snapshot of every simulator and app store of this copy.
func (a *API) Snapshot(name string) (sobek.Value, error) {
	return a.do("snapshot", named{name}, 0)
}

// Restore returns this copy to a named snapshot.
func (a *API) Restore(name string) (sobek.Value, error) {
	return a.do("restore", named{name}, 0)
}

// Arm sets a control by its registry name; an empty simulator sets a
// stack-scoped control on every simulator of the copy.
func (a *API) Arm(simulator, control string, value any) (sobek.Value, error) {
	return a.do("arm", struct {
		Simulator string `json:"simulator"`
		Control   string `json:"control"`
		Value     any    `json:"value"`
	}{simulator, control, value}, 0)
}

// Off turns a control off.
func (a *API) Off(simulator, control string) (sobek.Value, error) {
	return a.do("off", struct {
		Simulator string `json:"simulator"`
		Control   string `json:"control"`
	}{simulator, control}, 0)
}

// Armed lists the fault and setting controls armed now, the clock aside; an
// empty simulator asks about every simulator of the copy.
func (a *API) Armed(simulator string) (sobek.Value, error) {
	return a.do("armed", simArgs{simulator}, 0)
}

// Mark sets a diff mark at now.
func (a *API) Mark(simulator, name string) (sobek.Value, error) {
	return a.do("mark", struct {
		Simulator string `json:"simulator"`
		Name      string `json:"name"`
	}{simulator, name}, 0)
}

// Diff is the world change since a mark; an empty mark is the last reset.
func (a *API) Diff(simulator, since string) (sobek.Value, error) {
	return a.world("diff", struct {
		Simulator string `json:"simulator"`
		Since     string `json:"since"`
	}{simulator, since}, 0)
}

type queryArgs struct {
	Simulator string         `json:"simulator"`
	Query     map[string]any `json:"query,omitempty"`
}

// Calls is the simulator's call log, filtered by the log's own parameters.
func (a *API) Calls(simulator string, query map[string]any) (sobek.Value, error) {
	return a.world("calls", queryArgs{simulator, query}, 0)
}

// Settle waits until the simulator's pending work is done; the query's
// timeout_ms is a wait the call asks for, so it is added to its deadline.
func (a *API) Settle(simulator string, query map[string]any) (sobek.Value, error) {
	return a.do("settle", queryArgs{simulator, query}, askedWait(query["timeout_ms"]))
}

// askedWait is a timeout_ms the runner serves as a wait: a number, a string
// of digits, or a list of one of them; the runner waits on no other. (RYS-11054)
func askedWait(v any) time.Duration {
	switch v := v.(type) {
	case int64:
		return millis(v)
	case float64:
		if v >= math.MaxInt64 {
			return math.MaxInt64
		}
		return millis(int64(v))
	case string:
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return millis(n)
		}
	case []any:
		if len(v) == 1 {
			return askedWait(v[0])
		}
	}
	return 0
}

// BarrierWait blocks until the named barrier holds a call or timeoutMs
// passes. Its state is the simulator's answer, so it is a world read.
// (RYS-11015)
func (a *API) BarrierWait(simulator, name string, timeoutMs int64) (sobek.Value, error) {
	return a.world("barrierWait", struct {
		Simulator string `json:"simulator"`
		Name      string `json:"name"`
		TimeoutMs int64  `json:"timeout_ms"`
	}{simulator, name, timeoutMs}, millis(timeoutMs))
}

// Barriers lists every barrier and what it holds, a world read. (RYS-11015)
func (a *API) Barriers(simulator string) (sobek.Value, error) {
	return a.world("barriers", simArgs{simulator}, 0)
}

// Clock sets or moves the simulated clock; an empty simulator moves every one.
func (a *API) Clock(simulator string, set map[string]any) (sobek.Value, error) {
	return a.do("clock", struct {
		Simulator string         `json:"simulator"`
		Set       map[string]any `json:"set"`
	}{simulator, set}, 0)
}

// Deliver sends a webhook delivery now.
func (a *API) Deliver(simulator string, ask map[string]any) (sobek.Value, error) {
	return a.do("deliver", struct {
		Simulator string         `json:"simulator"`
		Ask       map[string]any `json:"ask"`
	}{simulator, ask}, 0)
}

type sessionArgs struct {
	Simulator    string `json:"simulator"`
	User         string `json:"user"`
	SignUp       bool   `json:"sign_up,omitempty"`
	Password     string `json:"password,omitempty"`
	Code         string `json:"code,omitempty"`
	EmailedCode  bool   `json:"emailed_code,omitempty"`
	RealLifetime bool   `json:"real_lifetime,omitempty"`
}

// Session signs a user in (or up) on an auth simulator and returns the session
// token the app accepts, matching `rystic compose session`. (RYS-12423)
func (a *API) Session(simulator, user string, options map[string]any) (sobek.Value, error) {
	args := sessionArgs{Simulator: simulator, User: user}
	for k, v := range options {
		switch k {
		case "signUp":
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("rystic.session: signUp must be a boolean, got %T", v)
			}
			args.SignUp = b
		case "password":
			s, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("rystic.session: password must be a string, got %T", v)
			}
			args.Password = s
		case "code":
			s, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("rystic.session: code must be a string, got %T", v)
			}
			args.Code = s
		case "emailedCode":
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("rystic.session: emailedCode must be a boolean, got %T", v)
			}
			args.EmailedCode = b
		case "realLifetime":
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("rystic.session: realLifetime must be a boolean, got %T", v)
			}
			args.RealLifetime = b
		default:
			return nil, fmt.Errorf("rystic.session: takes signUp, password, code, emailedCode, realLifetime, not %s", k)
		}
	}
	if args.Code != "" && args.EmailedCode {
		return nil, errors.New("rystic.session: give code or emailedCode, not both")
	}
	return a.world("session", args, 0)
}

// Checkout pays a checkout session (its id, checkout URL, or client secret) on
// a payments simulator as email and returns the redirect Location URL,
// matching `rystic compose checkout`. (RYS-12423)
func (a *API) Checkout(simulator, ref, email string) (sobek.Value, error) {
	return a.world("checkout", struct {
		Simulator string `json:"simulator"`
		Ref       string `json:"ref"`
		Email     string `json:"email"`
	}{simulator, ref, email}, 0)
}

// Portal takes an action on a customer portal URL on a payments simulator and
// returns the redirect Location URL, matching `rystic compose portal`. (RYS-12423)
func (a *API) Portal(simulator, ref, action string) (sobek.Value, error) {
	return a.world("portal", struct {
		Simulator string `json:"simulator"`
		Ref       string `json:"ref"`
		Action    string `json:"action"`
	}{simulator, ref, action}, 0)
}

// Inbox returns every email message delivered to address on a mail simulator,
// matching `rystic compose inbox`. (RYS-12423)
func (a *API) Inbox(simulator, address string) (sobek.Value, error) {
	return a.world("inbox", struct {
		Simulator string `json:"simulator"`
		Address   string `json:"address"`
	}{simulator, address}, 0)
}

// pollInterval is how often a waiting verb asks again unless the journey
// names its own: until is the journey's own function, so only the VU can
// judge a list. (RYS-10925, RYS-11429)
var pollInterval = 500 * time.Millisecond

// Received lists the requests the stack's receiver took under a name. With a
// wait, {timeoutMs, until}, it asks again until the list holds a request
// until accepts, and throws past timeoutMs; only the list it returns is a
// read. (RYS-10925)
func (a *API) Received(name string, wait sobek.Value) (sobek.Value, error) {
	if wait == nil || sobek.IsUndefined(wait) {
		return a.world("received", named{name}, 0)
	}
	w, err := parseReceivedWait(wait)
	if err != nil {
		return nil, fmt.Errorf("rystic.received: %w", err)
	}
	end := time.Now().Add(w.timeout)
	ctx, cancel := context.WithDeadline(a.ctx(), end)
	defer cancel()
	var n int64
	expired := func() error {
		return fmt.Errorf("rystic.received: none of the %d requests the receiver took under %q within %v is one until accepts", n, name, w.timeout)
	}
	for {
		if time.Until(end) <= 0 {
			return nil, expired()
		}
		raw, err := a.rawContext(ctx, "received", named{name}, 0)
		if err != nil {
			if time.Until(end) <= 0 {
				return nil, expired()
			}
			return nil, err
		}
		v, err := a.parse(raw)
		if err != nil {
			return nil, err
		}
		if a.keeping {
			sse.Stamp(a.vu.Runtime(), v)
		}
		ordinal := a.ordinals["received"]
		var done bool
		n, done, err = w.holds(a.vu.Runtime(), v)
		if err != nil {
			return nil, err
		}
		if time.Until(end) <= 0 {
			return nil, expired()
		}
		if done {
			if a.keeping {
				a.reads = append(a.reads, Read{ordinal, "rystic.received", v})
			}
			return v, nil
		}
		left := time.Until(end)
		if left <= 0 {
			return nil, expired()
		}
		select {
		case <-a.ctx().Done():
			return nil, fmt.Errorf("rystic.received: %w", a.ctx().Err())
		case <-time.After(min(pollInterval, left)):
		}
	}
}

// receivedWait is what a waiting received waits for.
type receivedWait struct {
	timeout time.Duration
	until   sobek.Callable
}

func parseReceivedWait(v sobek.Value) (receivedWait, error) {
	var w receivedWait
	obj, ok := v.(*sobek.Object)
	if !ok {
		return w, errors.New("a wait is {timeoutMs, until}")
	}
	for _, k := range obj.Keys() {
		x := obj.Get(k)
		switch k {
		case "timeoutMs":
			switch exported(x).(type) {
			case int64, float64:
				if t := x.ToFloat(); t >= 1 && t < 1e15 {
					w.timeout = millis(int64(t))
				}
			}
			if w.timeout == 0 {
				return w, errors.New("timeoutMs is the most it waits, a positive number of milliseconds")
			}
		case "until":
			if w.until, ok = sobek.AssertFunction(x); !ok {
				return w, errors.New("until is a function of one request")
			}
		default:
			return w, fmt.Errorf("a wait takes timeoutMs and until, not %s", k)
		}
	}
	switch {
	case w.timeout == 0:
		return w, errors.New("a wait needs timeoutMs, the most it waits")
	case w.until == nil:
		return w, errors.New("a wait needs until, the request it waits for")
	}
	return w, nil
}

func (w receivedWait) holds(rt *sobek.Runtime, list sobek.Value) (int64, bool, error) {
	return accepts("received", w.until, rt, list)
}

// accepts says how many items the list verb answered holds and whether
// until, given each item and its index, accepts one, or with no until
// whether it holds any; until answers true or false, since a promise or a
// string reads as true whatever it decided. (RYS-10925, RYS-11429)
func accepts(verb string, until sobek.Callable, rt *sobek.Runtime, list sobek.Value) (int64, bool, error) {
	obj, ok := list.(*sobek.Object)
	if !ok || obj.ClassName() != "Array" {
		return 0, false, fmt.Errorf("rystic.%s: the bridge answered no list", verb)
	}
	n := obj.Get("length").ToInteger()
	if until == nil {
		return n, n > 0, nil
	}
	for i := range n {
		got, err := until(sobek.Undefined(), obj.Get(fmt.Sprint(i)), rt.ToValue(i))
		if err != nil {
			return n, false, err
		}
		accept, ok := got.Export().(bool)
		if !ok {
			return n, false, fmt.Errorf("rystic.%s: until answered %s, not true or false", verb, got.String())
		}
		if accept {
			return n, true, nil
		}
	}
	return n, false, nil
}

type sqlArgs struct {
	Service   string `json:"service"`
	Statement string `json:"statement"`
}

// Sql runs one statement in this copy's database service, where the runner
// runs it, and returns its rows as a world read: a write returns the rows
// its RETURNING names, or none. With a wait, {tries, intervalMs, until}, it
// runs the statement again until a row comes back, or one until accepts,
// and throws after tries runs; only the rows it returns are a read.
// (RYS-11429)
func (a *API) Sql(service, statement string, wait sobek.Value) (sobek.Value, error) {
	args := sqlArgs{service, statement}
	if wait == nil || sobek.IsUndefined(wait) {
		return a.world("sql", args, 0)
	}
	w, err := parseSQLWait(wait)
	if err != nil {
		return nil, fmt.Errorf("rystic.sql: %w", err)
	}
	for try := int64(1); ; try++ {
		raw, err := a.raw("sql", args, 0)
		if err != nil {
			return nil, err
		}
		v, err := a.parse(raw)
		if err != nil {
			return nil, err
		}
		if a.keeping {
			sse.Stamp(a.vu.Runtime(), v)
		}
		ordinal := a.ordinals["sql"]
		n, done, err := accepts("sql", w.until, a.vu.Runtime(), v)
		switch {
		case err != nil:
			return nil, err
		case done:
			if a.keeping {
				a.reads = append(a.reads, Read{ordinal, "rystic.sql", v})
			}
			return v, nil
		case try >= w.tries && w.until == nil:
			return nil, fmt.Errorf("rystic.sql: the statement returned no row in %d tries, %v apart", w.tries, w.interval)
		case try >= w.tries:
			return nil, fmt.Errorf("rystic.sql: none of the %d rows the statement returned on the last of %d tries is one until accepts", n, w.tries)
		}
		select {
		case <-a.ctx().Done():
			return nil, fmt.Errorf("rystic.sql: %w", a.ctx().Err())
		case <-time.After(w.interval):
		}
	}
}

// sqlWait is what a polling sql waits for: a row until accepts, or any row
// with no until, in at most tries runs of the statement, interval apart.
// v1 scenarios' until: {tries, interval} maps onto it. (RYS-11429)
type sqlWait struct {
	tries    int64
	interval time.Duration
	until    sobek.Callable
}

func parseSQLWait(v sobek.Value) (sqlWait, error) {
	w := sqlWait{interval: pollInterval}
	obj, ok := v.(*sobek.Object)
	if !ok {
		return w, errors.New("a wait is {tries, intervalMs, until}")
	}
	for _, k := range obj.Keys() {
		x := obj.Get(k)
		switch k {
		case "tries":
			if t, ok := wholeNumber(x); ok && t >= 1 {
				w.tries = t
				continue
			}
			return w, errors.New("tries is the most times the statement runs, a whole number from 1")
		case "intervalMs":
			t, ok := wholeNumber(x)
			if !ok {
				return w, errors.New("intervalMs is the wait between tries, a whole number of milliseconds from 0")
			}
			w.interval = millis(t)
		case "until":
			if w.until, ok = sobek.AssertFunction(x); !ok {
				return w, errors.New("until is a function of one row")
			}
		default:
			return w, fmt.Errorf("a wait takes tries, intervalMs and until, not %s", k)
		}
	}
	if w.tries == 0 {
		return w, errors.New("a wait needs tries, the most times the statement runs")
	}
	return w, nil
}

// wholeNumber is x as a whole number from 0 below 1e15, the bound received's
// timeoutMs keeps.
func wholeNumber(x sobek.Value) (int64, bool) {
	switch exported(x).(type) {
	case int64, float64:
		f := x.ToFloat()
		return int64(f), f >= 0 && f < 1e15 && f == math.Trunc(f)
	}
	return 0, false
}

type appArgs struct {
	Service  string             `json:"service"`
	Env      map[string]*string `json:"env,omitempty"`
	SinceMs  *int64             `json:"since_ms,omitempty"`
	Replicas *int64             `json:"replicas,omitempty"`
}

// StopApp stops one of the app's own services, as an outage of it would,
// until startApp or the body's end starts it again. (RYS-11813)
func (a *API) StopApp(service string) (sobek.Value, error) {
	return a.do("stopApp", appArgs{Service: service}, 0)
}

// ScaleApp scales one of the app's own services to replicas containers
// against the shared simulators and returns each replica's reachable URL.
// The body's end restores the original single container. (RYS-12246)
func (a *API) ScaleApp(service string, replicas sobek.Value) (sobek.Value, error) {
	n, ok := wholeNumber(replicas)
	if !ok || n < 1 {
		return nil, errors.New("rystic.scaleApp: takes a positive whole replica count")
	}
	return a.do("scaleApp", appArgs{Service: service, Replicas: &n}, 0)
}

// StartApp starts one of the app's own services. options.env starts it
// anew reading the environment the stack gave it with each name set to its
// string, or unset where null; the body's end puts the stack's own back.
// (RYS-11813)
func (a *API) StartApp(service string, options map[string]any) (sobek.Value, error) {
	args := appArgs{Service: service}
	for k, v := range options {
		env, ok := v.(map[string]any)
		if k != "env" || !ok {
			return nil, fmt.Errorf("rystic.startApp: takes the option env, an object of names to set (a string) or unset (null), not %s", k)
		}
		args.Env = make(map[string]*string, len(env))
		for name, x := range env {
			switch x := x.(type) {
			case nil:
				args.Env[name] = nil
			case string:
				args.Env[name] = &x
			default:
				return nil, fmt.Errorf("rystic.startApp: env.%s is a %T, not a string or null", name, x)
			}
		}
	}
	return a.do("startApp", args, 0)
}

// AppLog is what one of the app's own services wrote, its standard error
// among its output, as a world read: all its containers hold, or with
// options.sinceMs what they wrote from that epoch millisecond on.
// (RYS-11813)
func (a *API) AppLog(service string, options map[string]sobek.Value) (sobek.Value, error) {
	args := appArgs{Service: service}
	for k, v := range options {
		ms, ok := wholeNumber(v)
		if k != "sinceMs" || !ok {
			return nil, errors.New("rystic.appLog: takes the option sinceMs, a whole number of epoch milliseconds")
		}
		args.SinceMs = &ms
	}
	return a.world("appLog", args, 0)
}

type answerArgs struct {
	Name     string            `json:"name"`
	Statuses []int64           `json:"statuses"`
	Body     any               `json:"body,omitempty"`
	Path     string            `json:"path,omitempty"`
	Every    bool              `json:"every,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
}

// Answer has the stack's receiver answer the requests it takes under a
// name with statuses in turn, then 200. options.body gives each a body, a
// string as text and any other value as JSON; options.headers sets response
// headers, each value a string; options.path keeps them to one path;
// options.every makes the one status stand. It reads nothing, so tree.js
// files no read from it. (RYS-10819, RYS-11056)
func (a *API) Answer(name string, statuses sobek.Value, options map[string]any) (sobek.Value, error) {
	args := answerArgs{Name: name}
	var err error
	if args.Statuses, err = statusList(exported(statuses)); err != nil {
		return nil, fmt.Errorf("rystic.answer: %w", err)
	}
	for k, v := range options {
		ok := true
		switch k {
		case "body":
			args.Body = v
		case "path":
			args.Path, ok = v.(string)
		case "every":
			args.Every, ok = v.(bool)
		case "headers":
			args.Headers, ok = stringValues(v)
		default:
			return nil, fmt.Errorf("rystic.answer: takes the options body, path, headers and every, not %s", k)
		}
		if !ok && v != nil {
			return nil, fmt.Errorf("rystic.answer: %s is a %T", k, v)
		}
	}
	return a.do("answer", args, 0)
}

// stringValues is an object whose every value is a string.
func stringValues(v any) (map[string]string, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	out := make(map[string]string, len(m))
	for k, x := range m {
		if out[k], ok = x.(string); !ok {
			return nil, false
		}
	}
	return out, true
}

// statusList is a status or a list of them, each a whole number.
func statusList(v any) ([]int64, error) {
	list, ok := v.([]any)
	if !ok {
		list = []any{v}
	}
	out := make([]int64, 0, len(list))
	for _, x := range list {
		switch n := x.(type) {
		case int64:
			out = append(out, n)
		case float64:
			if n != math.Trunc(n) || math.Abs(n) >= math.MaxInt64 {
				return nil, fmt.Errorf("%v is not a status", n)
			}
			out = append(out, int64(n))
		default:
			return nil, fmt.Errorf("takes a status or a list of statuses, not %T", x)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("takes at least one status")
	}
	return out, nil
}

func (a *API) context() (*copyContext, error) {
	if a.copyCtx != nil {
		return a.copyCtx, nil
	}
	raw, err := a.raw("context", map[string]int{"app_reads": 1}, 0)
	if err != nil {
		return nil, err
	}
	c, err := parseContext(raw)
	if err != nil {
		return nil, fmt.Errorf("rystic.context: the bridge answered %w: %s", err, raw)
	}
	a.copyCtx = c
	return a.copyCtx, nil
}

// parseContext reads the context verb's answer; a missing or ill-typed member
// is an error, never copy 0 or no apps.
func parseContext(raw json.RawMessage) (*copyContext, error) {
	var m struct {
		AppReads    json.RawMessage `json:"app_reads"`
		Copy        json.RawMessage `json:"copy"`
		Apps        json.RawMessage `json:"apps"`
		BrowserApps json.RawMessage `json:"browser_apps"`
	}
	_ = json.Unmarshal(raw, &m)
	var c copyContext
	if json.Unmarshal(m.Copy, &c.Copy) != nil || bytes.Equal(m.Copy, []byte("null")) {
		return nil, errors.New("no copy index")
	}
	if m.AppReads != nil && string(m.AppReads) != "1" {
		return nil, errors.New("unsupported app_reads version")
	}
	for _, f := range []struct {
		name string
		raw  json.RawMessage
		dst  *json.RawMessage
		keys *[]string
	}{{"apps", m.Apps, &c.Apps, &c.AppKeys}, {"browser_apps", m.BrowserApps, &c.BrowserApps, &c.BrowserKeys}} {
		if m.AppReads != nil {
			if json.Unmarshal(f.raw, f.keys) != nil || *f.keys == nil {
				return nil, fmt.Errorf("no %s list", f.name)
			}
			seen := map[string]bool{}
			for _, key := range *f.keys {
				if key == "" || seen[key] {
					return nil, fmt.Errorf("empty or duplicate %s key", f.name)
				}
				seen[key] = true
			}
			continue
		}
		var obj map[string]any
		if json.Unmarshal(f.raw, &obj) != nil || obj == nil {
			return nil, fmt.Errorf("no %s map", f.name)
		}
		*f.dst = f.raw
	}
	return &c, nil
}

// CopyIndex is the index of the stack copy this k6 process drives.
func (a *API) CopyIndex() (int, error) {
	c, err := a.context()
	if err != nil {
		return 0, err
	}
	return c.Copy, nil
}

// appMap leaves discovery local but resolves each projected value at the
// bridge, before the script can catch a refusal. Unknown computed keys
// report a coverage gap without sending user data. (RYS-11925)
func (a *API) appMap(verb string, keys []string, raw json.RawMessage) (sobek.Value, error) {
	if keys == nil {
		if w := a.objects; w != nil && verb == "appURL" {
			var apps map[string]string
			if json.Unmarshal(raw, &apps) == nil {
				w.address(w.Service, apps[w.Service])
			}
		}
		return a.parse(raw)
	}
	rt := a.vu.Runtime()
	obj := rt.NewObject()
	for _, key := range keys {
		getter := rt.ToValue(func() (string, error) {
			raw, err := a.raw(verb, named{key}, 0)
			if err != nil {
				return "", err
			}
			var url string
			if json.Unmarshal(raw, &url) != nil || url == "" {
				return "", fmt.Errorf("rystic.%s: no URL", verb)
			}
			if verb == "appURL" {
				a.objects.address(key, url)
			}
			return url, nil
		})
		if err := obj.DefineAccessorProperty(key, getter, nil, sobek.FLAG_FALSE, sobek.FLAG_TRUE); err != nil {
			return nil, err
		}
	}
	proxy := rt.NewProxy(obj, &sobek.ProxyTrapConfig{Get: func(target *sobek.Object, key string, _ sobek.Value) sobek.Value {
		if v := target.Get(key); v != nil {
			return v
		}
		if _, err := a.raw(verb, named{}, 0); err != nil {
			panic(rt.NewGoError(err))
		}
		return sobek.Undefined()
	}})
	return rt.ToValue(proxy), nil
}

// Apps maps each app of this copy to the base URL a script's HTTP calls use.
func (a *API) Apps() (sobek.Value, error) {
	c, err := a.context()
	if err != nil {
		return nil, err
	}
	return a.appMap("appURL", c.AppKeys, c.Apps)
}

// BrowserApps maps each app to the URL a browser behind the gateway opens.
func (a *API) BrowserApps() (sobek.Value, error) {
	c, err := a.context()
	if err != nil {
		return nil, err
	}
	return a.appMap("browserAppURL", c.BrowserKeys, c.BrowserApps)
}

// RegisterTree sends the declared branch tree in a dry-run discovery pass.
func (a *API) RegisterTree(tree map[string]any) (sobek.Value, error) {
	return a.do("registerTree", tree, 0)
}

// NextBranch takes the next branch the runner's queue gives this copy, or null.
func (a *API) NextBranch() (sobek.Value, error) { return a.do("nextBranch", nil, 0) }

// BranchPointBegin asks whether this copy must run a branch point's prefix;
// when it must, the runner has first put the copy in the parent's state.
func (a *API) BranchPointBegin(name string) (sobek.Value, error) {
	raw, err := a.raw("branchPointBegin", named{name}, 0)
	if err != nil {
		return nil, err
	}
	v, err := a.parse(raw)
	if err != nil {
		return nil, err
	}
	return a.objectBegin(raw, v)
}

// BranchPointEnd reports a prefix's outcome; the runner snapshots on success.
func (a *API) BranchPointEnd(name string, outcome map[string]any) (sobek.Value, error) {
	report := with(outcome, "name", name)
	a.objectEnd(report)
	return a.do("branchPointEnd", report, 0)
}

// BranchBegin has the runner restore the branch's starting state.
func (a *API) BranchBegin(path string, module ...*sse.API) (sobek.Value, error) {
	raw, err := a.raw("branchBegin", struct {
		Path string `json:"path"`
	}{path}, 0)
	if err != nil {
		return nil, err
	}
	var begin map[string]json.RawMessage
	if json.Unmarshal(raw, &begin) == nil && begin["stream_window"] != nil {
		var window string
		if len(module) == 1 && module[0] != nil && json.Unmarshal(begin["stream_window"], &window) == nil && window != "" {
			a.streams = sse.Begin(module[0], window, func() (uint32, int) {
				a.position++
				return a.bridge.action, a.position
			})
		}
		delete(begin, "stream_window")
		raw, _ = json.Marshal(begin)
	}
	v, err := a.parse(raw)
	if err == nil {
		v, err = a.objectBegin(raw, v)
	}
	if c := a.streams; err == nil && c != nil {
		// Return the hooks to the branch runner only. Neither the witness
		// nor its write methods belong on the shared SSE API. (RYS-11949)
		err = v.ToObject(a.vu.Runtime()).Set("streams", map[string]any{"origin": c.EvidenceOrigin, "check": c.EvidenceCheck, "publish": c.EvidencePublish})
	}
	return v, err
}

// BranchClosing tells the runner that a branch or branch-point body finished
// and entered teardown so the runner arms its SIGKILL teardown watchdog even
// when no branch deadline is set. (RYS-12216)
func (a *API) BranchClosing(path string) (sobek.Value, error) {
	return a.do("branchClosing", struct {
		Path string `json:"path,omitempty"`
	}{path}, 0)
}

// BranchEnd reports the branch's verdict for the runner's ledger.
func (a *API) BranchEnd(path string, verdict map[string]any) (sobek.Value, error) {
	report := with(verdict, "path", path)
	a.objectEnd(report)
	delete(report, "streams")
	if c := a.streams; c != nil {
		c.Finish()
		a.streams = nil
		report["streams"] = c
		// Preserve the grade even when adding private reads would exceed
		// the runner bridge maxCall. A missing journal fails capture. (RYS-11949)
		if body, err := json.Marshal(report); err != nil || len(body) > 16<<20 {
			delete(report, "streams")
		}
	}
	return a.do("branchEnd", report, 0)
}

func with(m map[string]any, key, value string) map[string]any {
	out := make(map[string]any, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	out[key] = value
	return out
}
