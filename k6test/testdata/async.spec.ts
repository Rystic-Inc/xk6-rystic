// Concurrent work inside the one k6 VU: a call held at a barrier, an event
// stream read on its own goroutine, and a browser step, alone and together.
import http from 'k6/http';
import rystic from 'k6/x/rystic';
import sse, { type SSEEvent } from 'k6/x/rystic/sse';
import { branch, expect, type BranchContext } from 'k6/x/rystic/tree';

export { options, run as default } from 'k6/x/rystic/tree';

const app = (): string => rystic.apps().app;
const kind = (ev: SSEEvent): string => JSON.parse(ev.data).kind;

branch('barrier race', null, async () => {
  rystic.arm('app', 'barrier', { name: 'hold-a', endpoint: 'POST /checkout' });
  let aDone = 0;
  const pA = http.asyncRequest('POST', `${app()}/checkout`, null, { redirects: 0 }).then((res) => {
    aDone = Date.now();
    return res;
  });
  expect(rystic.barrierWait('app', 'hold-a', 10000).state, 'barrier after A').toBe('holding');
  const resB = await http.asyncRequest('POST', `${app()}/checkout`, null, { redirects: 0 });
  const bDone = Date.now();
  expect(resB.status, 'B').toBe(303);
  expect(aDone, 'A while B was answered').toBe(0);
  rystic.arm('app', 'barrier', { release: 'hold-a' });
  const resA = await pA;
  expect(resA.status, 'A').toBe(303);
  expect(aDone, 'A answered after B').toBeGreaterThanOrEqual(bDone);
  expect(resA.headers.Location, 'A and B are two orders').not.toBe(resB.headers.Location);
});

branch('sse while the VU is blocked', null, async () => {
  const s = sse.open(`${app()}/events`);
  try {
    const before = Date.now();
    // The app sends the event, then holds the answer: the VU is parked in
    // http.post while the stream's goroutine reads the event.
    const res = http.post(`${app()}/emit?hold=400ms`, JSON.stringify({ kind: 'paid' }));
    const after = Date.now();
    expect(res.status, 'emit').toBe(204);
    const ev = await s.next(5000);
    expect(kind(ev), 'event').toBe('paid');
    expect(ev.atMs, 'read before http.post returned').toBeLessThan(after);
    expect(ev.atMs, 'read after the stream opened').toBeGreaterThanOrEqual(before);
    let timedOut = '';
    try {
      await s.next(200);
    } catch (e) {
      timedOut = String((e as Error).message);
    }
    expect(timedOut, 'an empty wait').toContain('no event within 200ms');
  } finally {
    s.close();
  }
});

branch('sse during a browser step', null, async ({ newPage }: BranchContext) => {
  const page = await newPage();
  const clicked = sse.readUntil(`${app()}/events`, { timeoutMs: 10000, until: (ev) => kind(ev) === 'clicked' });
  await page.goto(`${rystic.browserApps().app}/page`);
  await page.locator('#emit').click();
  const evs = await clicked;
  expect(kind(evs[evs.length - 1]), 'the click streamed').toBe('clicked');
});

branch('barrier, stream and browser together', null, async ({ newPage }: BranchContext) => {
  const s = sse.open(`${app()}/events`);
  try {
    rystic.arm('app', 'barrier', { name: 'hold-b', endpoint: 'POST /checkout' });
    const held = http.asyncRequest('POST', `${app()}/checkout`, null, { redirects: 0 });
    expect(rystic.barrierWait('app', 'hold-b', 10000).state, 'barrier').toBe('holding');

    const page = await newPage();
    await page.goto(`${rystic.browserApps().app}/page`);
    await page.locator('#emit').click();
    expect(kind(await s.next(5000)), 'the click streamed while the checkout is held').toBe('clicked');

    rystic.arm('app', 'barrier', { release: 'hold-b' });
    expect((await held).status, 'the held checkout').toBe(303);
    expect(kind(await s.next(5000)), 'the checkout streamed once released').toBe('checkout');
  } finally {
    s.close();
  }
});
