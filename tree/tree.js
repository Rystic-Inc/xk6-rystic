// tree.js is k6/x/rystic/tree, which k6-rystic serves itself: it runs
// branched journeys on k6. A journey declares branch points (shared prefixes
// the runner snapshots once per copy) and branches (leaves that each start
// from one branch point's snapshot), then exports `run` as its default
// function and `options` as its options:
//
//   import { branchPoint, branch, expect } from 'k6/x/rystic/tree';
//   export { options, run as default } from 'k6/x/rystic/tree';
//
// The runner owns every state change, deadline and verdict through the
// k6/x/rystic bridge. This file runs the bodies the runner asks for and
// reports what happened, with each branch's assertion trace; it writes no
// verdict of its own.
import { browser } from 'k6/browser';
import { sha256 } from 'k6/crypto';
import exec from 'k6/execution';
import http from 'k6/http';
import { WebSocket } from 'k6/websockets';
import rystic from 'k6/x/rystic';
import sse from 'k6/x/rystic/sse';
import { WebURL, URLSearchParams, engineSelector } from 'k6/x/rystic/web';

const points = new Map();
const branches = new Map();

// The k6 options a journey exports: one VU that runs the branches its copy is
// given. maxDuration is not a limit of its own: the runner's deadline ends a
// run, and RYSTIC_MAX_DURATION passes that deadline on when the runner sets
// one. k6 has no unbounded maxDuration and its default is 10m, so the
// fallback is a year, longer than any run (RYS-10561).
const needsBrowser = __ENV.RYSTIC_LIST_ONLY !== '1' && __ENV.RYSTIC_NO_BROWSER !== '1';

export const options = {
  scenarios: {
    journeys: {
      executor: 'shared-iterations',
      vus: 1,
      iterations: 1,
      maxDuration: __ENV.RYSTIC_MAX_DURATION || '8760h',
      ...(needsBrowser ? { options: { browser: { type: 'chromium' } } } : {}),
    },
  },
};

/** An expectation that did not hold. It ends the branch at once. */
export class AssertionError extends Error {
  constructor(message) {
    super(message);
    this.name = 'AssertionError';
  }
}

/** A branch or branch point that ran past the deadline the runner gave it. */
export class TimeoutError extends Error {
  constructor(message) {
    super(message);
    this.name = 'TimeoutError';
  }
}

// expired holds the TimeoutErrors a deadline raised; one a body throws itself
// is an ordinary failure.
const expired = new WeakSet();

function pastDeadline(message) {
  const e = new TimeoutError(message);
  expired.add(e);
  return e;
}

function nonEmpty(value, what) {
  if (typeof value !== 'string' || value === '') {
    throw new TypeError(`${what} must be a non-empty string, got ${show(value)}`);
  }
}

/** Declares a prefix: `run` brings the world from its parent's state (or boot) to this point. */
export function branchPoint(name, run, opts = {}) {
  nonEmpty(name, 'branchPoint name');
  if (typeof run !== 'function') throw new TypeError(`branchPoint ${name}: run must be a function`);
  if (points.has(name)) throw new Error(`branchPoint ${name} is declared twice`);
  const parent = opts.parent ?? null;
  if (parent !== null) nonEmpty(parent, `branchPoint ${name}: parent`);
  points.set(name, { name, parent, run });
}

/**
 * Declares a leaf that starts from branch point `at` (or from boot when `at`
 * is null). `opts.notPossible: { lacks, why }` declares that the stack lacks
 * a capability the branch needs: the runner rules it NOT POSSIBLE and never
 * runs it. (RYS-11711)
 */
export function branch(path, at, fn, opts = {}) {
  nonEmpty(path, 'branch path');
  if (at !== null) nonEmpty(at, `branch ${path}: at`);
  if (typeof fn !== 'function') throw new TypeError(`branch ${path}: fn must be a function`);
  if (branches.has(path)) throw new Error(`branch ${path} is declared twice`);
  const timeoutMs = opts.timeoutMs ?? null;
  if (timeoutMs !== null && !(Number.isInteger(timeoutMs) && timeoutMs > 0)) {
    throw new TypeError(`branch ${path}: timeoutMs must be a positive integer`);
  }
  const notPossible = opts.notPossible ?? null;
  if (notPossible !== null) {
    if (!isObject(notPossible)) throw new TypeError(`branch ${path}: notPossible must be { lacks, why }`);
    nonEmpty(notPossible.lacks, `branch ${path}: notPossible.lacks`);
    nonEmpty(notPossible.why, `branch ${path}: notPossible.why`);
  }
  branches.set(path, { path, at, fn, timeoutMs, notPossible });
}

// chain is a branch point's ancestors and itself, root first.
function chain(name) {
  const out = [];
  for (let p = name; p !== null; p = points.get(p).parent) out.unshift(p);
  return out;
}

function validate() {
  for (const p of points.values()) {
    if (p.parent !== null && !points.has(p.parent)) {
      throw new Error(`branchPoint ${p.name}: parent ${p.parent} is not declared`);
    }
    const seen = new Set();
    for (let q = p.name; q !== null; q = points.get(q).parent) {
      if (seen.has(q)) throw new Error(`branchPoint ${p.name}: its parents form a cycle through ${q}`);
      seen.add(q);
    }
  }
  for (const b of branches.values()) {
    if (b.at !== null && !points.has(b.at)) throw new Error(`branch ${b.path}: branch point ${b.at} is not declared`);
  }
}

function show(v) {
  if (typeof v === 'string') return JSON.stringify(v);
  if (v === undefined || typeof v === 'function' || typeof v === 'symbol' || typeof v === 'bigint') return String(v);
  try {
    if (v instanceof RegExp) return String(v);
    const kind = v instanceof Map ? 'Map ' : v instanceof Set ? 'Set ' : '';
    return kind + (special(v, new Set()) ?? JSON.stringify(v, replacer(new Set())) ?? text(v));
  } catch (e) {
    return text(v);
  }
}

// special is how show prints what JSON would lose: an error as its name,
// message and other fields, a date that holds no time as "Invalid Date".
// ancestors are the values v sits inside.
function special(v, ancestors) {
  if (v instanceof Date && Number.isNaN(v.getTime())) return 'Invalid Date';
  if (!(v instanceof Error)) return undefined;
  const head = `${v.name}: ${v.message}`;
  try {
    const fields = Object.fromEntries(Object.entries(v).filter(([k]) => !['name', 'message', 'stack'].includes(k)));
    if (v.cause !== undefined) fields.cause = v.cause;
    if (v.errors !== undefined) fields.errors = v.errors;
    return Object.keys(fields).length > 0 ? `${head} ${JSON.stringify(fields, replacer(new Set([...ancestors, v])))}` : head;
  } catch (e) {
    return head;
  }
}

// replacer is show's JSON replacer: a map or set shows as its members (nested,
// under its kind), an error and a date as special prints them, and a value
// inside itself as "[Circular]". open holds each container JSON is inside,
// with the value it stands for, so a repeat that is no cycle shows in full.
function replacer(ancestors) {
  const open = [];
  const inside = new Set(ancestors);
  const holders = new Set();
  const isObject = (x) => x !== null && typeof x === 'object';
  return function (key, json) {
    while (open.length > 0 && open[open.length - 1].holder !== this) {
      const done = open.pop();
      holders.delete(done.holder);
      inside.delete(done.value);
    }
    const v = this[key];
    if (v instanceof Date && Number.isNaN(v.getTime())) return special(v, inside);
    if (isObject(v) && inside.has(v)) return '[Circular]';
    if (v instanceof Error) return special(v, inside);
    let out = json;
    if (v instanceof Map || v instanceof Set) out = key === '' ? [...v] : { [v instanceof Map ? 'Map' : 'Set']: [...v] };
    if (!isObject(out)) return out;
    if (holders.has(out)) return '[Circular]';
    open.push({ holder: out, value: v });
    holders.add(out);
    if (isObject(v)) inside.add(v);
    return out;
  };
}

// text is v as a string, or its type tag when it has no string form.
function text(v) {
  try {
    return String(v);
  } catch (e) {
    return Object.prototype.toString.call(v);
  }
}

function sameBytes(a, b) {
  return a.length === b.length && a.every((x, i) => x === b[i]);
}

function bytesOf(v) {
  return v instanceof ArrayBuffer ? new Uint8Array(v) : new Uint8Array(v.buffer, v.byteOffset, v.byteLength);
}

// pairUp says whether the members of as and bs pair off one to one under
// same, an equivalence.
function pairUp(as, bs, same) {
  const rest = [...bs];
  if (as.length !== rest.length) return false;
  return as.every((x) => {
    const i = rest.findIndex((y) => same(x, y));
    if (i === -1) return false;
    rest.splice(i, 1);
    return true;
  });
}

