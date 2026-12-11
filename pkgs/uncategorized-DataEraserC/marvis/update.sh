#!/usr/bin/env nix-shell
#!nix-shell -i bash -p bash -p curl -p gawk -p gzip -p jq -p nix -p coreutils
# shellcheck shell=bash
set -euo pipefail

# Marvis (腾讯马维斯) publishes no downloadable Linux build on its own site; the
# client is distributed only through the Kylin/UOS/deepin stores. The UOS apt
# pool is the reproducible source: its Packages index carries the version,
# Filename and SHA256 of the current deb for each architecture, so one fetch
# gives version and bytes from the same fact (no version guessing from a URL).
#
# The pool is keyed by a stable object name, so a new release normally appears
# as a new Filename/Version in the index. Values ride on parallel indexed
# arrays with case dispatch, never on associative arrays whose hyphenated
# system keys treefmt's shfmt would rewrite into arithmetic.
DIR="$(dirname "$(readlink -f "$0")")"
ATTR_PATH="${UPDATE_NIX_ATTR_PATH:-marvis}"
PKG="marvis"
DEB_PKG="com.tencent.marvis"
RELEASE="$DIR/release.json"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

BASE="https://com-store-packages.uniontech.com/appstore"
SYSTEMS=(x86_64-linux aarch64-linux)

arch_for() {
	case "$1" in
	x86_64-linux) printf '%s\n' "amd64" ;;
	aarch64-linux) printf '%s\n' "arm64" ;;
	*) return 1 ;;
	esac
}

# Distinguish "the package disappeared from the index" (hard fail: upstream
# removed or renamed it) from transport trouble (skip without writing; no
# write means no unverified hash, and the next run re-probes).
fetch_index() {
	local arch="$1" url="$2" out="$3" attempt code
	for attempt in 1 2 3; do
		code="$(curl -sS -o "$out" -w '%{http_code}' -L --max-time 120 "$url" || true)"
		case "$code" in
		200) return 0 ;;
		404 | 410)
			echo "$PKG: $url answers HTTP $code (package removed or renamed)" >&2
			return 2
			;;
		esac
		sleep $((attempt * 5))
	done
	return 1
}

# One stanza per package. sort -V picks the newest if the pool ever carries
# more than one version; today it carries exactly one.
extract_stanza() {
	gzip -dc "$1" | awk -v want="$DEB_PKG" '
		BEGIN { RS = ""; FS = "\n" }
		{
			pkg = ""; ver = ""; file = ""; sha = ""
			for (i = 1; i <= NF; i++) {
				if ($i ~ /^Package: /) pkg = substr($i, 10)
				else if ($i ~ /^Version: /) ver = substr($i, 10)
				else if ($i ~ /^Filename: /) file = substr($i, 11)
				else if ($i ~ /^SHA256: /) sha = substr($i, 9)
			}
			if (pkg == want && ver != "" && file != "" && sha != "")
				print ver "\t" file "\t" sha
		}' | sort -V | tail -1
}

changed=0
for index in "${!SYSTEMS[@]}"; do
	system="${SYSTEMS[index]}"
	arch="$(arch_for "$system")"
	url="$BASE/dists/eagle/appstore/binary-$arch/Packages.gz"
	out="$TMP/Packages-$arch.gz"
	set +e
	fetch_index "$arch" "$url" "$out"
	status=$?
	set -e
	case "$status" in
	0) ;;
	2) exit 1 ;;
	*)
		echo "$PKG: could not fetch $url; leaving release.json untouched" >&2
		exit 0
		;;
	esac

	line="$(extract_stanza "$out")"
	if [ -z "$line" ]; then
		echo "$PKG: no com.tencent.marvis stanza in the $arch index" >&2
		exit 1
	fi
	IFS=$'\t' read -r NEW_VERSIONS[index] NEW_FILES[index] NEW_SHAS[index] <<<"$line"
	NEW_HASHES[index]="$(nix hash convert --hash-algo sha256 --to sri "${NEW_SHAS[index]}")"
done

if [ "${NEW_VERSIONS[0]}" != "${NEW_VERSIONS[1]}" ]; then
	echo "$PKG: amd64 and arm64 indices disagree on version (${NEW_VERSIONS[0]} vs ${NEW_VERSIONS[1]})" >&2
	exit 1
fi
new_version="${NEW_VERSIONS[0]}"
if ! [[ $new_version =~ ^[0-9][0-9.]*(-[0-9]+)?$ ]]; then
	echo "$PKG: unexpected version '$new_version'" >&2
	exit 1
fi

old_version="$(jq -r '.version' "$RELEASE")"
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
		--arg url "$BASE/${NEW_FILES[index]}" \
		--arg file "$(basename "${NEW_FILES[index]}")" \
		--arg hash "${NEW_HASHES[index]}" \
		'.[$system].url = $url | .[$system].file = $file | .[$system].hash = $hash' \
		"$tmp" >"$tmp.next"
	mv "$tmp.next" "$tmp"
done
chmod 0644 "$tmp"
mv "$tmp" "$RELEASE"
echo "$PKG: updated $old_version -> $new_version"

# Verify the freshly written URL and hashes by building, so a bad index entry
# never reaches a commit.
ROOT="$(git -C "$DIR" rev-parse --show-toplevel)"
(cd "$ROOT" && nix build --no-link ".#$ATTR_PATH")
