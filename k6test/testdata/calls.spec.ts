import rystic from 'k6/x/rystic';
import { branch, expect } from 'k6/x/rystic/tree';

export { options, run as default } from 'k6/x/rystic/tree';

branch('reads the captured exchange', null, () => {
  const [call] = rystic.calls('mail', { wire: 1 }).calls;
  expect(call.wire?.request.body, 'sent').toContain('invoice');
  expect(call.wire?.response.body, 'answered').toContain('queued');
});
