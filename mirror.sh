#!/usr/bin/env bash
# Mirrors tools/xk6-rystic to the public Rystic-Inc/xk6-rystic repository
# after verifying boundary_test.go and notices_test.go pass. (RYS-11987)
#
# Usage:
#   XK6_MIRROR_REMOTE=<git-url> tools/xk6-rystic/mirror.sh [--dry-run]
set -euo pipefail

dry_run=0
if [ "${1:-}" = "--dry-run" ]; then
  dry_run=1
fi

src="$(cd "$(dirname "$0")" && pwd)"
repo_root="$(cd "$src/../.." && pwd)"
commit="$(git -C "$repo_root" rev-parse HEAD)"

# Never mirror unless the boundary and AGPL notice tests pass cleanly.
(cd "$src" && go test -count=1 -run 'Test.*Boundary|TestNoPrivate|TestThirdPartyNotices' ./...)

stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT

git -C "$repo_root" archive --format=tar HEAD -- tools/xk6-rystic | tar -xf - -C "$stage" --strip-components=2

# Verify the staged tree itself has zero references to rystic-sim.
(cd "$stage" && go test -count=1 -run 'TestThirdPartyNotices' ./...)

if [ "$dry_run" -eq 1 ]; then
  echo "mirror.sh --dry-run: staged $(find "$stage" -type f | wc -l | tr -d ' ') files from ${commit:0:12}"
  exit 0
fi

remote="${XK6_MIRROR_REMOTE:-}"
if [ -z "$remote" ]; then
  echo "mirror.sh: set XK6_MIRROR_REMOTE (or pass --dry-run)" >&2
  exit 2
fi

dest="$(mktemp -d)"
trap 'rm -rf "$stage" "$dest"' EXIT

if git clone --quiet --depth 1 --branch main "$remote" "$dest" 2>/dev/null; then
  find "$dest" -mindepth 1 -maxdepth 1 ! -name .git -exec rm -rf {} +
else
  git init -q -b main "$dest"
  git -C "$dest" remote add origin "$remote"
fi

cp -a "$stage"/. "$dest"/
git -C "$dest" add -A
if git -C "$dest" diff --cached --quiet; then
  echo "mirror.sh: Rystic-Inc/xk6-rystic is already up to date with ${commit:0:12}"
  exit 0
fi

git -C "$dest" -c user.name="Rystic Release Bot" -c user.email="releases@rystic.ai" commit -q -m "mirror tools/xk6-rystic from rystic-sim@${commit:0:12}"
git -C "$dest" push origin HEAD:refs/heads/main
echo "mirror.sh: pushed ${commit:0:12} to $remote"
