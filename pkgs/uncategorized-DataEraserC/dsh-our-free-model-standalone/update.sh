#!/usr/bin/env nix-shell
#!nix-shell -i bash -p bash -p curl -p jq -p nix-update -p nix
# shellcheck shell=bash
set -euo pipefail

SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" &>/dev/null && pwd)
REPO_ROOT=$(cd -- "$SCRIPT_DIR/../../.." && pwd)
FLAT_PATH="${UPDATE_NIX_ATTR_PATH##*.}"
REPO="Ebony-Vinyl/dsh-our-free-model"

source "$REPO_ROOT/tools/github-api.sh"

current_version=$(sed -n 's/^[[:space:]]*version = "\([^"]*\)";/\1/p' "$SCRIPT_DIR/default.nix" | head -n1)
[ -n "$current_version" ] || {
	echo "dsh-our-free-model-standalone: cannot read current version" >&2
	exit 1
}

# Pick the newest published release whose release metadata is internally
# consistent. v3.2.8 shipped package.json 3.2.8 with feed/manifest.json 3.1.2
# and catalog/integrity.json 3.2.7, which fails the build-manifest check and
# would install an upgrader manifest that does not match its files. Skipping
# such a tag keeps the nightly update green and avoids pinning broken bytes.
version_of() {
	curl -fsSL --max-time 30 "https://raw.githubusercontent.com/$REPO/$1/$2" 2>/dev/null |
		jq -r '.version // empty' 2>/dev/null || true
}

chosen=""
while IFS= read -r tag; do
	[ -n "$tag" ] || continue
	[[ $tag =~ ^v([0-9].*)$ ]] || continue
	candidate="${BASH_REMATCH[1]}"
	pkg_version=$(version_of "$tag" package.json)
	manifest_version=$(version_of "$tag" feed/manifest.json)
	integrity_version=$(version_of "$tag" catalog/integrity.json)
	if [ "$pkg_version" = "$candidate" ] &&
		[ "$manifest_version" = "$candidate" ] &&
		[ "$integrity_version" = "$candidate" ]; then
		chosen="$candidate"
		break
	fi
	echo "dsh-our-free-model-standalone: skipping $tag (package.json=${pkg_version:-?}, feed/manifest.json=${manifest_version:-?}, catalog/integrity.json=${integrity_version:-?})" >&2
done < <(gh_release_tags "$REPO" 20)

[ -n "$chosen" ] || {
	echo "dsh-our-free-model-standalone: no consistent release found" >&2
	exit 1
}

if [ "$chosen" = "$current_version" ]; then
	echo "dsh-our-free-model-standalone: already at $chosen"
	exit 0
fi

cd "$REPO_ROOT"
nix-update --flake --version "$chosen" "$FLAT_PATH"
