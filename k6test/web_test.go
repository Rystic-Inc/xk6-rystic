package k6test

import (
	"strings"
	"testing"
)

// A journey selects by text as in Playwright, reads an address through URL
// with its parts live, signs in on a consent screen that asks for an email,
// and is told of a missing element by the selector it wrote.
func TestTheWebPlatformAJourneyIsWrittenWith(t *testing.T) {
	a := newApp(t)
	r, bridge := newRunner(t, a)
	runTree(t, r, bridge, "web.spec.ts")
	for _, path := range []string{"text selectors", "a control in a web component", "an address", "the parts that are live", "a consent screen that signs in first", "one person after another"} {
		if v := r.verdict(t, path); str(v, "status") != "passed" {
			t.Errorf("%s: %s", path, jsonOf(t, v))
		}
	}
	for path, want := range map[string]string{
		"a text that is not there":                `button:has-text("Invite")`,
		"a page with no email and no user button": "offers no user to choose",
		"a consent screen that refuses the email": "refused nobody@example.com: Enter a valid email address",
	} {
		if v := r.verdict(t, path); str(v, "status") != "failed" || !strings.Contains(str(v, "error"), want) {
			t.Errorf("%s: want a failure naming %q: %s", path, want, jsonOf(t, v))
		}
	}
	for path, want := range map[string][]bool{
		"an address":              {true, true, false},
		"the parts that are live": {true, true, true, false, true, true, true},
	} {
		asserted := r.verdict(t, path)["trace"].(map[string]any)["assertions"].([]any)
		if len(asserted) != len(want) {
			t.Fatalf("%s made %d assertions, want %d", path, len(asserted), len(want))
		}
		for i, live := range want {
			if got := asserted[i].(map[string]any)["subject"].(map[string]any)["live"]; got != live {
				t.Errorf("%s: assertion %d: live %v, want %v: %s", path, i, got, live, jsonOf(t, asserted[i]))
			}
		}
	}
}
