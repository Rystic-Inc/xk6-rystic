// The request and response a page waited for, whose methods a journey calls
// as on any other browser object, and a page a journey writes to.
import rystic from 'k6/x/rystic';
import { branch, expect, type BranchContext } from 'k6/x/rystic/tree';

export { options, run as default } from 'k6/x/rystic/tree';

branch('a request the page sent', null, async ({ newPage }: BranchContext) => {
  const page = await newPage();
  await page.goto(`${rystic.browserApps().app}/page`);
  const sent = page.waitForRequest(/\/emit$/);
  await page.locator('#emit').click();
  const request = await sent;
  if (request === null) throw new Error('the page sent no request to /emit');
  expect(request.method(), 'the request method').toBe('POST');
  expect(request.url(), 'the request url').toContain('/emit');
});

branch('a response the page took', null, async ({ newPage }: BranchContext) => {
  const page = await newPage();
  await page.goto(`${rystic.browserApps().app}/page`);
  const took = page.waitForResponse(/\/emit$/);
  await page.locator('#emit').click();
  const response = await took;
  if (response === null) throw new Error('the page took no response from /emit');
  expect(response.status(), 'the response status').toBe(204);
  expect(response.request().method(), 'its request method').toBe('POST');
});

branch('a property the journey deleted from a page', null, async ({ newPage }: BranchContext) => {
  const page = (await newPage()) as unknown as { mark?: number };
  page.mark = 1;
  delete page.mark;
  expect('mark' in page, 'the deleted property').toBe(false);
});