// unmatched is m's entries without an equal one (under eq) under the same key in n.
function unmatched(m, n, eq) {
  return [...m].filter(([k, v]) => !(n.has(k) && eq(v, n.get(k))));
}

const boxes = [Number, String, Boolean, BigInt, Symbol];

// deepEqual compares by content: a map's keys too, a set's members one to
// one, an error's name, message, cause and errors, a boxed primitive's value.
// A pair met again on the way down (a cycle) counts as equal, so the rest of
// the two values decides; path maps each a on the way down to its bs.
function deepEqual(a, b, path = new Map()) {
  if (Object.is(a, b)) return true;
  if (typeof a !== 'object' || typeof b !== 'object' || a === null || b === null) return false;
  if (Object.getPrototypeOf(a) !== Object.getPrototypeOf(b)) return false;
  const bs = path.get(a) ?? new Set();
  if (bs.has(b)) return true;
  path.set(a, bs.add(b));
  try {
    return sameContent(a, b, (x, y) => deepEqual(x, y, path));
  } finally {
    bs.delete(b);
    if (bs.size === 0) path.delete(a);
  }
}

// sameContent is deepEqual for two objects of one prototype; eq compares
// their parts.
function sameContent(a, b, eq) {
  if (a instanceof Date) return Object.is(a.getTime(), b.getTime());
  if (a instanceof RegExp || a instanceof WebURL || a instanceof URLSearchParams) return String(a) === String(b);
  if (boxes.some((T) => a instanceof T)) return Object.is(a.valueOf(), b.valueOf());
  if (a instanceof Error) {
    const own = (e) => [e.name, e.message, e.cause, e.errors];
    if (!eq(own(a), own(b))) return false;
  }
  if (a instanceof Map) {
    const entry = ([k, v], [l, w]) => eq(k, l) && eq(v, w);
    return a.size === b.size && pairUp(unmatched(a, b, eq), unmatched(b, a, eq), entry);
  }
  if (a instanceof Set) return a.size === b.size && pairUp([...a].filter((v) => !b.has(v)), [...b].filter((v) => !a.has(v)), eq);
  if (a instanceof ArrayBuffer || ArrayBuffer.isView(a)) return sameBytes(bytesOf(a), bytesOf(b));
  if (Array.isArray(a)) {
    if (a.length !== b.length) return false;
    // An index loop, since every() skips an array's holes.
    for (let i = 0; i < a.length; i++) if (!eq(a[i], b[i])) return false;
    return true;
  }
  const keys = (o) => Object.keys(o).filter((k) => o[k] !== undefined);
  const ka = keys(a);
  const kb = keys(b);
  return ka.length === kb.length && ka.every((k) => Object.prototype.hasOwnProperty.call(b, k) && eq(a[k], b[k]));
}

function contains(actual, item) {
  if (typeof actual === 'string') return actual.includes(String(item));
  return Array.from(actual).some((x) => Object.is(x, item) || deepEqual(x, item));
}

function matches(actual, pattern) {
  return pattern instanceof RegExp ? actual.search(pattern) !== -1 : actual.includes(pattern);
}

const isNumber = (v) => (typeof v === 'number' && !Number.isNaN(v)) || typeof v === 'bigint';
const isDate = (v) => v instanceof Date && !Number.isNaN(v.getTime());

function hasPath(obj, key) {
  let o = obj;
  for (const k of Array.isArray(key) ? key : String(key).split('.')) {
    if (o === null || o === undefined || !Object.prototype.hasOwnProperty.call(Object(o), k)) return [false];
    o = o[k];
  }
  return [true, o];
}

// check is the one place a matcher decides. It throws when the expectation
// fails, and when the matcher cannot judge its values (unjudged says why),
// negated or not: a missing value never passes a `not`.
function check(actual, what, negated, pass, wanted, unjudged = null) {
  const label = what ? `${what}: ` : '';
  if (unjudged !== null) throw new AssertionError(`${label}${said(unjudged)}`);
  if (pass !== negated) return;
  throw new AssertionError(`${label}expected ${show(actual)} ${negated ? 'not ' : ''}${said(wanted)}`);
}

// said is a matcher's text, which a matcher that prints a value gives as a
// function, so a passing expectation never prints one.
function said(text) {
  return typeof text === 'function' ? text() : text;
}

// A read is a value a journey got from the app (an HTTP answer, a page, a
// WebSocket message from the body's webSocket) or a simulator (diff, calls,
// received, a barrier's state, a server-sent event). Each expect records its
// subject, which reads returned it and when, and the matcher's arguments;
// the runner's vacuity audit judges that trace. Reads are matched by value,
// so a value a journey computes from them is matched by its parts
// (RYS-10570).
let phase = 0;
let trace = null;

function stripQueryAndFragment(raw) {
  if (typeof raw !== 'string' || raw === '') return '';
  let end = raw.length;
  const q = raw.indexOf('?');
  if (q >= 0 && q < end) end = q;
  const h = raw.indexOf('#');
  if (h >= 0 && h < end) end = h;
  return raw.slice(0, end);
}

function noteSurfaceCall(res, asked, method) {
  if (surfaceCalls === null || res === null || typeof res !== 'object') return;
  let rawUrl = '';
  if (typeof asked === 'string' && asked !== '') rawUrl = asked;
  else if (asked !== null && typeof asked === 'object' && typeof asked.url === 'string') rawUrl = asked.url;
  else if (typeof res.request?.url === 'string' && res.request.url !== '') rawUrl = res.request.url;
  else if (typeof res.url === 'string' && res.url !== '') rawUrl = res.url;
  const cleanUrl = stripQueryAndFragment(rawUrl);
  if (cleanUrl === '') return;
  let m = String(method || res.request?.method || '').trim().toUpperCase();
  if (m === 'DEL') m = 'DELETE';
  if (m === '') return;
  const status = typeof res.status === 'number' && Number.isFinite(res.status) ? Math.trunc(res.status) : 0;
  const key = `${m}\0${cleanUrl}\0${status}`;
  const existing = surfaceCalls.get(key);
  if (existing) {
    existing.count += 1;
    return;
  }
  if (surfaceCalls.size >= MAX_SURFACE_CALLS) {
    surfaceTruncated = true;
    return;
  }
  surfaceCalls.set(key, { method: m, url: cleanUrl, status, count: 1 });
}

const readPrims = new Map();
const readObjects = new WeakMap();
const readStamps = new WeakMap();
const stringify = JSON.stringify;
const parse = JSON.parse;
const NUMBERS = /(?<![\w.])-?\d+(?:\.\d+)?(?!\w)/g;
const LINKS = /\bhttps?:\/\/[^\s"'<>`]+/g;
const EMPTY_ARRAY = Symbol.for('rystic.emptyArray');
const EMPTY_OBJECT = Symbol.for('rystic.emptyObject');

const primKey = (v) => (v === null ? 'null' : typeof v === 'symbol' ? String(v) : `${typeof v}:${String(v)}`);
// Keep occurrences distinct for evidence without changing the audit's
// source vocabulary. A later step may assert on an earlier read. (RYS-11934)
function readAt(source, count = false) {
  if (trace?.action) {
    const [kind, verb] = source.split('.');
    if (kind === 'http') source += '@' + trace.http.length;
    if (kind === 'rystic') source += '@' + trace.reads.get(verb);
  }
  return { phase, sources: new Set([source]), count };
}

// keySet is the record key of a plain object's own keys, in any order.
const keySet = (keys) => `keys:${JSON.stringify([...keys].sort())}`;

// canonical fingerprints own data-property presence and values, including
// array fields and undefined. It never calls accessors or toJSON. Sorted
// keys keep Go-backed map order immaterial (RYS-10914). An object ident
// numbers, a browser object, is fingerprinted by that number (RYS-11015).
function canonical(v, ident = () => undefined) {
  const prototypes = canonical.prototypes ??= new WeakMap();
  const prototype = (x) => {
    const p = Object.getPrototypeOf(x);
    if (p === null) return 0;
    if (!prototypes.has(p)) prototypes.set(p, canonical.nextPrototype = (canonical.nextPrototype ?? 0) + 1);
    return prototypes.get(p);
  };
  const open = new Set();
  const shape = (x) => {
    if (x === null) return ['null'];
    const type = typeof x;
    if (type !== 'object') return [type, type === 'function' ? '' : Object.is(x, -0) ? '-0' : String(x)];
    const id = ident(x);
    if (id !== undefined) return ['identity', id];
    if (open.has(x)) throw new TypeError('a read contains a cycle');
    open.add(x);
    try {
      const fields = Object.getOwnPropertyNames(x).sort().map((key) => {
        const field = Object.getOwnPropertyDescriptor(x, key);
        if (!field || !Object.prototype.hasOwnProperty.call(field, 'value')) throw new TypeError('a read contains an accessor');
        return [key, field.enumerable, shape(field.value)];
      });
      return [Array.isArray(x) ? 'array' : 'object', prototype(x), fields];
    } finally {
      open.delete(x);
    }
  };
  return stringify(shape(v));
}

// fileObject files the object v as read. Stamped, it keeps v's shape as
// read, and v is the read's only while it holds it (RYS-10914).
function fileObject(v, read, stamped) {
  readObjects.set(v, read);
  if (!stamped) return;
  try {
    readStamps.set(v, canonical(v, browserId));
  } catch (e) {
    readStamps.set(v, null);
  }
}

// intact says the read object v holds the shape it was read with; one with
// no stamp is taken as read (RYS-10914).
function intact(v, memo) {
  if (memo.has(v)) return memo.get(v);
  let ok = true;
  if (readStamps.has(v)) {
    try {
      ok = canonical(v, browserId) === readStamps.get(v);
    } catch (e) {
      ok = false;
    }
  }
  memo.set(v, ok);
  return ok;
}

// notePrim files a value under its own record key.
function notePrim(v, read) {
  noteKey(primKey(v), read);
}

// noteKey keeps, for each record key (a value's or a key set's), the latest
// phase that read it and every source that read it then. A part of an older
// read's address never replaces a newer read.
function noteKey(key, read) {
  const was = readPrims.get(key);
  if (was && was.phase === read.phase) {
    read.sources.forEach((x) => was.sources.add(x));
    was.count = was.count || read.count;
    return;
  }
  if (was && was.phase > read.phase) return;
  readPrims.set(key, { phase: read.phase, sources: new Set(read.sources), count: read.count });
}

// noteText reads a text as its whole, its trimmed form and lines, and the
// JSON it holds, or else the numbers and links written in it: a link a mail
// or page carries mid-sentence is the app's answer too (RYS-10820).
function noteText(text, read, seen) {
  notePrim(text, read);
  const t = text.trim();
  notePrim(t, read);
  for (const line of t.split('\n')) notePrim(line.trim(), read);
  if ((t.startsWith('{') && t.endsWith('}')) || (t.startsWith('[') && t.endsWith(']'))) {
    let parsed;
    try {
      parsed = JSON.parse(t);
    } catch (e) {
      parsed = undefined;
    }
    if (parsed !== undefined) return noteValue(parsed, read, seen, null, false);
  }
  for (const m of t.matchAll(NUMBERS)) notePrim(Number(m[0]), read);
  for (const m of t.matchAll(LINKS)) {
    const link = m[0].replace(/[.,;:!?)\]]+$/, '');
    notePrim(link, read);
    notePrim(link.replaceAll('&amp;', '&'), read);
  }
  const query = /^https?:\/\/[^\s?#]*\?([^\s#]+)/.exec(t);
  if (query !== null) notePrim(query[1], read);
}

