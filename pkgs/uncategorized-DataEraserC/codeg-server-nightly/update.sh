#!/usr/bin/env nix-shell
#!nix-shell -i bash -p bash -p git -p nix
# shellcheck shell=bash
#
# Nightly updater for codeg-server-nightly (backend only). Pins the package to
# spacering-net/codeg main HEAD and refreshes the src and cargo-vendor hashes.
# The reused frontend `web/` follows ../codeg-server/release.json, not this file.
set -euo pipefail
SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" &>/dev/null && pwd)
REPO_ROOT=$(cd -- "$SCRIPT_DIR/../../.." && pwd)
DEFAULT_NIX="$SCRIPT_DIR/default.nix"
UPSTREAM="https://github.com/spacering-net/codeg"
DUMMY_HASH="sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

CURRENT_REV=$(sed -n 's/^[[:space:]]*rev = "\([^"]*\)";.*/\1/p' "$DEFAULT_NIX" | head -1)
[ -n "$CURRENT_REV" ] || {
	echo "codeg-server-nightly: no rev in $DEFAULT_NIX" >&2
	exit 1
}

NEW_REV=$(git ls-remote "$UPSTREAM" refs/heads/main | cut -f1)
[ -n "$NEW_REV" ] || {
	echo "codeg-server-nightly: cannot resolve main HEAD" >&2
	exit 1
}
if [ "$NEW_REV" = "$CURRENT_REV" ]; then
	echo "codeg-server-nightly: already at ${NEW_REV:0:12}"
	exit 0
fi
NEW_VERSION="unstable-$(date -u +%Y-%m-%d)"
export NEW_REV NEW_VERSION

fod_hash() {
	local output line
	output="$(nix build --no-link --impure --expr "$1" 2>&1 || true)"
	while IFS= read -r line; do
		if [[ $line =~ got:[[:space:]]*(sha256-[A-Za-z0-9+/=]+) ]]; then
			printf '%s\n' "${BASH_REMATCH[1]}"
			return 0
		fi
	done <<<"$output"
	return 1
}

echo "codeg-server-nightly: ${CURRENT_REV:0:12} -> ${NEW_REV:0:12} ($NEW_VERSION)"

SRC_HASH=$(fod_hash '
  let pkgs = (builtins.getFlake "'"$REPO_ROOT"'").inputs.nixpkgs.legacyPackages.${builtins.currentSystem};
  in pkgs.fetchFromGitHub { owner = "spacering-net"; repo = "codeg"; rev = builtins.getEnv "NEW_REV"; hash = "'"$DUMMY_HASH"'"; }' || true)
export SRC_HASH
CARGO_HASH=$(fod_hash '
  let pkgs = (builtins.getFlake "'"$REPO_ROOT"'").inputs.nixpkgs.legacyPackages.${builtins.currentSystem};
      src = pkgs.fetchFromGitHub { owner = "spacering-net"; repo = "codeg"; rev = builtins.getEnv "NEW_REV"; hash = builtins.getEnv "SRC_HASH"; };
  in pkgs.rustPlatform.fetchCargoVendor { name = "codeg-server-nightly-cargo"; inherit src; sourceRoot = "source/src-tauri"; hash = "'"$DUMMY_HASH"'"; }' || true)
export CARGO_HASH
[ -n "$SRC_HASH" ] && [ -n "$CARGO_HASH" ] || {
	echo "codeg-server-nightly: hash echo failed (src=$SRC_HASH cargo=$CARGO_HASH)" >&2
	exit 1
}

sed -i \
	-e "s|^  version = \"unstable-[0-9-]*\";$|  version = \"$NEW_VERSION\";|" \
	-e "s|^  rev = \"$CURRENT_REV\";$|  rev = \"$NEW_REV\";|" \
	-e "/^  src = fetchFromGitHub {$/,/^  };$/ s|hash = \"sha256-[^\"]*\";|hash = \"$SRC_HASH\";|" \
	-e "s|^\([[:space:]]*cargoHash = \)\"sha256-[^\"]*\";$|\1\"$CARGO_HASH\";|" \
	"$DEFAULT_NIX"

grep -q "rev = \"$NEW_REV\";" "$DEFAULT_NIX" || {
	echo "codeg-server-nightly: rev rewrite failed" >&2
	exit 1
}
grep -q "hash = \"$SRC_HASH\";" "$DEFAULT_NIX" || {
	echo "codeg-server-nightly: src hash rewrite failed" >&2
	exit 1
}
grep -q "cargoHash = \"$CARGO_HASH\";" "$DEFAULT_NIX" || {
	echo "codeg-server-nightly: cargoHash rewrite failed" >&2
	exit 1
}

# The full backend is a large Rust build that exceeds the per-package update
# timeout (UPDATE_PACKAGE_TIMEOUT=1800s in the auto-update workflow). The
# hashes were already computed from real FOD builds above; verify only the
# cheap source FOD here and leave the full closure to the build-cache
# workflow, which has no per-package timeout. The top-level derivation does
# not expose `.src`, so build the fetchFromGitHub expression directly.
nix build --no-link --impure --expr '
  let pkgs = (builtins.getFlake "'"$REPO_ROOT"'").inputs.nixpkgs.legacyPackages.${builtins.currentSystem};
  in pkgs.fetchFromGitHub {
    owner = "spacering-net";
    repo = "codeg";
    rev = builtins.getEnv "NEW_REV";
    hash = builtins.getEnv "SRC_HASH";
  }'
