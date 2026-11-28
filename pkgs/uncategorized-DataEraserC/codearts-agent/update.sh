#!/usr/bin/env nix-shell
#!nix-shell -i bash -p bash -p curl -p jq -p gnugrep -p gnused -p gawk -p nix
# shellcheck shell=bash

set -euo pipefail

FILE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/default.nix"

html=$(curl -fsSL --retry 3 --retry-delay 10 'https://codearts.huaweicloud.com/download.html')

url_x64=$(grep -oE 'https://[^"]*codearts-agent-linux-x64-[0-9.]+-[0-9a-f]+\.deb' <<<"$html" | sort -u | tail -1)
url_arm64=$(grep -oE 'https://[^"]*codearts-agent-linux-arm64-[0-9.]+-[0-9a-f]+\.deb' <<<"$html" | sort -u | tail -1)

[ -n "$url_x64" ] || {
	echo "No codearts-agent Linux deb URL found on download page, page layout changed" >&2
	exit 1
}

version=$(sed -n 's#.*codearts-agent-linux-x64-\([0-9.]*\)-[0-9a-f]*\.deb.*#\1#p' <<<"$url_x64")
commit=$(sed -n 's#.*codearts-agent-linux-x64-[0-9.]*-\([0-9a-f]*\)\.deb.*#\1#p' <<<"$url_x64")
[ -n "$version" ] && [ -n "$commit" ] || {
	echo "Failed to parse version/commit from $url_x64" >&2
	exit 1
}

if [ -z "$url_arm64" ]; then
	echo "WARN: arm64 deb not yet published for $version-$commit, keeping current version" >&2
	exit 0
fi
case "$url_arm64" in
*"codearts-agent-linux-arm64-$version-$commit.deb") ;;
*)
	echo "WARN: arm64 asset $url_arm64 does not match x64 $version-$commit, keeping current version" >&2
	exit 0
	;;
esac

current_version=$(grep -oP 'version = "\K[0-9.]+(?=";)' "$FILE")
current_commit=$(grep -oP 'commit = "\K[0-9a-f]+(?=";)' "$FILE")
[ "$version" = "$current_version" ] && [ "$commit" = "$current_commit" ] && exit 0

hash_x64=$(nix store prefetch-file --json "$url_x64" | jq -er '.hash')
hash_arm64=$(nix store prefetch-file --json "$url_arm64" | jq -er '.hash')

old_x64=$(awk '/codearts-agent-linux-x64-.*\.deb/{f=1;next} f && /hash = /{match($0, /sha256-[^"]+/); print substr($0, RSTART, RLENGTH); exit}' "$FILE")
old_arm64=$(awk '/codearts-agent-linux-arm64-.*\.deb/{f=1;next} f && /hash = /{match($0, /sha256-[^"]+/); print substr($0, RSTART, RLENGTH); exit}' "$FILE")
[ -n "$old_x64" ] && [ -n "$old_arm64" ] || {
	echo "Failed to locate old hashes in $FILE" >&2
	exit 1
}

sed -i "s|version = \"$current_version\"|version = \"$version\"|" "$FILE"
sed -i "s|commit = \"$current_commit\"|commit = \"$commit\"|" "$FILE"
sed -i "/codearts-agent-linux-x64-.*\.deb/,+1s|$old_x64|$hash_x64|" "$FILE"
sed -i "/codearts-agent-linux-arm64-.*\.deb/,+1s|$old_arm64|$hash_arm64|" "$FILE"

nix build ".#$UPDATE_NIX_ATTR_PATH.src"