// noteValue files a read value and its parts: a list's members and length,
// and an object's values and, for a plain object, its own key set, since a
// map keyed by id or name answers its keys; a key alone is no read. A string
// in dates is a Date header, filed whole (RYS-10887, RYS-10570).
function noteValue(v, read, seen = new Set(), dates = null, stamped = true) {
  if (v === undefined || typeof v === 'function') return;
  if (typeof v === 'string') return dates !== null && dates.has(v) ? notePrim(v, read) : noteText(v, read, seen);
  if (v === null || typeof v !== 'object') return notePrim(v, read);
  if (seen.has(v)) return;
  seen.add(v);
  fileObject(v, read, stamped);
  let members;
  try {
    members = Array.isArray(v) ? [...v] : Object.values(v);
  } catch (e) {
    return;
  }
  if (Array.isArray(v)) notePrim(v.length, { ...read, count: true });
  else if ((Object.getPrototypeOf(v) === Object.prototype || Object.getPrototypeOf(v) === null) && members.length > 0) noteKey(keySet(Object.keys(v)), read);
  if (members.length === 0) notePrim(Array.isArray(v) ? EMPTY_ARRAY : EMPTY_OBJECT, read);
  for (const m of members) noteValue(m, read, seen, dates, stamped);
}

// A Date header is the clock, not the app: tree.js reads it whole, never for
// its numbers, on a k6/http answer and on a page's (RYS-10570).
const isDateHeader = (name) => typeof name === 'string' && name.toLowerCase() === 'date';

// dateTexts are the Date values in what a page's response method returned:
// its headers, its header pairs, or the Date it was asked for (RYS-10570).
function dateTexts(method, x, args) {
  const out = new Set();
  const add = (v) => typeof v === 'string' && out.add(v);
  if ((method === 'headerValue' || method === 'headerValues') && isDateHeader(args[0])) {
    (Array.isArray(x) ? x : [x]).forEach(add);
  } else if (method === 'headersArray' && Array.isArray(x)) {
    for (const e of x) if (e !== null && typeof e === 'object' && isDateHeader(e.name)) add(e.value);
  } else if ((method === 'headers' || method === 'allHeaders') && x !== null && typeof x === 'object') {
    for (const [k, v] of Object.entries(x)) if (isDateHeader(k)) add(v);
  }
  return out;
}

// noteBarrier files of a barrier its state, its calls as a count, and the
// call it holds, whole and by method, path and actor; the rest restates the
// arm or times the hold, and the audit's answerKeys name it. Whole, it files
// the object too, as answered does an HTTP answer; a listed one is not, as
// which are listed is the journey's arms (RYS-11015).
function noteBarrier(b, whole) {
  if (b === null || typeof b !== 'object' || Array.isArray(b)) return;
  const read = readAt('rystic.barrier');
  if (whole) fileObject(b, read, true);
  notePrim(b.state, read);
  notePrim(b.calls, { ...read, count: true });
  const h = b.held;
  if (h === null || typeof h !== 'object') return;
  const held = readAt('rystic.barrier.held');
  fileObject(h, held, true);
  for (const k of ['method', 'path', 'actor']) noteValue(h[k], held);
}

// noteHostRead files one k6/x/rystic read as noteValue does, but the
// status the receiver answered each request is the one rystic.answer set,
// so it files as a presence read, as an HTTP status does (RYS-10819), and a
// barrier is filed by noteBarrier (RYS-11015).
function noteHostRead(r) {
  if (trace?.action) {
    const verb = r.source.slice('rystic.'.length);
    trace.reads.set(verb, r.ordinal);
  }
  const read = readAt(r.source);
  const seen = new Set();
  if (r.source === 'rystic.barrierWait') return noteBarrier(r.value, true);
  if (r.source === 'rystic.barriers') {
    const list = r.value !== null && typeof r.value === 'object' ? r.value.barriers : undefined;
    if (Array.isArray(list)) list.forEach((b) => noteBarrier(b, false));
    return;
  }
  if (r.source === 'rystic.received' && Array.isArray(r.value)) {
    const status = readAt('rystic.received.status');
    for (const req of r.value) {
      if (req === null || typeof req !== 'object' || seen.has(req)) continue;
      seen.add(req);
      fileObject(req, read, true);
      for (const [k, v] of Object.entries(req)) noteValue(v, k === 'status' ? status : read, seen);
    }
  }
  noteValue(r.value, read, seen);
}

// asHanded is the read v as its host module handed it: v while it holds its
// stamp, else what the stamp holds, each member of a list the script left
// as it was being its own, so a value the script put in a read before
// tree.js took it is no read (RYS-10914).
function asHanded(v) {
  const was = v !== null && typeof v === 'object' ? rystic.stampOf(v) : undefined;
  if (typeof was !== 'string') return v;
  const fingerprint = (x) => {
    try {
      return canonical(x);
    } catch (e) {
      return undefined;
    }
  };
  let orig;
  try {
    orig = parse(was);
  } catch (e) {
    throw new Error('a host read has an invalid stamp');
  }
  const before = fingerprint(orig);
  if (before !== undefined && fingerprint(v) === before) return v;
  if (!Array.isArray(orig) || !Array.isArray(v)) return orig;
  const live = [];
  for (const key of Object.getOwnPropertyNames(v)) {
    if (!/^(0|[1-9][0-9]*)$/.test(key)) continue;
    const field = Object.getOwnPropertyDescriptor(v, key);
    if (!field || !Object.prototype.hasOwnProperty.call(field, 'value')) continue;
    const x = field.value;
    if (x !== null && typeof x === 'object') live.push({ x, text: fingerprint(x) });
  }
  return orig.map((o) => {
    const text = fingerprint(o);
    const i = text !== undefined && o !== null && typeof o === 'object' ? live.findIndex((l) => l.text === text) : -1;
    return i < 0 ? o : live.splice(i, 1)[0].x;
  });
}

