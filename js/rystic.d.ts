// Types for journeys on k6-rystic: the k6/x/rystic and k6/x/rystic/sse
// modules, tree.js and shortcuts.js. Add this file to a project beside
// @types/k6, and a *.spec.ts journey typechecks with no other setup.

declare module 'k6/x/rystic' {
  /** One record a diff found changed. */
  export interface DiffEntry {
    family: string;
    owner?: string;
    key: string;
    before?: Record<string, unknown>;
    after?: Record<string, unknown>;
    /** JSON Pointers of the fields a modified record changed. */
    paths?: string[];
  }

  /** What changed in a simulator's world since a mark. */
  export interface DiffResult {
    since: string;
    epoch: number;
    added: DiffEntry[];
    modified: DiffEntry[];
    deleted: DiffEntry[];
    counts: { added: number; modified: number; deleted: number };
  }

  /** A captured body is absent for a headers-only capture or an encoded request. (RYS-11716) */
  export interface CapturedMessage {
    headers?: Record<string, string[]>;
    body?: string;
    body_bytes?: number;
    body_encoding?: 'utf8' | 'base64';
    body_truncated?: boolean;
  }

  /** One call a simulator answered. */
  export interface CallRecord {
    seq: number;
    at: string;
    method: string;
    path: string;
    template?: string;
    status: number;
    duration_ms: number;
    actor?: string;
    principal?: string;
    source?: string;
    runner?: string;
    client?: string;
    browser?: boolean;
    surface?: string;
    fault?: string;
    phase?: string;
    handler_status?: number;
    barrier?: string;
    token_issuer?: string;
    host?: string;
    args?: Record<string, unknown>;
    ok?: boolean;
    error?: string;
    summary?: string;
    writes?: unknown[];
    unknown_route?: boolean;
    wire?: { request: CapturedMessage & { query: string }; response: CapturedMessage };
    wire_dropped?: boolean;
  }

  export interface CallsQuery {
    /** Return only the last N calls. Pass `0` to read the current `{ seq, epoch }` cursor without fetching entries. */
    tail?: number;
    /**
     * Return only calls with `seq > since`. Must be paired with `epoch` from a
     * prior `rystic.calls()` read; omitting `epoch` returns HTTP 400.
     */
    since?: number;
    /**
     * Epoch from a prior `rystic.calls()` read. Required whenever `since` is set.
     */
    epoch?: number;
    summary?: boolean;
    writes?: boolean;
    /** Pass 1 to read the wire kept by call_capture. (RYS-11716) */
    wire?: boolean | 1;
  }

  export interface CallsResult {
    calls: CallRecord[];
    total: number;
    dropped: number;
    epoch: number;
    seq: number;
    missed?: number;
  }

  export interface SettleQuery {
    /** Whole milliseconds, 0 to 60000 (default 500). */
    quiet_ms?: number;
    /** Whole milliseconds from 0, as long as the journey needs (default 30000). */
    timeout_ms?: number;
    principal?: string | string[];
  }

  export interface SettleResult {
    settled: boolean;
    last_call_seq: number;
    idle_ms: number;
    pending?: Array<{ kind: string; id?: string; state?: string; endpoint?: string; attempt?: number }>;
    scheduled?: number;
    wall_time_work?: boolean;
  }

  export interface Barrier {
    name: string;
    endpoint: string;
    phase: string;
    on_call: number;
    actor?: string;
    timeout_ms: number;
    /** `armed` until a call arrives: a barrierWait that timed out answers `armed`. */
    state: 'armed' | 'holding' | 'released' | 'timed_out';
    calls: number;
    held?: { method: string; path: string; actor: string; since_ms: number };
    held_ms?: number;
  }

  /** A fault or setting control armed now. */
  export interface ArmedControl {
    simulator: string;
    control: string;
    class: 'fault' | 'setting';
    value?: unknown;
  }

  export interface ClockSet {
    time?: string;
    advance_seconds?: number;
    wall_offset_seconds?: number;
    follow_wall?: boolean;
    advance_to_dues_within_ms?: number;
  }

