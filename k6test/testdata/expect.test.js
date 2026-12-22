// A table of expectations, each with whether it must throw an AssertionError.
// It logs how many came out wrong, which the Go test reads.
import { expect, AssertionError } from 'k6/x/rystic/tree';

const bytes = (...b) => new Uint8Array(b).buffer;

const table = [
  ['toBe holds', () => expect(1).toBe(1), false],
  ['toBe fails', () => expect(1).toBe(2), true],
  ['not.toBe holds', () => expect(1).not.toBe(2), false],
  ['toContain in an array', () => expect([1, { a: 1 }]).toContain({ a: 1 }), false],
  ['not.toContain in a string', () => expect('abc').not.toContain('z'), false],
  ['toContain on undefined', () => expect(undefined).toContain('x'), true],
  ['not.toContain on undefined', () => expect(undefined).not.toContain('x'), true],
  ['not.toContain on a number', () => expect(12).not.toContain(1), true],
  ['toMatch a RegExp', () => expect('order 12').toMatch(/\d+/), false],
  ['not.toMatch on undefined', () => expect(undefined).not.toMatch(/x/), true],
  ['not.toMatch with a number pattern', () => expect('a').not.toMatch(5), true],
  ['toHaveLength holds', () => expect('abc').toHaveLength(3), false],
  ['not.toHaveLength holds', () => expect([]).not.toHaveLength(1), false],
  ['not.toHaveLength on undefined', () => expect(undefined).not.toHaveLength(0), true],
  ['not.toHaveLength on an object', () => expect({}).not.toHaveLength(0), true],
  ['toBeGreaterThan holds', () => expect(3).toBeGreaterThan(2), false],
  ['not.toBeGreaterThan holds', () => expect(1).not.toBeGreaterThan(2), false],
  ['not.toBeGreaterThan on undefined', () => expect(undefined).not.toBeGreaterThan(0), true],
  ['toBeGreaterThan on a string', () => expect('5').toBeGreaterThan(1), true],
  ['not.toBeLessThan against a string', () => expect(5).not.toBeLessThan('1'), true],
  ['not.toBeGreaterThanOrEqual on NaN', () => expect(NaN).not.toBeGreaterThanOrEqual(0), true],
  ['toHaveProperty a path', () => expect({ a: { b: 1 } }).toHaveProperty('a.b', 1), false],
  ['not.toHaveProperty holds', () => expect({ a: 1 }).not.toHaveProperty('b'), false],
  ['not.toHaveProperty on null', () => expect(null).not.toHaveProperty('a'), true],
  ['not.toHaveProperty on undefined', () => expect(undefined).not.toHaveProperty('a'), true],
  ['toEqual maps by content', () => expect(new Map([[1, { a: 1 }]])).toEqual(new Map([[1, { a: 1 }]])), false],
  ['toEqual a map with another', () => expect(new Map([[1, 2]])).toEqual(new Map()), true],
  ['toEqual sets by content', () => expect(new Set([{ a: 1 }])).toEqual(new Set([{ a: 1 }])), false],
  ['toEqual a set with another', () => expect(new Set([1])).toEqual(new Set([2])), true],
  ['toEqual bytes by content', () => expect(bytes(1, 2)).toEqual(bytes(1, 2)), false],
  ['toEqual bytes with others', () => expect(bytes(1, 2)).toEqual(bytes(1, 3)), true],
  ['toEqual typed arrays with others', () => expect(new Uint8Array([1])).toEqual(new Uint8Array([2])), true],
  ['toEqual drops undefined members', () => expect({ a: 1, b: undefined }).toEqual({ a: 1 }), false],
  ['toEqual drops nested undefined members', () => expect({ u: { n: undefined } }).toEqual({ u: {} }), false],
  ['toEqual drops them the other way', () => expect({ u: {} }).toEqual({ u: { n: undefined } }), false],
  ['toHaveProperty a member set to undefined', () => expect({ u: { n: undefined } }).toHaveProperty('u.n'), false],
  ['toHaveProperty a missing member', () => expect({ u: {} }).toHaveProperty('u.n'), true],
  ['toEqual sets both ways', () => expect(new Set([[1], [1]])).toEqual(new Set([[1], [2]])), true],
  ['not.toEqual sets both ways', () => expect(new Set([[1], [1]])).not.toEqual(new Set([[1], [2]])), false],
  ['toEqual map keys by content', () => expect(new Map([[{ k: 1 }, 'a']])).toEqual(new Map([[{ k: 1 }, 'a']])), false],
  ['not.toEqual map keys by content', () => expect(new Map([[{ k: 1 }, 'a']])).not.toEqual(new Map([[{ k: 1 }, 'a']])), true],
  ['toEqual errors by message', () => expect(new Error('a')).toEqual(new Error('b')), true],
  ['toEqual errors alike', () => expect(new Error('a')).toEqual(new Error('a')), false],
  ['toEqual boxed numbers', () => expect(new Number(1)).toEqual(new Number(2)), true],
  ['toBeGreaterThan on dates', () => expect(new Date(2)).toBeGreaterThan(new Date(1)), false],
  ['toBeLessThan on dates', () => expect(new Date(2)).toBeLessThan(new Date(1)), true],
  ['toEqual boxed bigints', () => expect(Object(1n)).toEqual(Object(2n)), true],
  ['toEqual boxed symbols', () => expect(Object(Symbol('a'))).toEqual(Object(Symbol('b'))), true],
  ['toEqual boxed strings', () => expect(new String('a')).toEqual(new String('b')), true],
  ['toEqual boxed booleans', () => expect(new Boolean(true)).toEqual(new Boolean(false)), true],
  ['toEqual invalid dates', () => expect(new Date(NaN)).toEqual(new Date(NaN)), false],
  ['toEqual invalid dates in sets', () => expect(new Set([new Date(NaN)])).toEqual(new Set([new Date(NaN)])), false],
  ['toEqual errors by cause', () => expect(new Error('a', { cause: 1 })).toEqual(new Error('a', { cause: 2 })), true],
  ['toEqual aggregate errors by errors', () => expect(new AggregateError([1], 'a')).toEqual(new AggregateError([2], 'a')), true],
  ['toEqual errors by kind', () => expect(new TypeError('a')).toEqual(new Error('a')), true],
  ['toEqual deep chains that differ', () => expect(chain(10000)).toEqual(chain(9999)), true],
  ['toEqual a hole against a value', () => expect(Array(1)).toEqual([123]), true],
  ['toEqual a value against a hole', () => expect([123]).toEqual(Array(1)), true],
  ['toEqual a hole against undefined', () => expect(Array(1)).toEqual([undefined]), false],
  ['toContain undefined in a hole', () => expect(Array(1)).toContain(undefined), false],
];

