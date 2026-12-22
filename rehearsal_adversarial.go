package rystic

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/grafana/sobek"
)

// A verifier-selected prefix of requests in a private window. Neither
// scripts nor response values choose an identifier field. (RYS-11949)
type objectRule struct {
	Method, Path, Prefix, UID, Name, Event, Check, Receiver, Order, Poll string
	Action, Status                                                       int
	List                                                                 bool
}

type objectAnswer struct {
	Index, Action, Status, Count, Assertion int
	ID                                      string
}

type objectWindow struct {
	Window  string
	Service string
	Safe    []string
	Wait    string
	Rules   []objectRule
	Answers []objectAnswer `json:"-"`
	Lost    bool           `json:"-"`
	base    string
	lastID  string
	polls   int
}

func (w *objectWindow) address(service, base string) {
	if w != nil {
		if w.Service != service || w.base != "" {
			w.Lost = true
		}
		w.base = strings.TrimSuffix(base, "/")
	}
}

// Preserve duplicate detection at each selected object, including
// escaped spellings. Unselected values never enter a report. (RYS-11949)
func objectFields(raw []byte) map[string]json.RawMessage {
	d := json.NewDecoder(bytes.NewReader(raw))
	if first, err := d.Token(); err != nil || first != json.Delim('{') {
		return nil
	}
	obj := map[string]json.RawMessage{}
	for d.More() {
		key, err := d.Token()
		k, ok := key.(string)
		var v json.RawMessage
		if err != nil || !ok || obj[k] != nil || d.Decode(&v) != nil {
			return nil
		}
		for _, name := range []string{"id", "uid", "data", "done", "url", "name", "eventType", "payload", "order"} {
			if k != name && strings.EqualFold(k, name) {
				return nil
			}
		}
		obj[k] = v
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') || d.Decode(new(json.RawMessage)) != io.EOF {
		return nil
	}
	return obj
}

func objectText(obj map[string]json.RawMessage, key string) string {
	var s string
	if json.Unmarshal(obj[key], &s) != nil {
		return ""
	}
	return s
}

// The three scoped object IDs use one base62 KSUID (27 characters).
// Never hash arbitrary strings, headers, URLs or response bodies. (RYS-11949)
var objectID = regexp.MustCompile(`^(app_|msg_|ep_)[A-Za-z0-9]{27}$`)

func (r objectRule) identifier(obj map[string]json.RawMessage) string {
	id := objectText(obj, "id")
	if !objectID.MatchString(id) || !strings.HasPrefix(id, r.Prefix) {
		return ""
	}
	switch r.Prefix {
	case "app_", "ep_":
		if r.Prefix == "ep_" && objectText(obj, "url") != r.callback() {
			return ""
		}
		if r.UID == "" || objectText(obj, "uid") != r.UID {
			return ""
		}
	case "msg_":
		if r.Event == "" || objectText(obj, "eventType") != r.Event {
			return ""
		}
	default:
		return ""
	}
	return id
}

func (r objectRule) callback() string {
	return "http://rystic-helper:8080/receive/" + r.Receiver + "/"
}

func (r objectRule) sent(data map[string]json.RawMessage) bool {
	if len(data) != 2 {
		return false
	}
	switch {
	case r.Name != "":
		return objectText(data, "uid") == r.UID && objectText(data, "name") == r.Name
	case r.Receiver != "":
		return objectText(data, "uid") == r.UID && objectText(data, "url") == r.callback()
	case r.Order != "":
		payload := objectFields(data["payload"])
		return len(payload) == 1 && objectText(payload, "order") == r.Order && objectText(data, "eventType") == r.Event
	}
	return false
}

