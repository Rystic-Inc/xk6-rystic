package sse

import "github.com/grafana/sobek"

// readStamp keys the JSON a read had when a host module handed it to the
// script, on a property the script can neither change nor remove.
var readStamp = sobek.NewSymbol("rystic.read")

// Stamp marks v, a read handed to the script and kept for tree.js's audit,
// with its JSON as handed, so tree.js tells a read the script changed
// before asserting on it from the read itself (RYS-10914).
func Stamp(rt *sobek.Runtime, v sobek.Value) {
	o, ok := v.(*sobek.Object)
	if !ok {
		return
	}
	j, ok := rt.Get("JSON").(*sobek.Object)
	if !ok {
		return
	}
	stringify, ok := sobek.AssertFunction(j.Get("stringify"))
	if !ok {
		return
	}
	s, err := stringify(j, v)
	if err != nil {
		return
	}
	_ = o.DefineDataPropertySymbol(readStamp, s, sobek.FLAG_FALSE, sobek.FLAG_FALSE, sobek.FLAG_FALSE)
}

// StampOf is the JSON Stamp gave v, or undefined for none.
func StampOf(v sobek.Value) sobek.Value {
	if o, ok := v.(*sobek.Object); ok {
		if s := o.GetSymbol(readStamp); s != nil {
			return s
		}
	}
	return sobek.Undefined()
}