  /**
   * Request body for `rystic.deliver(simulator, ask)`:
   * - `{ again: '<event type>', record?: '<id>' }` redelivers the latest logged
   *   event of that type (optionally narrowed by record id), signed afresh.
   * - `{ event: '<event type>', record: '<id>', field?: '<member>' }` renders
   *   and delivers a new event about an existing simulator record (`field` is
   *   for single-property change events).
   */
  export type DeliverAsk =
    | { again: string; record?: string }
    | { event: string; record: string; field?: string };

  export interface DeliverResult {
    seq: number;
    type: string;
    event?: string;
    held?: boolean;
    delayed?: boolean;
    deliveries: Array<{ seq: number; endpoint?: string; status: string; http_status?: number; reason?: string; body: string }>;
  }

  /** Options for `rystic.session()` / `session()`, matching `rystic compose session`. */
  export interface SessionOptions {
    /** Sign up a new user instead of signing in an existing one (`--sign-up`). */
    signUp?: boolean;
    /** Password for password sign-in (`--password`). */
    password?: string;
    /** Verification code (`--code`). Mutually exclusive with `emailedCode`. */
    code?: string;
    /** Use the simulator's fixed emailed verification code (`--emailed-code`). */
    emailedCode?: boolean;
    /** Issue a token with the real service lifetime instead of a lasting test token (`--real-lifetime`). */
    realLifetime?: boolean;
  }

  /** One delivered email returned by `rystic.inbox()` / `inbox()`. */
  export interface InboxMessage {
    id?: string;
    from?: string;
    to?: string | string[];
    subject?: string;
    html?: string;
    text?: string;
    created_at?: string;
    [key: string]: unknown;
  }

  /**
   * How the stack's receiver answers: `body` gives each status a body, a
   * string as text and any other value as JSON; `headers` sets response
   * headers, a `Content-Type` replacing the body's, but not the framing
   * ones; `path` answers only requests to that path below the receiver's
   * address; `every` makes the one status the answer that stands once the
   * queued ones run out.
   */
  export interface AnswerOptions {
    body?: string | Record<string, unknown> | unknown[] | number | boolean;
    headers?: Record<string, string>;
    path?: string;
    every?: boolean;
  }

  /** One request the stack's receiver took. */
  export interface ReceivedRequest {
    method: string;
    /** The path below the address it was sent to: `/` for `…/receive/<name>/`, `/card` for `…/receive/<name>/card`. */
    path: string;
    query?: string;
    headers: Record<string, string[]>;
    body?: string;
    body_base64?: string;
    truncated?: boolean;
    /** What the receiver answered: 200, or what `rystic.answer` set. */
    status: number;
    /** `collector` for a request to the stack's collector address, which every other name's list holds too. */
    source?: string;
  }

  /** What a waiting `received` waits for. */
  export interface ReceivedWait {
    /** The most received waits. */
    timeoutMs: number;
    /**
     * Return once a request this accepts has arrived. The list keeps what the
     * branch point received, so `index` can skip those; what until throws,
     * received throws.
     */
    until: (request: ReceivedRequest, index: number) => boolean;
  }

  /** What a polling `sql` waits for: v1 scenarios' `until: {tries, interval}`. */
  export interface SqlWait<Row> {
    /** The most times the statement runs, a whole number from 1. */
    tries: number;
    /** Whole milliseconds between two tries (default 500). */
    intervalMs?: number;
    /**
     * Return once a row this accepts comes back; without it, once any row
     * does. What until throws, sql throws.
     */
    until?: (row: Row, index: number) => boolean;
  }

  /** The tree a dry run declares; tree.js builds it. */
  export interface TreeRegistration {
    branch_points: Array<{ name: string; parent: string | null }>;
    branches: Array<{ path: string; at: string | null; timeout_ms: number | null }>;
  }

  export interface BranchVerdict {
    status: 'passed' | 'failed' | 'timedOut';
    error?: string;
    stack?: string;
    steps: string[];
    ms: number;
    /** Each expect the branch body ran, for the runner's vacuity audit. */
    trace?: {
      assertions: AssertionRecord[];
      count?: number;
      actions?: number;
      http?: { action: number; after: number; at: string; method: string; status: number }[];
    };
    /** Browser state captured before page teardown on UI branches; discarded by the runner on pass. */
    ui?: { url?: string; dom?: string; screenshot_base64?: string };
  }