func (w *objectWindow) observe(index, action int, method, asked, final string, status int, sent, body string) {
	n := len(w.Answers)
	if w.Lost || len(w.Rules) == 0 {
		return
	}
	w.Lost = true
	// Refuse a value larger than the bridge maxCall before a second
	// copy or parse. Never accept the first part as a full answer. (RYS-11949)
	if len(sent) > 16<<20 || len(body) > 16<<20 {
		return
	}
	base := w.base
	w.base = ""
	if n == len(w.Rules) {
		poll := w.Rules[n-1].Poll
		path := base + poll + w.lastID
		if poll != "" && base != "" && w.lastID != "" && index == n+w.polls+1 && method == "GET" && final == asked && sent == "" && status == 200 && (asked == path || asked == path+"?limit=50") {
			w.polls++
			w.Lost = false
		}
		return
	}
	r := w.Rules[n]
	path := r.Path
	if strings.Contains(path, "{id}") {
		if w.lastID == "" {
			return
		}
		path = strings.Replace(path, "{id}", w.lastID, 1)
	}
	if base == "" || index != n+1 || action != r.Action || method != r.Method || status != r.Status || asked != base+path || final != asked {
		return
	}
	switch method {
	case "POST":
		if !r.sent(objectFields([]byte(sent))) {
			return
		}
	case "GET":
		if sent != "" {
			return
		}
	default:
		return
	}
	a := objectAnswer{Index: index, Action: action, Status: status, Count: 1}
	obj := objectFields([]byte(body))
	if r.Status == 404 {
		if path == r.Path {
			return
		}
		a.Count = 0
	} else if r.List {
		var rows []json.RawMessage
		if string(obj["done"]) != "true" || json.Unmarshal(obj["data"], &rows) != nil || rows == nil || len(rows) > 1 {
			return
		}
		a.Count = len(rows)
		if len(rows) == 1 {
			obj = objectFields(rows[0])
		}
	}
	if a.Count == 1 {
		id := r.identifier(obj)
		if id == "" {
			return
		}
		if (r.Prefix == "app_" && !r.List) || r.Poll != "" {
			w.lastID = id
		}
		encoded, _ := json.Marshal(id)
		a.ID = fmt.Sprintf("sha256:%x", sha256.Sum256(encoded))
	}
	w.Answers = append(w.Answers, a)
	w.Lost = false
}

// Bind the subject as passed to expect, not just the last HTTP status.
// The runner independently checks the site, source and matcher. (RYS-11949)
func (w *objectWindow) check(ordinal, action int, at string, count int, id string) {
	for i, r := range w.Rules {
		if r.Check == "" || !strings.HasSuffix(at, "/"+r.Check) {
			continue
		}
		if ordinal <= 0 || i+1 != len(w.Answers) || w.Answers[i].Assertion != 0 || r.Action != action {
			w.Lost = true
			return
		}
		a := &w.Answers[i]
		if r.List && a.Count != count || !r.List && count != -1 {
			w.Lost = true
			return
		}
		if a.Count > 0 {
			if !objectID.MatchString(id) || !strings.HasPrefix(id, r.Prefix) {
				w.Lost = true
				return
			}
			encoded, _ := json.Marshal(id)
			if fmt.Sprintf("sha256:%x", sha256.Sum256(encoded)) != a.ID {
				w.Lost = true
				return
			}
		} else if id != "" {
			w.Lost = true
			return
		}
		a.Assertion = ordinal
	}
}

var objectWindowPin = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (a *API) objectBegin(raw []byte, v sobek.Value) (sobek.Value, error) {
	a.objects = nil
	if !bytes.Contains(raw, []byte(`"w29"`)) {
		return v, nil
	}
	var begin struct {
		Capture, PrivateFailure bool
		W29                     *objectWindow
	}
	if json.Unmarshal(raw, &begin) != nil || !begin.Capture || !begin.PrivateFailure || begin.W29 == nil || !objectWindowPin.MatchString(begin.W29.Window) {
		return v, nil
	}
	a.objects = begin.W29
	err := v.ToObject(a.vu.Runtime()).Set("w29", map[string]any{"observe": a.objects.observe, "check": a.objects.check, "safe": a.objects.Safe, "wait": a.objects.Wait})
	return v, err
}

func (a *API) objectEnd(report map[string]any) {
	w := a.objects
	a.objects = nil
	if trace, ok := report["trace"].(map[string]any); ok && w != nil {
		delete(trace, "w29")
		if !w.Lost && len(w.Answers) > 0 && len(w.Answers) == len(w.Rules) {
			for i, r := range w.Rules {
				if r.Check != "" && w.Answers[i].Assertion == 0 {
					return
				}
			}
			trace["w29"] = struct {
				Window  string
				Polls   int
				Answers []objectAnswer
			}{w.Window, w.polls, w.Answers}
		}
	}
}
