// The web platform parts k6 lacks. tree.js installs URL and URLSearchParams
// as globals and hands each selector a journey gives a page to
// engineSelector.

const PORTS = { 'http:': '80', 'https:': '443', 'ws:': '80', 'wss:': '443', 'ftp:': '21', 'file:': '' };
const isSpecial = (protocol) => Object.prototype.hasOwnProperty.call(PORTS, protocol);

// escaped percent-encodes what `keep` does not match, leaving escapes as
// they are; a lone surrogate reads as U+FFFD, as a browser writes it.
function escaped(text, keep) {
  return Array.from(text, (c) => {
    if (c === '%' || keep.test(c)) return c;
    return c.length === 1 && c >= '\ud800' && c <= '\udfff' ? '%EF%BF%BD' : hex(c);
  }).join('');
}

const hex = (c) => encodeURIComponent(c).replace(/^[^%]$/, (x) => `%${x.charCodeAt(0).toString(16).toUpperCase().padStart(2, '0')}`);

const PATH = /[^\u0000-\u0020"#<>?`{}^\u007f-\u{10ffff}]/u;
const QUERY = /[^\u0000-\u0020"#<>\u007f-\u{10ffff}]/u;
const HASH = /[^\u0000-\u0020"<>`\u007f-\u{10ffff}]/u;
const USER = /[^\u0000-\u0020"#<>?`{}/:;=@[\\\]^|\u007f-\u{10ffff}]/u;

// queryText is a query's own escapes: a special URL's also escapes '.
const queryText = (text, protocol) => escaped(text, QUERY).replace(/'/g, isSpecial(protocol) ? '%27' : "'");

function resolved(segments) {
  const out = [];
  segments.forEach((s, i) => {
    const plain = s.replace(/%2e/gi, '.');
    const last = i === segments.length - 1;
    if (plain === '..') {
      out.pop();
      if (last) out.push('');
    } else if (plain === '.') {
      if (last) out.push('');
    } else out.push(s);
  });
  return out;
}

const pathText = (path, protocol) => `/${resolved(escaped(isSpecial(protocol) ? path.replace(/\\/g, '/') : path, PATH).replace(/^\//, '').split('/')).join('/')}`;

function hostText(host, protocol) {
  if (host.startsWith('[') ? !/^\[[0-9a-f:.]+\]$/i.test(host) : /[\u0000-\u0020#/:<>?@[\\\]^|%\u007f-\uffff]/.test(host)) return null;
  return isSpecial(protocol) ? host.toLowerCase() : host;
}

function portText(port, protocol) {
  if (port === '' || port === undefined) return '';
  if (!/^\d+$/.test(port) || Number(port) > 65535) return null;
  const n = String(Number(port));
  return n === PORTS[protocol] ? '' : n;
}

// parsed is a URL's parts, or null for text that is no URL.
function parsed(input, base) {
  const text = input.replace(/^[\u0000-\u0020]+|[\u0000-\u0020]+$/g, '').replace(/[\t\n\r]/g, '');
  const [, beforeHash, hash] = /^([^#]*)(#[^]*)?$/.exec(text);
  const [, before, query] = /^([^?]*)(\?[^]*)?$/.exec(beforeHash);
  const scheme = /^([a-z][a-z0-9+.-]*):/i.exec(before);
  let protocol = scheme === null ? null : `${scheme[1].toLowerCase()}:`;
  let rest = scheme === null ? before : before.slice(scheme[0].length);
  const slashes = (p) => (isSpecial(p) ? rest.replace(/\\/g, '/') : rest);
  const out = { username: '', password: '', host: '', port: '', opaque: false };
  const end = (path, q) => {
    out.pathname = path;
    out.search = q === undefined || q === '' ? '' : `?${queryText(q.slice(1), protocol)}`;
    out.hash = hash === undefined ? '' : `#${escaped(hash.slice(1), HASH)}`;
    return Object.assign(out, { protocol });
  };
  const relative = protocol === null || (base !== null && protocol === base.protocol && isSpecial(protocol) && !/^[/\\]{2}/.test(rest));
  if (relative) {
    if (base === null) return null;
    if (base.opaque) return before === '' && query === undefined && hash !== undefined ? { ...base, hash: `#${escaped(hash.slice(1), HASH)}` } : null;
    protocol = base.protocol;
    rest = slashes(protocol);
    if (!rest.startsWith('//')) {
      Object.assign(out, { username: base.username, password: base.password, host: base.host, port: base.port });
      if (rest === '') return end(base.pathname, query ?? base.search);
      return end(pathText(rest.startsWith('/') ? rest : base.pathname.replace(/[^/]*$/, '') + rest, protocol), query);
    }
  }
  rest = slashes(protocol);
  if (isSpecial(protocol) && protocol !== 'file:') rest = `//${rest.replace(/^\/+/, '')}`;
  if (!rest.startsWith('//')) {
    if (rest.startsWith('/')) return end(pathText(rest, protocol), query);
    if (protocol === 'file:') return end(pathText(rest, protocol), query);
    out.opaque = true;
    return end(escaped(rest, /[^\u0000-\u001f\u007f-\u{10ffff}]/u), query);
  }
  const [, authority, path] = /^\/\/([^/]*)([^]*)$/.exec(rest);
  const at = authority.lastIndexOf('@');
  if (at >= 0) {
    const [, user, password] = /^([^:]*):?([^]*)$/.exec(authority.slice(0, at));
    out.username = escaped(user, USER);
    out.password = escaped(password, USER);
  }
  const place = /^(\[[^\]]*\]|[^:]*)(?::([^]*))?$/.exec(authority.slice(at + 1));
  if (place === null) return null;
  out.host = hostText(place[1], protocol);
  out.port = portText(place[2], protocol);
  if (out.host === null || out.port === null || (out.host === '' && isSpecial(protocol) && protocol !== 'file:')) return null;
  return end(path === '' && !isSpecial(protocol) ? '' : pathText(path, protocol), query);
}

const formEscape = (text) => text.split('%').map((s) => escaped(s, /[A-Za-z0-9*._ -]/)).join('%25').replace(/ /g, '+');

function formDecode(text) {
  const spaced = text.replace(/\+/g, ' ');
  return spaced.replace(/(?:%[0-9a-f]{2})+/gi, (run) => {
    try {
      return decodeURIComponent(run);
    } catch (e) {
      return run.replace(/(?:%[0-7][0-9a-f])+/gi, (ascii) => decodeURIComponent(ascii)).replace(/(?:%[89a-f][0-9a-f])+/gi, '\ufffd');
    }
  });
}

const formPairs = (text) =>
  text.replace(/^\?/, '').split('&').filter((s) => s !== '').map((s) => {
    const i = s.indexOf('=');
    return i < 0 ? [formDecode(s), ''] : [formDecode(s.slice(0, i)), formDecode(s.slice(i + 1))];
  });

// refill gives a URL's own params the pairs of its new query.
let refill;

/** The web's URLSearchParams. */
export class URLSearchParams {
  #pairs;
  #changed = () => {};
  static {
    refill = (params, text) => {
      if (params !== null) params.#pairs = formPairs(text);
    };
  }

  constructor(init = '', changed = undefined) {
    if (init !== null && typeof init === 'object') {
      const entries = typeof init[Symbol.iterator] === 'function' ? [...init] : Object.entries(init);
      this.#pairs = entries.map((pair) => {
        const kv = [...pair];
        if (kv.length !== 2) throw new TypeError('URLSearchParams: each entry must be a [name, value] pair');
        return kv.map(String);
      });
    } else this.#pairs = formPairs(String(init));
    if (typeof changed === 'function') this.#changed = changed;
  }

  get size() { return this.#pairs.length; }
  get(name) { return this.#pairs.find(([k]) => k === String(name))?.[1] ?? null; }
  getAll(name) { return this.#pairs.filter(([k]) => k === String(name)).map(([, v]) => v); }
  has(name, value) { return this.#pairs.some(([k, v]) => k === String(name) && (value === undefined || v === String(value))); }
  append(name, value) {
    this.#pairs.push([String(name), String(value)]);
    this.#changed();
  }
  delete(name, value) {
    this.#pairs = this.#pairs.filter(([k, v]) => k !== String(name) || (value !== undefined && v !== String(value)));
    this.#changed();
  }
  set(name, value) {
    const at = this.#pairs.findIndex(([k]) => k === String(name));
    if (at < 0) this.#pairs.push([String(name), String(value)]);
    else this.#pairs = this.#pairs.filter(([k], i) => k !== String(name) || i === at).map((p, i) => (i === at ? [p[0], String(value)] : p));
    this.#changed();
  }
  sort() {
    this.#pairs.sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
    this.#changed();
  }
  forEach(fn, self) { for (const [k, v] of this) fn.call(self, v, k, this); }
  // Each iterator reads the pairs as they are when it reaches them.
  *entries() { for (let i = 0; i < this.#pairs.length; i++) yield [...this.#pairs[i]]; }
  *keys() { for (const [k] of this) yield k; }
  *values() { for (const [, v] of this) yield v; }
  [Symbol.iterator]() { return this.entries(); }
  toString() { return this.#pairs.map((p) => p.map(formEscape).join('=')).join('&'); }
}

/** The web's URL, for every host written in ASCII. */
export class WebURL {
  #u;
  #params = null;

  constructor(url, base = undefined) {
    const from = base === undefined ? null : parsed(String(base), null);
    const u = base !== undefined && from === null ? null : parsed(String(url), from);
    if (u === null) throw new TypeError(`Invalid URL: ${String(url)}${base === undefined ? '' : ` (base ${String(base)})`}`);
    this.#u = u;
  }

  static canParse(url, base = undefined) { return this.parse(url, base) !== null; }
  static parse(url, base = undefined) {
    try {
      return new this(url, base);
    } catch (e) {
      return null;
    }
  }

  get protocol() { return this.#u.protocol; }
  set protocol(v) {
    const next = /^([a-z][a-z0-9+.-]*)/i.exec(String(v))?.[1].toLowerCase();
    if (next === undefined || isSpecial(`${next}:`) !== isSpecial(this.#u.protocol)) return;
    this.#u.protocol = `${next}:`;
    this.#u.port = portText(this.#u.port, this.#u.protocol);
  }
  get username() { return this.#u.username; }
  set username(v) { if (this.#u.host !== '') this.#u.username = escaped(String(v), USER); }
  get password() { return this.#u.password; }
  set password(v) { if (this.#u.host !== '') this.#u.password = escaped(String(v), USER); }
  get host() { return this.#u.host + (this.#u.port === '' ? '' : `:${this.#u.port}`); }
  set host(v) {
    const m = /^(\[[^\]]*\]|[^:/?#]*)(?::(\d+))?/.exec(String(v));
    this.hostname = m[1];
    if (m[2] !== undefined) this.port = m[2];
  }
  get hostname() { return this.#u.host; }
  set hostname(v) {
    const host = hostText(String(v), this.#u.protocol);
    if (!this.#u.opaque && host !== null && host !== '') this.#u.host = host;
  }
  get port() { return this.#u.port; }
  set port(v) {
    const digits = /^\d*/.exec(String(v))[0];
    const port = digits === '' && String(v) !== '' ? null : portText(digits, this.#u.protocol);
    if (this.#u.host !== '' && port !== null) this.#u.port = port;
  }
  get pathname() { return this.#u.pathname; }
  set pathname(v) { if (!this.#u.opaque) this.#u.pathname = pathText(String(v).replace(/[?#]/g, encodeURIComponent), this.#u.protocol); }
  get search() { return this.#u.search === '?' ? '' : this.#u.search; }
  set search(v) {
    const text = String(v).replace(/^\?/, '');
    this.#u.search = text === '' ? '' : `?${queryText(text.replace(/#/g, '%23'), this.#u.protocol)}`;
    refill(this.#params, this.#u.search);
  }
  get searchParams() {
    return (this.#params ??= new URLSearchParams(this.#u.search, () => {
      const text = String(this.#params);
      this.#u.search = text === '' ? '' : `?${text}`;
    }));
  }
  get hash() { return this.#u.hash === '#' ? '' : this.#u.hash; }
  set hash(v) {
    const text = String(v).replace(/^#/, '');
    this.#u.hash = text === '' ? '' : `#${escaped(text, HASH)}`;
  }
  get origin() { return isSpecial(this.#u.protocol) && this.#u.protocol !== 'file:' ? `${this.#u.protocol}//${this.host}` : 'null'; }
  get href() {
    const u = this.#u;
    const user = u.username === '' && u.password === '' ? '' : `${u.username}${u.password === '' ? '' : `:${u.password}`}@`;
    const authority = u.host !== '' || u.protocol === 'file:' ? `//${user}${this.host}` : '';
    return u.protocol + authority + u.pathname + u.search + u.hash;
  }
  set href(v) {
    const u = parsed(String(v), null);
    if (u === null) throw new TypeError(`Invalid URL: ${String(v)}`);
    this.#u = u;
    refill(this.#params, u.search);
  }
  toString() { return this.href; }
  toJSON() { return this.href; }
}

// k6's CSS engine is the browser's own querySelectorAll, which has no text
// pseudo-class, and its text= engine throws. A CSS part that names one
// becomes the XPath k6's engine takes; every other part stays as written.
// k6's internal:has-text will not do: it keeps the first text it read.
const TEXT_PSEUDO = /:(?:has-text|text|text-is)\(/;
const ENGINE = /^(\*?)([a-zA-Z_0-9:+-]+)\s*=([^]*)$/;

// chainParts splits a selector at each >> outside quotes, as k6 does.
function chainParts(selector) {
  const out = [];
  let start = 0;
  let quote = '';
  for (let i = 0; i < selector.length; i++) {
    const c = selector[i];
    if (c === '\\') i++;
    else if (c === quote) quote = '';
    else if (quote !== '') continue;
    else if (/["'`]/.test(c) && !/^\s*text\s*=\s*[^\s]/.test(selector.slice(start, i))) quote = c;
    else if (c === '>' && selector[i + 1] === '>') {
      out.push(selector.slice(start, i));
      start = i + 2;
      i++;
    }
  }
  return [...out, selector.slice(start)];
}

const folded = (text) => text.replace(/[\u200b\u00ad]/g, '').trim().replace(/\s+/g, ' ');

const isQuoted = (text) => text.length > 1 && (text[0] === '"' || text[0] === "'") && text[text.length - 1] === text[0];

function textEngine(body) {
  const text = body.trim();
  if (/^\/[^]*\/[a-z]*$/.test(text)) return `internal:text=${text}`;
  if (isQuoted(text)) return `internal:text=${JSON.stringify(text.slice(1, -1).replace(/\\([^])/g, '$1'))}s`;
  return `internal:text=${JSON.stringify(text)}i`;
}

/**
 * The selector k6's browser takes for one written as Playwright takes it:
 * `text=`, a quoted text, and `:has-text()`, `:text()` and `:text-is()` in a
 * CSS selector. Any other selector is returned as it is.
 */
export function engineSelector(selector) {
  if (typeof selector !== 'string' || !(TEXT_PSEUDO.test(selector) || /text\s*=|(?:^|>>)\s*\*?["']/.test(selector))) return selector;
  let changed = false;
  const parts = chainParts(selector).map((part) => {
    const text = part.trim();
    const named = ENGINE.exec(text);
    let out = text;
    if (named !== null && named[2] === 'text') out = named[1] + textEngine(named[3]);
    else if (isQuoted(text)) out = textEngine(text);
    else if ((named === null || named[2] === 'css') && TEXT_PSEUDO.test(text) && !/^\(*\/\/|^\.\./.test(text)) {
      out = `${named?.[1] ?? ''}xpath=${new CSS(named === null ? text : named[3]).xpath()}`;
    }
    changed ||= out !== text;
    return out;
  });
  return changed ? parts.join(' >> ') : selector;
}

const literal = (text) =>
  !text.includes('"') ? `"${text}"` : !text.includes("'") ? `'${text}'` : `concat(${text.split('"').map((s) => `"${s}"`).join(`, '"', `)})`;

const ELEMENT_TEXT = (node) => `normalize-space(translate(${node}, "\u00a0\u200b\u00ad", " "))`;

// lower is XPath's lower case of an expression, over ASCII and the letters
// of the text it is compared with.
function lower(expression, text) {
  const pairs = new Map(Array.from('abcdefghijklmnopqrstuvwxyz', (c) => [c.toUpperCase(), c]));
  for (const c of text) if (c.toUpperCase() !== c && c.toUpperCase().length === c.length) pairs.set(c.toUpperCase(), c);
  return `translate(${expression}, "${[...pairs.keys()].join('')}", "${[...pairs.values()].join('')}")`;
}

// UNSEEN is what a page never shows as text; SEEN_TEXTS are the texts of an
// element outside it.
const UNSEEN = 'self::script or self::style or self::noscript or self::head';
const SEEN_TEXTS = `descendant::text()[normalize-space() and not(ancestor::*[${UNSEEN}])]`;

// shown holds for an element whose shown text meets `on`. XPath 1.0 cannot
// join texts, so an element with unseen parts is read by its pieces: each
// text and each element without such parts; exact, its only text.
function shown(on, exact) {
  const pieces = exact
    ? `count(${SEEN_TEXTS})=1 and ${SEEN_TEXTS}[${on}]`
    : `(${SEEN_TEXTS}[${on}] or descendant::*[not(ancestor-or-self::*[${UNSEEN}] or descendant::*[${UNSEEN}]) and ${on}])`;
  return `(not(ancestor-or-self::*[${UNSEEN}]) and ((not(descendant::*[${UNSEEN}]) and ${on}) or (descendant::*[${UNSEEN}] and ${pieces})))`;
}

// textCondition holds for an element whose text is or contains `wanted`; a
// submit or button input's text is its value. Smallest, no child also does.
function textCondition(wanted, exact, smallest) {
  const want = exact ? folded(wanted) : folded(wanted).toLowerCase();
  const on = (node) => (exact ? `${ELEMENT_TEXT(node)}=${literal(want)}` : `contains(${lower(ELEMENT_TEXT(node), want)}, ${literal(want)})`);
  const input = `(local-name()="input" and (@type="submit" or @type="button") and ${on('@value')})`;
  const own = shown(on('.'), exact);
  return `((${own}${smallest ? ` and not(*[${own}])` : ''}) or ${input})`;
}

const NAME = /^(?:[\w\u0080-\uffff-]|\\[^])+/;

// CSS reads a CSS selector list and gives the XPath that finds the same
// elements. It refuses what it cannot carry over rather than match others.
class CSS {
  constructor(text) {
    this.text = text;
    this.rest = text.trim();
  }

  xpath() {
    const list = this.list(false);
    if (this.rest !== '') this.refuse(`does not read ${this.rest}`);
    return `.//*[${list.map((c) => this.matches(c)).join(' or ')}]`;
  }

  refuse(why) {
    throw new Error(`selector ${this.text}: k6-rystic ${why}; it takes tags, #ids, .classes, [attributes], the four combinators, :has-text(), :text(), :text-is(), :has(), :not(), :is(), :nth-child(), :first-child, :last-child, :only-child, :empty, :disabled and :enabled beside a text`);
  }

  take(re) {
    const m = re.exec(this.rest);
    if (m === null) return null;
    this.rest = this.rest.slice(m[0].length);
    return m;
  }

  // list is each complex selector, as its [combinator, conditions] steps.
  list(relative) {
    const out = [];
    do {
      this.take(/^\s+/);
      const steps = [[relative ? this.take(/^([>+~])\s*/)?.[1] ?? ' ' : null, this.compound()]];
      for (let m; (m = this.take(/^\s*([>+~])\s*|^\s+(?=[^\s,)])/)) !== null; ) steps.push([m[1] ?? ' ', this.compound()]);
      out.push(steps);
      this.take(/^\s+/);
    } while (this.take(/^,/) !== null);
    return out;
  }

  // matches is the condition that an element is one a complex selector finds.
  matches(steps) {
    const [combinator, own] = steps[steps.length - 1];
    if (combinator === null) return own;
    const axis = { ' ': 'ancestor::*', '>': 'parent::*', '+': 'preceding-sibling::*[1]', '~': 'preceding-sibling::*' }[combinator];
    return `(${own} and ${axis}[${this.matches(steps.slice(0, -1))}])`;
  }

  // holds is the condition that a relative selector finds something from here.
  holds(steps) {
    const axis = { ' ': 'descendant::*', '>': '*', '+': 'following-sibling::*[1]', '~': 'following-sibling::*' };
    return steps.map(([combinator, own]) => `${axis[combinator]}[${own}]`).join('/');
  }

  name() {
    const m = this.take(NAME);
    if (m === null) this.refuse(`expects a name at ${this.rest || 'its end'}`);
    return m[0].replace(/\\([0-9a-f]{1,6})\s?/gi, (_, h) => String.fromCodePoint(parseInt(h, 16))).replace(/\\([^])/g, '$1');
  }

  string() {
    const m = this.take(/^"((?:[^"\\]|\\[^])*)"|^'((?:[^'\\]|\\[^])*)'/);
    return m === null ? null : (m[1] ?? m[2]).replace(/\\([^])/g, '$1');
  }

  close() {
    if (this.take(/^\s*\)/) === null) this.refuse('finds an unclosed (');
  }

  compound() {
    const all = [];
    let tag = null;
    if (this.take(/^\*/) !== null) all.push('true()');
    else if (NAME.test(this.rest)) {
      tag = this.name().toLowerCase();
      all.push(`local-name()=${literal(tag)}`);
    }
    for (;;) {
      if (this.take(/^#/) !== null) all.push(`@id=${literal(this.name())}`);
      else if (this.take(/^\./) !== null) all.push(`contains(concat(" ", normalize-space(@class), " "), ${literal(` ${this.name()} `)})`);
      else if (this.take(/^\[\s*/) !== null) all.push(this.attribute());
      else if (this.take(/^:(?!:)/) !== null) all.push(this.pseudo(tag));
      else break;
    }
    if (all.length === 0) this.refuse(`expects an element at ${this.rest || 'its end'}`);
    return all.length === 1 ? all[0] : `(${all.join(' and ')})`;
  }

  attribute() {
    const at = `@*[name()=${literal(this.name().toLowerCase())}]`;
    if (this.take(/^\s*\]/) !== null) return at;
    const op = this.take(/^\s*([~|^$*]?)=\s*/)?.[1] ?? this.refuse(`does not read [${this.rest}`);
    let value = this.string() ?? this.name();
    const any = this.take(/^\s*([is])?\s*\]/i) ?? this.refuse('finds an unclosed [');
    let v = '.';
    if (any[1]?.toLowerCase() === 'i') {
      value = value.toLowerCase();
      v = lower('.', value);
    }
    if (value === '' && /[~^$*]/.test(op)) return 'false()';
    const want = literal(value);
    const holds = {
      '': `${v}=${want}`,
      '~': `contains(concat(" ", normalize-space(${v}), " "), ${literal(` ${value} `)})`,
      '|': `(${v}=${want} or starts-with(${v}, ${literal(`${value}-`)}))`,
      '^': `starts-with(${v}, ${want})`,
      '$': `substring(${v}, string-length(${v}) - ${Array.from(value).length - 1})=${want}`,
      '*': `contains(${v}, ${want})`,
    }[op];
    return `${at}[${holds}]`;
  }

  pseudo(tag) {
    const name = this.name().toLowerCase();
    if (this.take(/^\(\s*/) === null) return this.state(name);
    let out;
    switch (name) {
      case 'has-text':
      case 'text':
      case 'text-is': {
        const wanted = this.string() ?? this.take(/^[^()"']+/)?.[0] ?? this.refuse(`expects a quoted text in :${name}()`);
        out = textCondition(wanted, name === 'text-is', name !== 'has-text');
        break;
      }
      case 'has':
        out = `(${this.list(true).map((c) => this.holds(c)).join(' or ')})`;
        break;
      case 'not':
      case 'is':
      case 'where':
        out = `(${this.list(false).map((c) => this.matches(c)).join(' or ')})`;
        if (name === 'not') out = `not${out}`;
        break;
      case 'nth-child':
      case 'nth-last-child':
        out = this.nth(`(count(${name === 'nth-child' ? 'preceding' : 'following'}-sibling::*) + 1)`);
        break;
      case 'nth-of-type':
        if (tag === null) this.refuse('needs a tag before :nth-of-type()');
        out = this.nth(`(count(preceding-sibling::*[local-name()=${literal(tag)}]) + 1)`);
        break;
      default:
        this.refuse(`does not take :${name}() beside a text`);
    }
    this.close();
    return out;
  }

  nth(position) {
    const m = this.take(/^(?:(odd|even)|([+-]?\d*)n(?:\s*([+-])\s*(\d+))?|([+-]?\d+))/i) ?? this.refuse('does not read the position');
    if (m[5] !== undefined) return `${position}=${Number(m[5])}`;
    const a = m[1] !== undefined ? 2 : /^[+-]?$/.test(m[2]) ? Number(`${m[2]}1`) : Number(m[2]);
    const b = m[1] !== undefined ? (m[1].toLowerCase() === 'odd' ? 1 : 0) : Number(`${m[3] ?? ''}${m[4] ?? 0}`);
    if (a === 0) return `${position}=${b}`;
    return `((${position} - ${b}) mod ${Math.abs(a)}=0 and ${position} ${a > 0 ? '>' : '<'}= ${b})`;
  }

  state(name) {
    const control = `(${['button', 'input', 'select', 'textarea', 'option', 'optgroup', 'fieldset'].map((t) => `local-name()="${t}"`).join(' or ')})`;
    const disabled = `(${control} and (@disabled or ancestor::*[local-name()="fieldset" and @disabled]))`;
    const states = {
      'first-child': 'not(preceding-sibling::*)',
      'last-child': 'not(following-sibling::*)',
      'only-child': 'not(preceding-sibling::* or following-sibling::*)',
      empty: 'not(node())',
      disabled,
      enabled: `(${control} and not${disabled})`,
    };
    if (name === 'visible') this.refuse('takes visibility as a step of its own, `>> visible=true`');
    return Object.prototype.hasOwnProperty.call(states, name) ? states[name] : this.refuse(`does not take :${name} beside a text`);
  }
}
