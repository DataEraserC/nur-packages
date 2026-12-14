#!/usr/bin/env nix-shell
#!nix-shell -i bash -p bash -p curl -p jq -p gnused -p nix -p python3
# shellcheck shell=bash
set -euo pipefail

# Trae CN has no GitHub releases; the only machine-readable version source is
# the launcher API used by the official download button. It returns per-region
# CDN URLs whose path embeds the build version (stable/<version>/linux/...).
# Hashes are prefetched from those exact URLs and the result is verified with a
# real src build, so a URL template in default.nix that drifts away from the
# API (e.g. a CDN host rename) fails here instead of at CI time.
#
# Each tarball is ~550 MB. Fetching them one after another from the China-region
# CDN used to hit the per-package update timeout on GitHub Actions, so both
# prefetches run at the same time. `nix store prefetch-file` also puts the
# tarballs in the store, so the verification build below does not download
# them a second time.

FILE="$(dirname "$(readlink -f "$0")")/default.nix"
ATTR="${UPDATE_NIX_ATTR_PATH:-uncategorized-DataEraserC.trae-cn}"

URLS=$(curl -fsSL --retry 3 --retry-delay 10 'https://api.trae.cn/icube/api/v1/native/version/trae/cn/latest' |
	jq -r '.data.manifest.linux.versions[] | select(.region == "cn" and (.arch == "x64.tar.gz" or .arch == "arm64.tar.gz")) | .arch + " " + .url')
URL_X64=$(echo "$URLS" | grep '^x64.tar.gz ' | cut -d' ' -f2)
URL_ARM64=$(echo "$URLS" | grep '^arm64.tar.gz ' | cut -d' ' -f2)
NEW_VERSION=$(echo "$URL_X64" | sed -n 's#.*/stable/\([0-9.]*\)/linux/.*#\1#p')

[ -n "$NEW_VERSION" ] || {
	echo "Failed to detect new version"
	exit 1
}
echo "detected version: $NEW_VERSION"

OLD_VERSION=$(sed -n 's/^  version = "\([^"]*\)";/\1/p' "$FILE")
if [ "$NEW_VERSION" = "$OLD_VERSION" ] && [ "$NEW_VERSION" = "${UPDATE_NIX_OLD_VERSION:-$NEW_VERSION}" ]; then
	echo "trae-cn already at $NEW_VERSION"
	exit 0
fi

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

prefetch() {
	local url="$1" out="$2"
	echo "prefetching $url"
	nix store prefetch-file --json "$url" >"$out"
	echo "prefetched $(basename "$url")"
}

# Two ~550 MB downloads in parallel; a serial loop times out on CI.
prefetch "$URL_X64" "$TMP/x64.json" 2>"$TMP/x64.err" &
PID_X64=$!
prefetch "$URL_ARM64" "$TMP/arm64.json" 2>"$TMP/arm64.err" &
PID_ARM64=$!
STATUS=0
wait "$PID_X64" || STATUS=1
wait "$PID_ARM64" || STATUS=1
if [ "$STATUS" -ne 0 ]; then
	cat "$TMP/x64.err" "$TMP/arm64.err" >&2
	exit 1
fi

HASH_X64=$(jq -r .hash "$TMP/x64.json")
HASH_ARM64=$(jq -r .hash "$TMP/arm64.json")

python3 - "$FILE" "$NEW_VERSION" "$HASH_X64" "$HASH_ARM64" <<'PYEOF'
import re
import sys

path, new_ver, hash_x64, hash_arm64 = sys.argv[1:]
content = open(path).read()

for arch, new_hash in (('x86_64-linux', hash_x64), ('aarch64-linux', hash_arm64)):
    content, n = re.subn(rf'{arch} = "sha256-[^"]+"', f'{arch} = "{new_hash}"', content)
    assert n == 1, f'{arch} hash line not found'

content, n = re.subn(r'version = "[^"]+"', f'version = "{new_ver}"', content, count=1)
assert n == 1, 'version line not found'

open(path, 'w').write(content)
print(f'trae-cn updated to {new_ver}')
PYEOF

nix build --no-link ".#$ATTR.src"
