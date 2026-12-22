package sse

import (
	"bufio"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

// Event is one dispatched server-sent event.
type Event struct {
	ID   string
	Type string
	Data string
	At   time.Time
}

// decoder reads an event stream as the HTML standard's event-stream format
// defines it: CR, LF or CRLF line ends, a leading byte order mark, one space
// stripped after a field's colon, and an event cut off by the end dropped.
type decoder struct {
	r        *bufio.Reader
	started  bool
	skipLF   bool
	idBuf    string // the id field read last, committed at the event's end
	lastID   string
	retry    time.Duration
	retrySet bool
	data     strings.Builder
	hasData  bool
	typ      string
}

func newDecoder(r io.Reader, lastID string) *decoder {
	return &decoder{r: bufio.NewReader(r), idBuf: lastID, lastID: lastID}
}

// line reads one line without its end. A CR ends the line at once; an LF
// right after it is skipped on the next read, so a lone CR never waits.
func (d *decoder) line() (string, error) {
	var b []byte
	for {
		c, err := d.r.ReadByte()
		if err != nil {
			return "", err
		}
		if d.skipLF {
			d.skipLF = false
			if c == '\n' {
				continue
			}
		}
		switch c {
		case '\r':
			d.skipLF = true
			return string(b), nil
		case '\n':
			return string(b), nil
		}
		b = append(b, c)
	}
}

// next returns the next dispatched event, or the read's error (io.EOF at the
// end of the stream).
func (d *decoder) next() (Event, error) {
	for {
		l, err := d.line()
		if err != nil {
			return Event{}, err
		}
		if !d.started {
			d.started = true
			l = strings.TrimPrefix(l, "\ufeff")
		}
		if l == "" {
			if ev, ok := d.dispatch(); ok {
				return ev, nil
			}
			continue
		}
		if strings.HasPrefix(l, ":") {
			continue
		}
		field, value, _ := strings.Cut(l, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			d.typ = value
		case "data":
			d.data.WriteString(value)
			d.data.WriteByte('\n')
			d.hasData = true
		case "id":
			if !strings.ContainsRune(value, 0) {
				d.idBuf = value
			}
		case "retry":
			if value != "" && strings.Trim(value, "0123456789") == "" {
				// Digits only, so the one error is a value past int64.
				ms, err := strconv.ParseInt(value, 10, 64)
				if err != nil {
					ms = math.MaxInt64
				}
				d.retry, d.retrySet = millis(ms), true
			}
		}
	}
}

// dispatch ends an event at a blank line. The id read last becomes the
// stream's last event id even when the event has no data.
func (d *decoder) dispatch() (Event, bool) {
	defer func() { d.data.Reset(); d.hasData = false; d.typ = "" }()
	d.lastID = d.idBuf
	if !d.hasData {
		return Event{}, false
	}
	ev := Event{ID: d.lastID, Type: d.typ, Data: strings.TrimSuffix(d.data.String(), "\n")}
	if ev.Type == "" {
		ev.Type = "message"
	}
	return ev, true
}
