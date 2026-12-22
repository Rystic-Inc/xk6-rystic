// Branches against their deadline: one held and then waiting that ends in
// time, and three past it: one held in a synchronous call, one whose body
// would go on after its verdict, and one held and then waiting.
import http from 'k6/http';
import rystic from 'k6/x/rystic';
import { branch } from 'k6/x/rystic/tree';

export { options, run as default } from 'k6/x/rystic/tree';

branch(
  'blocks, then passes in time',
  null,
  async () => {
    http.post(`${rystic.apps().app}/emit?hold=1500ms`, JSON.stringify({ kind: 'early' }));
    await new Promise<void>((resolve) => setTimeout(resolve, 300));
  },
  { timeoutMs: 2000 },
);

branch(
  'blocks past its deadline',
  null,
  () => {
    http.post(`${rystic.apps().app}/emit?hold=1500ms`, JSON.stringify({ kind: 'late' }));
  },
  { timeoutMs: 500 },
);

branch(
  'outlives its deadline',
  null,
  async () => {
    await new Promise<void>((resolve) => setTimeout(resolve, 3000));
    rystic.mark('app', 'after the deadline');
  },
  { timeoutMs: 500 },
);

branch(
  'blocks, then waits past its deadline',
  null,
  async () => {
    http.post(`${rystic.apps().app}/emit?hold=1500ms`, JSON.stringify({ kind: 'late' }));
    await new Promise<void>((resolve) => setTimeout(resolve, 10000));
    rystic.mark('app', 'after the deadline');
  },
  { timeoutMs: 2000 },
);
