// A page a journey routes ends with its body: k6 keeps a routed page's task
// queue open on the VU until the page itself closes.
import rystic from 'k6/x/rystic';
import { branch, expect, type BranchContext } from 'k6/x/rystic/tree';

export { options, run as default } from 'k6/x/rystic/tree';

branch('a routed page', null, async ({ newPage }: BranchContext) => {
  const page = await newPage();
  await page.route(/\/alive$/, (route) => route.fulfill({ status: 200, body: '' }));
  await page.goto(`${rystic.browserApps().app}/page`);
  expect(await page.locator('#status').textContent(), 'the page').toBe('ready');
});

branch('a routed page in a context', null, async ({ newContext }: BranchContext) => {
  const context = await newContext();
  const page = await context.newPage();
  await page.route(/\/alive$/, (route) => route.abort('blockedbyclient'));
  await page.goto(`${rystic.browserApps().app}/page`);
  expect(await page.locator('#status').textContent(), 'the page').toBe('ready');
});

branch('a routed page whose context the body closed', null, async ({ newContext }: BranchContext) => {
  const context = await newContext();
  const page = await context.newPage();
  await page.route(/\/alive$/, (route) => route.abort('blockedbyclient'));
  await page.goto(`${rystic.browserApps().app}/page`);
  expect(await page.locator('#status').textContent(), 'the page').toBe('ready');
  await context.close();
});
