package shortcuts

import (
	"encoding/base64"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	netmail "net/mail"
	"strings"
	"testing"

	"github.com/grafana/sobek"

	"github.com/Rystic-Inc/xk6-rystic/internal/jsmodule"
)

// fakes stand in for the modules shortcuts.js imports: each records what it
// was asked in log, and a test sets what it answers.
const fakes = `
const log = [];
let armedNow = [];
let diffs = [];
let apps = { web: 'http://web.test' };
let answers = [];
let callLog = { calls: [], seq: 0, epoch: 1 };
const fakeRystic = {
  arm(s, c, v) { log.push(['arm', s, c, v]); return null; },
  off(s, c) { log.push(['off', s, c]); },
  mark(s, name) { log.push(['mark', s, name]); if (!/^[a-z0-9][a-z0-9_.:-]{0,63}$/.test(name)) throw new Error('POST /_rystic/diff answered 400: a mark name is lower case, got ' + name); },
  armed(s) { log.push(['armed', s]); return armedNow.filter((c) => s === '' || c.simulator === s); },
  diff(s, since) { log.push(['diff', s, since]); const d = typeof diffs === 'function' ? diffs() : diffs.length > 1 ? diffs.shift() : diffs[0]; return d; },
  calls(s, q) { log.push(['calls', s, q]); return typeof callLog === 'function' ? callLog(q) : callLog; },
  session(s, u, o) { log.push(['session', s, u, o]); return 'tok_' + u; },
  checkout(s, r, e) { log.push(['checkout', s, r, e]); return 'http://app.test/success?ref=' + r; },
  portal(s, r, a) { log.push(['portal', s, r, a]); return 'http://app.test/billing?action=' + a; },
  inbox(s, a) { log.push(['inbox', s, a]); return [{ id: 'em_1', to: [a], subject: 'Welcome' }]; },
  apps() { return apps; },
};
class CookieJar {}
const fakeHTTP = {
  CookieJar,
  request(method, url, body, params) { log.push(['request', method, url, body, params]); return answers.length > 1 ? answers.shift() : answers[0]; },
};
const fakeK6 = { sleep(s) { log.push(['sleep', s]); } };
class AssertionError extends Error {}
function matcher(actual, what) {
  const fail = (m) => { throw new AssertionError(what + ': ' + m); };
  return {
    toBe(e) { log.push(['expect', what, 'toBe', actual, e]); if (actual !== e) fail(actual + ' is not ' + e); },
    toBeGreaterThanOrEqual(e) { log.push(['expect', what, 'toBeGreaterThanOrEqual', actual, e]); if (!(actual >= e)) fail(actual + ' < ' + e); },
    toBeLessThan(e) { log.push(['expect', what, 'toBeLessThan', actual, e]); if (!(actual < e)) fail(actual + ' >= ' + e); },
  };
}
const fakeTree = { expect: matcher, AssertionError };
const sorted = (v) => JSON.stringify(v, (k, x) => (x && typeof x === 'object' && !Array.isArray(x) ? Object.fromEntries(Object.entries(x).sort()) : x));
function eq(actual, want, what) {
  if (sorted(actual) !== sorted(want)) throw new Error(what + ':\n got  ' + sorted(actual) + '\n want ' + sorted(want));
}
function throws(fn, pattern, what) {
  try { fn(); } catch (e) { if (!pattern.test(String(e && e.message))) throw new Error(what + ': threw ' + e); return; }
  throw new Error(what + ': did not throw');
}
const calls = (verb) => log.filter((l) => l[0] === verb).map((l) => l.slice(1));
const b64 = (s) => fakeEncoding.b64encode(s, 'rawurl');
`

