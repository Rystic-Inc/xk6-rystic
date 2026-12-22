package sse

import (
	"testing"

	"github.com/grafana/sobek"
)

// A stamp keeps a read's JSON as handed: the script may change the read,
// never the stamp, and the stamp shows in no key, copy or JSON.
// (RYS-10914)
func TestAStampKeepsTheReadAsHanded(t *testing.T) {
	rt := sobek.New()
	v, err := rt.RunString(`[{"id":"1","data":"x"}]`)
	if err != nil {
		t.Fatal(err)
	}
	Stamp(rt, v)
	const was = `[{"id":"1","data":"x"}]`
	if got := StampOf(v); got.String() != was {
		t.Fatalf("stamp = %v, want %s", got, was)
	}
	if err := rt.Set("v", v); err != nil {
		t.Fatal(err)
	}
	out, err := rt.RunString(`'use strict';
		const s = Object.getOwnPropertySymbols(v)[0];
		let set = true, removed = true;
		try { v[s] = 'y'; } catch (e) { set = false; }
		try { delete v[s]; } catch (e) { removed = false; }
		v.push({ id: '2' });
		[set, removed, JSON.stringify(v), Object.keys(v).length, Object.getOwnPropertySymbols([...v]).length].join('|');`)
	if err != nil {
		t.Fatal(err)
	}
	if want := `false|false|[{"id":"1","data":"x"},{"id":"2"}]|2|0`; out.String() != want {
		t.Errorf("the script read %s, want %s", out, want)
	}
	if got := StampOf(v); got.String() != was {
		t.Errorf("after the script, stamp = %v, want %s", got, was)
	}
	for _, x := range []sobek.Value{rt.ToValue(1), rt.NewObject()} {
		if got := StampOf(x); !sobek.IsUndefined(got) {
			t.Errorf("StampOf(%v) = %v, want undefined", x, got)
		}
	}
}
