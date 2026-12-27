#!/usr/bin/env nix-shell
#!nix-shell -i bash -p bash -p curl -p jq -p nix -p coreutils
# shellcheck shell=bash
set -euo pipefail

# shellcheck source=../../../tools/github-api.sh
source "$(dirname "$(readlink -f "$0")")/../../../tools/github-api.sh"

# Codeg publishes a signed server bundle per release: a tarball with the four
# binaries, the Next.js static export, and the bundled speech engine directory,
# plus a `.sha256` next to it. The GitHub "latest" release excludes release
# candidates, which is what the package wants, so one release lookup gives the
# tag and each checksum gives the bytes. Systems ride on parallel indexed
# arrays with case dispatch, never on associative arrays whose hyphenated keys
# treefmt's shfmt would rewrite.
DIR="$(dirname "$(readlink -f "$0")")"
ATTR_PATH="${UPDATE_NIX_ATTR_PATH:-codeg-server}"
PKG="codeg-server"
RELEASE="$DIR/release.json"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

SYSTEMS=(x86_64-linux aarch64-linux)

arch_for() {
	case "$1" in
	x86_64-linux) printf '%s\n' "x64" ;;
	aarch64-linux) printf '%s\n' "arm64" ;;
	*) return 1 ;;
	esac
}

fetch() {
	local url="$1" out="$2" attempt code
	for attempt in 1 2 3; do
		code="$(curl -sS -o "$out" -w '%{http_code}' -L --max-time 120 "$url" || true)"
		case "$code" in
		200) return 0 ;;
		404 | 410)
			echo "$PKG: $url answers HTTP $code (asset removed or renamed)" >&2
			return 2
			;;
		esac
		sleep $((attempt * 5))
	done
	return 1
}

tag="$(gh_latest_tag spacering-net/codeg || true)"
if [ -z "$tag" ]; then
	echo "$PKG: could not resolve the latest release tag; leaving release.json untouched" >&2
	exit 0
fi
if ! [[ $tag =~ ^v[0-9][0-9.]*$ ]]; then
	echo "$PKG: unexpected release tag '$tag'" >&2
	exit 1
fi
new_version="${tag#v}"
base="https://github.com/spacering-net/codeg/releases/download/$tag"

for index in "${!SYSTEMS[@]}"; do
	system="${SYSTEMS[index]}"
	arch="$(arch_for "$system")"
	file="codeg-server-linux-$arch.tar.gz"
	set +e
	fetch "$base/$file.sha256" "$TMP/$system.sha256"
	status=$?
	set -e
	case "$status" in
	0) ;;
	2) exit 1 ;;
	*)
		echo "$PKG: could not fetch the $system checksum; leaving release.json untouched" >&2
		exit 0
		;;
	esac
	NEW_URLS[index]="$base/$file"
	NEW_FILES[index]="$file"
	NEW_HASHES[index]="$(nix hash convert --hash-algo sha256 --to sri "$(cut -d' ' -f1 "$TMP/$system.sha256")")"
done

old_version="$(jq -r '.version' "$RELEASE")"
changed=0
for index in "${!SYSTEMS[@]}"; do
	system="${SYSTEMS[index]}"
	old_hash="$(jq -r --arg s "$system" '.[$s].hash // ""' "$RELEASE")"
	if [ "$new_version" != "$old_version" ] || [ "${NEW_HASHES[index]}" != "$old_hash" ]; then
		changed=1
	fi
done
if [ "$changed" = 0 ]; then
	echo "$PKG: already at $old_version"
	exit 0
fi

tmp="$RELEASE.tmp"
jq --arg version "$new_version" '.version = $version' "$RELEASE" >"$tmp"
for index in "${!SYSTEMS[@]}"; do
	system="${SYSTEMS[index]}"
	jq --arg system "$system" \
		--arg url "${NEW_URLS[index]}" \
		--arg file "${NEW_FILES[index]}" \
		--arg hash "${NEW_HASHES[index]}" \
		'.[$system].url = $url | .[$system].file = $file | .[$system].hash = $hash' \
		"$tmp" >"$tmp.next"
	mv "$tmp.next" "$tmp"
done
chmod 0644 "$tmp"
mv "$tmp" "$RELEASE"
echo "$PKG: updated $old_version -> $new_version"

# Build the freshly written URL and hashes, so a bad checksum never reaches a
# commit.
ROOT="$(git -C "$DIR" rev-parse --show-toplevel)"
(cd "$ROOT" && nix build --no-link ".#$ATTR_PATH")