  /** A value an expect saw, as tree.js describes it to the runner. */
  export interface TracedValue {
    type: string;
    text: string;
    num?: number;
    /** The expected value is the very object the subject is. */
    same?: boolean;
  }

  export interface AssertionRecord {
    action?: number;
    length?: number;
    matcher: string;
    not: boolean;
    outcome: 'passed' | 'failed';
    /** The expect's call site, `file:line:column` as k6 reports it. */
    at: string;
    what?: string;
    /** The subject with the reads that returned it, live when read in this branch. */
    subject: TracedValue & { sources: string[]; origins?: string[]; live: boolean; count?: boolean };
    expected: TracedValue[];
  }

  /**
   * The verbs of the loopback bridge the runner serves. Each call blocks the VU
   * until the bridge answers, and throws the bridge's refusal as an Error.
   * `simulator` names one simulator of this stack copy; where a verb allows an
   * empty name, it means every simulator of the copy.
   */
  export interface Rystic {
    /** Every simulator and app store of this copy back to boot. */
    reset(): void;
    snapshot(name: string): void;
    restore(name: string): void;
    /**
     * Sets a control by its registry name (`fail`, `barrier`, `rate_limits`, ...).
     * Set `call_capture` in the stack, not here. An exact `endpoint` of
     * `barrier` or `fail` names a route as the real API serves it or as
     * `GET /_rystic/routes` lists it. An alias's `template` arms the route
     * its row targets, so it also covers every other path reaching that
     * route. A pattern (`METHOD /prefix/*`) covers served routes only. (RYS-11716)
     */
    arm(simulator: string, control: string, value: Record<string, unknown>): unknown;
    off(simulator: string, control: string): void;
    /** Fault and setting controls armed now, the clock aside. */
    armed(simulator?: string): ArmedControl[];
    mark(simulator: string, name: string): void;
    /**
     * World state changes on `simulator` since `since` (default: last reset).
     * Returns `{ since, epoch, added, modified, deleted, counts }` where each
     * entry in `added` / `modified` / `deleted` is `{ family, owner?, key, before?, after?, paths? }`.
     * Use `changed(diff, family)` or `record(diff, family, key)` from `k6/x/rystic/shortcuts` to query entries.
     */
    diff(simulator: string, since?: string): DiffResult;
    /**
     * Recorded API calls answered by `simulator`, filtered by `query` (`tail`,
     * `since`, `epoch`, `summary`, `writes`, `wire`). Returns
     * `{ calls: CallRecord[], total, dropped, seq, epoch }`.
     * When using `since`, always pass `epoch` from a prior `rystic.calls()`
     * read (e.g., `const { seq, epoch } = rystic.calls('stripe', { tail: 0 })`,
     * then `rystic.calls('stripe', { since: seq, epoch })`); omitting `epoch`
     * returns HTTP 400.
     */
    calls(simulator: string, query?: CallsQuery): CallsResult;
    settle(simulator: string, query?: SettleQuery): SettleResult;
    /**
     * Waits until the barrier holds a call, or timeoutMs passes (state stays
     * `armed`); timeoutMs is whole milliseconds from 0, as long as the
     * journey needs.
     */
    barrierWait(simulator: string, name: string, timeoutMs: number): Barrier;
    barriers(simulator: string): { barriers: Barrier[] };
    /**
     * With simulator '', moves the whole stack, its apps and every simulator,
     * forward by `advance_seconds` (whole seconds) or to `time`, and takes
     * nothing else; a named simulator's clock takes any ClockSet.
     */
    clock(simulator: string, set: ClockSet): void;
    /**
     * Triggers a signed webhook delivery to the app and returns
     * `{ seq, type, event?, held?, delayed?, deliveries }`. An armed hold or
     * delay keeps delivery back (HTTP 202) and sets `held` or `delayed` instead
     * of delivering right away. Pass either:
     * - `{ again: '<event type>', record?: '<id>' }` to replay the latest logged
     *   event of that type (optionally narrowed by `record`), or
     * - `{ event: '<event type>', record: '<id>', field?: '<member>' }` to render
     *   and deliver a new event about an existing record.
     */
    deliver(simulator: string, ask: DeliverAsk): DeliverResult;
    /**
     * Signs `user` in (or up) on an auth simulator (such as Clerk) and returns
     * the session token the app accepts, matching `rystic compose session`.
     */
    session(simulator: string, user: string, options?: SessionOptions): string;
    /**
     * Pays a checkout session (`ref` — its id, checkout URL, or client secret)
     * on a payments simulator (such as Stripe) as `email` and returns the
     * redirect `Location` URL (or `""` if none), matching `rystic compose checkout`.
     */
    checkout(simulator: string, ref: string, email: string): string;
    /**
     * Takes `action` on a billing portal page (`ref` — its URL) on a payments
     * simulator (such as Stripe) and returns the redirect `Location` URL,
     * matching `rystic compose portal`.
     */
    portal(simulator: string, ref: string, action: string): string;
    /**
     * Returns every email message delivered to `address` on a mail simulator
     * (such as Resend), matching `rystic compose inbox`.
     */
    inbox<M = InboxMessage>(simulator: string, address: string): M[];
    /**
     * The requests the stack's receiver took under `name`. With a wait, it
     * returns once they hold one `until` accepts, and throws past `timeoutMs`.
     */
    received(name: string, wait?: ReceivedWait): ReceivedRequest[];
    /**
     * Runs one statement in this copy's database service (a `databases:`
     * Postgres; any other service is refused, since a branch's restore
     * covers only those) and returns its rows, each an object as `to_json`
     * writes it: a number, boolean, string, null, or a `json` column's
     * value; a number a JavaScript number cannot hold exactly (a bigint past
     * 2^53, a numeric past 15 digits) loses digits, so select it `::text`. A
     * write returns its RETURNING rows, or none. The runner runs it in the
     * service's container; the journey never connects. Change only tables'
     * rows: a branch's restore does not undo every other change. With a
     * wait, it runs again until a row comes back, and throws after `tries`.
     */
    sql<Row = Record<string, unknown>>(service: string, statement: string, wait?: SqlWait<Row>): Row[];
    /**
     * Stops one of the app's own services, as an outage of it would: a
     * service `rystic.apps()` names or another of the app's, never a
     * simulator, and one with a single container. It stays stopped until
     * `startApp`, and the body's end starts it again, so a stop never
     * reaches the next branch or a branch point's snapshot.
     */
    stopApp(service: string): void;
    /**
     * Starts a service `stopApp` stopped, once it is healthy. With `env` it
     * starts a new container that reads the environment the stack gave the
     * service with each name set to its string, or unset where `null`; each
     * call's `env` is over the stack's own, not the last call's, and the
     * body's end puts the stack's own back. A name the service's image
     * sets cannot be unset, and the call throws.
     */
    startApp(service: string, options?: { env: Record<string, string | null> }): void;
    /**
     * Scales one of the app's own services to `replicas` (>= 1) concurrent
     * containers against the shared simulators and returns each replica's
     * reachable HTTP URL. The branch's end scales the service back to its
     * original single container.
     */
    scaleApp(service: string, replicas: number): string[];
    /**
     * What one of the app's own services wrote, its standard error among
     * its output: all its containers hold, or with `sinceMs` what they
     * wrote from that epoch millisecond on (`Date.now()` before the step).
     * The text is a read, as an answer's body is.
     */
    appLog(service: string, options?: { sinceMs: number }): string;
    /**
     * Has the receiver answer the requests it takes under `name` with each
     * status in turn, then 200. Each branch starts with the receiver as its
     * branch point left it, so an answer never reaches a sibling branch.
     */
    answer(name: string, statuses: number | number[], options?: AnswerOptions): void;
    /** The index of the stack copy this k6 process drives. */
    copyIndex(): number;
    /** Each app's base URL for HTTP calls from the script. */
    apps(): Record<string, string>;
    /** Each app's URL as a browser behind this copy's gateway opens it. */
    browserApps(): Record<string, string>;
    /** tree.js's calls to the runner; a journey makes none of these itself. */
    registerTree(tree: TreeRegistration): void;
    nextBranch(): { path: string } | null;
    branchPointBegin(name: string): { run: boolean; capture?: true; timeout_ms?: number | null };
    branchPointEnd(name: string, outcome: { ok: boolean; error?: string; ms: number; trace?: BranchVerdict['trace'] }): void;
    branchBegin(path: string): { capture?: true; timeout_ms: number | null };
    branchEnd(path: string, verdict: BranchVerdict): void;
    /** Past epoch millisecond `at`, every call but tree.js's throws; null lifts it. */
    deadline(at: number | null): void;
    /** Internal to tree.js: join reads with the current action, or zero outside capture. */
    evidenceAction(action: number): void;
    /** Internal to tree.js: number of bridge reads including intermediate polls. */
    evidencePosition(): number;
  }

