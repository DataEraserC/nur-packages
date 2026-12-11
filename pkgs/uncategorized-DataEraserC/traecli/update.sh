#!/usr/bin/env nix-shell
#!nix-shell -i bash -p bash -p curl -p jq -p nix
# shellcheck shell=bash
set -euo pipefail

# TRAE CLI publishes a per-channel manifest instead of GitHub releases. The
# manifest carries every platform's URL, size and sha256, so the update only
# has to rewrite release.json; the binary is a single gzip, not an archive.
DIR="$(dirname "$(readlink -f "$0")")"
ATTR_PATH="${UPDATE_NIX_ATTR_PATH:?UPDATE_NIX_ATTR_PATH is not set}"
MANIFEST_URL='https://lf-cdn.trae.com.cn/obj/trae-com-cn/trae-cli/v2/public/stable/latest.json'

manifest="$(curl -fsSL "$MANIFEST_URL")"
NEW_VERSION="$(jq -r '.version' <<<"$manifest")"
if ! [[ "$NEW_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
	echo "traecli: unexpected version '${NEW_VERSION}'" >&2
	exit 1
fi

OLD_VERSION="$(jq -r '.version' "$DIR/release.json")"
if [ "$NEW_VERSION" = "$OLD_VERSION" ]; then
	echo "traecli: already at ${OLD_VERSION}"
	exit 0
fi

out="$(mktemp)"
cp "$DIR/release.json" "$out"
trap 'rm -f "$out" "$out.new"' EXIT

for system in x86_64-linux aarch64-linux; do
	case "$system" in
	x86_64-linux) platform=linux-x86_64 ;;
	aarch64-linux) platform=linux-aarch64 ;;
	esac
	main="$(jq -c --arg p "$platform" '.artifacts[] | select(.platform == $p)' <<<"$manifest")"
	url="$(jq -r '.url' <<<"$main")"
	hash="$(nix hash convert --hash-algo sha256 --to sri "$(jq -r '.sha256' <<<"$main")")"
	host="$(jq -c --arg p "$platform" \
		'.artifacts[] | select(.platform == $p) | .sidecars[] | select(.name == "code_mode_host")' \
		<<<"$manifest")"
	host_url="$(jq -r '.url' <<<"$host")"
	host_hash="$(nix hash convert --hash-algo sha256 --to sri "$(jq -r '.sha256' <<<"$host")")"
	jq --arg system "$system" --arg url "$url" --arg hash "$hash" \
		--arg hostUrl "$host_url" --arg hostHash "$host_hash" \
		'.[$system] = { url: $url, hash: $hash, codeModeHostUrl: $hostUrl, codeModeHostHash: $hostHash }' \
		"$out" >"$out.new"
	mv "$out.new" "$out"
done

jq --arg version "$NEW_VERSION" '.version = $version' "$out" >"$out.new"
mv "$out.new" "$DIR/release.json"
echo "traecli: updated ${OLD_VERSION} -> ${NEW_VERSION}"

nix build --no-link ".#${ATTR_PATH}"