// takeHostReads files the reads k6/x/rystic and its sse module handed over
// since the last call, in the phase that is running now.
function takeHostReads() {
  for (const r of rystic.takeReads()) noteHostRead({ source: r.source, ordinal: r.ordinal, value: asHanded(r.value) });
  for (const taken of sse.takeReads()) {
    const origin = trace?.streams ? '@' + trace.streams.origin(taken) : '';
    const got = asHanded(taken);
    if (Array.isArray(got)) {
      // its events came over on their own; the array read is its length (RYS-10844)
      const read = readAt('sse.events' + origin);
      fileObject(got, read, true);
      notePrim(got.length, { ...read, count: true });
      if (got.length === 0) notePrim(EMPTY_ARRAY, read);
      continue;
    }
    const read = readAt('sse.event' + origin);
    fileObject(got, read, true);
    for (const part of [got.id, got.event, got.data]) if (typeof part === 'string' && part !== '') noteText(part, read, new Set());
  }
}

// The host modules keep their reads only once asked, so tree.js asks as it
// loads: a branch point's reads count from the first one on.
takeHostReads();

// LONG is the length past which a value read two phases ago is forgotten:
// asserting on it then reads as no read, which fails as an earlier read
// would, and the record stays the size of what recent branches read.
const LONG = 200;

function forget() {
  for (const [k, r] of readPrims) if (r.phase < phase - 1 && k.length > LONG) readPrims.delete(k);
}

// answered files one k6/http answer: its status, headers and body, and its
// URL when it is not the one the journey asked for (null: unknown).
function answered(res, asked = null, method = '', sent = null) {
  noteSurfaceCall(res, asked, method);
  if (trace?.action) {
    takeHostReads();
    const h = { action: trace.action, after: rystic.evidencePosition(), at: callSite(), method, status: res?.status };
    if (trace.predicate?.origin === trace.http.length + 1) predicateRead(trace, h, res?.body);
    trace.http.push(h);
    // A private observer reads the original response before returning it.
    // Never forward headers or retain request or response text. (RYS-11949)
    if (trace.w29) {
      try {
        const req = res.request;
        if (req.url === asked && req.method === method && req.body === (sent ?? '')) {
          trace.w29.observe(trace.http.length, h.action, method, asked, res.url, h.status, req.body, res.body);
        }
      } catch {
        // An incomplete journal cannot prove an identity. (RYS-11949)
      }
    }
    if (trace.streamBind && method === 'post' && h.status === 200 && typeof res.body === 'string' && res.url === asked) {
      trace.streams.publish(res.url, res.body, h.after);
    }
    // Only a parsed answer can witness an absent field. Never file
    // undefined itself as a live value in the assertion audit. (RYS-11942)
    if (trace.absence && method === 'get' && h.status === 200 && typeof res.body === 'string') {
      try {
        const row = JSON.parse(res.body);
        if (isObject(row) && !Array.isArray(row) && !(trace.absence in row)) h.absent = trace.absence;
      } catch (_) {
        // No proof from an unreadable or multi-record response. (RYS-11942)
      }
    }
  }
  if (res === null || typeof res !== 'object') return res;
  try {
    fileObject(res, readAt('http.answer'), true);
    notePrim(res.status, readAt('http.status'));
    if (typeof res.status_text === 'string') notePrim(res.status_text, readAt('http.status'));
    for (const [k, v] of Object.entries(res.headers || {})) {
      if (isDateHeader(k)) notePrim(String(v), readAt('http.header'));
      else noteText(String(v), readAt('http.header'), new Set());
    }
    if (typeof res.body === 'string') noteText(res.body, readAt('http.body'), new Set());
    const wanted = typeof asked === 'string' ? asked : asked !== null && typeof asked === 'object' ? asked.url : undefined;
    if (typeof res.url === 'string' && typeof wanted === 'string' && res.url !== wanted) notePrim(res.url, readAt('http.url'));
  } catch (e) {
    // an answer k6 could not read holds nothing to file
  }
  return res;
}

// asText is an address as k6 takes it.
const asText = (url) => (url instanceof WebURL ? url.href : url);

// k6/http's functions are one object every module of the VU shares, so
// filing its answers here files the journey's.
for (const name of ['get', 'post', 'put', 'patch', 'del', 'head', 'options']) {
  const f = http[name];
  if (typeof f === 'function') http[name] = (url, ...rest) => answered(f.call(http, asText(url), ...rest), asText(url), name);
}
{
  const request = http.request;
  http.request = (method, url, ...rest) => answered(request.call(http, method, asText(url), ...rest), asText(url), method, rest[0]);
  const batch = http.batch;
  http.batch = (...args) => {
    const out = batch.apply(http, args);
    if (trace?.action) {
      // Object responses come from a Go map. Keep the input order and
      // use the method k6 actually sent for all batch forms. (RYS-11934)
      for (const key of Object.keys(args[0])) {
        const res = out?.[key];
        answered(res, null, res?.request?.method);
      }
    } else {
      Object.values(out || {}).forEach((res) => answered(res));
    }
    return out;
  };
  const asyncRequest = http.asyncRequest;
  if (typeof asyncRequest === 'function') http.asyncRequest = (method, url, ...rest) => asyncRequest.call(http, method, asText(url), ...rest).then((res) => answered(res, asText(url), method));
}

// A journey reads an address through URL as in a browser. The parts of an
// address the app gave are that read's too, so an expect on one is live;
// with a base, each part is the read's of the address it came from.
function noteParts(given, parts) {
  const read = given === null ? undefined : readPrims.get(primKey(given));
  if (read) for (const part of parts) if (part !== '') notePrim(part, { phase: read.phase, sources: read.sources, count: false });
}

const pairsOf = (params) => [...params].flat();

globalThis.URLSearchParams = class extends URLSearchParams {
  constructor(init = undefined, changed = undefined) {
    super(init, changed);
    takeHostReads();
    if (typeof init === 'string') noteParts(init.replace(/^\?/, ''), pairsOf(this));
  }
};
globalThis.URL = class URL extends WebURL {
  constructor(url, base = undefined) {
    super(url, base);
    takeHostReads();
    const given = String(url);
    const whole = base === undefined || WebURL.canParse(given);
    const place = [this.origin, this.host, this.hostname, this.port];
    noteParts(given, [this.pathname, this.search, this.hash, ...pairsOf(this.searchParams), ...(whole || /^\s*[\\/]{2}/.test(given) ? place : []), ...(whole ? [this.href] : [])]);
    if (!whole) noteParts(String(base), place);
  }
};

// A browser object (a context, page, locator, frame, element, request or
// response) files what its methods return: a value as a dom.<method> read,
// another browser object wrapped the same way. k6 hands some over as Go
// objects whose methods cannot be redefined, so each is reached through an
// empty object's proxy that reads, writes, deletes and lists as the object
// would (RYS-11503).
const unwrapped = new WeakMap();
const unwrap = (v) => unwrapped.get(v) ?? v;
const browserIds = new WeakMap();
let lastBrowserId = 0;
const browserId = (p) => (unwrapped.has(p) ? browserIds.get(p) ?? browserIds.set(p, ++lastBrowserId).get(p) : undefined);

// SELECTS are a page's or frame's methods whose first argument is a
// selector, and SELECTS_IN those of a locator, frame locator or element.
const SELECTS_IN = new Set(['locator', 'frameLocator', '$', '$$', 'waitForSelector']);
const SELECTS = new Set([...SELECTS_IN, 'check', 'uncheck', 'setChecked', 'click', 'dblclick', 'dispatchEvent', 'fill', 'focus',
  'getAttribute', 'hover', 'innerHTML', 'innerText', 'inputValue', 'isChecked', 'isDisabled', 'isEditable', 'isEnabled', 'isHidden',
  'isVisible', 'press', 'selectOption', 'setInputFiles', 'tap', 'textContent', 'type']);
// written is each selector as its journey wrote it, by the one k6 was given.
const written = new Map();

function selecting(o, method, args) {
  if (typeof args[0] !== 'string' || !(typeof o.goto === 'function' ? SELECTS : SELECTS_IN).has(method)) return args;
  const selector = engineSelector(args[0]);
  if (selector === args[0]) return args;
  written.set(selector, args[0]);
  return [selector, ...args.slice(1)];
}

// goQuoted is a text as k6's errors quote it, without the quotes.
const goQuoted = (text) => JSON.stringify(text).slice(1, -1).replace(/[\u00a0\u00ad\u200b]/g, (c) => `\\u${c.charCodeAt(0).toString(16).padStart(4, '0')}`);

// asWritten names each selector in a k6 error as its journey wrote it.
function asWritten(text) {
  let out = text;
  for (const [given, own] of written) out = out.replaceAll(goQuoted(given), () => own).replaceAll(given, () => own);
  return out;
}

