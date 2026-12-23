// What a browser journey is written with: Playwright's text selectors, URL,
// a consent screen that signs in by email, and one person after another.
import http from 'k6/http';
import rystic from 'k6/x/rystic';
import { branch, branchPoint, expect, type BranchContext } from 'k6/x/rystic/tree';
import { approveConsent } from 'k6/x/rystic/shortcuts';

export { options, run as default } from 'k6/x/rystic/tree';

const app = () => rystic.browserApps().app;

branch('text selectors', null, async ({ newPage }: BranchContext) => {
  const page = await newPage();
  await page.goto(`${app()}/people`);
  await page.locator('tr:has(td:text-is("ann")) button:has-text("remove")').click();
  expect(await page.locator('button:has-text("Removed")').count(), 'the removed rows').toBe(1);
  expect(await page.locator('text=two people').innerText(), 'the status').toBe('Two people');
  expect(await page.locator('tr').first().locator(':text("ann")').innerText(), 'the first name').toBe('ann');
  expect(await page.textContent('td:text-is("annie")'), 'the other name').toBe('annie');
});

branch('a control in a web component', null, async ({ newPage }: BranchContext) => {
  const page = await newPage();
  await page.goto(`${app()}/people`);
  await page.evaluate(() => {
    const host = document.body.appendChild(document.createElement('div'));
    host.attachShadow({ mode: 'open' }).innerHTML = '<p><button onclick="this.textContent=\'Saved\'">Save</button></p>';
  });
  await page.locator('text=save').click();
  expect(await page.locator('text=saved').count(), 'the saved button').toBe(1);
  expect(await page.getByRole('button', { name: 'Saved' }).count(), 'its role').toBe(1);
});

branch('a text that is not there', null, async ({ newPage }: BranchContext) => {
  const page = await newPage();
  await page.goto(`${app()}/people`);
  await page.locator('button:has-text("Invite")').click({ timeout: 500 });
});

branch('an address', null, async ({ newPage }: BranchContext) => {
  const page = await newPage();
  await page.goto(`${app()}/people?team=red%20one#top`);
  const at = new URL(page.url());
  expect(at.pathname, 'the page').toBe('/people');
  expect(at.searchParams.get('team'), 'the team').toBe('red one');
  expect(new URL('/x?y=1', 'http://h.test/a').href, 'a literal').toBe('http://h.test/x?y=1');
});

let link = '';
branchPoint('mailed', async () => {
  link = String(http.get(`${rystic.apps().app}/verify`).json('link'));
});

branch('the parts that are live', 'mailed', async () => {
  const path = http.get(`${rystic.apps().app}/verify`).json('path') as string;
  const at = new URL(link);
  expect(path, 'a path read again in this branch').toBe('/verify');
  expect(new URLSearchParams(link.slice(link.indexOf('?') + 1)).get('token'), 'the token of a query').toBe('t-1');
  const own = new URL(path, 'http://made.up/');
  expect(own.pathname, 'a path the app gave').toBe('/verify');
  expect(own.host, "the journey's own host").toBe('made.up');
  expect(at, 'one address').toEqual(new URL(link));
  expect(at, 'another address').not.toEqual(new URL('/verify?token=t-2', link));
  expect(http.get(at as unknown as string).status, 'a request to a URL').toBe(200);
});

branch('a page with no email and no user button', null, async (ctx: BranchContext) => {
  await approveConsent(ctx, `${app()}/install?redirect_uri=x`, 'U1', { callback: `${app()}/oauth/callback` });
});

branch('a consent screen that signs in first', null, async (ctx: BranchContext) => {
  expect(await approveConsent(ctx, consent(), 'ann@example.com', { organization: 'Birch' }), 'the query').toBe('code=ann%40example.com%2Forg_2');
  const context = await ctx.newContext();
  expect(await approveConsent(context, consent(), 'ann@example.com'), 'the first').toBe('code=ann%40example.com%2Forg_1');
  expect(await approveConsent(context, consent(), 'ann@example.com'), 'still signed in').toBe('code=ann%40example.com%2Forg_1');
  expect(await approveConsent(context, consent(), 'bob@example.com'), 'switched').toBe('code=bob%40example.com%2Forg_1');
});

branch('a consent screen that refuses the email', null, async (ctx: BranchContext) => {
  await approveConsent(ctx, consent(), 'nobody@example.com');
});

branch('one person after another', null, async ({ newContext }: BranchContext) => {
  const ann = await newContext();
  await (await ann.newPage()).goto(`${app()}/people`);
  await (await ann.newPage()).goto(`${app()}/people`);
  await ann.close();
  const bob = await (await newContext()).newPage();
  await bob.goto(`${app()}/people`);
  expect(await bob.title(), 'the page').toBe('People');
});

function consent(): string {
  return `${app()}/signin-consent?redirect_uri=${encodeURIComponent(`${app()}/oauth/callback`)}`;
}
