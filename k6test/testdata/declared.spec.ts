// A branch the stack cannot exercise, declared NOT POSSIBLE with the
// capability it lacks, beside one that runs.
import { branch, expect } from 'k6/x/rystic/tree';

export { options, run as default } from 'k6/x/rystic/tree';

branch('runs', null, () => {
  expect(1, 'one').toBe(1);
});

branch('push', null, () => {
  expect(0, 'never runs').toBe(1);
}, { notPossible: { lacks: 'a Google OIDC signing key', why: 'the app verifies each push against Google\'s keys' } });
