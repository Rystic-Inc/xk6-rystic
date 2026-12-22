// The shortcuts a journey imports from k6-rystic: each reaches the bridge as
// the verb it stands for, and an expect one runs names the journey's line.
import { browser } from 'k6/browser';
import rystic from 'k6/x/rystic';
import { branch, expect, type BranchContext } from 'k6/x/rystic/tree';
import { Console, approveConsent, clear, fail, record, recordsUntil, timeOut } from 'k6/x/rystic/shortcuts';

export { options, run as default } from 'k6/x/rystic/tree';

branch('a console request', null, () => {
  const res = new Console().request('POST', '/checkout', { status: 303 });
  expect(res.headers.Location, 'the order').toMatch(/^\/orders\/\d+$/);
});

branch('a console request the app refuses', null, () => {
  new Console('app').request('GET', '/health', { status: 201 });
});

branch('faults and records', null, () => {
  fail('mail', 'POST /send', { status: 502, html: '<h1>Bad Gateway</h1>' });
  timeOut('mail', 'GET /inbox', { afterHandler: true });
  const d = recordsUntil('mail', { tries: 2, intervalMs: 10, until: (x) => x.added.length === 0 });
  expect(record(d, 'message', 'm1'), 'no message').toBeUndefined();
  clear('mail');
});

branch('a consent page', null, async (ctx: BranchContext) => {
  const query = await approveConsent(ctx, consent(), 'ANN@example.com');
  expect(query, 'the callback query').toBe('code=code-ann%40example.com&state=s1');
});

branch('a consent page by label in the browser', null, async () => {
  const query = await approveConsent(browser, consent(), 'bob');
  expect(query, 'the callback query').toBe('code=code-bob&state=s1');
});

branch('a consent page that sends the browser straight back', null, async (ctx: BranchContext) => {
  const query = await approveConsent(ctx, consent('token'), 'ann@example.com');
  expect(query, 'the callback query').toBe('error=unsupported_response_type&state=s1');
});

branch('a consent page that refuses the user', null, async ({ newContext }: BranchContext) => {
  await approveConsent(await newContext(), consent(), 'nobody');
});

function consent(responseType = 'code'): string {
  const app = rystic.browserApps().app;
  return `${app}/authorize?client_id=c&response_type=${responseType}&redirect_uri=${encodeURIComponent(`${app}/oauth/callback`)}&state=s1`;
}