  const rystic: Rystic;
  export default rystic;
}

declare module 'k6/x/rystic/sse' {
  /** One server-sent event. `event` is `message` when the server named no type. */
  export interface SSEEvent {
    id: string;
    event: string;
    data: string;
    /** Wall-clock milliseconds when the event was read, though the VU may have been busy. */
    atMs: number;
  }

  export interface OpenOptions {
    headers?: Record<string, string>;
    /** How long open() waits for the response headers. Default: 60000, as k6/http. */
    timeoutMs?: number;
    /** A proxy for this stream instead of the one k6/http uses. */
    proxy?: string;
    /** PEM certificates to trust on top of the system's, for this stream. */
    ca?: string;
    lastEventId?: string;
    /** Reconnect when the server ends the stream, sending Last-Event-ID. */
    reconnect?: boolean;
    /** The wait before reconnecting when the server sent no `retry`. Default: 3000. */
    retryMs?: number;
  }

  export interface ReadUntilOptions extends OpenOptions {
    /** The most readUntil waits, connecting included. */
    timeoutMs: number;
    /** Stop at the first event this accepts; what it throws rejects readUntil. */
    until?: (event: SSEEvent) => boolean;
    /** Stop at this many events. */
    count?: number;
  }

  export interface Stream {
    /** The next unread event; rejects after timeoutMs or once the stream has ended. */
    next(timeoutMs: number): Promise<SSEEvent>;
    /** Every buffered event, without waiting. */
    poll(): SSEEvent[];
    close(): void;
  }

