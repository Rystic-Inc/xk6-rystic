// A NOT POSSIBLE declaration that gives no reason.
import { branch } from 'k6/x/rystic/tree';

export { options, run as default } from 'k6/x/rystic/tree';

// @ts-expect-error: a declaration needs its reason.
branch('push', null, () => {}, { notPossible: { lacks: 'a Google OIDC signing key' } });
