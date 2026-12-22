package rystic

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Rystic-Inc/xk6-rystic/internal/jsmodule"
	"github.com/grafana/sobek"
)

func TestConsoleAndBrowserDiscoverLogicalAppsBeforeReadingOne(t *testing.T) {
	var mu sync.Mutex
	var reads []string
	snapshot := func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(reads) }
	fb := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a struct {
			AppReads int    `json:"app_reads"`
			Name     string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
			t.Error(err)
		}
		switch verb := strings.TrimPrefix(r.URL.Path, "/v1/"); verb {
		case "context":
			if a.AppReads != 1 {
				w.Write([]byte(`{"result":{"copy":0,"apps":{"shop":"http://shop"},"browser_apps":{"shop":"https://shop"}}}`))
				return
			}
			w.Write([]byte(`{"result":{"copy":0,"app_reads":1,"apps":["admin","shop"],"browser_apps":["admin","shop"]}}`))
		default:
			mu.Lock()
			reads = append(reads, verb+":"+a.Name)
			mu.Unlock()
			if a.Name == "" {
				http.Error(w, `{"error":"uncovered"}`, 400)
				return
			}
			if a.Name != "shop" {
				http.Error(w, `{"error":"missing_requirement"}`, 400)
			} else if verb == "browserAppURL" {
				w.Write([]byte(`{"result":"https://shop"}`))
			} else {
				w.Write([]byte(`{"result":"http://shop/"}`))
			}
		}
	})
	vu := newVU(t, fb, nil)
	rt := vu.VU.Runtime()
	src, err := os.ReadFile("shortcuts/shortcuts.js")
	if err != nil {
		t.Fatal(err)
	}
	httpStub, err := rt.RunString(`({CookieJar: class {}, request: (_,url)=>url})`)
	if err != nil {
		t.Fatal(err)
	}
	lib, err := jsmodule.Run(rt, jsmodule.Must("shortcuts.js", string(src)).Program(), func(name string) sobek.Value {
		switch name {
		case "k6/x/rystic":
			return rt.Get("rystic")
		case "k6/http":
			return httpStub
		}
		return rt.NewObject()
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Set("lib", lib); err != nil {
		t.Fatal(err)
	}
	got := run(t, vu, `
 function send(app) {return new lib.Console(app).send('GET','/orders',{})}
 function caught(fn) {try {return fn()} catch(e) {return e.message}}
 [Object.keys(rystic.apps()), Object.keys(rystic.browserApps()), caught(()=>send())].join('|')
 `)
	if got != "admin,shop|admin,shop|Console: the stack has the apps admin, shop; name the one to call" || len(snapshot()) != 0 {
		t.Fatalf("discovery = %s; URL reads = %v", got, snapshot())
	}
	if got := run(t, vu, `[send("shop"),rystic.browserApps().shop].join("|")`); got != "http://shop/orders|https://shop" {
		t.Fatal(got)
	}
	for _, js := range []string{`send("admin")`, `rystic.apps()["ad"+"min"]`, `rystic.browserApps().admin`, `Object.values(rystic.apps())`} {
		if got := run(t, vu, "caught(()=>"+js+")"); !strings.Contains(got, "missing_requirement") {
			t.Errorf("%s = %s", js, got)
		}
	}
	for _, js := range []string{`send("unknown")`, `rystic.browserApps()["unknown"]`} {
		if got := run(t, vu, "caught(()=>"+js+")"); !strings.Contains(got, "uncovered") {
			t.Errorf("%s = %s", js, got)
		}
	}
	readsGot := snapshot()
	if want := []string{"appURL:shop", "browserAppURL:shop", "appURL:admin", "appURL:admin", "browserAppURL:admin", "appURL:admin", "appURL:", "browserAppURL:"}; !slices.Equal(readsGot, want) {
		t.Errorf("reads = %v, want %v", readsGot, want)
	}
}

func TestProjectedContextRejectsIncompleteCoverage(t *testing.T) {
	for _, raw := range []string{
		`{"copy":0,"app_reads":2,"apps":{},"browser_apps":{}}`,
		`{"copy":0,"app_reads":1,"apps":{},"browser_apps":{}}`,
		`{"copy":0,"app_reads":1,"apps":["x","x"],"browser_apps":[]}`,
		`{"copy":0,"app_reads":1,"apps":[],"browser_apps":null}`,
		`{"copy":0,"app_reads":1,"apps":[],"browser_apps":[null]}`,
	} {
		if _, err := parseContext(json.RawMessage(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
