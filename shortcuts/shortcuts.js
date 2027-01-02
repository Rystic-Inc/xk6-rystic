// shortcuts.js is k6/x/rystic/shortcuts, which k6-rystic serves itself: one
// named call for each thing journeys do again and again, so a journey arms a
// fault, scripts a model, delivers a mail or reads its records without
// knowing a control's name or payload:
//
//   import { fail, clear, Console } from 'k6/x/rystic/shortcuts';
//
// Each shortcut is a k6/x/rystic verb or a k6 call. It throws on an argument
// it cannot send before it calls anything, and reads nothing the journey
// could not read itself, so what it returns counts as the read it came from.
import { sleep } from 'k6';
import encoding from 'k6/encoding';
import http from 'k6/http';
import rystic from 'k6/x/rystic';
import { expect } from 'k6/x/rystic/tree';

const show = (v) => (v === undefined ? 'undefined' : JSON.stringify(v));

function need(value, what) {
  if (typeof value !== 'string' || value === '') throw new TypeError(`${what} must be a non-empty string, got ${show(value)}`);
}

// takes refuses options that are not an object of the keys a shortcut names.
function takes(what, options, keys) {
  if (options === null || typeof options !== 'object' || Array.isArray(options)) throw new TypeError(`${what}: options must be an object, got ${show(options)}`);
  for (const k of Object.keys(options)) {
    if (!keys.includes(k)) throw new TypeError(`${what}: takes ${keys.join(', ')}, not ${k}`);
  }
}

// fields is a copy of a headers option, which must be an object of strings.
function fields(what, map) {
  if (map === undefined) return {};
  if (map === null || typeof map !== 'object' || Array.isArray(map) || Object.values(map).some((v) => typeof v !== 'string')) throw new TypeError(`${what}: headers must be an object of strings, got ${show(map)}`);
  return { ...map };
}

// strings is a header object, each name once in any case and none of the
// names `refused` lists, which another option or the server sets.
function strings(what, map, refused = []) {
  fields(what, map);
  if (map === undefined) return {};
  const seen = new Set();
  for (const name of Object.keys(map)) {
    if (seen.has(name.toLowerCase())) throw new TypeError(`${what}: headers name ${name} twice`);
    seen.add(name.toLowerCase());
    const no = refused.find((r) => r[0].toLowerCase() === name.toLowerCase());
    if (no) throw new TypeError(`${what}: headers cannot set ${no[0]}: ${no[1]}`);
  }
  return { ...map };
}

const isWhole = (n, from) => Number.isInteger(n) && n >= from;

// holds is an until's answer, which must be true or false: a promise or a
// string reads as true whatever it decided.
function holds(what, answer) {
  if (typeof answer !== 'boolean') throw new TypeError(`${what}: until answered ${show(answer)}, not true or false`);
  return answer;
}

// Faults. Each arms the simulator's `fail` control on one endpoint: a route
// as `METHOD /path` (the real API's path or GET /_rystic/routes' template),
// a pattern `METHOD /prefix/*`, or `*`. `onCalls`, `rate`, `duration` and
// `until` say which calls and how long; arming an endpoint again replaces
// its fault, and `clear` turns them off.
const WHEN = { onCalls: 'on_calls', rate: 'rate', duration: 'duration', until: 'until' };
const BODY = ['status', 'json', 'html', 'text', 'headers'];

function when(options) {
  const out = {};
  for (const [k, key] of Object.entries(WHEN)) if (options[k] !== undefined) out[key] = options[k];
  return out;
}

// refusal is the answer a refused call gets: a status, a body as JSON, HTML
// or text, and headers, which the arm judges as the runtime writes them.
function refusal(what, options, status) {
  if (!isWhole(status, 100) || status > 599) throw new TypeError(`${what}: status must be an HTTP status, got ${show(status)}`);
  const bodies = ['json', 'html', 'text'].filter((k) => options[k] !== undefined);
  if (bodies.length > 1) throw new TypeError(`${what}: takes one of json, html and text, not ${bodies.join(' and ')}`);
  const out = { status };
  if (options.json !== undefined) out.body = options.json;
  for (const [k, type] of [['html', 'text/html'], ['text', 'text/plain']]) {
    if (options[k] === undefined) continue;
    if (typeof options[k] !== 'string') throw new TypeError(`${what}: ${k} must be a string, got ${show(options[k])}`);
    out.body_text = options[k];
    out.content_type = `${type}; charset=utf-8`;
  }
  const headers = fields(what, options.headers);
  if (Object.keys(headers).length > 0) out.headers = headers;
  return out;
}

function armFail(what, simulator, endpoint, value) {
  need(simulator, `${what}: simulator`);
  need(endpoint, `${what}: endpoint`);
  rystic.arm(simulator, 'fail', { endpoint, ...value });
}

/** Refuses each call to `endpoint` with `status` and a `json`, `html` or `text` body. */
export function fail(simulator, endpoint, options) {
  takes('fail', options, [...BODY, ...Object.keys(WHEN)]);
  if (options.status === undefined) throw new TypeError('fail: needs status, the answer a refused call gets');
  armFail('fail', simulator, endpoint, { ...when(options), refusal: refusal('fail', options, options.status) });
}

/**
 * Refuses each call to `endpoint` as the service refuses a call over its
 * rate limit, with the refusal the simulator declares for it. A `status`
 * (429 when left out), body, `headers` or `retryAfter` (seconds) gives the
 * refusal instead, as a simulator that declares none needs.
 */