function browserObject(o) {
  if (o === null || typeof o !== 'object' || unwrapped.has(o)) return o;
  const p = new Proxy({}, {
    get(_, k) {
      const v = Reflect.get(o, k, o);
      if (typeof v !== 'function') return v;
      return (...args) => browserResult(String(k), v.apply(o, selecting(o, String(k), args).map(unwrap)), args);
    },
    set: (_, k, v) => Reflect.set(o, k, v),
    deleteProperty: (_, k) => Reflect.deleteProperty(o, k),
    has: (_, k) => Reflect.has(o, k),
    ownKeys: () => Reflect.ownKeys(o),
    getOwnPropertyDescriptor: (_, k) => {
      const d = Reflect.getOwnPropertyDescriptor(o, k);
      return d && { ...d, configurable: true };
    },
    getPrototypeOf: () => Reflect.getPrototypeOf(o),
  });
  unwrapped.set(p, o);
  return p;
}

function browserResult(method, out, args = []) {
  if (out !== null && typeof out === 'object' && typeof out.then === 'function') return out.then((x) => browserValue(method, x, args));
  return browserValue(method, out, args);
}

// PAGE_LISTS are the methods whose list of browser objects is the page's
// answer: the elements a selector matched, the frames its document embeds.
// A context's pages are the journey's own (RYS-11015).
const PAGE_LISTS = new Set(['$$', 'all', 'frames', 'childFrames']);

// browserValue: an object with methods is a browser object; anything else
// is a value the page gave. A page list is filed with its length, as
// sse.events files one, and a locator's count as a count (RYS-11015).
function browserValue(method, x, args = []) {
  if (Array.isArray(x) && x.some((e) => hasMethods(e))) {
    const out = x.map((e) => browserValue(method, e));
    if (PAGE_LISTS.has(method)) {
      const read = readAt(`dom.${method}`);
      fileObject(out, read, true);
      notePrim(out.length, { ...read, count: true });
    }
    return out;
  }
  if (hasMethods(x)) return browserObject(x);
  noteValue(x, readAt(`dom.${method}`, method === 'count'), new Set(), dateTexts(method, x, args));
  return x;
}

function hasMethods(x) {
  if (x === null || typeof x !== 'object' || Array.isArray(x)) return false;
  try {
    for (const k in x) if (typeof x[k] === 'function') return true;
    return Object.getOwnPropertyNames(x).some((k) => typeof x[k] === 'function');
  } catch (e) {
    return false;
  }
}

for (const name of ['newContext', 'newPage']) {
  const f = browser[name];
  if (typeof f === 'function') browser[name] = async (...args) => browserObject(await f.apply(browser, args));
}

function exactArray(v, values) {
  return Array.isArray(v) && Object.getPrototypeOf(v) === Array.prototype && v.length === values.length &&
    Reflect.ownKeys(v).length === v.length + 1 && values.every((x, i) => {
      const d = Object.getOwnPropertyDescriptor(v, i);
      return d?.enumerable && d.value === x;
    });
}

// An array must match when expect attributes the read and again at the
// matcher. Neither audit quotations nor new payloads are proof. (RYS-11949)
function literalWitness(a, actual, args, rule) {
  if (!rule || a.action !== rule.action || args.length !== 1 || a.not) return;
  if (rule.values === null) {
    if (a.matcher !== 'toBe' || typeof actual !== 'string' || typeof args[0] !== 'string') return;
    a.subject.text = a.expected[0].text = '[body]';
    if (actual === args[0] && !/[\uD800-\uDFFF]/u.test(actual) && 'sha256:' + sha256(actual, 'hex') === rule.digest) a.literal = rule.digest;
  } else if (a.matcher === 'toEqual' && exactArray(actual, rule.values) && exactArray(args[0], rule.values)) {
    a.literal = rule.digest;
  }
}

// Only native dispatch on this branch's single reviewed socket can bind
// a frame. Calling the journey's own handler is not a receipt. (RYS-11949)
function watchSocket(ws, protocols, params) {
  const t = trace;
  const p = t?.socket;
  if (!p) return;
  const endpoint = 'sha256:' + sha256(ws.url, 'hex');
  if (t.upgrade || endpoint !== p.endpoint || protocols !== undefined || params !== undefined) {
    t.unsupportedSocket = true;
    return;
  }
  t.upgrade = t.action;
  return (e) => {
    try {
      const row = typeof e.data === 'string' && parse(e.data);
      if (trace !== t || e.target !== ws || e.origin !== ws.url || !isObject(row) || !Object.hasOwn(row, p.field)) {
        t.unsupportedSocket = true;
      } else if (!t.ready && row[p.field] === p.ready && t.action === t.upgrade) {
        // The verified ready frame and the delivery share one socket
        // source. Both can supply the same primitive. (RYS-11949)
        t.ready = true;
        return true;
      } else if (t.ready && !t.delivery && row[p.field] === p.event) {
        t.delivery = t.action;
        t.frame = row;
        t.endpoint = endpoint;
        return true;
      } else {
        t.unsupportedSocket = true;
      }
    } catch {
      t.unsupportedSocket = true;
    }
  };
}

function bindSocket(a, actual, position) {
  const p = trace.socket;
  if (!p || !a.subject.origins.includes('ws.message@1')) return;
  const field = p.fields[position];
  const matches = position === p.length
    ? deepEqual(actual, [trace.frame])
    : field && Object.hasOwn(trace.frame, field) && deepEqual(actual, trace.frame[field]);
  if (!matches || trace.delivery !== a.action) trace.unsupportedSocket = true;
}

// listening is a WebSocket whose handlers file each text message, and a
// close's code and reason, before they run. A close is the app's unless its
// code is the one the body's first close() of the open socket sent, as k6
// sends it (an integer, 1000 for none), or one no frame carries (1005, 1006,
// 1015). Each handler's event names this proxy as its target, so the body
// closes through it. The socket's own properties cannot be redefined, so it
// is reached through an empty object's proxy (RYS-11037).
function listening(ws, observe) {
  let asked = null;
  let self = null;
  const handler = (type, fn) =>
    typeof fn !== 'function'
      ? fn
      : function (e) {
          if (type === 'message') {
            const source = observe?.(e) ? 'ws.message@1' : 'ws.message';
            if (e && typeof e.data === 'string') noteText(e.data, readAt(source), new Set());
          }
          if (type === 'close' && e && typeof e.code === 'number' && e.code !== asked && ![1005, 1006, 1015].includes(e.code)) {
            const read = readAt('ws.close');
            notePrim(e.code, read);
            if (typeof e.reason === 'string' && e.reason !== '') noteText(e.reason, read, new Set());
          }
          const seen = e && typeof e === 'object' ? new Proxy(e, { get: (o, k) => (k === 'target' ? self : o[k]) }) : e;
          return fn.call(this, seen);
        };
  self = new Proxy(
    {},
    {
      get(_, k) {
        if (k === 'addEventListener') return (type, fn, ...rest) => ws.addEventListener(type, handler(type, fn), ...rest);
        if (k === 'close')
          return (code, ...rest) => {
            const open = ws.readyState < 2;
            const n = Math.trunc(Number(code ?? 0));
            const sent = Number.isFinite(n) && n !== 0 ? n : 1000;
            const done = ws.close(sent, ...rest);
            if (open && asked === null) asked = sent;
            return done;
          };
        return ws[k];
      },
      set(_, k, v) {
        ws[k] = typeof k === 'string' && k.startsWith('on') ? handler(k.slice(2), v) : v;
        return true;
      },
      has: (_, k) => k in ws,
    },
  );
  return self;
}

// originOf is the read that returned v: the object itself while intact, a
// value read by value, or, for a container the journey built or changed, its
// members' reads, the earliest phase deciding; a list of strings that is a
// read object's key set is that read's when later, both reads' in a tie
// (RYS-10887, RYS-10914). undefined and a function are never read.
function originOf(v, seen, memo = new Map()) {
  if (v === undefined || typeof v === 'function') return null;
  if (v instanceof WebURL) return originOf(v.href, seen, memo);
  if (v === null || typeof v !== 'object') return readPrims.get(primKey(v)) ?? null;
  const own = readObjects.get(v);
  if (own && intact(v, memo)) return own;
  if (seen.has(v)) return null;
  seen.add(v);
  let members;
  if (Array.isArray(v)) members = [...v];
  else if (v instanceof Map || v instanceof Set) members = [...v.values()];
  else if (Object.getPrototypeOf(v) === Object.prototype || Object.getPrototypeOf(v) === null) members = Object.values(v);
  else return null;
  if (members.length === 0) return readPrims.get(primKey(Array.isArray(v) || v instanceof Set ? EMPTY_ARRAY : EMPTY_OBJECT)) ?? null;
  const keys = Array.isArray(v) && members.every((m) => typeof m === 'string') ? readPrims.get(keySet(members)) ?? null : null;
  let out = null;
  for (const m of members) {
    const o = originOf(m, seen, memo);
    if (o === null) return keys;
    if (out === null) out = { phase: o.phase, sources: new Set(o.sources), count: false };
    else {
      o.sources.forEach((x) => out.sources.add(x));
      out.phase = Math.min(out.phase, o.phase);
    }
  }
  if (keys === null || keys.phase < out.phase) return out;
  if (keys.phase > out.phase) return keys;
  keys.sources.forEach((x) => out.sources.add(x));
  return out;
}

