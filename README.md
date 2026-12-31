# xk6-rystic

Branched user journeys on [k6](https://k6.io), run by `rystic verify` against
Rystic simulators. This directory holds six parts:

| Part | What it is |
|---|---|
| `k6/x/rystic` (`rystic.go`, `bridge.go`) | A k6 extension: the verbs a journey calls (reset, snapshot, arm a control, diff, calls, barriers, what the receiver answers, a statement in the app's database, a stop, a start and the log of one of the app's services, the branch lifecycle), each one request to the runner's loopback bridge. |
| `k6/x/rystic/sse` (`sse/`) | A k6 extension: a server-sent events client that reads on its own goroutine, so a virtual user can hold a stream open while it makes HTTP calls and drives a browser. |
| `k6/x/rystic/tree` (`tree/`) | The branch-tree runtime a journey imports: `tree.js`, which `k6-rystic` serves itself, so no repository or checkout holds a copy. |
| `k6/x/rystic/shortcuts` (`shortcuts/`) | One named call for each step journeys share: arm a fault, script a model, deliver a mail, read records, call an app, approve a consent page, lay a seed. `shortcuts.js`, served the same way. |
| `k6/x/rystic/web` (`web/`) | What browser code expects and k6 lacks: `URL` and `URLSearchParams`, which `tree.js` makes globals, and Playwright's text selectors, which it gives every page. `web.js`, served the same way; a journey does not import it. |
| `js/rystic.d.ts` | TypeScript types for the four modules a journey imports. |

## License

This directory is licensed under the Apache License 2.0 (`LICENSE`). k6 itself
is licensed under the GNU Affero General Public License 3.0, so `k6-rystic`,
the k6 binary `build.sh` produces, is a modified k6: its corresponding source
is the k6 release `go.mod` names, this directory, and `build.sh`.

The extension imports only the Go standard library, k6 and its JavaScript
engine, Sobek. `boundary_test.go` fails on any other import, on any module of
Rystic's private repository in the build, and on a `replace` that points
outside this directory. The extension reaches the runner only through the
documented bridge protocol below; no runner code is linked into `k6-rystic`,
and no simulator credential enters it.

## Build

```sh
./build.sh                 # bin/k6-rystic for this machine
./build.sh /path/k6-rystic # elsewhere; GOOS and GOARCH name another target
```

`build.sh` runs `xk6 build` with the k6 release and the Go toolchain `go.mod`
pins, without cgo, build paths or version-control stamps, so two builds of one
commit give the same binary from any checkout. The binary's build information
names the module's directory, so xk6 reaches it through the symlink
`/tmp/xk6-rystic`, and a lock on `/tmp/xk6-rystic.lock` keeps a second build on
the host waiting until the first is done. It needs Go, Perl for the lock and the
Go module proxy; it needs no Docker.

## A journey

```ts
import http from 'k6/http';
import rystic from 'k6/x/rystic';
import { branchPoint, branch, expect, type BranchContext } from 'k6/x/rystic/tree';

export { options, run as default } from 'k6/x/rystic/tree';

branchPoint('signed-in', async ({ newPage }: BranchContext) => {
  const page = await newPage();
  await page.goto(`${rystic.browserApps().shop}/login`);
  // ... sign in
});

branch('signed-in › refund fails upstream', 'signed-in', () => {
  rystic.arm('stripe', 'fail', { endpoint: 'POST /v1/refunds', refusal: { status: 502 } });
  const res = http.post(`${rystic.apps().shop}/orders/1/refund`);
  expect(res.status, 'refund').toBe(502);
  expect(rystic.diff('stripe', 'branch').added, 'refunds made').toHaveLength(0);
});
```

- `branchPoint(name, run, { parent })` declares a shared prefix. The runner
  snapshots the world once `run` has finished, and each branch from it starts
  from that snapshot. A branch point with a `parent` starts from the parent's.
- `branch(path, at, fn, { timeoutMs, notPossible })` declares a leaf that
  starts from branch point `at`, or from boot when `at` is `null`.
  `notPossible: { lacks, why }` declares that the stack lacks a capability
  the branch needs: the runner never runs it and rules it NOT POSSIBLE with
  that reason.
- `expect(actual, what)` throws on the first expectation that does not hold
  and ends the branch. Its matchers are `toBe`, `toEqual`, `toContain`,
  `toMatch`, `toBeGreaterThan`, `toBeGreaterThanOrEqual`, `toBeLessThan`,
  `toBeLessThanOrEqual`, `toBeTruthy`, `toBeFalsy`, `toBeNull`,
  `toBeUndefined`, `toBeDefined`, `toHaveLength` and `toHaveProperty`, each
  with `.not`. A matcher given a value it cannot judge (`toContain` on
  `undefined`, `toBeGreaterThan` on a string) fails, with `.not` too.
  `toEqual` compares by content: maps (their keys too), sets member for
  member, errors by name, message, cause and errors, boxed primitives and
  bytes. Like Playwright's, it reads a property set to `undefined` as absent;
  `toHaveProperty` tells the two apart. The comparisons take two numbers or
  two dates.
- A body gets `newContext()` and `newPage()`, whose browser contexts and
  their pages close when the body ends however it ends, each page first,
  since k6 holds a page the body routed open until the page itself closes,
  `webSocket(url, protocols, params)`, a
  `k6/websockets` socket closed when the body ends, and `step(title, fn)`,
  which names the steps the verdict lists. Browser state does not carry from a branch point to a
  branch: only the world the runner snapshots does, the receiver's answers
  and requests among it.
- `rystic.received(name, { timeoutMs, until })` waits for what the app posts
  to the receiver. It asks the bridge again every 500 ms until `until`,
  given each request and its index, answers `true` for one, then returns the
  list. The list keeps what the branch point received, so a journey can
  skip those by index. Past `timeoutMs` it throws, saying how many requests
  the receiver took. It throws what `until` throws, and refuses an answer
  that is not `true` or `false`, such as an async `until`'s promise. Only
  the list it returns counts as a read. Without a wait it returns the list
  at once.
- `rystic.sql(service, statement, { tries, intervalMs, until })` runs one
  statement in the copy's database service, a Postgres the stack file's
  `databases:` lists, and refuses any other service, since a branch's
  restore covers only those. It returns the rows, each an object as
  Postgres' `to_json` writes it; a number a JavaScript number cannot hold
  exactly (a `bigint` past 2^53, a `numeric` past 15 digits) loses digits,
  so select it as `::text` to read it exactly. A write returns the rows its
  `RETURNING` names, or none. The runner runs the statement in that
  service's container, so the journey never connects to the database, and a
  snapshot keeps the rows a branch point wrote. A branch's restore puts the
  database back to its branch point's snapshot with the reset's transaction,
  under the rules and the list of what it leaves in
  `schemas/decisions/2026-11-22-a-reset-drops-the-schemas-and-tables-the-apps-postgres-snapshot-lacks.md`,
  so a statement should change only tables' rows: another change can fail
  the restore or outlast it. One statement a `WITH` clause can hold returns
  its rows; any other (a write without `RETURNING`, a schema change, several
  statements) runs as written and returns none, or fails if it printed rows.
  A psql command (a statement opening with a backslash) is refused before it
  runs, and a row that names one column twice after it ran. With a wait it
  runs the statement again, `intervalMs` apart (500 by default), until a row
  comes back, or one `until` accepts, given each row and its index, and
  throws after `tries` runs. Each try runs the statement again, a write too.
  Only the rows it returns count as a read.
- `rystic.stopApp(service)` stops one of the app's own services, as an
  outage of it would, and `rystic.startApp(service)` starts it again once
  it is healthy. `rystic.startApp(service, { env })` starts a new container
  that reads the environment the stack gave the service with each name set
  to its string, or unset where `null`: each call's `env` is over the
  stack's own, not the last call's. The service is one of the app's with a
  single container, never a simulator, the gateway or a helper. The change
  lasts until the body ends: the runner then starts the service as the
  stack started it, so a branch point's snapshot holds no stopped app and
  the next branch reads the stack's own environment. A name the service's
  image sets, or one the project's `.env` file sets, cannot be unset, and
  the call throws. The container check leaves the service the body named
  alone and still watches the rest. `rystic.appLog(service, { sinceMs })`
  returns what the service wrote, its standard error among its output, as
  text: all its containers hold, or what they wrote from the epoch
  millisecond `sinceMs` on.
- With `RYSTIC_LIST_ONLY=1`, `run` sends the declared tree to the runner and
  runs nothing. Otherwise it takes branches from the runner's queue until the
  queue is empty. For each one it walks the branch's branch points from the
  root, runs those the runner says are missing on this copy, then runs the
  leaf. A body that outlives the deadline the runner gives it ends its branch
  as `timedOut`, even when a synchronous call held it past the deadline and
  then returned. The worker then stops with `exec.test.abort()` (k6's exit code
  108), since a JavaScript body cannot be cancelled, so nothing it left running
  reaches the runner; the runner starts a fresh worker for the branches left.
  Past the deadline, until the next body starts, every `k6/x/rystic` verb the
  body calls throws without reaching the runner, while the worker closes its
  browser contexts and sends its verdict, and the branch is timed out.
- A worker that cannot go on, such as one given a queue answer without a branch
  path, stops with `exec.test.fail()` (k6's exit code 110) and logs why.
- A promise a body leaves unawaited that rejects later ends k6's iteration, and
  with it the worker, during whichever branch runs then. That branch has begun
  and has no verdict; the runner fails it and starts a fresh worker for the
  branches left, as it does after a timed-out worker.
- tree.js writes no verdict file: every outcome goes to the runner's ledger
  through `branchPointEnd` and `branchEnd`.

To read only the calls the app makes after a step starts, take
`const { seq, epoch } = rystic.calls(name, { tail: 0 })` before the step and
read `rystic.calls(name, { since: seq, epoch })` after it. For a body the
call's `args` shortens, set `call_capture: all` on that simulator in the
stack and include `wire: 1` in the read. Check `body_truncated` before using
`wire.request.body` or `wire.response.body`. The bridge forwards query
values as written: `wire: true` does not set `wire=1`.

### What an expect has to check

`rystic verify` fails a branch whose body passed without checking the app.
tree.js records each `expect` in a branch body: the line it is written on, its
matcher, and its subject's value with each read that returned it. The reads it
tags are `k6/http`'s answers (status, headers, body, url), messages heard on a
socket from `ctx.webSocket(url)` and the code and reason of a close the app
sent (not one with the code the body's first `close()` of the open socket
sent, nor 1005, 1006 or 1015, which no close frame carries), events from
`k6/x/rystic/sse` and the
arrays, empty too, its `poll()` and `readUntil()` return, what a page,
locator or element handle from `ctx.newPage()` or `ctx.newContext()` returns,
the elements `$$(selector)` or a locator's `all()` lists and the frames a
page's `frames()` or a frame's `childFrames()` lists included, and
`rystic.diff`, `rystic.calls`, `rystic.received`, the rows `rystic.sql`
returns and the text `rystic.appLog` returns, whole, trimmed or a line of
it. Of a barrier, its
`state`, its `calls` and the call it `held` count, that call whole and by
its `method`, `path` and `actor`: the parts the app's calls make. The rest
restates the arm or times the hold. The barrier `rystic.barrierWait` returns
counts whole too. One that `rystic.barriers` lists does not, and nor does the
list, as the journey's arms set which are listed: assert `barriers[0].state`.
A list of elements or frames
counts with its length while the journey leaves it as it came; a context's
`pages()` does not count.
An answer's URL counts only when it is not the one the journey asked for. A `Date` header, on a
`k6/http` answer or a page's, counts only as its whole value, never for the
numbers in it. A list of keys counts when it holds exactly the keys of an
object a read returned, in any order, as `Object.keys` of a map the app
answered does. A key alone does not. The `status` of a request
`rystic.received` returns is the one `rystic.answer` set, so it counts as a
status does, and `rystic.answer` reads nothing. A read counts in the
branch whose body made it. A value read in a branch point's body or before the
branch began does not count. At the branch's end the runner fails it, naming
the rule, the `expect` as written and its line, when:

- no-assertion: no `expect` held, or the worker sent no record.
- literal-subject: the subject is a literal, or a value no tagged read
  returned, such as a count the journey worked out.
- not-live: the subject was read before the branch began, or comes from
  `page.evaluate`, which runs the journey's own code in the page.
- tautology: the `expect` cannot fail: `toBeDefined()`, a subject compared with
  itself, `toContain('')` on a string, `toMatch` with a pattern every
  string matches, `.not.toBe` an object the journey built, a length, a
  locator's `count()` or a barrier's `calls` compared with 0, a length
  compared with itself, or an `expect` that failed while the body caught the
  error and passed.
- presence-only: every `expect` checks only that an answer or element is
  there: a status code (the receiver's too), a header, an element visible or
  enabled, a value defined or truthy, a property named with no value, a
  count above 0 (a barrier's `calls` too), or of an answer or a barrier only
  the parts the journey set.

Assert on what the app or a simulator answered: a field of the body, a
message's content, the text of an element, a row `rystic.diff` reports or
`rystic.sql` reads. A
count is `expect(list).toHaveLength(n)`, and a count of one or more is
`expect(list).not.toHaveLength(0)`; a barrier's calls is
`expect(barrier.calls).toBe(n)`.

`rystic.d.ts` types `k6/x/rystic`, `k6/x/rystic/sse`, `k6/x/rystic/tree` and `k6/x/rystic/shortcuts`. Add it to a TypeScript project beside `@types/k6`.

### Shortcuts

```ts
import { fail, clear, deliverMail, recordsUntil, sentTo, Console } from 'k6/x/rystic/shortcuts';

branch('signed-in › a reply that Gmail refuses', 'signed-in', () => {
  fail('gmail', 'POST /gmail/v1/users/{userId}/messages/send', { status: 502, html: '<h1>Bad Gateway</h1>' });
  const mail = deliverMail({ user: 'nick@example.com', from: 'Ann <ann@client.example>', to: 'nick@example.com', subject: 'Quote', text: 'Price for 3?' });
  const app = new Console('console');
  app.request('POST', '/replies', { form: { thread: mail.threadId } });
  const d = recordsUntil('gmail', { tries: 10, until: (x) => x.counts.added > 1 });
  expect(sentTo(d, mail.threadId, 'ann@client.example'), 'replies sent').toHaveLength(0);
  clear('gmail');
});
```

Each shortcut is a `k6/x/rystic` verb or a k6 call, so its reads count as
those verbs' reads, and it throws on an argument it cannot send before it
calls anything.

- **Faults** arm the simulator's `fail` control on one endpoint: a route as
  `METHOD /path` (the real API's path, or the template `GET /_rystic/routes`
  lists), a pattern `METHOD /prefix/*`, or `*`. `fail(sim, endpoint,
  { status, json | html | text, headers })` refuses each call with that
  answer. `rateLimit(sim, endpoint)` refuses it with the rate-limit refusal
  the simulator declares for the route; `status` (429 by default), a body,
  `headers` or `retryAfter` (seconds) give the refusal instead, which a
  simulator that declares none needs. `stall(sim, endpoint, ms)` holds each
  call `ms` milliseconds, then drops it unanswered; `timeOut(sim, endpoint)`
  holds it until the caller gives up. Either with `afterHandler: true` lets
  the simulator carry the call out first, so its effect lands and its answer
  never does. `refuseScope(sim, endpoint, { scope })` answers 403 with RFC
  6750's `WWW-Authenticate: Bearer error="insufficient_scope"`, and
  `refusePermission(sim, endpoint)` answers 403; both take a `status` and a
  body. The simulator refuses at arm a refusal's `headers` that name a
  header twice in any case, set `Content-Type` (the body's kind sets it)
  or a framing header, so the fault never arms. Every
  fault takes `onCalls` (call numbers from 1), `rate` (0 to 1),
  and `duration` (a Go duration) or `until` (an RFC 3339 time on the
  simulator's clock). Arming an endpoint again replaces its fault.
  `failSequence(sim, endpoint, steps, { duration | until })` arms one answer
  per call number before the run: each step names its `onCalls` and one of
  `status` (with a body), `stall` (ms), `timeOut`, `malformed` or
  `rateLimit`, with `afterHandler` if it acts after the call is carried
  out. Calls count from the arm, and a call no step names passes. The
  simulator refuses with 409 a fault that could take no call, because a
  more specific one owns every route it covers.
  `clear(sim)` turns off every fault on the simulator, and `clear()` on
  every simulator; the runner fails a branch that ends with one armed.
- **Model scripting**: `script(sim, turns, { unmatched })` replaces a model
  simulator's scripted turns. A turn gives `text`, a `tool` call with
  `input`, or `content` blocks, a `stopReason`, and `when` (`model`,
  `system`, `message`) to answer only the requests it matches.
  For client-side tool search in Responses, use
  `{ content: [{ type: "tool_search", input: { query: "orders" } }] }`.
  Use `tool` for a function loaded by the next request's `tool_search_output`,
  or for a function literally named `tool_search`.
  `disarm(sim)`, or `disarm()` for every simulator, turns the script off
  before the branch ends.
- **Mail**: `deliverMail({ from, to, subject, text, attachments, user, cc,
  headers, threadId, labels })` files a mail from outside in a Gmail mailbox as
  Gmail's `messages.insert` does (labeled `INBOX` and `UNREAD` by default),
  waits until the simulator has run the insert, reading its call log every
  500 ms, and returns its `id`, `threadId` and `messageId` from the diff
  since a mark it moves, `deliver-mail`, with each attachment's `name`,
  `partId` and `attachmentId` as the message's `payload` there names them.
  An attachment gives a `name` (one line with no `"` or `\`), a MIME `type`
  with no parameters, its `data` as a string (its UTF-8 bytes) or an
  `ArrayBuffer`, a `disposition` (`attachment`, the default, or `inline`)
  and, inline, an `id` Content-ID such as `<logo@example.com>`. With any,
  the mail is `multipart/mixed`, its text first, each part base64 in
  76-column lines; without, it is the one text part. A Gmail simulator
  whose diff shows no `payload` names no attachment ids, so deliverMail
  throws once such a mail is filed. An insert the simulator refused,
  such as one with a label the mailbox lacks, throws its status, and the
  branch's deadline ends a mail the simulator never runs. `user` names the
  mailbox's caller, and `headers` such as `In-Reply-To` thread it; a header
  deliverMail writes itself (`From`, `To`, `Cc`, `Subject`, `Message-ID`
  and the MIME ones) is refused there. The simulator's `inject` control
  carries the insert and is off again once the mail lands, so deliverMail
  refuses a simulator with an inject schedule a journey armed rather than
  replace it. A schedule the simulator loaded at boot reads unarmed, so the
  insert replaces it, and deliverMail throws, naming it, once its insert is
  off: a stack that delivers mail loads no inject schedule at boot.
  `headers(message, name)`
  reads a message's header values from its rendered `payload.headers`,
  encoded words decoded as `messages.get` serves them, or else from its
  `raw` as written; a value it decodes from `raw` is no read of its own, so
  pick records with it and assert on the records. `sentTo(diff, threadId,
  to)` picks a thread's sent messages whose `To` names the one address
  `to` names, itself and in any case, and `draftsOn(diff, threadIds)` a
  thread's drafts.
- **Records**: `recordsUntil(sim, { tries, intervalMs, until, since })`
  reads `rystic.diff` until `until` holds or `tries` reads, `intervalMs`
  (500) apart, are done, and returns the last read for the expects after it.
  `since` is a mark, `branch` by default: the runner marks every simulator
  `branch` as each branch begins, so a branch point's body names its own.
  `changed(diff, family, owner)` is a family's records the diff added or
  changed, of one owner, of none (`null`) or of every owner, as it left
  them, and `record(diff, family, key, owner)` one of them by key. A
  family each owner keys alike, such as a mailbox's settings, needs
  `owner`: without it, a key two owners changed throws. The poll is the journey's own loop
  of `rystic.diff`, so each read it makes counts, not only the last.
- **App requests**: `new Console(app)` is a client of the app
  `rystic.apps()` names `app` (the only app when left out), with one cookie
  jar, `jar`. `request(method, path, { form | json | body, headers, status,
  redirects })` follows no redirect unless `redirects` says how many, and
  expects the answer's `status`, or a 2xx; the expect names the journey's
  line. `requestUntil(method, path, { tries, intervalMs, until, ... })` asks
  again until the status is as expected and `until` holds, and expects and
  returns the last answer.
- **OAuth consent**: `await approveConsent(opener, authUrl, user)` opens a
  simulator's consent page at `authUrl`, chooses `user` (the email a button
  offers, in any case, or else a label the form posts), and returns the
  query the simulator sent the browser back with (`code=...&state=...`).
  Given the body's context or k6's `browser`, it opens a browser context
  of its own and closes it; k6 holds one context at a time, so a body with
  a page open passes that page's context instead, and the consent page
  shares its cookies. The browser stops at the authorize URL's
  `redirect_uri`, matched by scheme, host, port and path whatever query
  the simulator adds, or at `{ callback }`, a URL or a RegExp, so the
  journey hands the query to the app through its own client. The callback
  is a GET the simulator redirects the browser to, never the authorize page
  or its form. An authorize URL that sends the browser straight back, as an
  OAuth error does, returns that query. A page that asks for an email first,
  as Clerk's does, is signed in to as `user` (switching account if someone
  else is) and allowed, for `{ organization }`, an id or a name, when given.
  A page that offers no user to
  choose, or a consent that lands anywhere else, throws, naming where.
- **Seeds**: `laySeed(sim, seed)` lays a seed over the simulator's state:
  the JSON text a journey's `seed/<simulator>.json` holds, as k6's `open()`
  reads it in the init context, or its object.

### Server-sent events

```ts
import sse from 'k6/x/rystic/sse';

const stream = sse.open(`${rystic.apps().shop}/api/events`);  // returns once the server answers
http.post(`${rystic.apps().shop}/checkout`);                  // events buffer meanwhile
const event = await stream.next(5000);                        // { id, event, data, atMs }
stream.close();

const events = await sse.readUntil(url, { timeoutMs: 10000, until: (e) => e.event === 'paid' });
```

- `open(url, options)` and `readUntil(url, options)` return once the server has
  answered the request, so an action the script takes next cannot fire its
  event before the stream listens.
- `next(timeoutMs)` needs its wait, and pending `next()` calls settle in the
  order they were made. `poll()` takes every buffered event without waiting.
  `readUntil` rejects at `timeoutMs`, even under a flood. Like a branch body
  held past its deadline, a VU that a synchronous call holds past `timeoutMs`
  finds it timed out, even for an event that arrived in time, and its stream
  takes no event after `timeoutMs`. It reads one event per turn of the VU's
  event loop, so the VU's timers run meanwhile, and rejects with what `until`
  throws, so an `expect` inside it fails as itself.
- A stream takes k6's own HTTP transport, so whatever proxy, TLS and hosts
  settings k6/http has (`HTTPS_PROXY`, `SSL_CERT_FILE`, the `hosts` option)
  route it too. The `proxy` and `ca` options route one stream differently.
- The stream is read as the HTML standard's event-stream format defines it.
  With `reconnect: true` it reconnects when the server ends the stream,
  sending `Last-Event-ID`, after the server's `retry` or `retryMs`.


### Selectors and addresses

A page, frame, locator or element takes Playwright's `text=`, a quoted text,
and `:has-text()`, `:text()` and `:text-is()` in a CSS selector. k6's own
CSS engine has none of them, so `web.js` rewrites such a selector as the
XPath that finds the same elements. In an open shadow root use `text=` or
`getByRole`: k6 cannot act on what an XPath finds there. Any other selector
reaches k6 as written, and an error names the selector the journey wrote.
Beside a text it reads tags, ids, classes, attributes, the combinators,
`:has()`, `:not()`, `:is()`, `:nth-child()` and the like, and refuses what
it cannot carry over. A CSS class such as `:visible` is k6's own step, `>>
visible=true`.

`URL` and `URLSearchParams` are globals, for hosts written in ASCII. The
parts of a `URL` made from an address the app gave count as that read.

## The bridge protocol

The runner serves one bridge per run on loopback and starts each k6 process
with two variables: `RYSTIC_BRIDGE`, the bridge's base URL, and
`RYSTIC_BRIDGE_TOKEN`, its bearer token. A worker that opens a browser also
needs `K6_BROWSER_ARGS` to hold `no-sandbox` wherever the machine denies the
user namespaces Chromium's sandbox needs, as GitHub's Ubuntu runners do. A
runner with a deadline for the whole run passes it as `RYSTIC_MAX_DURATION`
(a k6 duration, such as `45m`); without one, k6 does not end the run. Every
verb is one request:

```
POST {RYSTIC_BRIDGE}/v1/{verb}
Authorization: Bearer {RYSTIC_BRIDGE_TOKEN}
Content-Type: application/json

{ ...the verb's arguments }
```

The bridge answers `200` with `{"result": <value>}`, `null` when the verb has
nothing to return; a `200` without `result` is an error. Any other status, or
an answer that carries `error`, is a refusal, `{"error": "<message>"}`, which
the script sees as a thrown `Error` naming the verb. A call ends at `RYSTIC_BRIDGE_TIMEOUT` (a Go duration, 60s
when unset: k6/http's default request timeout) plus any wait the call itself
asks for (`barrierWait`'s `timeout_ms`, `settle`'s `query.timeout_ms`), or when
the virtual user stops. A runner that enforces its own deadline on a verb sets
`RYSTIC_BRIDGE_TIMEOUT` above it.

`simulator` names one simulator of the stack copy the k6 process drives.
`arm`, `off` and `armed` take an empty `simulator` to mean every simulator of
the copy. `clock` with an empty `simulator` moves the copy's whole stack, its
apps and every simulator, and takes `advance_seconds` (whole seconds above 0)
or `time` (an RFC3339 instant) alone.

| Verb | Arguments | Result |
|---|---|---|
| `context` | `app_reads: 1` advertises observed lookups | `{copy, apps, browser_apps}`: the copy's index and each app's URL for scripts and for a browser behind the copy's gateway, all three required. With `app_reads: 1` in the answer, the two maps are instead lists of full-stack keys. |
| `appURL`, `browserAppURL` | `name` | Only with observed lookups: the script or browser URL of one app key, or a refusal |
| `reset` | | every simulator and app store of the copy back to boot |
| `snapshot` | `name` | a named snapshot of the copy |
| `restore` | `name` | the copy back to a named snapshot |
| `arm` | `simulator`, `control`, `value` | the control's answer; `control` is its registry name |
| `off` | `simulator`, `control` | |
| `armed` | `simulator` | `[{simulator, control, class, value}]`: the fault and setting controls armed now, the clock aside |
| `mark` | `simulator`, `name` | a diff mark at now |
| `diff` | `simulator`, `since` | the simulator's diff since the mark (the last reset when empty) |
| `calls` | `simulator`, `query` | the simulator's call log; `query` holds the log's own parameters |
| `settle` | `simulator`, `query` | the simulator's settle answer; `query` holds its parameters. A `timeout_ms` past 60000, the most one settle call waits, is waited in full: the runner asks again with what is left until the answer is settled |
| `barrierWait` | `simulator`, `name`, `timeout_ms` | the barrier once it holds a call, or still `armed` at `timeout_ms`. A `timeout_ms` past 60000, the most one barrier wait waits, is waited in full: the runner asks again with what is left |
| `barriers` | `simulator` | `{barriers}` |
| `clock` | `simulator`, `set` | |
| `deliver` | `simulator`, `ask` | the delivery's answer |
| `received` | `name` | the requests the stack's receiver took under `name`; a waiting `rystic.received` sends it again until its wait holds |
| `answer` | `name`, `statuses`, `body`, `path`, `headers`, `every` | the runner runs `rystic compose answer` on the copy: the receiver answers the requests it takes under `name` with each status in turn, then 200, each with `body` (a JSON string as text, any other value as JSON) and `headers` (an object of strings, set on the response) at `path` below its address, or any path; `every` makes the one status the answer that stands |
| `sql` | `service`, `statement` | the runner runs `rystic compose sql --json` on the copy: the statement runs in that database service's container, and the result is its rows, a JSON array of objects, `[]` for a statement that returns none; a waiting `rystic.sql` sends it again until its wait holds |
| `stopApp` | `service` | the runner runs `rystic compose app stop` on the copy: the service, one of the app's own with one container, stops until `startApp` or the window's end |
| `startApp` | `service`, `env` | the runner runs `rystic compose app start` on the copy, each name of `env` as `--set` (a string) or `--unset` (`null`): the service starts, in a new container when `env` changes what it reads or the last start did; the window's end runs it once with no `env`, naming every service the window stopped or started, so Compose starts the stopped ones in the order of the `depends_on` among them and each changed environment is put back before anything waits on health |
| `scaleApp` | `service`, `replicas` | the runner runs `rystic compose app scale --json` on the copy: the service scales to `replicas` (>= 1) containers and returns each replica's reachable URL; the window's end tears down the extra replicas and restores the single container |
| `appLog` | `service`, `since_ms` | the runner runs `rystic compose app logs` on the copy: the text the service's containers wrote, from the epoch millisecond `since_ms` on when given |
| `registerTree` | `branch_points: [{name, parent}]`, `branches: [{path, at, timeout_ms}]` | the dry run's tree |
| `nextBranch` | | `{path}` of this copy's next branch, or `null` when none is left |
| `branchPointBegin` | `name` | `{run, timeout_ms}`: `run` is false when the copy has the branch point's snapshot; when true, the runner has put the copy in the parent's state (boot for a root), and `timeout_ms` is the prefix's deadline, a positive integer or `null` for none |
| `branchPointEnd` | `name`, `ok`, `error`, `ms` | the runner snapshots the branch point when `ok` |
| `branchBegin` | `path` | `{timeout_ms}`: the runner has put the copy in the branch's starting state; `timeout_ms` is the branch's deadline, a positive integer or `null` for none |
| `branchEnd` | `path`, `status` (`passed`, `failed`, `timedOut`), `error`, `stack`, `steps`, `ms`, `trace` (each `expect` of the body, for the vacuity audit) | the verdict, for the runner's ledger. The runner alone rules a branch `notPossible`, from what the gateway counted, and refuses that status from a worker |

The runner may set `capture: true` on the begin reply of a prefix or
branch it runs. Then both end reports carry a trace, including when a
matcher throws. Action 1 starts the body; each `step` starts the next
action. The worker tags reads with `X-Rystic-Action` until the body ends.
The trace gives each assertion its action, read occurrences and, for a
length check on an array or string, the length before quoting. It reports
the matcher count and the ordered HTTP statuses, with each response's
position among host reads, counting each SQL or receiver poll. An
assertion on a returned answer refers to the poll that supplied it.
The trace is **private** to the bridge. Only
the runner selects facts for a stored artifact. Without the option,
only branches report their ordinary assertion trace for the audit.

An optional verifier `predicate` on branch begin selects one JSON
subvalue of one HTTP read. The HTTP entry records only the extra
prefix-match or own-property bit. The assertion reports `predicateBound`
only for the reviewed subject and argument. The host checks both entries
against its own policy and the actual matcher outcome. With
`privateFailure`, the worker withholds exception details that could
quote the subject in branch and branch-point reports. These options
never supply a matcher result to a journey.

The private diagnostic runner can request a `w29` HTTP identity
observation only with capture and private failures enabled. Otherwise
there is no observer. The native bridge checks an ordered request prefix
against the application address the copy actually supplied and verifies
the response before the journey sees it. It accepts only the reviewed
test object ID shapes. On a selected assertion the subject must match
the original answer. The bridge returns bounded counts, positions, status
codes and scoped identity digests, not bodies, headers or request URLs.
It discards an incomplete observation without changing the matcher or
grade. The host still has to verify the independent store and original
assertions. This is not a journey option.

For a reviewed branch the runner can supply `literals` keyed by assertion
position. The worker checks both operands directly, not their clipped
quotations. It returns a witness only for an exact ordered string array
or an approved body. A separate `socket` policy binds a single JSON
delivery to the expected endpoint digest and the native message target,
origin and action. A length or field assertion needs the delivered value
itself. The stored evidence includes no endpoint, frame or body bytes.

A captured branch can also request server-sent event evidence. The
native module consumes the runner's one-use `stream_window` on
`branchBegin` and supplies private hooks to the branch runner. It files
the actual connection and the original events and poll arrays on the
VU loop, in the same sequence as bridge reads. The tree records each
handoff by object identity before restoring its audit stamp and binds
each assertion when its matcher runs. With `stream_bind`, the module
also keeps the successful POST response for identity checks. Only the
native bridge adds the private `streams` journal to `branchEnd`. Neither
this journal nor the audit trace is a public result. An absent or lost
journal cannot prove a subscription and does not change the grade.

Ordinary copies return both URL maps in one context call. A projected copy
requires a worker that advertises observed lookups. It sends no URLs in
`context`: `Object.keys(rystic.apps())` and `Object.keys(rystic.browserApps())`
list the same names as the full copy, including service ports. Reading a
value, even with a computed key, asks the bridge for that URL. A missing key
sends an empty name rather than arbitrary script data. The runner records an
omission or coverage gap before refusing the call, so catching the error
does not make the projected result usable.

Results the runner reads from a simulator keep the simulator's own shape, which
`rystic.d.ts` types.

## Tests

```sh
go test ./...                                   # the extension, the SSE client, the license boundary
npm ci                                          # TypeScript, k6's types, and the installer of Chromium's libraries
K6_RYSTIC_BIN=$PWD/bin/k6-rystic go test ./k6test  # journeys on the built binary, and the types
```

`k6test` runs journeys on `k6-rystic` against a fake runner that keeps the
bridge's contract and a fake app with a barrier, an event stream, browser
pages and a consent page: the dry run, the queue across a worker that stops and a fresh one,
nested branch points, `expect` halting a branch and judging every shape,
browser contexts closed on failure and timeout, deadlines a synchronous call
outlives, malformed answers from the runner, one virtual user holding a
call at a barrier while it reads a stream and drives a browser, a routed page
closing with its body, and the shortcuts reaching the bridge as the verbs they
stand for. It needs Chrome or Chromium where k6 finds
it, or at `K6_BROWSER_EXECUTABLE_PATH`; CI uses the headless shell a verifier release ships
(`ingest/cmd/release/verifier-chromium.json`), and runs it headless without its
sandbox, which needs user namespaces a machine's AppArmor may deny. Without `K6_RYSTIC_BIN` or `npm ci` its
tests skip, unless `RYSTIC_REQUIRE_K6=1` or `RYSTIC_REQUIRE_TSC=1` makes the
missing piece a failure.