export function rateLimit(simulator, endpoint, options = {}) {
  takes('rateLimit', options, [...BODY, 'retryAfter', ...Object.keys(WHEN)]);
  const value = when(options);
  if ([...BODY, 'retryAfter'].some((k) => options[k] !== undefined)) {
    const headers = fields('rateLimit', options.headers);
    if (options.retryAfter !== undefined) {
      if (!isWhole(options.retryAfter, 0)) throw new TypeError(`rateLimit: retryAfter must be whole seconds, got ${show(options.retryAfter)}`);
      if (Object.keys(headers).some((k) => k.toLowerCase() === 'retry-after')) throw new TypeError('rateLimit: names Retry-After twice, as retryAfter and in headers');
      headers['Retry-After'] = String(options.retryAfter);
    }
    value.refusal = refusal('rateLimit', { ...options, headers }, options.status ?? 429);
  }
  armFail('rateLimit', simulator, endpoint, value);
}

function hang(what, simulator, endpoint, options, extra) {
  takes(what, options, ['afterHandler', ...Object.keys(WHEN)]);
  const value = { ...when(options), mode: 'hang', ...extra };
  if (options.afterHandler) value.phase = 'after_handler';
  armFail(what, simulator, endpoint, value);
}

/**
 * Holds each call to `endpoint` for `ms` milliseconds, then drops it
 * unanswered. With `afterHandler` the simulator first carries the call out,
 * so its effect lands and its answer never does.
 */
export function stall(simulator, endpoint, ms, options = {}) {
  if (!isWhole(ms, 1)) throw new TypeError(`stall: ms must be whole milliseconds from 1, got ${show(ms)}`);
  hang('stall', simulator, endpoint, options, { hang_ms: ms });
}

/**
 * Holds each call to `endpoint` unanswered until the caller gives up or
 * `clear` turns it off. With `afterHandler` the simulator first carries the
 * call out, so its effect lands and its answer never does.
 */
export function timeOut(simulator, endpoint, options = {}) {
  hang('timeOut', simulator, endpoint, options, {});
}

/**
 * Refuses each call to `endpoint` as a token without the scope it needs:
 * 403 (or `status`) with RFC 6750's `WWW-Authenticate: Bearer
 * error="insufficient_scope"`, naming `scope` when given, and the body given.
 */
export function refuseScope(simulator, endpoint, options = {}) {
  takes('refuseScope', options, [...BODY, 'scope', ...Object.keys(WHEN)]);
  const headers = fields('refuseScope', options.headers);
  if (!Object.keys(headers).some((k) => k.toLowerCase() === 'www-authenticate')) {
    let challenge = 'Bearer error="insufficient_scope"';
    if (options.scope !== undefined) {
      if (typeof options.scope !== 'string' || !/^[\x21\x23-\x5b\x5d-\x7e ]+$/.test(options.scope)) throw new TypeError(`refuseScope: scope must be scope tokens with no quote or backslash, got ${show(options.scope)}`);
      challenge += `, scope="${options.scope}"`;
    }
    headers['WWW-Authenticate'] = challenge;
  }
  const value = { ...when(options), refusal: refusal('refuseScope', { ...options, headers }, options.status ?? 403) };
  armFail('refuseScope', simulator, endpoint, value);
}

/** Refuses each call to `endpoint` as a caller without permission: 403 (or `status`) with the body given. */
export function refusePermission(simulator, endpoint, options = {}) {
  takes('refusePermission', options, [...BODY, ...Object.keys(WHEN)]);
  armFail('refusePermission', simulator, endpoint, { ...when(options), refusal: refusal('refusePermission', options, options.status ?? 403) });
}

// STEP is each answer a sequence step gives, one per step.
const STEP = ['status', 'stall', 'timeOut', 'malformed', 'rateLimit'];

// step is one sequence step's body: the calls it takes and its answer.
function step(what, s) {
  takes(what, s, ['onCalls', ...STEP, 'json', 'html', 'text', 'headers', 'afterHandler']);
  if (!Array.isArray(s.onCalls) || s.onCalls.length === 0 || !s.onCalls.every((n) => isWhole(n, 1))) throw new TypeError(`${what}: onCalls must list call numbers from 1, got ${show(s.onCalls)}`);
  const given = STEP.filter((k) => s[k] !== undefined && s[k] !== false);
  if (given.length !== 1) throw new TypeError(`${what}: takes one of ${STEP.join(', ')}, got ${given.length === 0 ? 'none' : given.join(' and ')}`);
  if (given[0] !== 'status' && given[0] !== 'rateLimit' && ['json', 'html', 'text', 'headers'].some((k) => s[k] !== undefined)) throw new TypeError(`${what}: a body or headers go with status or rateLimit, not ${given[0]}`);
  const out = { on_calls: s.onCalls };
  switch (given[0]) {
    case 'status':
      out.refusal = refusal(what, s, s.status);
      break;
    case 'rateLimit':
      if (['json', 'html', 'text', 'headers'].some((k) => s[k] !== undefined)) out.refusal = refusal(what, s, 429);
      break;
    case 'stall':
      if (!isWhole(s.stall, 1)) throw new TypeError(`${what}: stall must be whole milliseconds from 1, got ${show(s.stall)}`);
      out.mode = 'hang';
      out.hang_ms = s.stall;
      break;
    case 'timeOut':
      out.mode = 'hang';
      break;
    default:
      out.mode = 'malformed';
  }
  if (s.afterHandler) out.phase = 'after_handler';
  return out;
}