  export interface SSE {
    /** Connects, and returns once the server has answered; events then buffer. */
    open(url: string, options?: OpenOptions): Stream;
    /** Reads one stream until a condition holds; it is listening when it returns. */
    readUntil(url: string, options: ReadUntilOptions): Promise<SSEEvent[]>;
  }

  const sse: SSE;
  export default sse;
}

declare module 'k6/x/rystic/tree' {
  import type { BrowserContext, Page } from 'k6/browser';
  import type { Options } from 'k6/options';

  type BrowserContextOptions = Parameters<typeof import('k6/browser').browser.newContext>[0];

  /** What a branch point or branch body gets. */
  export interface BranchContext {
    /** The branch point's name or the branch's path. */
    name: string;
    /**
     * A browser context closed when the body ends, however it ends. k6 holds
     * one at a time: close it (`await context.close()`) before opening the
     * next person's, and carry a session over with `context.cookies()` and
     * `addCookies()`.
     */
    newContext(options?: BrowserContextOptions): Promise<BrowserContext>;
    /** A page in a new context closed when the body ends; a second tab is `page.context().newPage()`. */
    newPage(options?: BrowserContextOptions): Promise<Page>;
    /** A k6/websockets socket closed when the body ends, whose messages count as the app's answers. */
    webSocket(url: string, protocols?: string | string[], params?: object): import('k6/websockets').WebSocket;
    /** Names a step; the verdict lists the steps a branch reached. */
    step<T>(title: string, fn: () => T | Promise<T>): Promise<T>;
  }

