// A multi-branch journey over nested branch points. Every body marks what it
// ran, so a test reads from the runner's log what ran and what did not.
import http from 'k6/http';
import rystic, { type DiffResult } from 'k6/x/rystic';
import { branchPoint, branch, expect, type BranchContext } from 'k6/x/rystic/tree';

export { options, run as default } from 'k6/x/rystic/tree';

const app = (): string => rystic.apps().app;
const ran = (what: string): void => {
  rystic.mark('app', what);
};

function emit(kind: string): number {
  return http.post(`${app()}/emit`, JSON.stringify({ kind })).status;
}

branchPoint('signed-in', () => {
  ran('prefix:signed-in');
  expect(emit('signed-in'), 'sign in').toBe(204);
});

branchPoint(
  'cart-full',
  () => {
    ran('prefix:cart-full');
    expect(emit('cart-full'), 'fill the cart').toBe(204);
  },
  { parent: 'signed-in' },
);

branchPoint(
  'checkout-open',
  async ({ newPage }: BranchContext) => {
    ran('prefix:checkout-open');
    const page = await newPage();
    await page.goto(`${rystic.browserApps().app}/page`);
    expect(await page.locator('#status').textContent(), 'checkout page').toBe('ready');
  },
  { parent: 'cart-full' },
);

branchPoint(
  'broken-prefix',
  () => {
    ran('prefix:broken-prefix');
    throw new Error('the seed has no products');
  },
  { parent: 'signed-in' },
);

branch('home', null, () => {
  ran('body:home');
  const res = http.get(`${app()}/health`);
  expect(res.status, 'health').toBe(200);
  expect(res.body, 'health body').toMatch(/^ok$/);
});

branch('signed-in › profile', 'signed-in', () => {
  ran('body:profile');
  expect([1, 2, 3]).toContain(2);
  expect({ a: 1, b: [1, { c: 2 }] }).toEqual({ b: [1, { c: 2 }], a: 1 });
  expect('order-42').not.toMatch(/refund/);
});

branch('signed-in › cart-full › remove item', 'cart-full', () => {
  ran('body:remove-item');
  const diff: DiffResult | null = null;
  expect(diff).toBeNull();
  expect(emit('removed'), 'remove').toBeLessThan(300);
});

branch('signed-in › cart-full › checkout-open › pay', 'checkout-open', async ({ newPage, step }: BranchContext) => {
  ran('body:pay');
  const page = await newPage();
  await step('open checkout', () => page.goto(`${rystic.browserApps().app}/page`));
  await step('pay', () => page.locator('#emit').click());
  await page.waitForFunction("document.getElementById('status').textContent === 'sent'");
  expect(await page.locator('#status').textContent(), 'status after paying').toBe('sent');
});

branch('signed-in › halts at the first failed expect', 'signed-in', async ({ step }: BranchContext) => {
  await step('step 1', () => expect(http.get(`${app()}/health`).status, 'status').toBe(201));
  await step('step 2', () => ran('body:step-2'));
});

branch('signed-in › cart-full › checkout-open › leaves a page open and fails', 'checkout-open', async ({ newPage }: BranchContext) => {
  ran('body:leaves-page');
  const page = await newPage();
  await page.goto(`${rystic.browserApps().app}/page`);
  throw new Error('the order total is wrong');
});

branch(
  'signed-in › hangs',
  'signed-in',
  async ({ newPage }: BranchContext) => {
    ran('body:hangs');
    const page = await newPage();
    await page.goto(`${rystic.browserApps().app}/page`);
    await new Promise<void>(() => {});
  },
  { timeoutMs: 1500 },
);

branch('signed-in › broken-prefix › never runs', 'broken-prefix', () => {
  ran('body:after-broken-prefix');
});