/**
 * Arms one answer per call number on `endpoint`, before the run: each step
 * names its `onCalls` and one answer (`status` with a body, `stall` ms,
 * `timeOut`, `malformed` or `rateLimit`), counted from the arm, and every
 * call no step names passes. `duration` or `until` ends it.
 */
export function failSequence(simulator, endpoint, steps, options = {}) {
  takes('failSequence', options, ['duration', 'until']);
  if (!Array.isArray(steps) || steps.length === 0) throw new TypeError(`failSequence: steps must list at least one step, got ${show(steps)}`);
  const sequence = steps.map((s, i) => step(`failSequence: step ${i + 1}`, s));
  armFail('failSequence', simulator, endpoint, { ...when(options), sequence });
}

// offArmed turns `control` off on each simulator that has it armed.
function offArmed(simulator, control) {
  const done = new Set();
  for (const c of rystic.armed(simulator)) {
    if (c.control !== control || done.has(c.simulator)) continue;
    done.add(c.simulator);
    rystic.off(c.simulator, control);
  }
}

/** Turns off every fault the fault shortcuts armed, on `simulator` or, with none, on every simulator. */
export function clear(simulator = '') {
  offArmed(simulator, 'fail');
}

/**
 * Queues a model simulator's next turns, replacing its script. A turn says
 * `text`, calls `tool` with `input`, or gives its `content` blocks, and
 * answers only a request `when` matches (`model`, `system`, `message`);
 * `unmatched` says what a request no turn matches gets. `disarm` turns the
 * script off before the branch ends.
 */
export function script(simulator, turns, options = {}) {
  need(simulator, 'script: simulator');
  if (!Array.isArray(turns) || turns.length === 0) throw new TypeError(`script: turns must be a non-empty list, got ${show(turns)}`);
  takes('script', options, ['unmatched']);
  const replies = turns.map((turn, i) => {
    const what = `script: turn ${i}`;
    takes(what, turn, ['when', 'text', 'tool', 'input', 'id', 'content', 'stopReason']);
    const content = turn.content === undefined ? [] : [...turn.content];
    if (turn.text !== undefined) content.push({ type: 'text', text: turn.text });
    if (turn.tool !== undefined) content.push({ type: 'tool_use', name: turn.tool, input: turn.input ?? {}, ...(turn.id === undefined ? {} : { id: turn.id }) });
    if (content.length === 0) throw new TypeError(`${what} says nothing: give it text, tool or content`);
    const reply = { content };
    const match = Object.entries(turn.when ?? {}).filter(([, v]) => v !== undefined && v !== '');
    if (match.length > 0) reply.when = Object.fromEntries(match);
    if (turn.stopReason !== undefined) reply.stop_reason = turn.stopReason;
    return reply;
  });
  rystic.arm(simulator, 'replies', { replies, ...(options.unmatched === undefined ? {} : { unmatched: options.unmatched }) });
}

/** Turns off the scripted turns on `simulator` or, with none, on every simulator. */
export function disarm(simulator = '') {
  offArmed(simulator, 'replies');
}

/**
 * Lays a seed on a simulator over the state it has: the JSON text a
 * journey's `seed/<simulator>.json` holds, as k6's open() reads it, or
 * its object.
 */
export function laySeed(simulator, seed) {
  need(simulator, 'laySeed: simulator');
  const doc = typeof seed === 'string' ? JSON.parse(seed) : seed;
  if (doc === null || typeof doc !== 'object' || Array.isArray(doc)) throw new TypeError(`laySeed: a seed is a JSON object, got ${show(doc)}`);
  rystic.arm(simulator, 'seed', doc);
}

// INTERVAL_MS is the pause between the reads of a shortcut that waits.
const INTERVAL_MS = 500;

// every reads until `done` holds of a read or `tries` reads are done,
// `intervalMs` apart, and returns the last read; with no tries, the branch's
// deadline ends it.
function every(intervalMs, tries, read, done) {
  for (let i = 1; ; i++) {
    const v = read();
    if (done(v) || i === tries) return v;
    sleep(intervalMs / 1000);
  }
}

function wait(what, options, keys) {
  takes(what, options, ['tries', 'intervalMs', 'until', ...keys]);
  const { tries, intervalMs = INTERVAL_MS, until } = options;
  if (!isWhole(tries, 1)) throw new TypeError(`${what}: tries must be a whole number from 1, got ${show(tries)}`);
  if (!isWhole(intervalMs, 0)) throw new TypeError(`${what}: intervalMs must be whole milliseconds, got ${show(intervalMs)}`);
  if (typeof until !== 'function') throw new TypeError(`${what}: needs until, a function that says the read holds`);
  return { tries, intervalMs, until };
}

/**
 * Reads the simulator's diff since the mark `since` (`branch`, which the
 * runner sets as each branch begins, by default) until `until` holds or
 * `tries` reads, `intervalMs` (500) apart, are done, and returns the last
 * read, so the expects after it judge what the simulator holds.
 */
export function recordsUntil(simulator, options) {
  const w = wait('recordsUntil', options, ['since']);
  const since = options.since ?? 'branch';
  return every(w.intervalMs, w.tries, () => rystic.diff(simulator, since), (d) => holds('recordsUntil', w.until(d)));
}

const ownerOf = (e) => ('owner' in e ? e.owner : null);