  export interface BranchPointOptions {
    /** The branch point this one starts from; none starts from boot. */
    parent?: string | null;
  }

  export interface BranchOptions {
    /** This branch's deadline, which the runner enforces. */
    timeoutMs?: number;
    /**
     * Declares the branch NOT POSSIBLE on this stack: the runner never runs
     * it and the verdict shows it apart, with this reason.
     */
    notPossible?: NotPossible | null;
  }

  export interface NotPossible {
    /** The capability the stack lacks, never a failure ("a Google OIDC signing key"). */
    lacks: string;
    /** Why the branch needs it. */
    why: string;
  }

  export type Body = (ctx: BranchContext) => void | Promise<void>;

  export function branchPoint(name: string, run: Body, options?: BranchPointOptions): void;
  export function branch(path: string, at: string | null, fn: Body, options?: BranchOptions): void;

  export interface Matchers {
    toBe(expected: unknown): void;
    toEqual(expected: unknown): void;
    toContain(item: unknown): void;
    toMatch(pattern: RegExp | string): void;
    toBeGreaterThan(n: number | bigint | Date): void;
    toBeGreaterThanOrEqual(n: number | bigint | Date): void;
    toBeLessThan(n: number | bigint | Date): void;
    toBeLessThanOrEqual(n: number | bigint | Date): void;
    toBeTruthy(): void;
    toBeFalsy(): void;
    toBeNull(): void;
    toBeUndefined(): void;
    toBeDefined(): void;
    toHaveLength(n: number): void;
    toHaveProperty(key: string | string[], value?: unknown): void;
  }

  /** Expectations on `actual`; `what` names it in the failure, which halts the branch. */
  export function expect(actual: unknown, what?: string): Matchers & { not: Matchers };

  export class AssertionError extends Error {}
  export class TimeoutError extends Error {}

  export const options: Options;
  /** The journey's default function. */
  export function run(): Promise<void>;
}

declare module 'k6/x/rystic/shortcuts' {
  import type { Page } from 'k6/browser';
  import type { CookieJar, RefinedResponse } from 'k6/http';
  import type { DiffResult, InboxMessage, SessionOptions } from 'k6/x/rystic';

  /**
   * Which calls a fault takes and for how long: `onCalls` numbers them from
   * 1, `rate` draws each from 0 to 1, and `duration` (a Go duration) or
   * `until` (an RFC 3339 time on the simulator's clock) ends it.
   */
  export interface FaultWhen {
    onCalls?: number[];
    rate?: number;
    duration?: string;
    until?: string;
  }

  /** The answer a refused call gets: one body at most, as JSON, HTML or text. */
  export type RefusalBody =
    | { json?: unknown; html?: never; text?: never }
    | { html?: string; json?: never; text?: never }
    | { text?: string; json?: never; html?: never };

  export type Refusal = RefusalBody & { status: number; headers?: Record<string, string> };

  export interface HangOptions extends FaultWhen {
    /** The simulator carries the call out first, so its effect lands and its answer never does. */
    afterHandler?: boolean;
  }

