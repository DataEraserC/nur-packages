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
CURRENT_SRC_HASH=$(sed -n 's/^[[:space:]]*hash = "\(sha256-[^"]*\)";.*/\1/p' "$DEFAULT_NIX" | head -1)
CURRENT_CARGO_HASH=$(sed -n 's/^[[:space:]]*cargoHash = "\(sha256-[^"]*\)";.*/\1/p' "$DEFAULT_NIX" | head -1)
[ -n "$CURRENT_REV" ] || { echo "codeg-server-nightly: no rev in $DEFAULT_NIX" >&2; exit 1; }

NEW_REV=$(git ls-remote "$UPSTREAM" refs/heads/main | cut -f1)
[ -n "$NEW_REV" ] || { echo "codeg-server-nightly: cannot resolve main HEAD" >&2; exit 1; }
NEW_VERSION="unstable-$(date -u +%Y-%m-%d)"

fod_hash() {
  nix build --no-link --impure --expr "$1" 2>&1 |
    sed -n 's/.*got: *\(sha256-[A-Za-z0-9+/=]*\).*/\1/p' | head -n1
}

echo "codeg-server-nightly: ${CURRENT_REV:0:12} -> ${NEW_REV:0:12} ($NEW_VERSION)"

SRC_HASH=$(fod_hash '
  let pkgs = (builtins.getFlake "'"$REPO_ROOT"'").inputs.nixpkgs.legacyPackages.${builtins.currentSystem};
  in pkgs.fetchFromGitHub { owner = "spacering-net"; repo = "codeg"; rev = builtins.getEnv "NEW_REV"; hash = "'"$DUMMY_HASH"'"; }')
CARGO_HASH=$(fod_hash '
  let pkgs = (builtins.getFlake "'"$REPO_ROOT"'").inputs.nixpkgs.legacyPackages.${builtins.currentSystem};
      src = pkgs.fetchFromGitHub { owner = "spacering-net"; repo = "codeg"; rev = builtins.getEnv "NEW_REV"; hash = builtins.getEnv "SRC_HASH"; };
  in pkgs.rustPlatform.fetchCargoVendor { name = "codeg-server-nightly-cargo"; inherit src; sourceRoot = "source/src-tauri"; hash = "'"$DUMMY_HASH"'"; }')
export NEW_REV NEW_VERSION SRC_HASH CARGO_HASH
[ -n "$SRC_HASH" ] && [ -n "$CARGO_HASH" ] || {
  echo "codeg-server-nightly: hash echo failed (src=$SRC_HASH cargo=$CARGO_HASH)" >&2
  exit 1
}

sed -i "s|$CURRENT_REV|$NEW_REV|" "$DEFAULT_NIX"
sed -i "s|unstable-[0-9-]*|$NEW_VERSION|" "$DEFAULT_NIX"
[ "$SRC_HASH" = "$CURRENT_SRC_HASH" ] || sed -i "s|$CURRENT_SRC_HASH|$SRC_HASH|" "$DEFAULT_NIX"
[ "$CARGO_HASH" = "$CURRENT_CARGO_HASH" ] || sed -i "s|$CURRENT_CARGO_HASH|$CARGO_HASH|" "$DEFAULT_NIX"

grep -q "rev = \"$NEW_REV\";" "$DEFAULT_NIX" || { echo "codeg-server-nightly: rev rewrite failed" >&2; exit 1; }

cd "$REPO_ROOT"
nix build --no-link ".#codeg-server-nightly"