function entries(diff, family, owner) {
  return [...diff.added, ...diff.modified].filter((e) => e.family === family && (owner === undefined || ownerOf(e) === owner));
}

/** The records of `family` a diff added or changed, of `owner` (null for none) or of every owner, as the diff left them. */
export function changed(diff, family, owner) {
  return entries(diff, family, owner).filter((e) => e.after).map((e) => e.after);
}

/**
 * The record of `family` with `key` as the diff left it, or undefined when
 * the diff did not add or change it. A family whose records each owner
 * keys alike (a mailbox's settings) needs `owner`, null for the record no
 * owner holds; without it, a key two owners changed throws.
 */
export function record(diff, family, key, owner) {
  const hits = entries(diff, family, owner).filter((e) => e.key === key);
  const owners = [...new Set(hits.map(ownerOf))].sort((a, b) => (a === null) - (b === null) || String(a).localeCompare(String(b)));
  if (owners.length > 1) throw new Error(`record: ${owners.map((o) => (o === null ? 'no owner' : show(o))).join(' and ')} each changed a ${family} ${key}; name the owner, or null for none`);
  return hits[0]?.after;
}

// GMAIL is the Gmail simulator's own names, which the mail shortcuts use.
const GMAIL = { simulator: 'gmail', insert: '/gmail/v1/users/me/messages', inbox: ['INBOX', 'UNREAD'], message: 'state_message', draft: 'state_draft', sent: 'SENT' };

function hex(bytes) {
  let out = '';
  for (let i = 0; i < bytes * 2; i++) out += '0123456789abcdef'[Math.floor(Math.random() * 16)];
  return out;
}

// MAIL_HEADERS are the header lines deliverMail writes itself.
const MAIL_HEADERS = ['From', 'To', 'Cc', 'Subject', 'Message-ID', 'MIME-Version', 'Content-Type', 'Content-Transfer-Encoding'];