  /**
   * Refuses each call to `endpoint` with `status` and its body.
   * Endpoint glob syntax: `'METHOD /exact/path'` (e.g. `'POST /v1/checkout/sessions'`),
   * `'METHOD /prefix/*'` (matches served routes under the prefix), or `'*'` (every route).
   */
  export function fail(simulator: string, endpoint: string, options: Refusal & FaultWhen): void;
  /**
   * Refuses each call to `endpoint` (`'METHOD /path'`, `'METHOD /prefix/*'`, or `'*'`)
   * as the service's rate limit does, with the refusal the simulator declares unless one is given.
   */
  export function rateLimit(simulator: string, endpoint: string, options?: Partial<Refusal> & FaultWhen & { retryAfter?: number }): void;
  /** Holds each call to `endpoint` (`'METHOD /path'`, `'METHOD /prefix/*'`, or `'*'`) for `ms` milliseconds, then drops it unanswered. */
  export function stall(simulator: string, endpoint: string, ms: number, options?: HangOptions): void;
  /** Holds each call to `endpoint` (`'METHOD /path'`, `'METHOD /prefix/*'`, or `'*'`) unanswered until the caller gives up or `clear` turns it off. */
  export function timeOut(simulator: string, endpoint: string, options?: HangOptions): void;
  /** Refuses each call as a token without its scope: 403 with `WWW-Authenticate: Bearer error="insufficient_scope"`. */
  export function refuseScope(simulator: string, endpoint: string, options?: Partial<Refusal> & FaultWhen & { scope?: string }): void;
  /** Refuses each call as a caller without permission: 403 with the body given. */
  export function refusePermission(simulator: string, endpoint: string, options?: Partial<Refusal> & FaultWhen): void;
  /** One step of a fault sequence: the calls it takes and one answer. */
  export type SequenceStep = { onCalls: number[]; afterHandler?: boolean } & (
    | (Refusal & { stall?: never; timeOut?: never; malformed?: never; rateLimit?: never })
    | (Partial<Refusal> & { rateLimit: true; status?: never; stall?: never; timeOut?: never; malformed?: never })
    | { stall: number; status?: never; timeOut?: never; malformed?: never; rateLimit?: never }
    | { timeOut: true; status?: never; stall?: never; malformed?: never; rateLimit?: never }
    | { malformed: true; status?: never; stall?: never; timeOut?: never; rateLimit?: never }
  );
  /**
   * Arms one answer per call number on `endpoint` (`'METHOD /path'`, `'METHOD /prefix/*'`, or `'*'`)
   * before the run, counted from the arm; every call no step names passes.
   */
  export function failSequence(simulator: string, endpoint: string, steps: SequenceStep[], options?: { duration?: string; until?: string }): void;
  /** Turns off every fault the fault shortcuts armed, on one simulator or every one. */
  export function clear(simulator?: string): void;

  /** One turn of a model simulator's script. */
  export interface Turn {
    /** The requests this turn answers; an empty field matches any. */
    when?: { model?: string; system?: string; message?: string };
    text?: string;
    tool?: string;
    input?: Record<string, unknown>;
    /** The tool call's id. */
    id?: string;
    /** Content blocks as the model's API writes them, before `text` and `tool`. */
    content?: Array<Record<string, unknown>>;
    stopReason?: string;
  }

  /** Queues a model simulator's next turns, replacing its script. */
  export function script(simulator: string, turns: Turn[], options?: { unmatched?: 'default' | 'refuse' }): void;
  /** Turns off scripted turns on one simulator or every one. */
  export function disarm(simulator?: string): void;

  /** Lays a seed, its JSON text or object, on a simulator over the state it has. */
  export function laySeed(simulator: string, seed: string | Record<string, unknown>): void;

  /** A read asked again until `until` holds or `tries` are done, `intervalMs` (500) apart. */
  export interface Until<T> {
    tries: number;
    intervalMs?: number;
    until: (read: T) => boolean;
  }

  /** Reads the diff since `since` (`branch` by default) until it holds, and returns the last read. */
  export function recordsUntil(simulator: string, wait: Until<DiffResult> & { since?: string }): DiffResult;
  /** The records of a family the diff added or changed, of one owner (null for none) or every owner, as it left them. */
  export function changed<R = Record<string, any>>(diff: DiffResult, family: string, owner?: string | null): R[];
  /** One record by key as the diff left it, or undefined; a key two owners changed needs `owner`, null for none. */
  export function record<R = Record<string, any>>(diff: DiffResult, family: string, key: string, owner?: string | null): R | undefined;

  export interface MailAttachment {
    /** The filename: one line with no `"` or `\`. */
    name: string;
    /** A MIME type with no parameters, such as application/pdf; not multipart. */
    type: string;
    /** The bytes; a string sends its UTF-8 bytes. */
    data: string | ArrayBuffer;
    /** Default: attachment. */
    disposition?: 'attachment' | 'inline';
    /** An inline part's Content-ID, such as `<logo@example.com>`. */
    id?: string;
  }