// QUOTE is how much of a value the trace quotes: a finding names a value
// for a person to read, it never carries it whole.
const QUOTE = 200;
const typeOf = (v) => (v === null ? 'null' : Array.isArray(v) ? 'array' : typeof v);

function described(v) {
  let text = show(v);
  if (text.length > QUOTE) text = `${text.slice(0, QUOTE)}…`;
  const out = { type: typeOf(v), text };
  if (typeof v === 'number') out.num = v;
  return out;
}

// callSite is the file, line and column of the call into k6-rystic's own
// modules, this file's folder, as k6's stack gives them: the journey's own
// lines, also for an expect a shortcut runs (RYS-11663).
function callSite() {
  const frames = String(new Error().stack || '').split('\n').map((l) => /((?:file:\/\/)?\/\S+?):(\d+):(\d+)(?:\(\d+\))?\)?$/.exec(l.trim()));
  const own = frames.find((m) => m !== null);
  const folder = own === undefined ? '' : own[1].slice(0, own[1].lastIndexOf('/') + 1);
  const caller = frames.find((m) => m !== null && own !== undefined && !m[1].startsWith(folder));
  return caller ? `${caller[1]}:${caller[2]}:${caller[3]}` : '';
}

// recording is an expect's record in the running branch's trace, or null
// outside a branch body.
function recording(actual) {
  if (trace === null) return null;
  takeHostReads();
  const subject = described(actual);
  const o = originOf(actual, new Set());
  subject.sources = o === null ? [] : [...o.sources].sort();
  if (trace.action) {
    subject.origins = subject.sources;
    subject.sources = [...new Set(subject.origins.map((s) => s.split('@')[0]))].sort();
  }
  subject.live = o !== null && o.phase === trace.phase;
  if (o !== null && o.count) subject.count = true;
  const rec = { trace, subject, at: callSite() };
  if (trace.w29) {
    try {
      const count = Array.isArray(actual) ? actual.length : -1;
      const id = count === 1 ? actual[0]?.id : actual;
      trace.w29.check(trace.count + 1, trace.action, rec.at, count, typeof id === 'string' ? id : '');
    } catch {
      // The matcher still runs. A missing subject never binds. (RYS-11949)
    }
  }
  if (trace.literals || trace.socket) {
    rec.position = rec.at.split(':').slice(-2).join(':');
    const rule = trace.literals?.[rec.position];
    try {
      if (rule && (rule.values === null || exactArray(actual, rule.values))) rec.rule = rule;
    } catch {
      // An unreadable operand cannot prove equality. (RYS-11949)
    }
  }
  return rec;
}

