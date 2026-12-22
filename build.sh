#!/usr/bin/env bash
# Builds k6-rystic: k6 with k6/x/rystic and k6/x/rystic/sse from this module.
#
#   tools/xk6-rystic/build.sh [output]   (default: tools/xk6-rystic/bin/k6-rystic)
#
# go.mod is the one pin: it names the k6 release and the Go toolchain, and the
# build uses both, so two builds from one commit give the same binary. The
# target is this machine unless GOOS and GOARCH name another; xk6 itself always
# runs on this machine, and only a binary for it is run to print its version.
# xk6 fetches k6 and its modules through the Go module proxy; it needs no Docker.
#
# Go records the module's directory in the binary's build information, so xk6
# reaches it through $link, one path on every checkout. A lock on $link.lock
# holds that link for one build at a time on a host (RYS-11094).
set -euo pipefail

XK6_VERSION=v1.5.1
link=/tmp/xk6-rystic

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
out=${1:-$here/bin/k6-rystic}
case "$out" in /*) ;; *) out="$PWD/$out" ;; esac
mkdir -p "$(dirname "$out")"

cd "$here"
toolchain=$(sed -n 's/^toolchain //p' go.mod)
[ -n "$toolchain" ] || { echo "build.sh: go.mod names no toolchain" >&2; exit 1; }
export GOTOOLCHAIN=$toolchain
k6_version=$(go list -m -f '{{.Version}}' go.k6.io/k6)
module=$(go list -m)
goos=$(go env GOOS)
goarch=$(go env GOARCH)
hostos=$(go env GOHOSTOS)
hostarch=$(go env GOHOSTARCH)

[ -e "$link.lock" ] || : >"$link.lock"
exec 9<"$link.lock"
perl -MFcntl=:flock -e 'open(my $f, "<&=", 9) or die "$!\n"; flock($f, LOCK_EX) or die "$!\n"' \
  || { echo "build.sh: cannot lock $link.lock" >&2; exit 1; }
[ ! -e "$link" ] || [ -L "$link" ] || { echo "build.sh: $link is not a symlink" >&2; exit 1; }
ln -sfn "$here" "$link"

echo "build.sh: k6 $k6_version + $module with $toolchain for $goos/$goarch (xk6 $XK6_VERSION)" >&2
GOOS=$hostos GOARCH=$hostarch CGO_ENABLED=0 go run "go.k6.io/xk6/cmd/xk6@$XK6_VERSION" build \
  --k6-version "$k6_version" \
  --with "$module=$link" \
  --os "$goos" --arch "$goarch" \
  --build-flags=-trimpath --build-flags=-buildvcs=false --build-flags='-ldflags=-s -w' \
  --output "$out"
if [ "$goos/$goarch" = "$hostos/$hostarch" ]; then
  "$out" version
fi