// Failures name what they compared, maps and sets included.
const messages = [
  [() => expect(new Map([[1, 2]])).toEqual(new Map()), 'expected Map [[1,2]] to equal Map []'],
  [() => expect(new Set(['a'])).toContain('a'), 'expected a string or an array, got Set ["a"]'],
  [() => expect(new Error('a')).toEqual(new Error('b')), 'expected Error: a to equal Error: b'],
  [() => expect(new Date(NaN)).toBeGreaterThan(new Date(1)), 'expected two numbers or two dates to compare, got Invalid Date and "1970-01-01T00:00:00.001Z"'],
  [() => expect({ a: new Map([[1, 2]]) }).toEqual({ a: [[1, 2]] }), 'expected {"a":{"Map":[[1,2]]}} to equal {"a":[[1,2]]}'],
  [() => expect({ e: new TypeError('x') }).toEqual({}), 'expected {"e":"TypeError: x"} to equal {}'],
  [() => expect(cyclic()).toEqual(new Map()), 'expected Map [[1,"[Circular]"]] to equal Map []'],
  [() => expect(twice(new Set([1]))).toEqual({}), 'expected {"a":{"Set":[1]},"b":{"Set":[1]}} to equal {}'],
  [() => expect([one, two, one]).toEqual([one, two, two]), 'expected [{"n":1},{"n":2},{"n":1}] to equal [{"n":1},{"n":2},{"n":2}]'],
  [() => expect({ k: 1, e: trappedError() }).toEqual({ k: 2 }), 'expected {"k":1,"e":"Error: z"} to equal {"k":2}'],
  [() => expect(chain(10000)).toEqual(chain(10000)), null],
  [() => expect(toJSONCycle()).toEqual({}), 'expected {"q":"[Circular]"} to equal {}'],
  [() => expect(dateToJSON(() => ({ when: 0 }))).toEqual(0), 'expected {"d":{"when":0},"self":"[Circular]"} to equal 0'],
  [() => expect(new HttpError('x', 404)).toEqual(new HttpError('x', 500)), 'expected HttpError: x {"code":404} to equal HttpError: x {"code":500}'],
  [() => expect(new Error('a', { cause: 1 })).toEqual(new Error('a', { cause: 2 })), 'expected Error: a {"cause":1} to equal Error: a {"cause":2}'],
  [() => expect(selfCaused()).toEqual(selfCaused()), null],
  [() => expect(selfCaused()).toEqual(new Error('other')), 'expected Error: self {"cause":"[Circular]"} to equal Error: other'],
  [() => expect(cyclicObject(1)).toEqual(cyclicObject(1)), null],
  [() => expect(cyclicObject(1)).toEqual(cyclicObject(2)), 'expected {"n":1,"self":"[Circular]"} to equal {"n":2,"self":"[Circular]"}'],
];