  export interface Mail {
    from: string;
    to: string;
    cc?: string;
    subject: string;
    text: string;
    /** Parts after the text, which make the mail multipart/mixed. */
    attachments?: MailAttachment[];
    /** The mailbox's caller, as the simulator's seed names it. */
    user?: string;
    /** More header lines, such as In-Reply-To and References; not one deliverMail writes. */
    headers?: Record<string, string>;
    threadId?: string;
    /** Default: INBOX and UNREAD. */
    labels?: string[];
    /** Default: gmail. */
    simulator?: string;
  }

  export interface DeliveredMail {
    id: string;
    threadId: string;
    messageId: string;
    /** Each attachment as Gmail filed it, in the order given; empty without any. */
    attachments: { name: string; partId: string; attachmentId: string }[];
  }

  /** Delivers a mail from outside to a Gmail mailbox and returns it once the simulator holds it, or throws the status of a refused insert. */
  export function deliverMail(mail: Mail): DeliveredMail;
  /** The values of a mail message's header, any case. */
  export function headers(message: Record<string, any>, name: string): string[];
  /** The sent Gmail messages the diff added or changed on a thread whose To names the one address `to` names, any case. */
  export function sentTo<R = Record<string, any>>(diff: DiffResult, threadId: string, to: string): R[];
  /** The Gmail drafts the diff added or changed on a thread or threads. */
  export function draftsOn<R = Record<string, any>>(diff: DiffResult, threads: string | string[]): R[];

  export type Answer = RefinedResponse<'text'>;

  export interface RequestOptions {
    form?: Record<string, string>;
    json?: unknown;
    body?: string;
    headers?: Record<string, string>;
    /** The status to expect; a 2xx when left out. */
    status?: number;
    /** How many redirects to follow; none when left out. */
    redirects?: number;
  }

  /** A client of one of the stack's apps, with one cookie jar. */
  export class Console {
    /** `app` as rystic.apps() names it; the stack's only app when left out. */
    constructor(app?: string);
    readonly jar: CookieJar;
    /** Sends one request and expects its status. */
    request(method: string, path: string, options?: RequestOptions): Answer;
    /** Sends the request until its status is as expected and `until` holds, and returns the last answer. */
    requestUntil(method: string, path: string, options: RequestOptions & Until<Answer>): Answer;
  }

  /**
   * What approveConsent opens its page with: the body's context or the
   * browser, in a browser context of its own, or a browser context.
   */
  export interface PageOpener {
    newPage(): Promise<Page>;
  }

  /**
   * Chooses `user` (an email or label) on a simulator's OAuth consent page,
   * in a page it closes, and returns the callback's query; the browser
   * stops at the authorize URL's redirect_uri, or `callback`, and an
   * authorize URL that sends it straight back returns that query. A page
   * that asks for an email first is signed in to as `user` and allowed, for
   * `organization` (its id or name) or else the one the page preselects.
   */
  export function approveConsent(opener: PageOpener, authUrl: string, user: string, options?: { callback?: RegExp | string; organization?: string }): Promise<string>;

  /**
   * Signs `user` in (or up) on an auth simulator (such as Clerk) and returns
   * the session token the app accepts, matching `rystic compose session`.
   */
  export function session(simulator: string, user: string, options?: SessionOptions): string;
  /**
   * Pays a checkout session (`sessionRef` — its id, checkout URL, or client
   * secret) on a payments simulator (such as Stripe) as `email` and returns
   * the redirect `Location` URL (or `""` if none), matching `rystic compose checkout`.
   */
  export function checkout(simulator: string, sessionRef: string, email: string): string;
  /**
   * Takes `action` on a customer billing portal URL (`portalUrl`) on a payments
   * simulator (such as Stripe) and returns the redirect `Location` URL,
   * matching `rystic compose portal`.
   */
  export function portal(simulator: string, portalUrl: string, action: string): string;
  /**
   * Lists every email message delivered to `address` on a mail simulator
   * (such as Resend), matching `rystic compose inbox`.
   */
  export function inbox<M = InboxMessage>(simulator: string, address: string): M[];
}
