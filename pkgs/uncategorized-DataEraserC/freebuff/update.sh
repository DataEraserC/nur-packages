#!/usr/bin/env nix-shell
#!nix-shell -i bash -p bash -p curl -p jq -p nix
# shellcheck shell=bash
set -euo pipefail

DIR="$(dirname "$(readlink -f "$0")")"
ATTR_PATH="${UPDATE_NIX_ATTR_PATH:?UPDATE_NIX_ATTR_PATH is not set}"
RELEASE="$DIR/release.json"
PKG="freebuff"
REGISTRY="https://registry.npmjs.org/$PKG/latest"

manifest="$(mktemp -t "$PKG-manifest-XXXXXX.json")"
tmp="$RELEASE.tmp"
entry="$RELEASE.tmp.entry"
trap 'rm -f "$manifest" "$tmp" "$entry"' EXIT

curl -fsSL "$REGISTRY" -o "$manifest"
new_version="$(jq -er '.version | select(test("^[0-9]+\\.[0-9]+\\.[0-9]+$"))' "$manifest")"
old_version="$(jq -er '.version' "$RELEASE")"
if [ "$new_version" = "$old_version" ]; then
  echo "$PKG: already at $old_version"
  exit 0
fi

jq --arg version "$new_version" '.version = $version' "$RELEASE" >"$tmp"
for system in x86_64-linux aarch64-linux; do
  case "$system" in
  x86_64-linux) target=linux-x64 ;;
  aarch64-linux) target=linux-arm64 ;;
  esac
  hex="$(jq -er --arg target "$target" '.binaryChecksums[$target] | select(test("^[0-9a-f]{64}$"))' "$manifest")"
  hash="$(nix hash convert --hash-algo sha256 --to sri "$hex")"
  url="https://codebuff.com/api/releases/download/$new_version/$PKG-$target.tar.gz"
  jq --arg system "$system" --arg url "$url" --arg hash "$hash" \
    '.[$system] = { url: $url, hash: $hash }' "$tmp" >"$entry"
  mv "$entry" "$tmp"
done

chmod 0644 "$tmp"
mv "$tmp" "$RELEASE"
echo "$PKG: updated $old_version -> $new_version"
nix build --no-link ".#${ATTR_PATH}"