function cyclic() {
  const m = new Map();
  m.set(1, m);
  return m;
}

function twice(v) {
  return { a: v, b: v };
}

const one = { n: 1 };
const two = { n: 2 };

function trappedError() {
  const e = new Error('z');
  Object.defineProperty(e, 'trap', {
    enumerable: true,
    get() {
      throw new Error('trap');
    },
  });
  return e;
}

// toJSONCycle is an object whose member's toJSON returns the object itself.
function toJSONCycle() {
  const p = {};
  p.q = { toJSON: () => p };
  return p;
}

// dateToJSON is a cyclic object holding a date whose toJSON gives toJSON().
function dateToJSON(toJSON) {
  const d = new Date(0);
  d.toJSON = toJSON;
  const o = { d };
  o.self = o;
  return o;
}

// chain is a linked list n deep, for the cost of expect on deep values.
function chain(n) {
  let head = null;
  for (let i = 0; i < n; i++) head = { i, next: head };
  return head;
}

class HttpError extends Error {
  constructor(message, code) {
    super(message);
    this.name = 'HttpError';
    this.code = code;
  }
}

function selfCaused() {
  const e = new Error('self');
  Object.defineProperty(e, 'cause', { value: e });
  return e;
}

function cyclicObject(n) {
  const o = { n };
  o.self = o;
  return o;
}

export default function () {
  const wrong = [];
  for (const [name, run, throws] of table) {
    let error = null;
    try {
      run();
    } catch (e) {
      error = e;
    }
    if ((error !== null) !== throws || (error !== null && !(error instanceof AssertionError))) {
      wrong.push(`${name} (${error === null ? 'no throw' : error})`);
    }
  }
  // A null message is an expectation that must hold, and end.
  for (const [run, want] of messages) {
    try {
      run();
      if (want !== null) wrong.push(`no throw where ${want}`);
    } catch (e) {
      if (e.message !== want) wrong.push(`message ${JSON.stringify(e.message)}, want ${JSON.stringify(want)}`);
    }
  }
  console.log(`expect table: ${wrong.length} wrong of ${table.length + messages.length}${wrong.length ? ': ' + wrong.join('; ') : ''}`);
}