// matchesEvery says a pattern matches every string: it matches the empty
// one with nothing that looks past its start (an end anchor, a lookaround,
// a word boundary), so it matches at the start of any string.
function matchesEvery(re) {
  return !/\$|\(\?<?[=!]|\\[bB]/.test(re.source) && new RegExp(re.source, re.flags.replace(/[gy]/g, '')).test('');
}

function expectedOf(x, actual) {
  const out = described(x);
  if (x !== null && typeof x === 'object' && x === actual) out.same = true;
  if (x instanceof RegExp && matchesEvery(x)) out.every = true;
  return out;
}

// Numeric selectors require array positions, not lookalike object keys.
// Only the response bit travels with the HTTP record. (RYS-11949)
function predicateRead(t, h, body) {
  const p = t.predicate;
  if (typeof body !== 'string') return;
  try {
    let value = parse(body);
    for (const key of p.subject) {
      if (/^[0-9]+$/.test(key) ? !Array.isArray(value) : !isObject(value)) return;
      if (!Object.prototype.hasOwnProperty.call(value, key)) return;
      value = value[key];
    }
    if (p.prefix && typeof value === 'string' && stringify(value).length <= QUOTE) h.predicate = value.startsWith(p.prefix);
    else if (p.missing && isObject(value)) h.predicate = hasPath(value, p.missing)[0];
    else return;
    t.predicateValue = value;
  } catch (_) {
    // No witness from an unreadable answer. (RYS-11949)
  }
}

// Require the entire JSON subvalue, not the audit's clipped description
// or a collection of leaves that happened to have live origins. (RYS-11949)
function witnessPredicate(a, actual, arg, t) {
  const p = t.predicate;
  if (!a.at.endsWith(':' + p.site) || a.expected.length !== 1) return;
  const value = t.predicateValue;
  if (p.prefix && typeof value === 'string' && value === actual &&
      arg instanceof RegExp && arg.flags === '' && arg.source === '^' + p.prefix) {
    a.predicateBound = true;
  } else if (p.missing && arg === p.missing && isObject(value)) {
    try {
      a.predicateBound = canonical(value) === canonical(actual);
    } catch (_) {
      // Cycles and accessors are not a JSON observation. (RYS-11949)
    }
  }
}

// matchers are expect's matchers on actual. Given rec, each one enters the
// branch's trace as failed before it judges and is marked passed after, so
// an expect whose throw the body caught stays failed (RYS-10570).
function matchers(actual, what, negated, rec) {
  const c = (pass, wanted, unjudged = null) => check(actual, what, negated, pass, wanted, unjudged);
  // only runs judge when the values can be judged, so it never throws a TypeError of its own.
  const judge = (ok, why, judged, wanted) => (ok ? c(judged(), wanted) : c(false, wanted, why));
  const compare = (n, holds, wanted) => {
    const dates = isDate(actual) && isDate(n);
    judge(
      (isNumber(actual) && isNumber(n)) || dates,
      () => `expected two numbers or two dates to compare, got ${show(actual)} and ${show(n)}`,
      () => (dates ? holds(actual.getTime(), n.getTime()) : holds(actual, n)),
      wanted,
    );
  };
  const m = {
    toBe: (v) => c(Object.is(actual, v), () => `to be ${show(v)}`),
    toEqual: (v) => c(deepEqual(actual, v), () => `to equal ${show(v)}`),
    toContain: (v) =>
      judge(typeof actual === 'string' || Array.isArray(actual), () => `expected a string or an array, got ${show(actual)}`, () => contains(actual, v), () => `to contain ${show(v)}`),
    toMatch: (p) =>
      judge(
        typeof actual === 'string' && (p instanceof RegExp || typeof p === 'string'),
        () => `expected a string and a RegExp or string to match, got ${show(actual)} and ${show(p)}`,
        () => matches(actual, p),
        () => `to match ${show(p)}`,
      ),
    toBeGreaterThan: (n) => compare(n, (a, b) => a > b, () => `to be greater than ${show(n)}`),
    toBeGreaterThanOrEqual: (n) => compare(n, (a, b) => a >= b, () => `to be at least ${show(n)}`),
    toBeLessThan: (n) => compare(n, (a, b) => a < b, () => `to be less than ${show(n)}`),
    toBeLessThanOrEqual: (n) => compare(n, (a, b) => a <= b, () => `to be at most ${show(n)}`),
    toBeTruthy: () => c(Boolean(actual), 'to be truthy'),
    toBeFalsy: () => c(!actual, 'to be falsy'),
    toBeNull: () => c(actual === null, 'to be null'),
    toBeUndefined: () => c(actual === undefined, 'to be undefined'),
    toBeDefined: () => c(actual !== undefined, 'to be defined'),
    toHaveLength: (n) =>
      judge(
        actual !== null && actual !== undefined && typeof actual.length === 'number' && typeof n === 'number',
        () => `expected a value with a length and a number, got ${show(actual)} and ${show(n)}`,
        () => actual.length === n,
        () => `to have length ${show(n)}`,
      ),
    toHaveProperty: (key, ...value) => {
      const wanted = () => `to have property ${show(key)}${value.length ? ` equal to ${show(value[0])}` : ''}`;
      judge(actual !== null && actual !== undefined, () => `expected a value to look into, got ${show(actual)}`, () => {
        const [found, got] = hasPath(actual, key);
        return found && (!value.length || deepEqual(got, value[0]));
      }, wanted);
    },
  };
  if (rec !== null) {
    for (const [name, fn] of Object.entries(m)) {
      m[name] = (...args) => {
        const a = { matcher: name, not: negated, outcome: 'failed', at: rec.at, subject: rec.subject, expected: args.map((x) => expectedOf(x, actual)) };
        if (what !== undefined) a.what = String(what);
        if (rec.trace.action) {
          rec.trace.count += 1;
          a.action = rec.trace.action;
          if (rec.trace.predicate) witnessPredicate(a, actual, args[0], rec.trace);
          if (rec.position && rec.trace === trace) {
            try {
              literalWitness(a, actual, args, rec.rule);
              bindSocket(a, actual, rec.position);
            } catch {
              rec.trace.unsupportedSocket = true;
              delete a.literal;
            }
          }
          if (name === 'toHaveLength' && (typeof actual === 'string' || Array.isArray(actual))) a.length = actual.length;
        }
        rec.trace.assertions.push(a);
        try {
          fn(...args);
          a.outcome = 'passed';
        } finally {
          if (rec.trace.streams) rec.trace.streams.check(a);
        }
      };
    }
  }
  if (!negated) m.not = matchers(actual, what, true, rec);
  return m;
}

/** Expectations on `actual`; `what` names it in the failure. A failure throws and halts the branch. */
export function expect(actual, what) {
  return matchers(actual, what, false, recording(actual));
}

// Diagnostic payload caps stay well below the runner bridge's 16 MiB maxCall
// limit (ingest/internal/journeyrun/bridge.go) so branchEnd is never refused
// with HTTP 400 and drops the verdict: a 5 MiB PNG base64-encodes to ~6.7 MiB,
// and 64 KiB DOM keeps visible markup without letting multi-MiB SPA bundles
// overflow maxCall.
const DIAG_DOM_MAX = 64 * 1024;
const DIAG_PNG_MAX = 5 * 1024 * 1024;
// 1/3 of ingest/internal/journeyrun/run.go's default Grace = 15s shutdown
// window, bounding capture so a wedged page still leaves headroom to close and
// report branchEnd before the runner fences the worker.
const DIAG_CAPTURE_MS = 5000;
// Bounds Page:Close and Context:Close so a wedged Chromium page cannot stall
// branchEnd indefinitely; leaves headroom inside DefaultTeardownTimeout = 15s. (RYS-12216)
const CLOSE_TIMEOUT_MS = 5000;
const B64_CHARS = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';

function bytesToBase64(data) {
  let bytes;
  if (data instanceof Uint8Array) bytes = data;
  else if (data instanceof ArrayBuffer) bytes = new Uint8Array(data);
  else if (ArrayBuffer.isView(data)) bytes = new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
  else if (Array.isArray(data)) bytes = Uint8Array.from(data);
  else return '';
  if (bytes.length === 0 || bytes.length > DIAG_PNG_MAX) return '';
  let out = '';
  for (let i = 0; i < bytes.length; i += 3) {
    const a = bytes[i];
    const b = i + 1 < bytes.length ? bytes[i + 1] : 0;
    const c = i + 2 < bytes.length ? bytes[i + 2] : 0;
    const n = (a << 16) | (b << 8) | c;
    out += B64_CHARS[(n >> 18) & 63];
    out += B64_CHARS[(n >> 12) & 63];
    out += i + 1 < bytes.length ? B64_CHARS[(n >> 6) & 63] : '=';
    out += i + 2 < bytes.length ? B64_CHARS[n & 63] : '=';
  }
  return out;
}

// scope is what one prefix or branch body gets: the browser contexts and
// WebSockets it opens, all closed when it ends however it ends, and the
// steps it names.
function scope(name, steps) {
  const contexts = [];
  const pages = [];
  const sockets = [];
  const trackPage = (p) => {
    if (p) pages.push(p);
    return p;
  };
  const newContext = async (opts) => {
    const c = await browser.newContext(opts);
    contexts.push(c);
    if (typeof c.newPage === 'function') {
      const origNewPage = c.newPage.bind(c);
      c.newPage = async (...args) => trackPage(await origNewPage(...args));
    }
    return c;
  };
  return {
    ctx: {
      name,
      newContext,
      newPage: async (opts) => (await newContext(opts)).newPage(),
      webSocket: (url, protocols, params) => {
        const socket = new WebSocket(url, protocols, params);
        const ws = listening(socket, watchSocket(socket, protocols, params));
        sockets.push(ws);
        return ws;
      },
      step: async (title, fn) => {
        steps.push(title);
        if (trace?.action) rystic.evidenceAction(++trace.action);
        return fn();
      },
    },
    async capturePage() {
      if (pages.length === 0 && contexts.length === 0) return null;
      const candidates = [...pages];
      for (const c of contexts) {
        try {
          if (typeof c.pages === 'function') {
            for (const p of c.pages() || []) {
              if (!candidates.includes(p)) candidates.push(p);
            }
          }
        } catch (e) {
          // ignore closed context
        }
      }
      let page = null;
      for (let i = candidates.length - 1; i >= 0; i--) {
        const p = candidates[i];
        try {
          if (typeof p.isClosed === 'function' && p.isClosed()) continue;
        } catch (e) {
          continue;
        }
        page = p;
        break;
      }
      if (!page) return null;
      const out = {};
      let timer;
      const cap = (async () => {
        try {
          if (typeof page.url === 'function') {
            const u = page.url();
            if (typeof u === 'string' && u) out.url = u;
          }
        } catch (e) {
          // best-effort URL
        }
        try {
          if (typeof page.content === 'function') {
            const html = await page.content();
            if (typeof html === 'string' && html) {
              out.dom = html.length > DIAG_DOM_MAX ? html.slice(0, DIAG_DOM_MAX) : html;
            }
          }
        } catch (e) {
          // best-effort DOM
        }
        try {
          if (typeof page.screenshot === 'function') {
            const raw = await page.screenshot();
            const b64 = bytesToBase64(raw);
            if (b64) out.screenshot_base64 = b64;
          }
        } catch (e) {
          // best-effort screenshot
        }
        return Object.keys(out).length > 0 ? out : null;
      })();
      const timeout = new Promise((resolve) => {
        timer = setTimeout(() => resolve(Object.keys(out).length > 0 ? { ...out } : null), DIAG_CAPTURE_MS);
      });
      try {
        return await Promise.race([cap, timeout]);
      } catch (e) {
        return Object.keys(out).length > 0 ? { ...out } : null;
      } finally {
        clearTimeout(timer);
      }
    },
    async close() {
      for (const ws of sockets.splice(0)) {
        try {
          if (ws.readyState !== 3) ws.close();
        } catch (e) {
          // a socket the body closed already
        }
      }
      // k6 holds the VU's event loop open for a routed page until the page
      // itself closes, whatever closes its context (RYS-11663).
      const open = pages.splice(0);
      for (const c of contexts) {
        try {
          for (const p of c.pages() || []) if (!open.includes(p)) open.push(p);
        } catch (e) {
          // a context the body closed already
        }
      }
      const closing = (async () => {
        for (const p of open) {
          try {
            await p.close();
          } catch (e) {
            // a page the body closed already
          }
        }
        for (const c of contexts.splice(0)) {
          try {
            await c.close();
          } catch (e) {
            // a context the body closed already
          }
        }
        return false;
      })();
      let timer;
      const timeout = new Promise((resolve) => {
        timer = setTimeout(() => resolve(true), CLOSE_TIMEOUT_MS);
      });
      try {
        return await Promise.race([closing, timeout]);
      } finally {
        clearTimeout(timer);
      }
    },
  };
}

// MAX_TIMER is the longest delay a timer holds; a longer deadline waits in
// steps of it, since a longer delay fires at once (RYS-10561).
const MAX_TIMER = 2 ** 31 - 1;

// within runs body under the runner's deadline (ms, or null for none),
// counted from the body's start, its synchronous part included. A synchronous
// call can hold the event loop past the deadline so the timer cannot fire
// first; the clock then decides, whatever the body did. Late is past
// started + ms, the millisecond the module fences the runner off at.
async function within(body, ms, what) {
  const started = Date.now();
  rystic.deadline(ms === null ? null : started + ms);
  const run = (async () => body())();
  if (ms === null) return run;
  const over = () => Date.now() > started + ms;
  const late = () => pastDeadline(`${what}: no result within ${ms}ms`);
  let timer;
  const timeout = new Promise((_, reject) => {
    const arm = () => {
      if (over()) reject(late());
      else timer = setTimeout(arm, Math.min(started + ms - Date.now() + 1, MAX_TIMER));
    };
    arm();
  });
  try {
    await Promise.race([run, timeout]);
  } catch (e) {
    if (expired.has(e) || !over()) throw e;
    throw late();
  } finally {
    clearTimeout(timer);
  }
  if (over()) throw late();
}

const isObject = (v) => v !== null && typeof v === 'object' && !Array.isArray(v);

// hasDeadline: the runner gives a deadline as a positive integer of
// milliseconds, or null for none; a missing or ill-typed one is not "none".
function hasDeadline(answer) {
  const ms = answer.timeout_ms;
  return Object.prototype.hasOwnProperty.call(answer, 'timeout_ms') && (ms === null || (Number.isInteger(ms) && ms > 0));
}

function malformed(verb, answer, shape) {
  return new Error(`rystic.${verb} answered ${show(answer)}, not ${shape}`);
}

// message and stackOf read a thrown value, which may throw on being read:
// message then ends in a fixed string, stackOf in no stack.
function message(e) {
  try {
    return asWritten(String((e && e.message) || e));
  } catch (err) {
    // falls through to show
  }
  try {
    return show(e);
  } catch (err) {
    return 'a thrown value with no string form';
  }
}

function stackOf(e) {
  try {
    return e && e.stack ? String(e.stack) : undefined;
  } catch (err) {
    return undefined;
  }
}

// ended sends a body's end report. A body past its deadline (timeout) is still
// running, so the worker stops for it whether or not the report goes through.
function ended(report, timeout) {
  try {
    report();
  } catch (e) {
    if (timeout === null) throw e;
    throw pastDeadline(`${timeout.message}; its end report failed: ${message(e)}`);
  }
  if (timeout !== null) throw timeout;
}

const MAX_SURFACE_CALLS = 500;
let surfaceCalls = null;
let surfaceTruncated = false;

function startSurfaceCapture(privateMode) {
  surfaceCalls = privateMode ? null : new Map();
  surfaceTruncated = false;
}

function flushSurfaceCapture(report) {
  if (surfaceCalls !== null && surfaceCalls.size > 0) {
    report.surface_calls = [...surfaceCalls.values()];
  }
  if (surfaceTruncated) {
    report.surface_truncated = true;
  }
  surfaceCalls = null;
  surfaceTruncated = false;
}

// A captured prefix has its own read phase. A branch always has the
// ordinary audit trace even when evidence is off. (RYS-11934)
function startTrace(capture, absence, begin) {
  takeHostReads();
  phase += 1;
  forget();
  trace = { phase, assertions: [] };
  if (capture) {
    trace.action = 1;
    trace.http = [];
    trace.predicate = begin?.predicate;
    trace.privateFailure = begin?.privateFailure;
    if (typeof begin?.w29?.observe === 'function') trace.w29 = begin.w29;
    trace.absence = absence;
    trace.literals = begin?.literals;
    trace.socket = begin?.socket;
    trace.streams = begin?.streams;
    trace.streamBind = begin?.stream_bind;
    trace.reads = new Map();
    trace.count = 0;
    rystic.evidenceAction(trace.action);
  }
}

function endTrace(report) {
  if (trace?.action) {
    if (trace.streams) takeHostReads();
    if (trace.w29) {
      // Numeric checks and the two refusal literals are public. Keep
      // all other string and collection previews out of the bridge. (RYS-11949)
      for (const a of trace.assertions) {
        for (const v of [a.subject, ...a.expected]) {
          if (v.type === 'string' && v.text !== '""' && !trace.w29.safe?.some((text) => stringify(text) === v.text)) v.text = '"[private]"';
          if ((v.type === 'array' && v.text !== '[]') || (v.type === 'object' && v.text !== '{}')) v.text = '[private]';
        }
      }
    }
    report.trace = { assertions: trace.assertions, count: trace.count, actions: trace.action, http: trace.http };
    if (trace.delivery && !trace.unsupportedSocket) {
      report.trace.socket = { endpoint: trace.endpoint, open: trace.upgrade, action: trace.delivery };
    }
    rystic.evidenceAction(0);
  }
  trace = null;
}

// notifyClosing arms the runner's SIGKILL teardown watchdog before post-body
// diagnostics and Page:Close run, even when BranchTimeout is 0. (RYS-12216)
function notifyClosing(path) {
  if (typeof rystic.branchClosing !== 'function') return;
  try {
    rystic.branchClosing(path);
  } catch (e) {
    // Older runners without branchClosing or already-fenced workers ignore it.
  }
}

// enter builds a branch point on this copy when the runner says it is
// missing; the runner has then put the copy in the parent's state.
async function enter(name) {
  const begin = rystic.branchPointBegin(name);
  if (!isObject(begin) || typeof begin.run !== 'boolean' || (begin.run && !hasDeadline(begin))) {
    throw malformed('branchPointBegin', begin, '{ run: a boolean, timeout_ms: a positive integer or null }');
  }
  if (!begin.run) return;
  const started = Date.now();
  const s = scope(name, []);
  startSurfaceCapture(Boolean(begin.privateFailure));
  if (begin.capture === true) startTrace(true, undefined, begin.w29 ? begin : undefined);
  // failed, not error, says whether the body threw: it may throw null.
  let failed = false;
  let error;
  let closeTimedOut = false;
  try {
    await within(() => points.get(name).run(s.ctx), begin.timeout_ms, `branch point ${name}`);
  } catch (e) {
    failed = true;
    error = e;
  } finally {
    notifyClosing(name);
    closeTimedOut = Boolean(await s.close());
  }
  const outcome = { ok: !failed, ms: Date.now() - started };
  if (failed) outcome.error = begin.privateFailure ? 'Private setup values withheld' : message(error);
  if (closeTimedOut) outcome.teardown_timed_out = true;
  endTrace(outcome);
  flushSurfaceCapture(outcome);
  const late = expired.has(error)
    ? error
    : closeTimedOut
      ? pastDeadline(`branch point ${name} browser teardown timed out: this worker stops`)
      : null;
  ended(() => rystic.branchPointEnd(name, outcome), late);
  if (failed) {
    const e = new Error(`branch point ${name} failed: ${outcome.error}`);
    if (!begin.privateFailure) e.stack = stackOf(error) || e.stack;
    throw e;
  }
}

// runBranch builds the missing prefixes, runs the leaf and reports it. It
// throws a TimeoutError when the branch or one of its prefixes timed out.
async function runBranch(path) {
  const started = Date.now();
  const verdict = { status: 'passed', steps: [] };
  const b = branches.get(path);
  const s = scope(path, verdict.steps);
  let closeTimedOut = false;
  try {
    if (!b) throw new Error(`branch ${path} is not declared in this script`);
    for (const name of b.at === null ? [] : chain(b.at)) await enter(name);
    const begin = rystic.branchBegin(path, sse);
    if (!isObject(begin) || !hasDeadline(begin)) {
      throw malformed('branchBegin', begin, '{ timeout_ms: a positive integer or null }');
    }
    startSurfaceCapture(Boolean(begin.privateFailure));
    startTrace(begin.capture === true, begin.absence, begin);
    verdict.trace = { assertions: trace.assertions };
    await within(() => b.fn(s.ctx), begin.timeout_ms, `branch ${path}`);
  } catch (e) {
    verdict.status = expired.has(e) ? 'timedOut' : 'failed';
    if (trace?.privateFailure) {
      // Both the error and its stack can quote the private subject. (RYS-11949)
      verdict.error = 'Branch failed; private assertion values withheld';
      if (trace.w29?.wait && message(e) === trace.w29.wait) verdict.error = trace.w29.wait;
    } else {
      verdict.error = message(e);
      const stack = stackOf(e);
      if (stack) verdict.stack = stack;
    }
  } finally {
    endTrace(verdict);
    flushSurfaceCapture(verdict);
    notifyClosing(path);
    try {
      const ui = await s.capturePage();
      if (ui) verdict.ui = ui;
    } catch (diagErr) {
      // failure diagnostics must never mask the branch outcome
    }
    closeTimedOut = Boolean(await s.close());
  }
  verdict.ms = Date.now() - started;
  if (closeTimedOut) verdict.teardown_timed_out = true;
  const late = verdict.status === 'timedOut'
    ? pastDeadline(`branch ${path} timed out: this worker stops`)
    : closeTimedOut
      ? pastDeadline(`branch ${path} browser teardown timed out: this worker stops`)
      : null;
  ended(() => rystic.branchEnd(path, verdict), late);
}

/**
 * The journey's default function. With RYSTIC_LIST_ONLY=1 it sends the
 * declared tree to the runner and runs nothing; otherwise it runs the
 * branches the runner's queue gives this copy until the queue is empty.
 */
export async function run() {
  try {
    await work();
  } catch (e) {
    // A body past its deadline cannot be cancelled: the worker stops (k6 exits
    // 108) before what it left running reaches the runner, which starts another.
    if (expired.has(e)) exec.test.abort(message(e));
    // Any other error fails the run (k6 exits 110) and ends the iteration, and
    // with it whatever a body left running.
    exec.test.fail();
    throw e;
  }
}

// work runs the list, or the queue until it is empty.
async function work() {
  validate();
  if (__ENV.RYSTIC_LIST_ONLY === '1') {
    rystic.registerTree({
      branch_points: [...points.values()].map((p) => ({ name: p.name, parent: p.parent })),
      branches: [...branches.values()].map((b) => ({
        path: b.path,
        at: b.at,
        timeout_ms: b.timeoutMs,
        ...(b.notPossible === null ? {} : { not_possible: { lacks: b.notPossible.lacks, why: b.notPossible.why } }),
      })),
    });
    return;
  }
  for (;;) {
    const next = rystic.nextBranch();
    if (next === null || next === undefined) return;
    if (!isObject(next) || typeof next.path !== 'string' || next.path === '') {
      throw malformed('nextBranch', next, '{ path: a non-empty string } or null');
    }
    await runBranch(next.path);
  }
}
