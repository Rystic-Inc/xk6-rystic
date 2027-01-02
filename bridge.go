package rystic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// defaultCallTimeout bounds a bridge call when RYSTIC_BRIDGE_TIMEOUT is unset:
// k6/http's own default request timeout, so a bridge call is bounded like any
// request a script makes.
const defaultCallTimeout = 60 * time.Second

// bridge is the client half of the loopback bridge: every verb is one
// authenticated POST, and no call outlives its deadline or the VU.
type bridge struct {
	action  uint32
	base    string
	token   string
	timeout time.Duration
	http    *http.Client
}

// newBridge reads the bridge from the environment the runner sets.
func newBridge(lookup func(string) (string, bool)) (*bridge, error) {
	base, _ := lookup("RYSTIC_BRIDGE")
	token, _ := lookup("RYSTIC_BRIDGE_TOKEN")
	if base == "" || token == "" {
		return nil, errors.New("RYSTIC_BRIDGE and RYSTIC_BRIDGE_TOKEN must be set: run the script with rystic verify")
	}
	b := &bridge{base: strings.TrimRight(base, "/"), token: token, timeout: defaultCallTimeout}
	if s, ok := lookup("RYSTIC_BRIDGE_TIMEOUT"); ok && s != "" {
		d, err := time.ParseDuration(s)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("RYSTIC_BRIDGE_TIMEOUT %q is not a positive duration", s)
		}
		b.timeout = d
	}
	// The bridge is on loopback: a proxy from the environment must not route it.
	b.http = &http.Client{Transport: &http.Transport{Proxy: nil}}
	return b, nil
}

// bridgeError is an answer the bridge refused, with its message.
type bridgeError struct {
	Verb    string
	Status  int
	Message string
}

func (e *bridgeError) Error() string {
	if e.Status == http.StatusUpgradeRequired {
		return fmt.Sprintf("rystic.%s: %s", e.Verb, e.Message)
	}
	return fmt.Sprintf("rystic.%s: %s (bridge answered %d)", e.Verb, e.Message, e.Status)
}

// call posts args to /v1/<verb> and returns the answer's raw "result", which
// a 200 must carry (null when the verb has nothing to return). A call that asks
// the bridge to wait (wait > 0) gets that wait on top of its deadline.
func (b *bridge) call(ctx context.Context, verb string, args any, wait time.Duration) (json.RawMessage, error) {
	if args == nil {
		args = struct{}{}
	}
	body, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("rystic.%s: arguments: %w", verb, err)
	}
	limit := b.timeout + wait
	if limit < b.timeout {
		limit = math.MaxInt64
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base+"/v1/"+verb, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("rystic.%s: %w", verb, err)
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("Content-Type", "application/json")
	if b.action != 0 {
		req.Header.Set("X-Rystic-Action", strconv.FormatUint(uint64(b.action), 10))
	}
	res, err := b.http.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("rystic.%s: no answer from the bridge within %v", verb, limit)
		}
		return nil, fmt.Errorf("rystic.%s: %w", verb, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, fmt.Errorf("rystic.%s: reading the answer: %w", verb, err)
	}
	var answer struct {
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	decodeErr := json.Unmarshal(raw, &answer)
	if res.StatusCode != http.StatusOK || (decodeErr == nil && answer.Error != "") {
		msg := answer.Error
		if decodeErr != nil || msg == "" {
			msg = strings.TrimSpace(string(raw))
		}
		return nil, &bridgeError{Verb: verb, Status: res.StatusCode, Message: msg}
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("rystic.%s: the bridge answered no JSON object: %w", verb, decodeErr)
	}
	if len(answer.Result) == 0 {
		return nil, fmt.Errorf("rystic.%s: the bridge answered no result: %s", verb, bytes.TrimSpace(raw))
	}
	return answer.Result, nil
}
