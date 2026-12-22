package sse

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
)

func TestStreamOriginsBoundToNativeHandoff(t *testing.T) {
	srv := streamServer(t, false, func(w io.Writer, r *http.Request, flush func(), quit <-chan struct{}) {
		fmt.Fprint(w, "data: original\n\n")
		flush()
		hold(r, quit)
	})
	rt := newVU(t, nil)
	a := rt.VU.Runtime().Get("sse").Export().(*API)
	pos := 0
	start := func() *Capture { return Begin(a, "window", func() (uint32, int) { pos++; return 2, pos }) }
	c := start()
	if err := rt.VU.Runtime().Set("origin", c.EvidenceOrigin); err != nil {
		t.Fatal(err)
	}
	got := runAsync(t, rt, `sse.takeReads(); globalThis.stream=sse.open("`+srv.URL+`");const x=await stream.next(1000); x.data="changed";const poll=stream.poll(); return [origin(x),origin({...x}),origin(poll)].join(",")`)
	if got != c.ID+"/2,,"+c.ID+"/3" || len(c.Reads) != 3 || c.Reads[1].Data != "original" || c.Reads[2].Kind != "poll" {
		t.Fatal(got, c)
	}
	c.Finish()
	other := start()
	runAsync(t, rt, `stream.poll();stream.close()`)
	if !other.Lost || len(other.Reads) != 0 {
		t.Fatal("prior stream credited")
	}
}

func TestStreamPublishIsUnique(t *testing.T) {
	rt := newVU(t, nil)
	a := rt.VU.Runtime().Get("sse").Export().(*API)
	c := Begin(a, "window", nil)
	c.EvidencePublish("url", "body", 1)
	if c.Lost || c.Creation == nil || c.Creation.Body != "body" {
		t.Fatal("missing creation")
	}
	c.EvidencePublish("url", "body", 1)
	if !c.Lost {
		t.Fatal("ambiguous creation")
	}
}

func TestStreamJournalNotPublic(t *testing.T) {
	rt := newVU(t, nil)
	got := runAsync(t, rt, `return [sse.evidenceOrigin,sse.evidencePublish,sse.evidenceCheck].every(fn => fn === undefined)`)
	if got != "true" {
		t.Fatal("a journey can author its own origin witness")
	}
}

// Synchronize on the client's actual EOF without issuing a second
// Next: the grader switches to poll after its last delivery. (RYS-11949)
func TestStreamPollAfterDisconnectLosesEvidence(t *testing.T) {
	srv := streamServer(t, false, func(w io.Writer, _ *http.Request, flush func(), _ <-chan struct{}) {
		fmt.Fprint(w, "data: delivered\n\n")
		flush()
	})
	rt := newVU(t, nil)
	a := rt.VU.Runtime().Get("sse").Export().(*API)
	c := Begin(a, "window", func() (uint32, int) { return 1, 1 })
	var ended bool
	if err := rt.VU.Runtime().Set("observeEnd", func(s *Stream) {
		s.read(defaultOpenTimeout, func(res result) error { ended = errors.Is(res.err, errEnded); return nil })
	}); err != nil {
		t.Fatal(err)
	}
	got := runAsync(t, rt, `globalThis.stream=sse.open("`+srv.URL+`");
 const ev=await stream.next(5000);observeEnd(stream);return ev.data`)
	if !ended || got != "delivered" || c.Lost {
		t.Fatalf("delivery=%q ended=%v lost=%v", got, ended, c.Lost)
	}
	if got := runAsync(t, rt, `return stream.poll().length`); got != "0" || !c.Lost {
		t.Fatalf("poll count=%s lost=%v", got, c.Lost)
	}
}
