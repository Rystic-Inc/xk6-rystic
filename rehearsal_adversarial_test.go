package rystic

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const (
	observerID      = "app_123456789012345678901234567"
	observerForeign = "app_223456789012345678901234567"
	observerAddress = "http://private-service"
	observerCanary  = "private-canary"
)

func TestPrivateObjectAnswers(t *testing.T) {
	for _, name := range []string{"creation", "owner read", "list", "empty", "missing read", "foreign endpoint", "different order", "other callback", "unapproved field", "duplicated name", "unknown action", "wrong host", "redirect", "other method", "other route", "not created", "order", "other owner", "wrong id type", "foreign key", "no id", "invalid id", "overlong", "ambiguous id", "case alias", "duplicate data", "multiple", "missing done", "partial", "missing data", "null list", "other list object", "swapped response", "other uid", "query", "issuer", "canary"} {
		t.Run(name, func(t *testing.T) {
			uid := "org-iso-acme"
			creation := `{"uid":"org-iso-acme","id":"` + observerID + `","extra":"private-canary"}`
			request := `{"name":"Acme","uid":"org-iso-acme"}`
			path := "/api/v1/app"
			rule := objectRule{Method: "POST", Path: path, Status: 201, Prefix: "app_", UID: uid, Name: "Acme", Action: 1}
			if name == "owner read" {
				rule.Method, rule.Path, rule.Status, rule.Name = "GET", path+"/"+uid, 200, ""
			}
			list := name == "list" || name == "empty" || name == "multiple" || name == "missing done" || name == "partial" || name == "missing data" || name == "null list" || name == "duplicate data" || name == "other list object"
			body := creation
			if list {
				rule.Method, rule.Status, rule.Name, rule.List = "GET", 200, "", true
				body = `{"done":true,"data":[` + creation + `]}`
			}
			w := objectWindow{Service: "backend", Rules: []objectRule{rule}}
			method, address, status, sent, index := rule.Method, observerAddress+rule.Path, rule.Status, request, 1
			if method == "GET" {
				sent = ""
			}
			actual := address
			issuer := "backend"
			switch name {
			case "empty":
				body = `{"data":[],"done":true}`
			case "wrong host":
				address = "http://foreign/api/v1/app"
				actual = address
			case "redirect":
				actual += "/"
			case "other method":
				method = "PUT"
			case "other route":
				address += "/other"
				actual = address
			case "not created":
				status = 200
			case "order":
				index = 2
			case "other owner":
				body = strings.ReplaceAll(body, uid, "other")
			case "wrong id type":
				body = strings.ReplaceAll(body, "app_", "msg_")
			case "foreign key":
				body = strings.ReplaceAll(body, `"id"`, `"key"`)
			case "no id":
				body = `{"uid":"org-iso-acme","id":null}`
			case "invalid id":
				body = strings.ReplaceAll(body, observerID, observerCanary)
			case "overlong":
				body = strings.ReplaceAll(body, observerID, observerID+"a")
			case "case alias":
				body = strings.Replace(body, `"id":`, `"ID":"foreign","id":`, 1)
			case "ambiguous id":
				body = strings.ReplaceAll(body, `"id":`, `"\\u0069d":"other","id":`)
				body = strings.ReplaceAll(body, `\\u`, `\u`)
			case "duplicate data":
				body = strings.ReplaceAll(body, `"data":`, `"data":[],"data":`)
			case "multiple":
				body = strings.ReplaceAll(body, `"data":[`, `"data":[`+creation+",")
			case "missing done":
				body = `{"data":[]}`
			case "partial":
				body = strings.ReplaceAll(body, "true", "false")
			case "missing data":
				body = `{"done":true}`
			case "null list":
				body = `{"done":true,"data":null}`
			case "other list object":
				body = strings.ReplaceAll(body, uid, "other")
			case "swapped response":
				sent = strings.ReplaceAll(sent, uid, "other")
			case "other uid":
				sent = strings.ReplaceAll(sent, "Acme", "Other")
			case "query":
				address += "?x=1"
				actual = address
			case "issuer":
				issuer = "other"
			case "canary":
				body = `{"id":"private-canary","uid":"org-iso-acme"}`
			}
			switch name {
			case "foreign endpoint", "other callback":
				address = observerAddress + "/endpoint"
				actual = address
				w.Rules[0] = objectRule{Path: "/endpoint", Status: 201, Method: "POST", Action: 1, Prefix: "ep_", UID: "test-ep", Receiver: "test"}
				sent = `{"uid":"test-ep","url":"http://rystic-helper:8080/receive/test/"}`
				body = `{"uid":"test-ep","url":"http://rystic-helper:8080/receive/test/","id":"ep_123456789012345678901234567"}`
				if name == "foreign endpoint" {
					body = strings.Replace(body, "/test/", "/foreign/", 1)
				} else {
					sent = strings.Replace(sent, "/test/", "/foreign/", 1)
				}
			case "different order":
				w.Rules[0] = objectRule{Path: path, Status: 201, Method: "POST", Action: 1, Prefix: "msg_", Event: "order.paid", Order: "ord_1"}
				sent = `{"eventType":"order.paid","payload":{"order":"ord_77"}}`
				body = `{"eventType":"order.paid","id":"msg_123456789012345678901234567"}`
			case "unapproved field":
				sent = strings.Replace(sent, "{", `{"extra":1,`, 1)
			case "duplicated name":
				sent = strings.Replace(sent, "{", `{"name":"wrong",`, 1)
			case "unknown action":
				w.Rules[0].Action++
			}
			if name != "missing read" {
				w.address(issuer, observerAddress)
			}
			w.observe(index, 1, method, address, actual, status, sent, body)
			valid := name == "owner read" || name == "creation" || name == "list" || name == "empty"
			if (!w.Lost && len(w.Answers) == 1) != valid {
				t.Fatal("wrong admission")
			}
			if !valid {
				return
			}
			a := w.Answers[0]
			if name == "empty" {
				if a.ID != "" || a.Count != 0 {
					t.Fatal("not empty")
				}
			} else if a.ID != fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(`"`+observerID+`"`))) || a.Count != 1 {
				t.Fatal("not bound")
			}
			raw, _ := json.Marshal(w.Answers)
			for _, s := range []string{observerAddress, observerCanary, observerID, uid, "api/v1"} {
				if strings.Contains(string(raw), s) {
					t.Fatal("raw witness")
				}
			}
		})
	}
}