func load(t *testing.T) *sobek.Runtime {
	t.Helper()
	rt := sobek.New()
	enc := rt.NewObject()
	_ = enc.Set("b64encode", func(v sobek.Value, kind string) string {
		if ab, ok := v.Export().(sobek.ArrayBuffer); ok {
			return codec(t, kind).EncodeToString(ab.Bytes())
		}
		return codec(t, kind).EncodeToString([]byte(v.String()))
	})
	_ = enc.Set("b64decode", func(s, kind, format string) string {
		b, err := codec(t, kind).DecodeString(s)
		if err != nil {
			panic(rt.NewGoError(err))
		}
		return string(b)
	})
	_ = rt.Set("fakeEncoding", enc)
	if _, err := rt.RunString(fakes); err != nil {
		t.Fatal(err)
	}
	m, err := jsmodule.Compile(sourceName, source)
	if err != nil {
		t.Fatal(err)
	}
	mods := map[string]string{"k6": "fakeK6", "k6/http": "fakeHTTP", "k6/encoding": "fakeEncoding", "k6/x/rystic": "fakeRystic", "k6/x/rystic/tree": "fakeTree"}
	out, err := jsmodule.Run(rt, m.Program(), func(spec string) sobek.Value {
		v, err := rt.RunString(mods[spec])
		if err != nil {
			t.Fatalf("no fake for %s", spec)
		}
		return v
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = rt.Set("lib", out)
	return rt
}

func codec(t *testing.T, kind string) *base64.Encoding {
	switch kind {
	case "rawurl":
		return base64.RawURLEncoding
	case "url":
		return base64.URLEncoding
	case "rawstd":
		return base64.RawStdEncoding
	case "", "std":
		return base64.StdEncoding
	}
	t.Fatalf("the fake encoding has no %q", kind)
	return nil
}

// run runs each case's script on a fresh load; a script throws to fail.
func run(t *testing.T, cases map[string]string) {
	t.Helper()
	for name, js := range cases {
		t.Run(name, func(t *testing.T) {
			rt := load(t)
			if _, err := rt.RunString("(() => {" + js + "\n})()"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestEachFaultArmsItsControl(t *testing.T) {
	run(t, map[string]string{
		"fail with a JSON body": `
			lib.fail('gmail', 'POST /gmail/v1/users/{userId}/messages/send', { status: 503, json: { error: { code: 503 } } });
			eq(calls('arm'), [['gmail', 'fail', { endpoint: 'POST /gmail/v1/users/{userId}/messages/send', refusal: { status: 503, body: { error: { code: 503 } } } }]], 'arm');`,
		"fail with an HTML body": `
			lib.fail('gmail', 'GET /x', { status: 502, html: '<h1>Bad Gateway</h1>' });
			eq(calls('arm'), [['gmail', 'fail', { endpoint: 'GET /x', refusal: { status: 502, body_text: '<h1>Bad Gateway</h1>', content_type: 'text/html; charset=utf-8' } }]], 'arm');`,
		"fail with text, headers and when": `
			lib.fail('s', '*', { status: 500, text: 'down', headers: { 'X-A': '1' }, onCalls: [2], duration: '5m' });
			eq(calls('arm'), [['s', 'fail', { endpoint: '*', on_calls: [2], duration: '5m', refusal: { status: 500, body_text: 'down', content_type: 'text/plain; charset=utf-8', headers: { 'X-A': '1' } } }]], 'arm');`,
		"fail with a status alone": `
			lib.fail('s', 'GET /x', { status: 404, rate: 0.5 });
			eq(calls('arm'), [['s', 'fail', { endpoint: 'GET /x', rate: 0.5, refusal: { status: 404 } }]], 'arm');`,
		"rate limit as the simulator declares it": `
			lib.rateLimit('s', 'GET /x');
			eq(calls('arm'), [['s', 'fail', { endpoint: 'GET /x' }]], 'arm');`,
		"rate limit with a Retry-After": `
			lib.rateLimit('s', 'GET /x', { retryAfter: 30, json: { error: 'slow down' }, until: '2026-01-01T00:00:00Z' });
			eq(calls('arm'), [['s', 'fail', { endpoint: 'GET /x', until: '2026-01-01T00:00:00Z', refusal: { status: 429, body: { error: 'slow down' }, headers: { 'Retry-After': '30' } } }]], 'arm');`,
		"stall": `
			lib.stall('s', 'GET /x', 2500);
			lib.stall('s', 'POST /y', 100, { afterHandler: true });
			eq(calls('arm'), [['s', 'fail', { endpoint: 'GET /x', mode: 'hang', hang_ms: 2500 }], ['s', 'fail', { endpoint: 'POST /y', mode: 'hang', hang_ms: 100, phase: 'after_handler' }]], 'arm');`,
		"time out": `
			lib.timeOut('s', 'GET /x');
			lib.timeOut('s', 'POST /y', { afterHandler: true, onCalls: [1] });
			eq(calls('arm'), [['s', 'fail', { endpoint: 'GET /x', mode: 'hang' }], ['s', 'fail', { endpoint: 'POST /y', mode: 'hang', phase: 'after_handler', on_calls: [1] }]], 'arm');`,
		"refuse for scope": `
			lib.refuseScope('s', 'POST /send', { scope: 'mail.send', json: { error: 'insufficient' } });
			lib.refuseScope('s', 'POST /draft');
			eq(calls('arm'), [
				['s', 'fail', { endpoint: 'POST /send', refusal: { status: 403, body: { error: 'insufficient' }, headers: { 'WWW-Authenticate': 'Bearer error="insufficient_scope", scope="mail.send"' } } }],
				['s', 'fail', { endpoint: 'POST /draft', refusal: { status: 403, headers: { 'WWW-Authenticate': 'Bearer error="insufficient_scope"' } } }],
			], 'arm');`,
		"refuse for permission": `
			lib.refusePermission('s', 'DELETE /x', { html: '<p>no</p>' });
			lib.refusePermission('s', 'GET /y', { status: 401, json: { message: 'no' } });
			eq(calls('arm'), [
				['s', 'fail', { endpoint: 'DELETE /x', refusal: { status: 403, body_text: '<p>no</p>', content_type: 'text/html; charset=utf-8' } }],
				['s', 'fail', { endpoint: 'GET /y', refusal: { status: 401, body: { message: 'no' } } }],
			], 'arm');`,
		"a sequence of answers by call number": `
			lib.failSequence('hubspot', 'GET /crm/v3/objects/notes', [
				{ onCalls: [4], status: 500, json: { message: 'boom' } },
				{ onCalls: [6], stall: 30000 },
				{ onCalls: [7, 9], timeOut: true, afterHandler: true },
				{ onCalls: [8], malformed: true },
				{ onCalls: [10], rateLimit: true },
			], { duration: '10m' });
			eq(calls('arm'), [['hubspot', 'fail', { endpoint: 'GET /crm/v3/objects/notes', duration: '10m', sequence: [
				{ on_calls: [4], refusal: { status: 500, body: { message: 'boom' } } },
				{ on_calls: [6], mode: 'hang', hang_ms: 30000 },
				{ on_calls: [7, 9], mode: 'hang', phase: 'after_handler' },
				{ on_calls: [8], mode: 'malformed' },
				{ on_calls: [10] },
			] }]], 'arm');`,
		"clear turns off each fault armed and nothing else": `
			armedNow = [{ simulator: 'gmail', control: 'fail', class: 'fault' }, { simulator: 'gmail', control: 'replies', class: 'setting' }, { simulator: 'hubspot', control: 'fail', class: 'fault' }, { simulator: 'hubspot', control: 'barrier', class: 'fault' }];
			lib.clear();
			lib.clear('gmail');
			eq(calls('armed'), [[''], ['gmail']], 'armed');
			eq(calls('off'), [['gmail', 'fail'], ['hubspot', 'fail'], ['gmail', 'fail']], 'off');`,
	})
}

func TestAFaultRefusesWhatItCannotArm(t *testing.T) {
	run(t, map[string]string{
		"no status":                  `throws(() => lib.fail('s', 'GET /x', { json: {} }), /status/, 'fail');`,
		"two bodies":                 `throws(() => lib.fail('s', 'GET /x', { status: 500, json: {}, html: '<p>' }), /one of json, html and text/, 'fail');`,
		"an unknown option":          `throws(() => lib.fail('s', 'GET /x', { status: 500, bdy: 'x' }), /bdy/, 'fail');`,
		"no endpoint":                `throws(() => lib.fail('s', '', { status: 500 }), /endpoint/, 'fail');`,
		"no simulator":               `throws(() => lib.timeOut('', 'GET /x'), /simulator/, 'timeOut');`,
		"a sequence of no steps":     `throws(() => lib.failSequence('s', 'GET /x', []), /steps/, 'failSequence');`,
		"a step with no calls":       `throws(() => lib.failSequence('s', 'GET /x', [{ status: 500 }]), /onCalls/, 'failSequence');`,
		"a step with two answers":    `throws(() => lib.failSequence('s', 'GET /x', [{ onCalls: [1], status: 500, stall: 5 }]), /one of/, 'failSequence');`,
		"a step with no answer":      `throws(() => lib.failSequence('s', 'GET /x', [{ onCalls: [1] }]), /one of/, 'failSequence');`,
		"a step's rate":              `throws(() => lib.failSequence('s', 'GET /x', [{ onCalls: [1], status: 500, rate: 0.5 }]), /rate/, 'failSequence');`,
		"a sequence's own rate":      `throws(() => lib.failSequence('s', 'GET /x', [{ onCalls: [1], status: 500 }], { rate: 1 }), /rate/, 'failSequence');`,
		"a stall of no time":         `throws(() => lib.stall('s', 'GET /x', 0), /milliseconds/, 'stall');`,
		"a stall's own body":         `throws(() => lib.stall('s', 'GET /x', 5, { status: 500 }), /status/, 'stall');`,
		"a scope's own scope":        `throws(() => lib.refuseScope('s', 'GET /x', { scope: 'a"b' }), /scope/, 'refuseScope');`,
		"Retry-After twice":          `throws(() => lib.rateLimit('s', 'GET /x', { retryAfter: 5, headers: { 'retry-after': '9' } }), /twice/, 'rateLimit');`,
		"nothing armed on a refusal": `try { lib.fail('s', 'GET /x', { status: 500, json: {}, text: 'x' }); } catch (e) {} eq(calls('arm'), [], 'arms');`,
		"headers that are no object of strings": `
			for (const headers of ['Retry-After: 5', ['X-A: 1'], null, { a: 1 }]) {
				throws(() => lib.fail('s', 'GET /x', { status: 500, headers }), /headers/, 'fail ' + headers);
				throws(() => lib.rateLimit('s', 'GET /x', { headers }), /headers/, 'rateLimit ' + headers);
				throws(() => lib.refusePermission('s', 'GET /x', { headers }), /headers/, 'refusePermission ' + headers);
				throws(() => lib.refuseScope('s', 'GET /x', { headers }), /headers/, 'refuseScope ' + headers);
			}
			eq(calls('arm'), [], 'nothing armed');`,
		"refuseScope leaves its headers to the arm": `
			lib.refuseScope('s', 'GET /x', { headers: { 'X-A': '1', 'x-a': '2' } });
			eq(calls('arm')[0][2].refusal.headers, { 'X-A': '1', 'x-a': '2', 'WWW-Authenticate': 'Bearer error="insufficient_scope"' }, 'headers');`,
		"the arm judges a refusal's headers": `
			lib.refusePermission('s', 'GET /x', { headers: { 'Content-Length': '0', 'x-a': '1', 'X-A': '2' } });
			eq(calls('arm')[0][2].refusal.headers, { 'Content-Length': '0', 'x-a': '1', 'X-A': '2' }, 'headers as given');`,
	})
}

func TestScriptQueuesTurnsAndDisarmTurnsThemOff(t *testing.T) {
	run(t, map[string]string{
		"script": `
			lib.script('anthropic', [
				{ text: 'Hello' },
				{ when: { message: 'find', model: '' }, text: 'Looking', tool: 'search', input: { q: 'x' } },
				{ content: [{ type: 'text', text: 'raw' }], stopReason: 'end_turn' },
			], { unmatched: 'refuse' });
			eq(calls('arm'), [['anthropic', 'replies', { unmatched: 'refuse', replies: [
				{ content: [{ type: 'text', text: 'Hello' }] },
				{ when: { message: 'find' }, content: [{ type: 'text', text: 'Looking' }, { type: 'tool_use', name: 'search', input: { q: 'x' } }] },
				{ content: [{ type: 'text', text: 'raw' }], stop_reason: 'end_turn' },
			] }]], 'arm');`,
		"a tool turn with no input": `
			lib.script('openai', [{ tool: 'noop' }]);
			eq(calls('arm')[0][2].replies[0].content, [{ type: 'tool_use', name: 'noop', input: {} }], 'content');`,
		"a turn that says nothing": `throws(() => lib.script('m', [{ when: { message: 'x' } }]), /text, tool or content/, 'script');`,
		"no turns":                 `throws(() => lib.script('m', []), /turns/, 'script');`,
		"disarm": `
			armedNow = [{ simulator: 'anthropic', control: 'replies' }, { simulator: 'gmail', control: 'fail' }, { simulator: 'openai', control: 'replies' }];
			lib.disarm();
			lib.disarm('anthropic');
			eq(calls('armed'), [[''], ['anthropic']], 'armed');
			eq(calls('off'), [['anthropic', 'replies'], ['openai', 'replies'], ['anthropic', 'replies']], 'off');`,
	})
}

func TestLaySeedArmsTheSeed(t *testing.T) {
	run(t, map[string]string{
		"text":   `lib.laySeed('gmail', '{"state_label": {"a": {"id": "a"}}}'); eq(calls('arm'), [['gmail', 'seed', { state_label: { a: { id: 'a' } } }]], 'arm');`,
		"object": `lib.laySeed('slack', { seed: { x: {} } }); eq(calls('arm'), [['slack', 'seed', { seed: { x: {} } }]], 'arm');`,
		"a list": `throws(() => lib.laySeed('s', '[1]'), /object/, 'laySeed');`,
	})
}

const diffOf = `
const entry = (family, key, after, kind = 'added') => ({ kind, family, key, after });
const diffOf = (...entries) => ({ since: 'branch', epoch: 1, added: entries.filter((e) => e.kind === 'added'), modified: entries.filter((e) => e.kind === 'modified'), deleted: entries.filter((e) => e.kind === 'deleted'), counts: {} });
`

func TestRecordsReadTheDiff(t *testing.T) {
	run(t, map[string]string{
		"recordsUntil asks until it holds": diffOf + `
			const a = diffOf(), b = diffOf(entry('deal', '1', { id: '1' }));
			diffs = [a, a, b];
			const got = lib.recordsUntil('hubspot', { tries: 5, intervalMs: 250, until: (d) => d.added.length > 0 });
			eq(got === b, true, 'the diff that held');
			eq(calls('diff'), [['hubspot', 'branch'], ['hubspot', 'branch'], ['hubspot', 'branch']], 'diffs');
			eq(calls('sleep'), [[0.25], [0.25]], 'sleeps');`,
		"recordsUntil returns the last read when tries run out": diffOf + `
			const a = diffOf();
			diffs = [a];
			const got = lib.recordsUntil('s', { tries: 3, until: () => false, since: 'm1' });
			eq(got === a, true, 'the last diff');
			eq(calls('diff'), [['s', 'm1'], ['s', 'm1'], ['s', 'm1']], 'diffs');
			eq(calls('sleep'), [[0.5], [0.5]], 'sleeps');`,
		"recordsUntil refuses a wait it cannot keep": `
			throws(() => lib.recordsUntil('s', { tries: 0, until: () => true }), /tries/, 'tries');
			throws(() => lib.recordsUntil('s', { tries: 2 }), /until/, 'until');
			throws(() => lib.recordsUntil('s', { tries: 2, until: () => 1 }), /true or false/, 'answer');`,
		"changed and record pick the records the diff left": diffOf + `
			const one = { id: '1' }, two = { id: '2' }, other = { id: 'o' };
			const d = diffOf(entry('deal', '1', one), entry('deal', '2', two, 'modified'), entry('task', 'o', other), entry('deal', '3', undefined, 'deleted'));
			const got = lib.changed(d, 'deal');
			eq(got.length === 2 && got[0] === one && got[1] === two, true, 'changed keeps the records as read');
			eq(lib.record(d, 'deal', '2') === two, true, 'record');
			eq(lib.record(d, 'deal', '3'), undefined, 'a deleted record');
			eq(lib.record(d, 'deal', '9'), undefined, 'no record');`,
		"an owner picks one mailbox's record": diffOf + `
			const a = { v: 'a' }, b = { v: 'b' };
			const d = diffOf({ kind: 'modified', family: 'settings', owner: 'ann', key: 'me', after: a }, { kind: 'modified', family: 'settings', owner: 'bob', key: 'me', after: b });
			eq(lib.record(d, 'settings', 'me', 'bob') === b, true, 'record by owner');
			throws(() => lib.record(d, 'settings', 'me'), /"ann" and "bob" each changed/, 'a key two owners hold');
			eq(lib.changed(d, 'settings', 'ann').length === 1 && lib.changed(d, 'settings', 'ann')[0] === a, true, 'changed by owner');
			eq(lib.changed(d, 'settings').length, 2, 'changed of every owner');`,
		"null picks the record no owner holds": diffOf + `
			const g = { v: 'g' }, a = { v: 'a' };
			const d = diffOf({ kind: 'added', family: 'label', key: 'k', after: g }, { kind: 'added', family: 'label', owner: 'ann', key: 'k', after: a });
			eq(lib.record(d, 'label', 'k', null) === g, true, 'the global record');
			eq(lib.record(d, 'label', 'k', 'ann') === a, true, 'the owned record');
			throws(() => lib.record(d, 'label', 'k'), /"ann" and no owner each changed a label k; name the owner, or null for none/, 'both');
			eq(lib.changed(d, 'label', null).length === 1 && lib.changed(d, 'label', null)[0] === g, true, 'changed of no owner');
			const e = { v: 'e' };
			const d2 = diffOf({ kind: 'added', family: 'label', key: 'k', after: g }, { kind: 'added', family: 'label', owner: '', key: 'k', after: e });
			eq([lib.record(d2, 'label', 'k', null) === g, lib.record(d2, 'label', 'k', '') === e], [true, true], 'an owner named empty is an owner');
			throws(() => lib.record(d2, 'label', 'k'), /each changed a label k/, 'an empty owner and none');`,
	})
}

const mail = `
const rawOf = (head, body = 'hi') => b64(head.join('\r\n') + '\r\n\r\n' + body);
`

// filed has each deliverMail's insert run at once and file the message it
// wrote, with the payload payloadOf renders from its raw, none by default.
const filed = diffOf + `
const injected = () => { const arms = calls('arm').filter((a) => a[1] === 'inject'); return arms[arms.length - 1][2].events[0]; };
callLog = (q) => ({ calls: q.tail === 0 ? [] : [{ event: injected().id, status: 200 }], seq: 0, epoch: 1 });
let payloadOf = () => undefined;
diffs = () => {
  const raw = injected().call.body.raw, payload = payloadOf(raw);
  return diffOf(entry('state_message', 'm1', { id: 'm1', threadId: 't1', raw, ...(payload === undefined ? {} : { payload }) }));
};
const gmailPayload = (raw, parts) => ({ partId: '', mimeType: 'multipart/mixed', filename: '', headers: [{ name: 'Message-ID', value: lib.headers({ raw }, 'message-id')[0] }], body: { size: 0 }, ...(parts === undefined ? {} : { parts }) });
`

func TestMailShortcuts(t *testing.T) {
	run(t, map[string]string{
		"deliverMail inserts the mail and finds it": diffOf + mail + `
			const injected = () => calls('arm').find((a) => a[1] === 'inject')[2].events[0];
			callLog = (q) => {
				if (q.tail === 0) return { calls: [], seq: 7, epoch: 2 };
				const mine = calls('calls').length >= 4 ? [{ event: injected().id, status: 200 }] : [];
				return { calls: [{ method: 'GET', path: '/gmail/v1/users/me/labels', status: 200 }, ...mine], seq: q.since + 1, epoch: 2 };
			};
			diffs = () => diffOf(entry('state_message', 'm1', { id: 'm1', threadId: 't1', raw: injected().call.body.raw, labelIds: ['INBOX'] }));
			const got = lib.deliverMail({ user: 'nick@example.com', from: 'Ann <ann@client.example>', to: 'nick@example.com', subject: 'Quote', text: 'Price for 3, please.\nThanks — Ann', headers: { 'In-Reply-To': '<x@y>' }, threadId: 't0' });
			eq({ id: got.id, threadId: got.threadId }, { id: 'm1', threadId: 't1' }, 'ids');
			eq(calls('armed'), [['gmail'], ['gmail']], 'what was armed, read before the insert and after its off');
			eq(calls('calls'), [['gmail', { tail: 0 }], ['gmail', { since: 7, epoch: 2 }], ['gmail', { since: 8, epoch: 2 }], ['gmail', { since: 9, epoch: 2 }]], 'its event read in the call log past where the delivery began');
			eq(calls('mark'), [['gmail', 'deliver-mail']], 'one mark, moved on each delivery');
			eq(calls('diff'), [['gmail', 'deliver-mail']], 'one diff once the insert answered');
			const at = (verb) => log.findIndex((l) => l[0] === verb);
			eq(at('calls') < at('arm') && at('mark') < at('arm'), true, 'cursor and mark before the insert');
			eq(calls('sleep'), [[0.5], [0.5]], 'polls 500 ms apart');
			const inject = calls('arm')[0];
			eq(inject[0], 'gmail', 'simulator');
			const ev = inject[2].events[0];
			eq({ at: ev.at, as: ev.as, method: ev.call.method, path: ev.call.path, labels: ev.call.body.labelIds, thread: ev.call.body.threadId }, { at: '+0s', as: 'nick@example.com', method: 'POST', path: '/gmail/v1/users/me/messages', labels: ['INBOX', 'UNREAD'], thread: 't0' }, 'the insert');
			const m = { raw: ev.call.body.raw };
			eq(lib.headers(m, 'From'), ['Ann <ann@client.example>'], 'From');
			eq(lib.headers(m, 'subject'), ['Quote'], 'Subject');
			eq(lib.headers(m, 'in-reply-to'), ['<x@y>'], 'In-Reply-To');
			eq(lib.headers(m, 'message-id'), [got.messageId], 'Message-ID');
			eq(/^<[0-9a-f]{24}@client\.example>$/.test(got.messageId), true, 'a Message-ID at the sender domain: ' + got.messageId);
			const body = fakeEncoding.b64decode(fakeEncoding.b64decode(ev.call.body.raw, 'rawurl', 's').split('\r\n\r\n')[1].replace(/\r\n/g, ''), 'std', 's');
			eq(body, 'Price for 3, please.\r\nThanks — Ann', 'the body, CRLF lines');
			eq(calls('off'), [['gmail', 'inject']], 'the inject turned off');`,
		"deliverMail refuses to replace an inject the journey armed": `
			armedNow = [{ simulator: 'gmail', control: 'inject', class: 'setting' }];
			throws(() => lib.deliverMail({ from: 'a@b.example', to: 'c@d.example', subject: 's', text: 't' }), /inject/, 'deliverMail');
			eq([calls('arm'), calls('off'), calls('mark')], [[], [], []], 'nothing armed or turned off');`,
		"deliverMail refuses a record it cannot name, and turns the inject off": diffOf + `
			callLog = (q) => ({ calls: q.tail === 0 ? [] : [{ event: calls('arm')[0][2].events[0].id, status: 200 }], seq: 0, epoch: 1 });
			diffs = () => {
				const inject = calls('arm').find((a) => a[1] === 'inject');
				return diffOf(entry('state_message', 'm1', { id: 'm1', raw: inject[2].events[0].call.body.raw }));
			};
			throws(() => lib.deliverMail({ from: 'a@b.example', to: 'c@d.example', subject: 's', text: 't' }), /threadId/, 'deliverMail');
			eq(calls('arm')[0][2].events[0].as, undefined, 'no caller named');
			eq(calls('off'), [['gmail', 'inject']], 'the inject turned off');`,
		"deliverMail names an inject schedule the simulator loaded at boot": diffOf + `
			callLog = (q) => {
				if (q.tail === 0) return { calls: [], seq: 0, epoch: 1 };
				armedNow = [{ simulator: 'gmail', control: 'inject', class: 'setting' }];
				return { calls: [{ event: calls('arm')[0][2].events[0].id, status: 200 }], seq: 1, epoch: 1 };
			};
			diffs = () => diffOf(entry('state_message', 'm1', { id: 'm1', threadId: 't1', raw: calls('arm')[0][2].events[0].call.body.raw }));
			throws(() => lib.deliverMail({ from: 'a@b.example', to: 'c@d.example', subject: 's', text: 't' }), /gmail loaded an inject schedule at boot, which the insert replaced/, 'deliverMail');
			eq(calls('off'), [['gmail', 'inject']], 'the inject turned off');
			eq(calls('armed'), [['gmail'], ['gmail']], 'armed read before the insert and after its off');`,
		"deliverMail throws on an insert the simulator refused": diffOf + `
			callLog = (q) => ({ calls: q.tail === 0 ? [] : [{ event: calls('arm')[0][2].events[0].id, status: 400 }], seq: 0, epoch: 1 });
			throws(() => lib.deliverMail({ from: 'a@b.example', to: 'c@d.example', subject: 's', text: 't', labels: ['NOPE'] }), /gmail refused the insert with 400/, 'deliverMail');
			eq([calls('diff'), calls('sleep')], [[], []], 'no diff read, no wait');
			eq(calls('off'), [['gmail', 'inject']], 'the inject turned off');`,
		"deliverMail throws when the insert filed no such message": diffOf + `
			callLog = (q) => ({ calls: q.tail === 0 ? [] : [{ event: calls('arm')[0][2].events[0].id, status: 200 }], seq: 0, epoch: 1 });
			diffs = [diffOf()];
			throws(() => lib.deliverMail({ from: 'a@b.example', to: 'c@d.example', subject: 's', text: 't' }), /the insert answered 200 but gmail holds no message with Message-ID/, 'deliverMail');`,
		"deliverMail writes a mail without attachments as one text part": filed + `
			Math.random = () => 0;
			const got = lib.deliverMail({ from: 'a@b.example', to: 'c@d.example', subject: 's', text: 'Hi\nthere' });
			const raw = fakeEncoding.b64decode(injected().call.body.raw, 'rawurl', 's');
			eq(raw, 'From: a@b.example\r\nTo: c@d.example\r\nSubject: s\r\nMessage-ID: <000000000000000000000000@b.example>\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\nSGkNCnRoZXJl', 'the raw');
			eq(got.attachments, [], 'no attachments');`,
		"deliverMail names the payload it needs to read attachment ids": filed + `
			throws(() => lib.deliverMail({ from: 'a@b.example', to: 'c@d.example', subject: 's', text: 't', attachments: [{ name: 'a.txt', type: 'text/plain', data: 'a' }] }), /gmail shows no payload for the message it filed/, 'no payload');
			eq(calls('off'), [['gmail', 'inject']], 'the inject turned off');`,
		"deliverMail refuses a payload whose parts are not the attachments it wrote": filed + `
			const mail = { from: 'a@b.example', to: 'c@d.example', subject: 's', text: 't', attachments: [{ name: 'a.txt', type: 'text/plain', data: 'a' }] };
			const text = { partId: '0', mimeType: 'text/plain', filename: '', body: { size: 1, data: 'dA' } };
			for (const [what, parts] of [
				['too few parts', [text]],
				['another name', [text, { partId: '1', mimeType: 'text/plain', filename: 'b.txt', body: { attachmentId: 'A', size: 1 } }]],
				['no attachmentId', [text, { partId: '1', mimeType: 'text/plain', filename: 'a.txt', body: { size: 1, data: 'YQ' } }]],
				['no partId', [text, { mimeType: 'text/plain', filename: 'a.txt', body: { attachmentId: 'A', size: 1 } }]],
				['no parts', undefined],
			]) {
				payloadOf = (raw) => gmailPayload(raw, parts);
				throws(() => lib.deliverMail(mail), /gmail filed attachment 1 \(a\.txt\) as /, what);
			}`,
		"deliverMail refuses an attachment it cannot write": `
			callLog = () => { throw new Error('it delivered'); };
			const mail = (a) => ({ from: 'a@b.example', to: 'c@d.example', subject: 's', text: 't', attachments: a });
			const ok = { name: 'a.txt', type: 'text/plain', data: 'a' };
			for (const [what, attachments, says] of [
				['not a list', ok, /attachments must be a list/],
				['null', null, /attachments must be a list/],
				['not an object', ['a.txt'], /attachment 1: options must be an object/],
				['an unknown key', [{ ...ok, size: 1 }], /attachment 1: takes name, type, data, disposition, id, not size/],
				['no name', [{ ...ok, name: undefined }], /attachment 1's name must be/],
				['an empty name', [{ ...ok, name: '' }], /attachment 1's name must be/],
				['a quote in the name', [{ ...ok, name: 'a".txt' }], /attachment 1's name must be/],
				['a backslash in the name', [{ ...ok, name: 'a\\' }], /attachment 1's name must be/],
				['a line break in the name', [{ ...ok, name: 'a\r\nBcc: x' }], /attachment 1's name must be/],
				['a tab in the name', [{ ...ok, name: 'a\tb' }], /attachment 1's name must be/],
				['an encoded word as the name', [{ ...ok, name: '=?utf-8?q?a?=' }], /attachment 1's name must be/],
				['an encoded word in the name', [{ ...ok, name: 'x =?utf-8?B?YWJj?=.txt' }], /attachment 1's name must be/],
				['a lone high surrogate in the name', [{ ...ok, name: 'a\uD800' }], /attachment 1's name must be/],
				['a lone low surrogate in the name', [{ ...ok, name: '\uDC00a' }], /attachment 1's name must be/],
				['no type', [{ ...ok, type: undefined }], /attachment 1's type must be a MIME type/],
				['a type with no subtype', [{ ...ok, type: 'text' }], /attachment 1's type must be a MIME type/],
				['a type with parameters', [{ ...ok, type: 'text/plain; charset=utf-8' }], /attachment 1's type must be a MIME type/],
				['a type with a space', [{ ...ok, type: 'text/ plain' }], /attachment 1's type must be a MIME type/],
				['a multipart type', [{ ...ok, type: 'multipart/mixed' }], /attachment 1's type cannot be multipart/],
				['data of a number', [{ ...ok, data: 1 }], /attachment 1's data must be a string or an ArrayBuffer/],
				['data of a typed array', [{ ...ok, data: new Uint8Array(2) }], /attachment 1's data must be a string or an ArrayBuffer/],
				['no data', [{ ...ok, data: undefined }], /attachment 1's data must be a string or an ArrayBuffer/],
				['another disposition', [{ ...ok, disposition: 'form-data' }], /attachment 1's disposition must be attachment or inline/],
				['a null disposition', [{ ...ok, disposition: null }], /attachment 1's disposition must be attachment or inline/],
				['an id on an attachment', [{ ...ok, id: '<a@b>' }], /attachment 1's id is a Content-ID for an inline part/],
				['an id with no brackets', [{ ...ok, disposition: 'inline', id: 'a@b' }], /attachment 1's id must be a Content-ID/],
				['an id with no at', [{ ...ok, disposition: 'inline', id: '<ab>' }], /attachment 1's id must be a Content-ID/],
				['an id with a space', [{ ...ok, disposition: 'inline', id: '<a b@c>' }], /attachment 1's id must be a Content-ID/],
				['an id with a line break', [{ ...ok, disposition: 'inline', id: '<a@b>\r\nBcc: x' }], /attachment 1's id must be a Content-ID/],
				['the second of two', [ok, { ...ok, type: 'x' }], /attachment 2's type/],
			]) throws(() => lib.deliverMail(mail(attachments)), says, what);
			eq([calls('arm'), calls('armed'), calls('calls')], [[], [], []], 'nothing armed or read');`,
		"deliverMail refuses a mail it cannot write": `
			throws(() => lib.deliverMail({ from: 'a@b.example', to: 'c@d.example', subject: 'two\r\nBcc: x', text: 't' }), /subject/, 'a header break');
			throws(() => lib.deliverMail({ from: 'a', to: 'c@d.example', subject: 's', text: 't' }), /from/, 'no address');
			throws(() => lib.deliverMail({ from: 'a@b.example', to: 'c@d.example', subject: 's', text: 't', headers: { 'message-id': '<x@y>' } }), /Message-ID/, 'a header it writes');
			throws(() => lib.deliverMail({ from: 'a@b.example', to: 'c@d.example', subject: 's', text: 't', headers: { Subject: 'x' } }), /Subject/, 'a header it writes');
			throws(() => lib.deliverMail({ from: 'a@b.example', to: 'c@d.example', subject: 's', text: 't', headers: { 'X-A: b\r\nBcc': 'x' } }), /header name/, 'a bad name');
			eq(calls('arm'), [], 'nothing armed');`,
		"headers reads a message's header block": mail + `
			const m = { raw: rawOf(['To: a@x.example', 'Subject: a long', '\tfolded line', 'to: b@x.example'], 'Subject: not a header') };
			eq(lib.headers(m, 'TO'), ['a@x.example', 'b@x.example'], 'To');
			eq(lib.headers(m, 'subject'), ['a long folded line'], 'Subject unfolded');
			eq(lib.headers({ raw: 1 }, 'to'), [], 'no raw');
			eq(lib.headers({ payload: { headers: [{ name: 'To', value: 'p@x.example' }] }, raw: rawOf(['To: r@x.example']) }, 'to'), ['p@x.example'], 'rendered headers first');`,
		"sentTo and draftsOn pick a thread's messages and drafts": diffOf + mail + `
			const sent = { id: '1', threadId: 't', labelIds: ['SENT'], raw: rawOf(['To: Ann <ann@client.example>']) };
			const elsewhere = { id: '2', threadId: 'u', labelIds: ['SENT'], raw: rawOf(['To: ann@client.example']) };
			const inbox = { id: '3', threadId: 't', labelIds: ['INBOX'], raw: rawOf(['To: ann@client.example']) };
			const other = { id: '4', threadId: 't', labelIds: ['SENT'], raw: rawOf(['To: bob@client.example']) };
			const draft = { id: 'd1', message: { id: '5', threadId: 't' } }, draft2 = { id: 'd2', message: { id: '6', threadId: 'v' } };
			const d = diffOf(entry('state_message', '1', sent), entry('state_message', '2', elsewhere), entry('state_message', '3', inbox), entry('state_message', '4', other, 'modified'), entry('state_draft', 'd1', draft), entry('state_draft', 'd2', draft2));
			const got = lib.sentTo(d, 't', 'ann@client.example');
			eq(got.length === 1 && got[0] === sent, true, 'sentTo');
			const near = (to) => ({ id: to, threadId: 't', labelIds: ['SENT'], raw: rawOf(['To: ' + to]) });
			const d2 = diffOf(...['joann@client.example', 'ann@client.example.evil', '"ann@client.example" <bob@x.example>', 'Bob <bob@x.example>, "Ann, A." <ANN@client.example>'].map((to) => entry('state_message', to, near(to))));
			eq(lib.sentTo(d2, 't', 'Ann@Client.example').map((m) => m.id), ['Bob <bob@x.example>, "Ann, A." <ANN@client.example>'], 'only the address itself, any case');
			eq(lib.sentTo(d, 't', 'Ann <ann@client.example>').map((m) => m.id), ['1'], 'an address with its name');
			for (const to of [undefined, '', 'ann', 'a@x.example, b@x.example']) throws(() => lib.sentTo(d, 't', to), /sentTo: to must be one address/, 'sentTo ' + to);
			eq(lib.draftsOn(d, 't').map((r) => r.id), ['d1'], 'draftsOn one thread');
			eq(lib.draftsOn(d, ['t', 'v']).map((r) => r.id), ['d1', 'd2'], 'draftsOn threads');`,
	})
}

func TestConsoleRequests(t *testing.T) {
	run(t, map[string]string{
		"request expects a 2xx and keeps one jar": `
			answers = [{ status: 200, body: 'ok' }];
			const app = new lib.Console();
			const res = app.request('POST', '/login', { form: { user: 'a b', pass: 'x&y' } });
			eq(res.body, 'ok', 'the answer');
			app.request('GET', '/me', { headers: { Accept: 'text/html' } });
			const [first, second] = calls('request');
			eq([first[0], first[1], first[2]], ['POST', 'http://web.test/login', 'user=a%20b&pass=x%26y'], 'the form request');
			eq(first[3].headers, { 'Content-Type': 'application/x-www-form-urlencoded' }, 'the form header');
			eq([first[3].redirects, first[3].responseType], [0, 'text'], 'no redirect followed');
			eq(first[3].jar === second[3].jar && first[3].jar instanceof CookieJar, true, 'one jar');
			eq(second[3].headers, { Accept: 'text/html' }, 'headers');
			eq(calls('expect').map((e) => [e[0], e[1], e[2], e[3]]), [
				['POST /login status', 'toBeGreaterThanOrEqual', 200, 200], ['POST /login status', 'toBeLessThan', 200, 300],
				['GET /me status', 'toBeGreaterThanOrEqual', 200, 200], ['GET /me status', 'toBeLessThan', 200, 300],
			], 'expects');`,
		"request takes JSON and an expected status": `
			apps = { api: 'http://api.test', web: 'http://web.test' };
			answers = [{ status: 302, headers: { Location: '/next' } }];
			new lib.Console('api').request('PUT', '/x', { json: { a: 1 }, status: 302 });
			const [r] = calls('request');
			eq([r[1], r[2], r[3].headers['Content-Type']], ['http://api.test/x', '{"a":1}', 'application/json'], 'the JSON request');
			eq(calls('expect').map((e) => [e[1], e[2], e[3]]), [['toBe', 302, 302]], 'expects');`,
		"a status outside 2xx fails": `
			answers = [{ status: 500 }];
			throws(() => new lib.Console().request('GET', '/x'), /GET \/x status/, 'request');`,
		"an inherited getter is not a named app": `
			apps = Object.create({ get inherited() { throw new Error('inherited getter ran'); } });
			throws(() => new lib.Console('inherited').request('GET', '/x'), /no app/, 'inherited');
			throws(() => new lib.Console('constructor').request('GET', '/x'), /no app/, 'prototype');`,
		"an app it cannot name": `
			apps = { api: 'http://api.test', web: 'http://web.test' };
			throws(() => new lib.Console().request('GET', '/x'), /api, web/, 'two apps');
			throws(() => new lib.Console('nope').request('GET', '/x'), /nope/, 'no such app');`,
		"requestUntil asks again until it holds": `
			answers = [{ status: 200, body: 'pending' }, { status: 503, body: 'done' }, { status: 200, body: 'done' }];
			const res = new lib.Console().requestUntil('GET', '/job', { tries: 5, intervalMs: 100, until: (r) => r.body === 'done' });
			eq(res.body, 'done', 'the answer that held');
			eq(calls('request').length, 3, 'asks');
			eq(calls('sleep'), [[0.1], [0.1]], 'sleeps');`,
		"requestUntil returns the last answer when tries run out": `
			answers = [{ status: 200, body: 'pending' }];
			const res = new lib.Console().requestUntil('GET', '/job', { tries: 2, until: () => false });
			eq([res.body, calls('request').length], ['pending', 2], 'the last answer');
			throws(() => new lib.Console().requestUntil('GET', '/job', { tries: 1 }), /until/, 'no until');`,
	})
}

// approveConsent opens a fake page whose click plays the requests a consent
// page sends through the route the shortcut set; its promises settle as the
// script returns, so a second script reads what the first one left.
func TestApproveConsentTakesTheCallback(t *testing.T) {
	const page = `
		var got = null, err = null, closed = 0, sent = [], answered = [], buttons = ['nick@example.com'], posted = null, pageURL = 'http://sim.test/auth';
		var playback = (user) => ['http://sim.test/favicon.ico', 'POST http://sim.test/authorize', 'https://app.example/oauth/callback?code=c-' + user + '&state=s1'];
		var arrive = (url) => [url];
		let handler = null;
		const listeners = {};
		const steps = async (list) => {
			for (const step of list) {
				if (typeof step === 'object') { listeners.response(step); continue; }
				const [method, url] = step.includes(' ') ? step.split(' ') : ['GET', step];
				const nav = !url.includes('favicon');
				await handler({ request: () => ({ url: () => url, method: () => method, isNavigationRequest: () => nav }), fulfill: async (o) => { answered.push(['fulfill', url, o.status]); }, abort: async (why) => { answered.push(['abort', url, why]); }, continue: async () => { answered.push(['continue', url]); } });
			}
		};
		const play = async (user) => {
			posted = user;
			await steps(playback(user));
		};
		const page = {
			async route(pattern, fn) { log.push(['route', String(pattern)]); handler = fn; },
			on(event, fn) { listeners[event] = fn; },
			async goto(url) { log.push(['goto', url]); await steps(arrive(url)); },
			url() { return pageURL; },
			locator(sel) {
				if (sel.includes('name="action"')) return { count: async () => 0 };
				if (sel === 'button[name="user"]') return { count: async () => buttons.length };
				const m = /^button\[name="user"\]\[value="(.*)" i\]$/.exec(sel);
				const user = m && m[1].replace(/\\(.)/g, '$1');
				const hit = user !== null && buttons.some((b) => b.toLowerCase() === user.toLowerCase());
				return { count: async () => (hit ? 1 : 0), click: async () => { log.push(['click', sel]); if (!hit) throw new Error('timeout clicking ' + sel); await play(buttons.find((b) => b.toLowerCase() === user.toLowerCase())); } };
			},
			async evaluate(fn, user) { log.push(['evaluate', user]); await play(user); },
			async close() { closed++; },
		};
		const opener = { async newPage() { log.push(['newPage']); return page; } };
		const settle = (p) => p.then((q) => { got = q; }, (e) => { err = e; });
	`
	for name, tc := range map[string]struct{ start, check string }{
		"a button for the user": {
			`settle(lib.approveConsent(opener, 'http://sim.test/o/oauth2/auth?client_id=x&redirect_uri=https%3A%2F%2Fapp.example%2Foauth%2Fcallback&state=s1', 'NICK@example.com'));`,
			`if (err) throw err;
			eq(got, 'code=c-nick@example.com&state=s1', 'the callback query');
			eq(log.map((l) => l[0]), ['newPage', 'route', 'goto', 'click'], 'the order');
			eq(answered, [['continue', 'http://sim.test/o/oauth2/auth?client_id=x&redirect_uri=https%3A%2F%2Fapp.example%2Foauth%2Fcallback&state=s1'], ['abort', 'http://sim.test/favicon.ico', 'blockedbyclient'], ['continue', 'http://sim.test/authorize'], ['fulfill', 'https://app.example/oauth/callback?code=c-nick@example.com&state=s1', 200]], 'what the route answered');
			eq(closed, 1, 'its page closed');`,
		},
		"a label no button shows": {
			`settle(lib.approveConsent(opener, 'http://sim.test/auth?redirect_uri=https%3A%2F%2Fapp.example%2Foauth%2Fcallback', 'nick'));`,
			`if (err) throw err;
			eq([got, posted], ['code=c-nick&state=s1', 'nick'], 'the form posted the label');
			eq(log.map((l) => l[0]), ['newPage', 'route', 'goto', 'evaluate'], 'the order');`,
		},
		"a redirect_uri of any form": {
			`const cases = [
				['https%3A%2F%2FAPP.example%3A443%2Foauth%2Fcallback', 'https://app.example/oauth/callback?code=1'],
				['https%3A%2F%2Fapp.example%2Foauth%2Fcallback%3Ftenant%3Da', 'https://app.example/oauth/callback?code=1&state=s1&tenant=a'],
				['https%3A%2F%2Fapp.example', 'https://app.example/?code=1'],
				['http%3A%2F%2Fapp.example%3A80%2Fcb%23top', 'http://app.example/cb?code=1'],
				['http%3A%2F%2Fapp.example%3A8080%2Fa%2520b', 'http://app.example:8080/a%20b?code=1'],
			];
			var results = [];
			(async () => {
				for (const [uri, url] of cases) {
					playback = () => ['https://app.example/oauth/callbackX?code=0', 'http://app.example:81/cb?code=0', url];
					try {
						results.push(await lib.approveConsent(opener, 'http://sim.test/auth?redirect_uri=' + uri, 'nick@example.com'));
					} catch (e) {
						results.push(String(e));
					}
				}
			})();`,
			`eq(results, ['code=1', 'code=1&state=s1&tenant=a', 'code=1', 'code=1', 'code=1'], 'each callback found');`,
		},
		"a callback the journey names": {
			`playback = () => ['https://app.example/cb?x=1', 'https://app.example/done?code=9'];
			settle(lib.approveConsent(opener, 'http://sim.test/auth?client_id=x', 'nick@example.com', { callback: 'https://app.example/done' }));`,
			`if (err) throw err;
			eq(got, 'code=9', 'the callback query');
			eq(answered[1], ['continue', 'https://app.example/cb?x=1'], 'another URL goes on');`,
		},
		"a loose callback pattern": {
			`const auth = 'http://sim.test/authorize?client_id=c&redirect_uri=https%3A%2F%2Fapp.example%2Foauth%2Fcallback&state=s1';
			playback = (user) => ['POST ' + auth, 'https://app.example/oauth/callback?code=c-' + user + '&state=s1'];
			settle(lib.approveConsent(opener, auth, 'nick@example.com', { callback: /callback/ }));`,
			`if (err) throw err;
			eq(got, 'code=c-nick@example.com&state=s1', 'the callback query');
			eq(answered.slice(0, 2).map((a) => a[0]), ['continue', 'continue'], 'the authorize page and its form go on');`,
		},
		"an authorize URL that sends the browser straight back": {
			`arrive = (url) => [url, 'https://app.example/cb?error=unsupported_response_type&state=s1'];
			settle(lib.approveConsent(opener, 'http://sim.test/auth?redirect_uri=https%3A%2F%2Fapp.example%2Fcb&state=s1', 'nick@example.com'));`,
			`if (err) throw err;
			eq(got, 'error=unsupported_response_type&state=s1', 'the query it was sent back with');
			eq(log.map((l) => l[0]), ['newPage', 'route', 'goto'], 'nothing chosen');
			eq(closed, 1, 'its page closed');`,
		},
		"a page that is no consent page": {
			`buttons = [];
			pageURL = 'https://app.example/login';
			settle(lib.approveConsent(opener, 'http://sim.test/auth?redirect_uri=https%3A%2F%2Fapp.example%2Fcb', 'nick@example.com'));`,
			`eq(String(err && err.message), 'approveConsent: https://app.example/login offers no user to choose; it is no consent page', 'refused');
			eq(log.map((l) => l[0]), ['newPage', 'route', 'goto'], 'nothing chosen');
			eq(closed, 1, 'its page closed');`,
		},
		"a page that goes elsewhere": {
			`playback = () => ['POST http://sim.test/authorize', { status: () => 400, url: () => 'http://sim.test/authorize', request: () => ({ isNavigationRequest: () => true, method: () => 'POST' }) }];
			settle(lib.approveConsent(opener, 'http://sim.test/auth?redirect_uri=https%3A%2F%2Fapp.example%2Fcb', 'nick@example.com'));`,
			`eq(/sent the browser to http:\/\/sim\.test\/authorize \(400\)/.test(String(err && err.message)), true, 'refused: ' + err);
			eq(closed, 1, 'its page closed');`,
		},
		"a click that fails": {
			`buttons = ['ann@example.com'];
			page.evaluate = async () => { throw new Error('the page has no form'); };
			settle(lib.approveConsent(opener, 'http://sim.test/auth?redirect_uri=https%3A%2F%2Fapp.example%2Fcb', 'nick@example.com'));`,
			`eq(String(err && err.message), 'the page has no form', 'the error');
			eq(closed, 1, 'its page closed');`,
		},
		"a context of its own from the body's context or the browser": {
			`var contextClosed = 0;
			const both = { async newContext() { log.push(['newContext']); return { newPage: opener.newPage, async close() { contextClosed++; } }; }, async newPage() { throw new Error('not this one'); } };
			settle(lib.approveConsent(both, 'http://sim.test/auth?redirect_uri=https%3A%2F%2Fapp.example%2Foauth%2Fcallback', 'nick@example.com'));`,
			`if (err) throw err;
			eq(got, 'code=c-nick@example.com&state=s1', 'the callback query');
			eq(log.map((l) => l[0]).slice(0, 2), ['newContext', 'newPage'], 'a context, then its page');
			eq([closed, contextClosed], [1, 1], 'its page and context closed');`,
		},
		"no redirect_uri": {
			`settle(lib.approveConsent(opener, 'http://sim.test/auth?client_id=x', 'u'));`,
			`eq(/redirect_uri/.test(String(err && err.message)), true, 'refused: ' + err);
			eq(log.length, 0, 'no page opened');`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			rt := load(t)
			if _, err := rt.RunString(page + tc.start); err != nil {
				t.Fatal(err)
			}
			if _, err := rt.RunString("(() => {" + tc.check + "\n})()"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestShortcutsJSCompiles(t *testing.T) {
	m, err := jsmodule.Compile(sourceName, source)
	if err != nil {
		t.Fatalf("shortcuts.js does not compile as k6/x/rystic/shortcuts: %v", err)
	}
	if got, want := strings.Join(m.Imports(), ","), "k6,k6/encoding,k6/http,k6/x/rystic,k6/x/rystic/tree"; got != want {
		t.Errorf("shortcuts.js imports %v, want %s", got, want)
	}
}

// deliverMail with attachments writes multipart/mixed: the text part as a mail
// without them has it, then each attachment base64 in 76-column lines, under a
// boundary no part holds; it returns each attachment's ids as Gmail filed them.
func TestDeliverMailWritesItsAttachments(t *testing.T) {
	type part struct {
		head map[string]string
		body string
	}
	pdf := make([]byte, 100)
	for i := range pdf {
		pdf[i] = byte(i * 7)
	}
	for name, tc := range map[string]struct {
		random, attachments string
		want                []part
	}{
		"a file and an inline image": {
			random:      "Math.random",
			attachments: `[{ name: 'quote.pdf', type: 'application/pdf', data: new Uint8Array([...Array(100).keys()].map((i) => (i * 7) & 255)).buffer }, { name: 'Ann’s logo.png', type: 'image/png', data: 'x'.repeat(80), disposition: 'inline', id: '<logo@client.example>' }, { name: 'empty.txt', type: 'text/plain', data: '' }]`,
			want: []part{
				{map[string]string{"Content-Type": `application/pdf; name="quote.pdf"`, "Content-Disposition": `attachment; filename="quote.pdf"`, "Content-Transfer-Encoding": "base64"}, string(pdf)},
				{map[string]string{"Content-Type": `image/png; name="Ann’s logo.png"`, "Content-Disposition": `inline; filename="Ann’s logo.png"`, "Content-Id": "<logo@client.example>", "Content-Transfer-Encoding": "base64"}, strings.Repeat("x", 80)},
				{map[string]string{"Content-Type": `text/plain; name="empty.txt"`, "Content-Disposition": `attachment; filename="empty.txt"`, "Content-Transfer-Encoding": "base64"}, ""},
			},
		},
		"a name holding the boundary first drawn": {
			random:      "() => 0",
			attachments: `[{ name: 'rystic-00000000000000000000000000000000.txt', type: 'text/plain', data: 'a' }]`,
			want: []part{
				{map[string]string{"Content-Type": `text/plain; name="rystic-00000000000000000000000000000000.txt"`, "Content-Disposition": `attachment; filename="rystic-00000000000000000000000000000000.txt"`, "Content-Transfer-Encoding": "base64"}, "a"},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			rt := load(t)
			v, err := rt.RunString(filed + `
				Math.random = ` + tc.random + `;
				const attachments = ` + tc.attachments + `;
				payloadOf = (raw) => gmailPayload(raw, [{ partId: '0', mimeType: 'text/plain', filename: '', body: { size: 9 } }, ...attachments.map((a, i) => ({ partId: String(i + 1), mimeType: a.type, filename: a.name, body: { attachmentId: 'att' + i, size: 1 } }))]);
				const got = lib.deliverMail({ from: 'Ann <ann@client.example>', to: 'nick@example.com', subject: 'Quote', text: 'Hi\nthere', attachments });
				eq(got.attachments, attachments.map((a, i) => ({ name: a.name, partId: String(i + 1), attachmentId: 'att' + i })), 'the ids Gmail filed');
				eq(calls('off'), [['gmail', 'inject']], 'the inject turned off');
				fakeEncoding.b64decode(injected().call.body.raw, 'rawurl', 's');`)
			if err != nil {
				t.Fatal(err)
			}
			msg, err := netmail.ReadMessage(strings.NewReader(v.String()))
			if err != nil {
				t.Fatal(err)
			}
			media, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
			if err != nil || media != "multipart/mixed" || params["boundary"] == "" || msg.Header.Get("Content-Transfer-Encoding") != "" || msg.Header.Get("MIME-Version") != "1.0" {
				t.Fatalf("head = %v (%v), want multipart/mixed with a boundary, MIME-Version 1.0 and no transfer encoding", msg.Header, err)
			}
			raw := v.String()
			if n := strings.Count(raw, params["boundary"]); n != len(tc.want)+3 {
				t.Errorf("the boundary %q shows %d times, want only in the head and its %d delimiters", params["boundary"], n, len(tc.want)+2)
			}
			r := multipart.NewReader(msg.Body, params["boundary"])
			text := part{map[string]string{"Content-Type": "text/plain; charset=utf-8", "Content-Transfer-Encoding": "base64"}, "Hi\r\nthere"}
			for i, want := range append([]part{text}, tc.want...) {
				p, err := r.NextRawPart()
				if err != nil {
					t.Fatalf("part %d: %v", i, err)
				}
				got := map[string]string{}
				for k := range p.Header {
					got[k] = p.Header.Get(k)
				}
				if !maps.Equal(got, want.head) {
					t.Errorf("part %d's head = %v, want %v", i, got, want.head)
				}
				b, _ := io.ReadAll(p)
				lines := strings.Split(strings.TrimSuffix(string(b), "\r\n"), "\r\n")
				for j, l := range lines {
					if len(l) > 76 || (j < len(lines)-1 && len(l) != 76) {
						t.Errorf("part %d's line %d is %d columns, want 76 but the last", i, j, len(l))
					}
				}
				body, err := base64.StdEncoding.DecodeString(strings.Join(lines, ""))
				if err != nil || string(body) != want.body {
					t.Errorf("part %d's body = %q (%v), want %q", i, body, err, want.body)
				}
			}
			if _, err := r.NextRawPart(); err != io.EOF {
				t.Errorf("past the last part: %v, want the closing boundary", err)
			}
		})
	}
}

func TestActorShortcuts(t *testing.T) {
	run(t, map[string]string{
		"session checkout portal inbox": `
			eq(lib.session('clerk', 'alice@example.com'), 'tok_alice@example.com', 'session token');
			eq(lib.session('clerk', 'bob@example.com', { signUp: true, emailedCode: true, realLifetime: true }), 'tok_bob@example.com', 'session with options');
			eq(lib.checkout('stripe', 'cs_test_1', 'alice@example.com'), 'http://app.test/success?ref=cs_test_1', 'checkout redirect');
			eq(lib.portal('stripe', 'http://billing.stripe.com/p/1', 'cancel'), 'http://app.test/billing?action=cancel', 'portal redirect');
			eq(lib.inbox('resend', 'alice@example.com'), [{ id: 'em_1', to: ['alice@example.com'], subject: 'Welcome' }], 'inbox messages');
			eq(calls('session'), [
				['clerk', 'alice@example.com', undefined],
				['clerk', 'bob@example.com', { signUp: true, emailedCode: true, realLifetime: true }],
			], 'session calls');
			eq(calls('checkout'), [['stripe', 'cs_test_1', 'alice@example.com']], 'checkout calls');
			eq(calls('portal'), [['stripe', 'http://billing.stripe.com/p/1', 'cancel']], 'portal calls');
			eq(calls('inbox'), [['resend', 'alice@example.com']], 'inbox calls');`,
		"argument validation": `
			throws(() => lib.session('', 'alice@example.com'), /session: simulator/);
			throws(() => lib.session('clerk', ''), /session: user/);
			throws(() => lib.session('clerk', 'alice@example.com', { code: '424242', emailedCode: true }), /not both/);
			throws(() => lib.session('clerk', 'alice@example.com', { unknown: true }), /not unknown/);
			throws(() => lib.checkout('stripe', '', 'a@b.com'), /checkout: session/);
			throws(() => lib.checkout('stripe', 'cs_1', ''), /checkout: email/);
			throws(() => lib.portal('stripe', '', 'cancel'), /portal: portalUrl/);
			throws(() => lib.portal('stripe', 'http://x', ''), /portal: action/);
			throws(() => lib.inbox('', 'a@b.com'), /inbox: simulator/);
			throws(() => lib.inbox('resend', ''), /inbox: address/);`,
	})
}
