package sse

import (
	"errors"
	"io"
	"math"
	"strings"
	"testing"
	"time"
)

func decodeAll(t *testing.T, stream string) ([]Event, *decoder) {
	t.Helper()
	d := newDecoder(strings.NewReader(stream), "")
	var out []Event
	for {
		ev, err := d.next()
		if errors.Is(err, io.EOF) {
			return out, d
		}
		if err != nil {
			t.Fatalf("%q: %v", stream, err)
		}
		out = append(out, ev)
	}
}

type want struct{ id, typ, data string }

func TestDecoderFramesEventsAsTheEventStreamFormatSays(t *testing.T) {
	for _, tc := range []struct {
		name, stream string
		want         []want
	}{
		{"one event", "data: hello\n\n", []want{{"", "message", "hello"}}},
		{"data lines join with LF", "data: a\ndata: b\n\n", []want{{"", "message", "a\nb"}}},
		{"CRLF line ends", "data: a\r\n\r\ndata: b\r\n\r\n", []want{{"", "message", "a"}, {"", "message", "b"}}},
		{"CR line ends", "data: a\r\rdata: b\r\r", []want{{"", "message", "a"}, {"", "message", "b"}}},
		{"mixed line ends", "data: a\r\ndata: b\rdata: c\n\r\n", []want{{"", "message", "a\nb\nc"}}},
		{"one leading space is stripped", "data:  two\ndata:none\n\n", []want{{"", "message", " two\nnone"}}},
		{"a byte order mark opens the stream", "\ufeffdata: x\n\n", []want{{"", "message", "x"}}},
		{"comments are ignored", ": keepalive\n\n:\ndata: x\n\n", []want{{"", "message", "x"}}},
		{"event names the type until dispatch", "event: paid\ndata: {}\n\ndata: next\n\n", []want{{"", "paid", "{}"}, {"", "message", "next"}}},
		{"no data, no event", "event: ping\n\n", nil},
		{"a bare data field is an empty event", "data\n\n", []want{{"", "message", ""}}},
		{"a field without a colon has an empty value", "event\ndata: x\n\n", []want{{"", "message", "x"}}},
		{"id lasts across events", "id: 7\ndata: a\n\ndata: b\n\n", []want{{"7", "message", "a"}, {"7", "message", "b"}}},
		{"an empty id clears it", "id: 7\ndata: a\n\nid\ndata: b\n\n", []want{{"7", "message", "a"}, {"", "message", "b"}}},
		{"an id with NUL is ignored", "id: 7\ndata: a\n\nid: 8\x009\ndata: b\n\n", []want{{"7", "message", "a"}, {"7", "message", "b"}}},
		{"unknown fields are ignored", "flavor: mint\ndata: x\n\n", []want{{"", "message", "x"}}},
		{"an event cut off by the end is dropped", "data: a\n\ndata: b\n", []want{{"", "message", "a"}}},
		{"a late byte order mark is part of a field name", "data: a\n\n\ufeffdata: b\n\n", []want{{"", "message", "a"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := decodeAll(t, tc.stream)
			if len(got) != len(tc.want) {
				t.Fatalf("got %d events %+v, want %d", len(got), got, len(tc.want))
			}
			for i, w := range tc.want {
				if got[i].ID != w.id || got[i].Type != w.typ || got[i].Data != w.data {
					t.Errorf("event %d = %+v, want %+v", i, got[i], w)
				}
			}
		})
	}
}

func TestDecoderKeepsTheServersRetry(t *testing.T) {
	for _, tc := range []struct {
		stream string
		retry  time.Duration
		set    bool
	}{
		{"retry: 2500\ndata: x\n\n", 2500 * time.Millisecond, true},
		{"retry: 0\n\n", 0, true},
		{"retry: 2.5\n\n", 0, false},
		{"retry: soon\n\n", 0, false},
		{"retry:\n\n", 0, false},
		{"retry: 100\nretry: x\n\n", 100 * time.Millisecond, true},
	} {
		_, d := decodeAll(t, tc.stream)
		if d.retry != tc.retry || d.retrySet != tc.set {
			t.Errorf("%q: retry %v set %v, want %v %v", tc.stream, d.retry, d.retrySet, tc.retry, tc.set)
		}
	}
}

// An id is the stream's last event id only once a blank line ends its event,
// with or without data; an event cut off by the end leaves it as it was.
func TestDecoderCommitsAnIDAtTheEventsEnd(t *testing.T) {
	for _, tc := range []struct{ stream, lastID string }{
		{"id: 1\ndata: one\n\nid: 2\ndata: tw", "1"},
		{"id: 1\ndata: one\n\nid: 2\n", "1"},
		{"id: 5\n\n", "5"},
		{"id: 5\n\nid\n\n", ""},
	} {
		if _, d := decodeAll(t, tc.stream); d.lastID != tc.lastID {
			t.Errorf("%q: last id %q, want %q", tc.stream, d.lastID, tc.lastID)
		}
	}
}

// A retry too long for a Duration is the longest one, never a negative wait.
func TestDecoderCapsARetryPastTheLongestDuration(t *testing.T) {
	for _, stream := range []string{"retry: 10000000000000\n\n", "retry: 99999999999999999999999\n\n"} {
		if _, d := decodeAll(t, stream); d.retry != math.MaxInt64 || !d.retrySet {
			t.Errorf("%q: retry %v set %v", stream, d.retry, d.retrySet)
		}
	}
}

// A reconnection resumes from the id the last connection left.
func TestDecoderStartsFromALastEventID(t *testing.T) {
	d := newDecoder(strings.NewReader("data: x\n\n"), "41")
	ev, err := d.next()
	if err != nil || ev.ID != "41" {
		t.Fatalf("got %+v, %v", ev, err)
	}
}

// A CR that ends a line dispatches at once: the decoder never waits for the
// next byte to learn whether an LF follows.
func TestDecoderDispatchesOnCRWithoutWaitingForMore(t *testing.T) {
	pr, pw := io.Pipe()
	t.Cleanup(func() { pw.Close() })
	go func() { _, _ = io.WriteString(pw, "data: a\r\r") }()
	got := make(chan Event, 1)
	go func() {
		ev, err := newDecoder(pr, "").next()
		if err == nil {
			got <- ev
		}
	}()
	select {
	case ev := <-got:
		if ev.Data != "a" {
			t.Errorf("got %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the event waited for a byte after its CR")
	}
}

// A CRLF split across two reads is one line end, not a line end and a blank line.
func TestDecoderJoinsACRLFSplitAcrossReads(t *testing.T) {
	pr, pw := io.Pipe()
	go func() {
		for _, chunk := range []string{"data: a\r", "\ndata: b\r", "\n\r", "\n"} {
			_, _ = io.WriteString(pw, chunk)
		}
		pw.Close()
	}()
	d := newDecoder(pr, "")
	ev, err := d.next()
	if err != nil || ev.Data != "a\nb" {
		t.Fatalf("got %+v, %v", ev, err)
	}
	if _, err := d.next(); !errors.Is(err, io.EOF) {
		t.Fatalf("want EOF, got %v", err)
	}
}
