#!/usr/bin/env nix-shell
#!nix-shell -i bash -p bash -p curl -p jq -p nix -p gnutar
# shellcheck shell=bash
set -euo pipefail

# The npm package @bytedance/doubao-cli is only a downloader: its
# scripts/install.cjs fetches a per-platform archive listed in artifacts.json.
# We package the real Linux x64 archive from the CDN and read version, URL and
# sha256 from that same artifacts.json so the pinned facts stay in one place.
DIR="$(dirname "$(readlink -f "$0")")"
ATTR_PATH="${UPDATE_NIX_ATTR_PATH:?UPDATE_NIX_ATTR_PATH is not set}"
PKG="doubao-cli"
REGISTRY='https://registry.npmmirror.com/@bytedance/doubao-cli'
RELEASE="$DIR/release.json"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

curl -fsSL "$REGISTRY/latest" -o "$tmp/latest.json"
new_version="$(jq -er '.version' "$tmp/latest.json")"
if ! [[ "$new_version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
	echo "${PKG}: unexpected version '${new_version}'" >&2
	exit 1
fi

old_version="$(jq -er '.version' "$RELEASE")"
if [ "$new_version" = "$old_version" ]; then
	echo "${PKG}: already at ${old_version}"
	exit 0
fi

curl -fsSL "$REGISTRY/-/doubao-cli-${new_version}.tgz" -o "$tmp/pkg.tgz"
tar -xOzf "$tmp/pkg.tgz" package/artifacts.json >"$tmp/artifacts.json"

meta_version="$(jq -er '.version' "$tmp/artifacts.json")"
if [ "$meta_version" != "$new_version" ]; then
	echo "${PKG}: artifacts.json version '${meta_version}' disagrees with package '${new_version}'" >&2
	exit 1
fi

url="$(jq -er '.platforms["linux-x64"].url' "$tmp/artifacts.json")"
hex="$(jq -er '.platforms["linux-x64"].sha256' "$tmp/artifacts.json")"
hash="$(nix hash convert --hash-algo sha256 --to sri "$hex")"

jq --arg version "$new_version" --arg url "$url" --arg hash "$hash" \
	'{ version: $version, "x86_64-linux": { url: $url, hash: $hash } }' \
	"$RELEASE" >"$tmp/release.json"
chmod 0644 "$tmp/release.json"
mv "$tmp/release.json" "$RELEASE"
echo "${PKG}: updated ${old_version} -> ${new_version}"

nix build --no-link ".#${ATTR_PATH}"
