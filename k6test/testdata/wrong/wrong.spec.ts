// Each line marked WRONG is a mistake rystic.d.ts must refuse.
import rystic, { type DiffResult } from 'k6/x/rystic';
import sse from 'k6/x/rystic/sse';
import { branchPoint, branch, expect, type BranchContext } from 'k6/x/rystic/tree';
import { Console, fail, script, stall } from 'k6/x/rystic/shortcuts';

export { options, run as default } from 'k6/x/rystic/tree';

branchPoint('signed-in', () => {}, { parnt: 'root' }); // WRONG: no such option

branch('signed-in › pay', 'signed-in', async ({ newPage }: BranchContext) => {
  rystic.arm('stripe', 'fail'); // WRONG: arm needs the control's value
  rystic.answer('hooks', 503, { every: true, body: { ok: true }, path: '/card' });
  rystic.answer('hooks', ['500']); // WRONG: a status is a number
  rystic.answer('hooks', [500], { bodyJson: '{}' }); // WRONG: no such option
  rystic.received('hooks', { timeoutMs: 60000, until: (r, i) => i >= 1 && r.method === 'POST' }).map((r) => r.body);
  rystic.received('hooks', { until: (r) => r.status === 200 }); // WRONG: a wait needs timeoutMs
  rystic.received('hooks', { timeoutMs: 60000 }); // WRONG: a wait needs until
  rystic.received('hooks', { timeoutMs: 60000, until: (r) => r.bdy === '' }); // WRONG: no such field
  rystic.sql<{ body: string }>('db', 'SELECT body FROM notes', { tries: 10, intervalMs: 500, until: (r, i) => i >= 0 && r.body === 'x' }).map((r) => r.body);
  rystic.sql('db', "INSERT INTO notes (body) VALUES ('x')");
  rystic.sql('db', 'SELECT 1', { intervalMs: 500 }); // WRONG: a wait needs tries
  rystic.sql<{ body: string }>('db', 'SELECT body FROM notes')[0].bdy; // WRONG: no such field
  rystic.stopApp('site');
  rystic.startApp('site', { env: { SECRET: null, MODE: 'dark' } });
  rystic.startApp('site', { env: { MODE: 3 } }); // WRONG: a value is a string or null
  rystic.scaleApp('site', 2)[0].startsWith('http://');
  rystic.scaleApp('site', '2'); // WRONG: replicas is a number
  rystic.appLog('site', { sinceMs: Date.now() }).split('\n');
  rystic.appLog('site', { since: 0 }); // WRONG: no such option
  expect(1).toBee(2); // WRONG: no such matcher
  const d: DiffResult = rystic.diff('stripe', 'branch');
  expect(d.added[0].famly).toBe('charge'); // WRONG: no such field
  await sse.open('http://app/events').next(); // WRONG: next needs a wait
  const n: number = await newPage(); // WRONG: newPage gives a Page
  expect(n).toBe(1);
  fail('gmail', 'POST /send', { status: 502, html: '<h1>Bad Gateway</h1>', onCalls: [1] });
  fail('gmail', 'POST /send', { json: {} }); // WRONG: a refusal needs a status
  fail('gmail', 'POST /send', { status: 500, json: {}, html: '<p>' }); // WRONG: one body at most
  stall('gmail', 'GET /inbox'); // WRONG: a stall needs its milliseconds
  script('anthropic', [{ text: 'hi', when: { mesage: 'x' } }]); // WRONG: no such field
  new Console().request('GET', '/', { stauts: 200 }).body; // WRONG: no such option
  new Console('web').requestUntil('GET', '/job', { tries: 3, until: (res) => res.body === 'done' });
});
