package sse

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"strconv"
	"unicode/utf8"

	"github.com/grafana/sobek"
)

// Capture lives on the VU loop for one approved branch. Only the Go
// bridge sends the journal, never the script's trace. (RYS-11949)
type Capture struct {
	Window, ID string
	Reads      []Observation
	Checks     [][]byte
	Lost       bool
	Creation   *Publish

	api      *API
	position func() (uint32, int)
	origins  map[sobek.Value]int
	opened   int
}

type Observation struct {
	Action           uint32
	Position, Stream int
	Kind             string
	Data             string `json:",omitempty"`
	Count            int
}

func Begin(api *API, window string, position func() (uint32, int)) *Capture {
	c := &Capture{Window: window, ID: rand.Text(), api: api, position: position, origins: map[sobek.Value]int{}}
	api.capture = c
	return c
}

func (c *Capture) Finish() {
	if len(c.origins) != 0 {
		c.Lost = true
	}
	c.api.capture = nil
	c.origins = nil
}

// EvidenceOrigin consumes a native handoff by object identity before
// tree.js restores its stamp. A copy cannot stand in for it. (RYS-11949)
func (c *Capture) EvidenceOrigin(v sobek.Value) string {
	if c.origins[v] == 0 {
		return ""
	}
	id := c.origins[v]
	delete(c.origins, v)
	return c.ID + "/" + strconv.Itoa(id)
}

// EvidenceCheck binds the matcher result to its original handoffs
// before the script reports the verdict. The fingerprint is private
// to the bridge, never a published fact. (RYS-11949)
func (c *Capture) EvidenceCheck(check map[string]any) {
	raw, err := json.Marshal(check)
	if err != nil {
		c.Lost = true
		return
	}
	sum := sha256.Sum256(raw)
	c.Checks = append(c.Checks, sum[:])
}

func (s *Stream) observe(kind, data string, count int, v sobek.Value) {
	c := s.api.capture
	if c == nil {
		return
	}
	if s.capture != c || !utf8.ValidString(data) {
		c.Lost = true
		return
	}
	action, pos := c.position()
	c.Reads = append(c.Reads, Observation{action, pos, s.stream, kind, data, count})
	if v != nil {
		c.origins[v] = len(c.Reads)
	}
}

type Publish struct {
	URL, Body string
	After     int
}

// EvidencePublish keeps the creation response out of the assertion
// trace. More than one possible owner loses the binding. (RYS-11949)
func (c *Capture) EvidencePublish(url, body string, after int) {
	if c.Creation != nil {
		c.Lost = true
		return
	}
	c.Creation = &Publish{url, body, after}
}