// MIME_TYPE is a type/subtype of RFC 2045's tokens, with no parameters.
const MIME_TYPE = /^[!#$%&'*+.^_`|~0-9A-Za-z-]+\/[!#$%&'*+.^_`|~0-9A-Za-z-]+$/;

// base64Lines is data's base64 in lines of 76 columns, RFC 2045's longest.
const base64Lines = (data) => encoding.b64encode(data, 'std').match(/.{1,76}/g) ?? [];

// wellFormed says a string holds no unpaired surrogate, which UTF-8 cannot
// carry and a reader gets back as U+FFFD.
function wellFormed(text) {
  try {
    encodeURIComponent(text);
    return true;
  } catch (e) {
    return false;
  }
}

// attached is each attachment's name and MIME part lines: its type with the
// name, its disposition with the filename, its Content-ID when inline, then
// its bytes in base64. A name is one line a reader takes back as written: no
// quote, backslash, control character or RFC 2047 encoded word.
function attached(list) {
  if (list === undefined) return [];
  if (!Array.isArray(list)) throw new TypeError(`deliverMail: attachments must be a list, got ${show(list)}`);
  return list.map((a, i) => {
    const what = `deliverMail: attachment ${i + 1}`;
    takes(what, a, ['name', 'type', 'data', 'disposition', 'id']);
    if (typeof a.name !== 'string' || !/^[^"\\\x00-\x1f\x7f]+$/.test(a.name) || /=\?.*\?=/.test(a.name) || !wellFormed(a.name)) throw new TypeError(`${what}'s name must be one line of text with no ", \\ or =?…?= encoded word, got ${show(a.name)}`);
    if (typeof a.type !== 'string' || !MIME_TYPE.test(a.type)) throw new TypeError(`${what}'s type must be a MIME type such as application/pdf, got ${show(a.type)}`);
    if (/^multipart\//i.test(a.type)) throw new TypeError(`${what}'s type cannot be multipart, which has no base64 body, got ${show(a.type)}`);
    if (typeof a.data !== 'string' && !(a.data instanceof ArrayBuffer)) throw new TypeError(`${what}'s data must be a string or an ArrayBuffer, got ${show(a.data)}`);
    const disposition = a.disposition === undefined ? 'attachment' : a.disposition;
    if (disposition !== 'attachment' && disposition !== 'inline') throw new TypeError(`${what}'s disposition must be attachment or inline, got ${show(a.disposition)}`);
    if (a.id !== undefined && disposition !== 'inline') throw new TypeError(`${what}'s id is a Content-ID for an inline part; give it disposition inline`);
    if (a.id !== undefined && (typeof a.id !== 'string' || !/^<[\x21-\x3b\x3d\x3f-\x7e]+@[\x21-\x3b\x3d\x3f-\x7e]+>$/.test(a.id) || a.id.split('@').length !== 2)) throw new TypeError(`${what}'s id must be a Content-ID such as <logo@example.com>, got ${show(a.id)}`);
    const head = [`Content-Type: ${a.type}; name="${a.name}"`, `Content-Disposition: ${disposition}; filename="${a.name}"`, ...(a.id === undefined ? [] : [`Content-ID: ${a.id}`])];
    return { name: a.name, lines: [...head, 'Content-Transfer-Encoding: base64', '', ...base64Lines(a.data)] };
  });
}

// multipart is the Content-Type line and body of a multipart/mixed holding
// parts, under a boundary none of them holds. (RFC 2046)
function multipart(parts) {
  const drawn = hex(16);
  let boundary = `rystic-${drawn}`;
  for (let n = 1; parts.some((p) => p.some((line) => line.includes(boundary))); n++) boundary = `rystic-${drawn}-${n}`;
  // An empty body keeps a line, so the delimiter has its own CRLF.
  const body = parts.flatMap((p) => [`--${boundary}`, ...p, ...(p[p.length - 1] === '' ? [''] : [])]);
  return [`Content-Type: multipart/mixed; boundary="${boundary}"`, '', ...body, `--${boundary}--`];
}

// filedAs is each attachment's partId and attachmentId as the filed
// message's payload names them: its parts after the text, in order.
function filedAs(simulator, found, files) {
  if (files.length === 0) return [];
  if (found.payload === undefined || found.payload === null) throw new Error(`deliverMail: ${simulator} shows no payload for the message it filed, so it names no attachment ids; a newer Gmail simulator shows it`);
  return files.map((f, i) => {
    const part = Array.isArray(found.payload.parts) ? found.payload.parts[i + 1] : undefined;
    const ids = part?.filename === f.name && typeof part.partId === 'string' && part.partId !== '' && typeof part.body?.attachmentId === 'string' && part.body.attachmentId !== '';
    if (!ids) throw new Error(`deliverMail: ${simulator} filed attachment ${i + 1} (${f.name}) as ${show(part)}, not a part of that name with a partId and an attachmentId`);
    return { name: f.name, partId: part.partId, attachmentId: part.body.attachmentId };
  });
}

/**
 * Delivers a mail from outside to a Gmail mailbox, as messages.insert files
 * it (INBOX and UNREAD unless `labels`), and returns its `id`, `threadId`,
 * `messageId` and each attachment's `partId` and `attachmentId` once the
 * simulator holds it, or throws the status of a refused insert. `user` names
 * the caller; `threadId` and `headers` (In-Reply-To) thread it. The inject
 * control carries the insert: a schedule a journey armed is refused, one
 * loaded at boot is replaced and named once the insert is off.
 */
export function deliverMail(mail) {
  takes('deliverMail', mail, ['from', 'to', 'cc', 'subject', 'text', 'attachments', 'user', 'headers', 'threadId', 'labels', 'simulator']);
  const simulator = mail.simulator ?? GMAIL.simulator;
  const domain = /@([^\s@<>]+)>?\s*$/.exec(typeof mail.from === 'string' ? mail.from : '');
  if (domain === null) throw new TypeError(`deliverMail: from must be an address, got ${show(mail.from)}`);
  const extra = strings('deliverMail', mail.headers, MAIL_HEADERS.map((h) => [h, 'deliverMail writes it']));
  for (const name of Object.keys(extra)) {
    if (!/^[\x21-\x39\x3b-\x7e]+$/.test(name)) throw new TypeError(`deliverMail: ${show(name)} is no header name`);
  }
  const messageId = `<${hex(12)}@${domain[1]}>`;
  const head = { From: mail.from, To: mail.to, ...(mail.cc === undefined ? {} : { Cc: mail.cc }), Subject: mail.subject, 'Message-ID': messageId, ...extra };
  for (const [k, v] of Object.entries(head)) {
    if (typeof v !== 'string' || /[\r\n]/.test(v)) throw new TypeError(`deliverMail: ${k.toLowerCase()} must be one line of text, got ${show(v)}`);
  }
  if (typeof mail.text !== 'string') throw new TypeError(`deliverMail: text must be a string, got ${show(mail.text)}`);
  const files = attached(mail.attachments);
  const text = ['Content-Type: text/plain; charset=utf-8', 'Content-Transfer-Encoding: base64', '', ...base64Lines(mail.text.replace(/\r?\n/g, '\r\n'))];
  const content = files.length === 0 ? text : multipart([text, ...files.map((f) => f.lines)]);
  const raw = [...Object.entries(head).map(([k, v]) => `${k}: ${v}`), 'MIME-Version: 1.0', ...content].join('\r\n');
  const insert = { labelIds: mail.labels ?? GMAIL.inbox, raw: encoding.b64encode(raw, 'rawurl'), ...(mail.threadId === undefined ? {} : { threadId: mail.threadId }) };
  const event = { id: `mail-${hex(6)}`, at: '+0s', call: { method: 'POST', path: GMAIL.insert, body: insert }, ...(mail.user === undefined ? {} : { as: mail.user }) };
  if (rystic.armed(simulator).some((c) => c.control === 'inject')) throw new Error(`deliverMail: ${simulator} has an inject schedule armed, which the delivery would replace; turn it off first`);
  let log = rystic.calls(simulator, { tail: 0 });
  rystic.mark(simulator, 'deliver-mail');
  rystic.arm(simulator, 'inject', { events: [event] });
  try {
    // The insert runs when the simulator next fires its schedule; the
    // branch's deadline ends a mail it never runs.
    const call = every(INTERVAL_MS, undefined, () => {
      log = rystic.calls(simulator, { since: log.seq, epoch: log.epoch });
      return log.calls.find((c) => c.event === event.id);
    }, (c) => c !== undefined);
    if (call.ok === false || !(call.status >= 200 && call.status < 300)) throw new Error(`deliverMail: ${simulator} refused the insert with ${call.status}`);
    const found = changed(rystic.diff(simulator, 'deliver-mail'), GMAIL.message).find((m) => headers(m, 'message-id').includes(messageId));
    if (found === undefined) throw new Error(`deliverMail: the insert answered ${call.status} but ${simulator} holds no message with Message-ID ${messageId}`);
    for (const k of ['id', 'threadId']) if (typeof found[k] !== 'string' || found[k] === '') throw new Error(`deliverMail: the message ${simulator} filed has no ${k}: ${show(found)}`);
    return { id: found.id, threadId: found.threadId, messageId, attachments: filedAs(simulator, found, files) };
  } finally {
    rystic.off(simulator, 'inject');
    // Off leaves inject armed only when boot loaded a schedule, which armed
    // does not list and the insert replaced (RYS-11663).
    if (rystic.armed(simulator).some((c) => c.control === 'inject')) throw new Error(`deliverMail: ${simulator} loaded an inject schedule at boot, which the insert replaced; a stack that delivers mail loads none`);
  }
}

/**
 * The values of a mail message's header `name`, any case: the message's
 * rendered `payload.headers` when it has them, else its base64url `raw`
 * header block, unfolded and left undecoded.
 */
export function headers(message, name) {
  const want = String(name).toLowerCase();
  const rendered = message?.payload?.headers;
  if (Array.isArray(rendered)) return rendered.filter((h) => String(h.name).toLowerCase() === want).map((h) => h.value);
  if (typeof message?.raw !== 'string') return [];
  const text = encoding.b64decode(message.raw.replace(/=+$/, '').replace(/\+/g, '-').replace(/\//g, '_'), 'rawurl', 's');
  const end = text.search(/\r?\n\r?\n/);
  const out = [];
  for (const line of (end < 0 ? text : text.slice(0, end)).replace(/\r?\n[ \t]+/g, ' ').split(/\r?\n/)) {
    const colon = line.indexOf(':');
    if (colon > 0 && line.slice(0, colon).trim().toLowerCase() === want) out.push(line.slice(colon + 1).trim());
  }
  return out;
}

// addresses are the addresses a header value names, in lower case: its
// quoted display names dropped.
function addresses(value) {
  return (value.replace(/"(?:[^"\\]|\\.)*"/g, '').match(/[^\s<>,;:"()]+@[^\s<>,;:"()]+/g) ?? []).map((a) => a.toLowerCase());
}

/** The sent Gmail messages a diff added or changed on thread `threadId` whose To names the one address `to` names, in any case. */
export function sentTo(diff, threadId, to) {
  const named = typeof to === 'string' ? addresses(to) : [];
  if (named.length !== 1) throw new TypeError(`sentTo: to must be one address, got ${show(to)}`);
  const [want] = named;
  return changed(diff, GMAIL.message).filter((m) => (m.labelIds ?? []).includes(GMAIL.sent) && m.threadId === threadId && headers(m, 'to').some((v) => addresses(v).includes(want)));
}

/** The Gmail drafts a diff added or changed on a thread, or on any of a list of threads. */
export function draftsOn(diff, threads) {
  const on = Array.isArray(threads) ? threads : [threads];
  return changed(diff, GMAIL.draft).filter((r) => on.includes(r.message?.threadId));
}

function appURL(app) {
  const apps = rystic.apps();
  const names = Object.keys(apps).sort();
  if (app === undefined && names.length !== 1) throw new Error(`Console: the stack has the apps ${names.join(', ')}; name the one to call`);
  const name = app ?? names[0];
  if (!Object.prototype.hasOwnProperty.call(apps, name)) {
    // Report an unknown computed key without invoking inherited getters. (RYS-11925)
    if (!(name in apps)) void apps[name];
    throw new Error(`Console: the stack has no app ${show(name)}; it has ${names.join(', ')}`);
  }
  return apps[name].replace(/\/+$/, '');
}

const REQUEST = ['form', 'json', 'body', 'headers', 'status', 'redirects'];

/**
 * A client of one of the stack's apps, `app` as rystic.apps() names it (the
 * only app when left out), with one cookie jar, `jar`, for its life. It
 * follows no redirect unless `redirects` says how many.
 */
export class Console {
  constructor(app) {
    if (app !== undefined) need(app, 'Console: app');
    this.app = app;
    this.jar = new http.CookieJar();
    this.base = undefined;
  }

  send(method, path, options) {
    const given = ['form', 'json', 'body'].filter((k) => options[k] !== undefined);
    if (given.length > 1) throw new TypeError(`${method} ${path}: takes one of form, json and body, not ${given.join(' and ')}`);
    const headers = strings(`${method} ${path}`, options.headers);
    const typed = Object.keys(headers).some((k) => k.toLowerCase() === 'content-type');
    let body = options.body ?? null;
    if (options.form !== undefined) {
      body = Object.entries(options.form).map(([k, v]) => `${encodeURIComponent(k)}=${encodeURIComponent(v)}`).join('&');
      if (!typed) headers['Content-Type'] = 'application/x-www-form-urlencoded';
    }
    if (options.json !== undefined) {
      body = JSON.stringify(options.json);
      if (!typed) headers['Content-Type'] = 'application/json';
    }
    if (this.base === undefined) this.base = appURL(this.app);
    return http.request(method, this.base + path, body, { headers, jar: this.jar, redirects: options.redirects ?? 0, responseType: 'text' });
  }

  /**
   * Sends one request, `form`, `json` or `body` as its body, and expects
   * its answer's status: `status`, or a 2xx when left out.
   */
  request(method, path, options = {}) {
    takes(`${method} ${path}`, options, REQUEST);
    const res = this.send(method, path, options);
    judge(res, method, path, options.status);
    return res;
  }

  /**
   * Sends the request again, `intervalMs` (500) apart, until its status is
   * as expected and `until` holds or `tries` are done, then expects the
   * last answer's status and returns it.
   */
  requestUntil(method, path, options = {}) {
    const w = wait(`${method} ${path}`, options, REQUEST);
    const res = every(w.intervalMs, w.tries, () => this.send(method, path, options), (r) => expected(r.status, options.status) && holds(`${method} ${path}`, w.until(r)));
    judge(res, method, path, options.status);
    return res;
  }
}

const expected = (status, want) => (want === undefined ? status >= 200 && status < 300 : status === want);

function judge(res, method, path, status) {
  const what = `${method} ${path} status`;
  if (status !== undefined) return expect(res.status, what).toBe(status);
  expect(res.status, what).toBeGreaterThanOrEqual(200);
  expect(res.status, what).toBeLessThan(300);
}

const quoteCSS = (s) => s.replace(/["\\]/g, '\\$&');
const FAVICON = /\/favicon\.ico(?:[?#]|$)/;

// place is a URL as a browser requests it, without its query: scheme and
// host in lower case, no default port, `/` for no path, the path decoded.
function place(url) {
  const m = /^([a-z][a-z0-9+.-]*):\/\/(?:[^/?#@]*@)?([^/?#]*)([^?#]*)/i.exec(String(url));
  if (m === null) return null;
  const scheme = m[1].toLowerCase();
  const host = m[2].toLowerCase().replace(scheme === 'https' ? /:443$/ : scheme === 'http' ? /:80$/ : /$^/, '');
  let path = m[3] || '/';
  try {
    path = decodeURI(path);
  } catch (e) {
    // a path that is not percent-encoding compares as written
  }
  return `${scheme}://${host}${path}`;
}

// callbackOf says whether a URL is the consent page's callback: the
// journey's pattern, or the place of its URL or of the authorize URL's
// redirect_uri, which the simulator sends the browser back to with its own
// query added.
function callbackOf(authUrl, callback) {
  if (callback instanceof RegExp) return (url) => new RegExp(callback.source, callback.flags.replace(/[gy]/g, '')).test(url);
  let want = callback;
  if (want === undefined) {
    const uri = /[?&]redirect_uri=([^&#]*)/.exec(String(authUrl));
    if (uri === null) throw new Error(`approveConsent: ${authUrl} names no redirect_uri; pass callback, the URL the simulator sends the browser back to`);
    want = decodeURIComponent(uri[1].replace(/\+/g, ' '));
  }
  const at = place(want);
  if (at === null) throw new TypeError(`approveConsent: callback must be a URL or a RegExp, got ${show(callback ?? want)}`);
  return (url) => place(url) === at;
}

// choose picks `user` on the consent page: the button that offers it, its
// email in any case, or else the buttons' form posted with it, as a label is.
async function choose(page, user) {
  const button = page.locator(`button[name="user"][value="${quoteCSS(user)}" i]`);
  if ((await button.count()) > 0) return button.click();
  return page.evaluate((u) => {
    const form = document.querySelector('button[name="user"]')?.form ?? null;
    if (form === null) throw new Error('the consent page has no form');
    const input = document.createElement('input');
    input.type = 'hidden';
    input.name = 'user';
    input.value = u;
    form.appendChild(input);
    form.submit();
  }, user);
}

/**
 * Chooses `user` (an email or label) on a simulator's OAuth consent page
 * at `authUrl`, and returns the query the simulator sent the browser back
 * with (`code=...&state=...`). Given the body's context or the browser, it
 * opens a browser context of its own and closes it; given a browser
 * context, a page in it. The browser stops at the callback, the authorize
 * URL's redirect_uri or `callback`, so the journey hands the query to the
 * app itself. A page that asks for an email first is signed in to as `user`
 * and allowed, for `organization` (an id or a name) when one is given.
 */
export async function approveConsent(opener, authUrl, user, options = {}) {
  takes('approveConsent', options, ['callback', 'organization']);
  need(user, 'approveConsent: user');
  const own = typeof opener?.newContext === 'function';
  if (!own && typeof opener?.newPage !== 'function') throw new TypeError('approveConsent: opener must be the body\'s context, a browser context or the browser');
  const isCallback = callbackOf(authUrl, options.callback);
  const authorize = place(authUrl);
  // The simulator sends the browser back with a redirect, which the browser
  // follows with a GET; the authorize page and its form are never it.
  const atCallback = (req) => req.isNavigationRequest() && req.method() === 'GET' && place(req.url()) !== authorize && isCallback(req.url());
  const context = own ? await opener.newContext() : null;
  try {
    const page = await (context ?? opener).newPage();
    try {
      return await consent(page, authUrl, user, atCallback, options.organization);
    } finally {
      await page.close();
    }
  } finally {
    if (context !== null) await context.close();
  }
}

const action = (name) => `button[name="action"][value="${name}"]`;

// signIn takes a consent screen that asks for an email first to its Allow
// button, as `user`: a visitor signed in as someone else switches first.
async function signIn(page, user, organization) {
  if ((await page.locator(action('allow')).count()) > 0) {
    if ((await page.locator('main strong').first().innerText()).trim().toLowerCase() === user.toLowerCase()) return pick(page, organization);
    await Promise.all([page.waitForNavigation(), page.locator(action('switch')).click()]);
  }
  await page.locator('input[name="email"]').fill(user);
  await Promise.all([page.waitForNavigation(), page.locator(action('sign_in')).click()]);
  const alert = page.locator('[role="alert"]');
  if ((await alert.count()) > 0) throw new Error(`approveConsent: ${page.url()} refused ${user}: ${await alert.innerText()}`);
  return pick(page, organization);
}

async function pick(page, organization) {
  if (organization === undefined) return;
  const select = page.locator('select[name="organization_id"]');
  if ((await select.count()) === 0) throw new Error(`approveConsent: ${page.url()} offers no organization to choose`);
  const options = await select.evaluate((el) => Array.from(el.options, (o) => [o.value, o.text]));
  const found = options.find((o) => o.includes(organization));
  if (found === undefined) throw new Error(`approveConsent: no organization ${organization}; the page offers ${options.map((o) => o[1]).join(', ')}`);
  await select.selectOption(found[0]);
}

async function consent(page, authUrl, user, atCallback, organization) {
  let chosen = false;
  let landed = null;
  let reached, strayed;
  const back = new Promise((resolve, reject) => {
    reached = resolve;
    strayed = reject;
  });
  await page.route(/.*/, (route) => {
    const url = route.request().url();
    if (atCallback(route.request())) {
      landed = url;
      reached(url);
      // An empty page, not a 204: Chromium aborts a navigation answered 204.
      return route.fulfill({ status: 200, contentType: 'text/html', body: '' });
    }
    // No simulator serves a favicon, and the gateway counts each miss.
    if (FAVICON.test(url)) return route.abort('blockedbyclient');
    return route.continue();
  });
  page.on('response', (res) => {
    const status = res.status();
    if (!chosen || (status >= 300 && status < 400) || !res.request().isNavigationRequest() || atCallback(res.request())) return;
    strayed(new Error(`approveConsent: choosing ${user} sent the browser to ${res.url()} (${status}), not the callback`));
  });
  const query = (url) => url.slice(url.indexOf('?') + 1);
  await page.goto(authUrl);
  if (landed !== null) return query(landed);
  if ((await page.locator(`${action('sign_in')}, ${action('switch')}`).count()) > 0) {
    await signIn(page, user, organization);
    chosen = true;
    const [url] = await Promise.all([back, page.locator(action('allow')).click()]);
    return query(url);
  }
  if ((await page.locator('button[name="user"]').count()) === 0) throw new Error(`approveConsent: ${page.url()} offers no user to choose; it is no consent page`);
  chosen = true;
  const [url] = await Promise.all([back, choose(page, user)]);
  return query(url);
}

/**
 * Signs `user` in (or up) on an auth simulator (such as Clerk) and returns the
 * session token the app accepts, matching `rystic compose session`.
 */
export function session(simulator, user, options) {
  need(simulator, 'session: simulator');
  need(user, 'session: user');
  if (options === undefined) return rystic.session(simulator, user);
  takes('session', options, ['signUp', 'password', 'code', 'emailedCode', 'realLifetime']);
  const out = {};
  if (options.signUp !== undefined) {
    if (typeof options.signUp !== 'boolean') throw new TypeError(`session: signUp must be a boolean, got ${show(options.signUp)}`);
    out.signUp = options.signUp;
  }
  if (options.password !== undefined) {
    if (typeof options.password !== 'string') throw new TypeError(`session: password must be a string, got ${show(options.password)}`);
    out.password = options.password;
  }
  if (options.code !== undefined) {
    if (typeof options.code !== 'string') throw new TypeError(`session: code must be a string, got ${show(options.code)}`);
    out.code = options.code;
  }
  if (options.emailedCode !== undefined) {
    if (typeof options.emailedCode !== 'boolean') throw new TypeError(`session: emailedCode must be a boolean, got ${show(options.emailedCode)}`);
    out.emailedCode = options.emailedCode;
  }
  if (options.realLifetime !== undefined) {
    if (typeof options.realLifetime !== 'boolean') throw new TypeError(`session: realLifetime must be a boolean, got ${show(options.realLifetime)}`);
    out.realLifetime = options.realLifetime;
  }
  if (out.code !== undefined && out.code !== '' && out.emailedCode) {
    throw new TypeError('session: give code or emailedCode, not both');
  }
  return rystic.session(simulator, user, out);
}

/**
 * Pays a checkout session (`sessionRef` — its id, checkout URL, or client
 * secret) on a payments simulator (such as Stripe) as `email` and returns the
 * redirect Location URL, matching `rystic compose checkout`.
 */
export function checkout(simulator, sessionRef, email) {
  need(simulator, 'checkout: simulator');
  need(sessionRef, 'checkout: session');
  need(email, 'checkout: email');
  return rystic.checkout(simulator, sessionRef, email);
}

/**
 * Takes `action` on a customer billing portal URL (`portalUrl`) on a payments
 * simulator (such as Stripe) and returns the redirect Location URL, matching
 * `rystic compose portal`.
 */
export function portal(simulator, portalUrl, action) {
  need(simulator, 'portal: simulator');
  need(portalUrl, 'portal: portalUrl');
  need(action, 'portal: action');
  return rystic.portal(simulator, portalUrl, action);
}

/**
 * Lists every email message delivered to `address` on a mail simulator (such
 * as Resend), matching `rystic compose inbox`.
 */
export function inbox(simulator, address) {
  need(simulator, 'inbox: simulator');
  need(address, 'inbox: address');
  return rystic.inbox(simulator, address);
}