func TestObjectWindowDefaultOff(t *testing.T) {
	for _, verb := range []string{"branchBegin", "branchPointBegin"} {
		for _, enabled := range []bool{true, false} {
			fb := &fakeBridge{answer: func(v string) (int, string) {
				if v != verb {
					return 200, `{"result":null}`
				}
				if enabled {
					return 200, `{"result":{"capture":true,"privateFailure":true,"w29":{"window":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","service":"backend","rules":[{"action":1,"method":"POST","status":201,"prefix":"app_"}]}}}`
				}
				return 200, `{"result":{"capture":true}}`
			}}
			got := run(t, newVU(t, fb, nil), `typeof rystic.`+verb+`("a").w29?.observe`)
			if (got == "function") != enabled {
				t.Fatal("wrong activation", verb, enabled)
			}
		}
	}
}

func TestPrivateAssertionBinding(t *testing.T) {
	for _, name := range []string{"exact", "missing assertion", "other site", "other object", "fake empty", "other action", "duplicate", "wrong refusal", "forged", "other count"} {
		t.Run(name, func(t *testing.T) {
			const site = "journey.spec.ts:22:9"
			rule := objectRule{Method: "GET", Path: "/api/v1/app", Status: 200, Prefix: "app_", UID: "test", Action: 1}
			owner := rule
			owner.Path += "/test"
			list := rule
			list.List = true
			list.Check = site
			w := objectWindow{Service: "backend", Rules: []objectRule{owner, {Method: "GET", Path: "/api/v1/app/{id}", Status: 404, Action: 1}, list}}
			body := `{"id":"` + observerID + `","uid":"test"}`
			for i, r := range w.Rules {
				w.address("backend", observerAddress)
				address := observerAddress + strings.Replace(r.Path, "{id}", observerID, 1)
				if i == 1 && name == "wrong refusal" {
					address = observerAddress + rule.Path + "/" + observerForeign
				}
				data := body
				if i == 1 {
					data = "{}"
				}
				if i == 2 {
					data = `{"done":true,"data":[` + body + `]}`
				}
				w.observe(i+1, 1, "GET", address, address, r.Status, "", data)
			}
			id, at, count, action := observerID, "file:///fixture/"+site, 1, 1
			switch name {
			case "other site":
				at += "2"
			case "other object":
				id = observerForeign
			case "fake empty":
				count = 0
				id = ""
			case "other count":
				count = 2
			case "other action":
				action++
			case "forged":
				w.Answers = nil
			}
			if name != "missing assertion" {
				w.check(2, action, at, count, id)
			}
			if name == "duplicate" {
				w.check(2, action, at, count, id)
			}
			a := API{objects: &w}
			tr := map[string]any{"w29": "forged"}
			a.objectEnd(map[string]any{"trace": tr})
			_, ok := tr["w29"]
			if ok != (name == "exact") || a.objects != nil {
				t.Fatal("bad assertion handoff")
			}
		})
	}
}

func TestPrivateRetryRequestBoundToCreation(t *testing.T) {
	const msg = "msg_123456789012345678901234567"
	for _, name := range []string{"poll", "final", "other ID", "wrong method", "wrong issuer", "no host", "wrong status", "missed request", "unapproved query", "redirect"} {
		t.Run(name, func(t *testing.T) {
			rule := objectRule{Method: "POST", Path: "/messages", Status: 202, Action: 2, Prefix: "msg_", Order: "one", Event: "order.paid", Poll: "/attempt/"}
			w := objectWindow{Service: "backend", Rules: []objectRule{rule}}
			w.address("backend", observerAddress)
			w.observe(1, 2, "POST", observerAddress+"/messages", observerAddress+"/messages", 202, `{"eventType":"order.paid","payload":{"order":"one"}}`, `{"id":"`+msg+`","eventType":"order.paid"}`)
			addr, index, status, method, service := observerAddress+"/attempt/"+msg, 2, 200, "GET", "backend"
			switch name {
			case "poll":
				addr += "?limit=50"
			case "other ID":
				addr += "a"
			case "wrong method":
				method = "POST"
			case "wrong issuer":
				service = "other"
			case "wrong status":
				status = 401
			case "missed request":
				index++
			case "unapproved query":
				addr += "?other=1"
			}
			if name != "no host" {
				w.address(service, observerAddress)
			}
			final := addr
			if name == "redirect" {
				final += "/"
			}
			w.observe(index, 3, method, addr, final, status, "", "{}")
			if (!w.Lost && w.polls == 1) != (name == "poll" || name == "final") {
				t.Fatal("unbound poll")
			}
		})
	}
}
