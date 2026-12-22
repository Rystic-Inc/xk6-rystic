// Bodies that stop a worker or test how it goes on: a prefix and a branch
// that outlive their deadline, two that wake while their pages close, one
// that spins into its deadline, branches that throw odd values, one that waits a
// moment, and one that marks that it ran.
import rystic from 'k6/x/rystic';
import { branchPoint, branch, TimeoutError, type BranchContext } from 'k6/x/rystic/tree';

export { options, run as default } from 'k6/x/rystic/tree';

const sleep = (ms: number): Promise<void> => new Promise<void>((resolve) => setTimeout(resolve, ms));

branchPoint('slow prefix', async () => {
  await sleep(2000);
  rystic.mark('app', 'prefix after the deadline');
});

branch('slow prefix › leaf', 'slow prefix', () => {
  rystic.mark('app', 'leaf ran');
});

const trap = (): never => {
  throw new Error('trap');
};
const trapping = (): object => new Proxy({}, { get: trap, getPrototypeOf: trap });

branchPoint('null prefix', () => {
  throw null;
});
branchPoint('null rejection prefix', () => Promise.reject(null));
branchPoint('trapping proxy prefix', () => {
  throw trapping();
});

for (const prefix of ['null prefix', 'null rejection prefix', 'trapping proxy prefix']) {
  branch(`${prefix} › leaf`, prefix, () => {
    rystic.mark('app', 'leaf ran');
  });
}

branch('outlives', null, async () => {
  await sleep(2000);
  rystic.mark('app', 'after the deadline');
});

branch('throws a bare object', null, () => {
  throw Object.create(null);
});

branch('throws a cyclic bare object', null, () => {
  const o = Object.create(null);
  o.self = o;
  throw o;
});

branch('throws a bare object holding a bigint', null, () => {
  const o = Object.create(null);
  o.n = 1n;
  throw o;
});

branch('throws an error whose stack has no string form', null, () => {
  throw { message: 'boom', stack: Object.create(null) };
});

branch('throws a value whose stack getter throws', null, () => {
  throw {
    message: 'm',
    get stack(): string {
      return trap();
    },
  };
});

branch('throws a trapping proxy', null, () => {
  throw trapping();
});

branch('throws its own TimeoutError', null, () => {
  throw new TimeoutError('my own wait gave up');
});

// Its deadline is 3000ms: it wakes each millisecond and, once past it, calls
// the runner while the worker closes its page, and logs each refusal.
branch('resumes while its pages close', null, async ({ newPage }: BranchContext) => {
  const t0 = Date.now();
  await newPage();
  for (;;) {
    await sleep(1);
    if (Date.now() - t0 < 3001) continue;
    try {
      rystic.mark('app', `resumed ${Date.now() - t0}ms in`);
    } catch (e) {
      console.log(`fenced: ${(e as Error).message}`);
    }
  }
});

// From the moment the worker starts closing its context, it calls the runner
// each turn of the event loop, and logs each refusal.
branch('calls the runner as its pages close', null, async ({ newContext }: BranchContext) => {
  const ctx = await newContext();
  const close = ctx.close.bind(ctx);
  let closing = false;
  ctx.close = (): Promise<void> => {
    closing = true;
    return close();
  };
  for (;;) {
    await sleep(0);
    if (!closing) continue;
    try {
      rystic.mark('app', `called as its pages close, ${Date.now()}`);
    } catch (e) {
      console.log(`fenced: ${(e as Error).message}`);
    }
  }
});

// It calls the runner without pause until a call throws.
branch('spins into its deadline', null, () => {
  for (;;) rystic.mark('app', 'spin');
});

branch('waits, then passes', null, async () => {
  await sleep(300);
});

branch('next', null, () => {
  rystic.mark('app', 'next ran');
});
