package rystic

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func lookupFrom(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := env[k]; return v, ok }
}

func TestNewBridgeNeedsTheBridgeAndItsToken(t *testing.T) {
	for _, env := range []map[string]string{
		{},
		{"RYSTIC_BRIDGE": "http://127.0.0.1:1"},
		{"RYSTIC_BRIDGE_TOKEN": "t"},
	} {
		if _, err := newBridge(lookupFrom(env)); err == nil || !strings.Contains(err.Error(), "rystic verify") {
			t.Errorf("env %v: want an error naming rystic verify, got %v", env, err)
		}
	}
}

func TestNewBridgeReadsItsTimeout(t *testing.T) {
	env := map[string]string{"RYSTIC_BRIDGE": "http://127.0.0.1:1/", "RYSTIC_BRIDGE_TOKEN": "t"}
	b, err := newBridge(lookupFrom(env))
	if err != nil {
		t.Fatal(err)
	}
	if b.timeout != defaultCallTimeout || b.base != "http://127.0.0.1:1" {
		t.Errorf("default bridge = %q %v", b.base, b.timeout)
	}
	env["RYSTIC_BRIDGE_TIMEOUT"] = "3m"
	if b, err = newBridge(lookupFrom(env)); err != nil || b.timeout != 3*time.Minute {
		t.Errorf("RYSTIC_BRIDGE_TIMEOUT=3m: %v %v", b, err)
	}
	for _, bad := range []string{"soon", "-1s", "0s"} {
		env["RYSTIC_BRIDGE_TIMEOUT"] = bad
		if _, err := newBridge(lookupFrom(env)); err == nil {
			t.Errorf("RYSTIC_BRIDGE_TIMEOUT=%s: want an error", bad)
		}
	}
}

func testBridge(t *testing.T, h http.HandlerFunc, timeout time.Duration) *bridge {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	b, err := newBridge(lookupFrom(map[string]string{"RYSTIC_BRIDGE": srv.URL, "RYSTIC_BRIDGE_TOKEN": "tok"}))
	if err != nil {
		t.Fatal(err)
	}
	b.timeout = timeout
	return b
}

func TestCallPostsTheVerbWithBearerAndJSONArgs(t *testing.T) {
	var got struct{ method, path, auth, ctype, body string }
	b := testBridge(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got.method, got.path, got.auth, got.ctype, got.body = r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), string(raw)
		_, _ = io.WriteString(w, `{"result":{"settled":true}}`)
	}, time.Second)
	res, err := b.call(context.Background(), "settle", map[string]any{"simulator": "stripe"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.method != "POST" || got.path != "/v1/settle" || got.auth != "Bearer tok" || got.ctype != "application/json" || got.body != `{"simulator":"stripe"}` {
		t.Errorf("request = %+v", got)
	}
	if string(res) != `{"settled":true}` {
		t.Errorf("result = %s", res)
	}
}

func TestCallWithANullResultIsNull(t *testing.T) {
	b := testBridge(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"result":null}`) }, time.Second)
	res, err := b.call(context.Background(), "reset", nil, 0)
	if err != nil || string(res) != "null" {
		t.Fatalf("got %s, %v", res, err)
	}
}

// An answer without "result" is malformed, never an empty result.
func TestCallRefusesAnAnswerWithoutResult(t *testing.T) {
	for _, body := range []string{`{}`, `{"results":{"run":true}}`, `null`} {
		b := testBridge(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) }, time.Second)
		if res, err := b.call(context.Background(), "branchPointBegin", nil, 0); err == nil || !strings.Contains(err.Error(), "rystic.branchPointBegin: the bridge answered no result") {
			t.Errorf("%s: got %s, %v", body, res, err)
		}
	}
}

// A wait too long for a Duration is the longest one, not a negative deadline.
func TestAWaitPastTheLongestDurationDoesNotWrap(t *testing.T) {
	b := testBridge(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(50 * time.Millisecond)
		_, _ = io.WriteString(w, `{"result":"held"}`)
	}, time.Hour)
	if res, err := b.call(context.Background(), "barrierWait", nil, millis(math.MaxInt64)); err != nil || string(res) != `"held"` {
		t.Fatalf("got %s, %v", res, err)
	}
	if millis(math.MaxInt64) <= 0 || millis(-5) != 0 {
		t.Errorf("millis(MaxInt64) = %v, millis(-5) = %v", millis(math.MaxInt64), millis(-5))
	}
}

func TestCallReturnsTheBridgesRefusal(t *testing.T) {
	for _, tc := range []struct {
		status     int
		body, want string
	}{
		{409, `{"error":"barrier hold-a is not holding a call"}`, "rystic.arm: barrier hold-a is not holding a call (bridge answered 409)"},
		{426, `{"error":"stripe speaks control-plane contract 88 and this needs 94; upgrade stripe-twin to 0.0.35"}`, "rystic.arm: stripe speaks control-plane contract 88 and this needs 94; upgrade stripe-twin to 0.0.35"},
		{502, "upstream gone\n", "rystic.arm: upstream gone (bridge answered 502)"},
	} {
		b := testBridge(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		}, time.Second)
		_, err := b.call(context.Background(), "arm", nil, 0)
		var be *bridgeError
		if !errors.As(err, &be) || err.Error() != tc.want {
			t.Errorf("status %d: got %v, want %q", tc.status, err, tc.want)
		}
	}
}

// A 200 that carries an error is a refusal, not an empty result.
func TestCallReadsAnErrorBesideA200AsARefusal(t *testing.T) {
	b := testBridge(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"error":"no such snapshot"}`) }, time.Second)
	_, err := b.call(context.Background(), "restore", nil, 0)
	var be *bridgeError
	if !errors.As(err, &be) || err.Error() != "rystic.restore: no such snapshot (bridge answered 200)" {
		t.Fatalf("got %v", err)
	}
}

func TestCallRefusesAnAnswerThatIsNotJSON(t *testing.T) {
	b := testBridge(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }, time.Second)
	if _, err := b.call(context.Background(), "mark", nil, 0); err == nil || !strings.Contains(err.Error(), "no JSON object") {
		t.Fatalf("got %v", err)
	}
}

// heldHandler never answers. It reads the body first: only then does the
// server notice the client hanging up and end the request's context.
func heldHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}
}

// A bridge that never answers costs at most the call's deadline.
func TestCallEndsAtItsDeadline(t *testing.T) {
	b := testBridge(t, heldHandler(), 50*time.Millisecond)
	start := time.Now()
	_, err := b.call(context.Background(), "barriers", nil, 0)
	if err == nil || !strings.Contains(err.Error(), "no answer from the bridge within 50ms") {
		t.Fatalf("got %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("took %v", took)
	}
}

// A call that asks the bridge to wait gets that wait on top of its deadline.
func TestCallGetsItsOwnWaitOnTop(t *testing.T) {
	b := testBridge(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "held"})
	}, 50*time.Millisecond)
	if _, err := b.call(context.Background(), "barrierWait", nil, time.Second); err != nil {
		t.Fatalf("with its wait: %v", err)
	}
	if _, err := b.call(context.Background(), "barrierWait", nil, 0); err == nil {
		t.Fatal("without its wait: want a deadline error")
	}
}

func TestCallEndsWhenTheVUStops(t *testing.T) {
	b := testBridge(t, heldHandler(), time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := b.call(ctx, "nextBranch", nil, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}
