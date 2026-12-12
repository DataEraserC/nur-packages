#!/usr/bin/env nix-shell
#!nix-shell -i bash -p bash -p curl -p git -p nix
# shellcheck shell=bash
set -e
SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" &>/dev/null && pwd)
REPO_ROOT=$(cd -- "$SCRIPT_DIR/../../.." && pwd)
DEFAULT_NIX="$SCRIPT_DIR/default.nix"
TAG_PREFIX="cua-driver-rs-v"
UPSTREAM="https://github.com/trycua/cua"
# Placeholder for the FOD-echo below: the build fails and reports the real
# hash on the "got:" line.
DUMMY_HASH="sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

# The GitHub releases atom feed only lists the ~10 most recent releases,
# which upstream fills with nightly-cua-driver-rs-*/cua-spaces-*/nightly-lume-*
# tags, so nix-update's --version-regex never matches and fails the whole CI
# run; read the full tag list instead. The version also lives in
# versionData.tag (there is no `version = "..."` literal for nix-update to
# rewrite), so the tag and both hashes are all maintained here.
#
# release-please cuts the git tag the moment it opens the release PR, but the
# GitHub release (and with it the -skills.tar.gz asset) can lag behind or fail
# to publish: cua-driver-rs-v0.56.5 sat as a bare tag on 2026-11-21 while the
# newest published release was v0.56.4. A bare tag builds fine as a
# fetchFromGitHub src but 404s the skills fetchurl, so the newest tag alone is
# not enough - walk newest-first and take the first tag whose release actually
# serves the asset. HEAD requests on the release download URL answer 200/404
# without any API quota (upstream also marks every driver release
# pre-release, so that flag must not be the filter).
# Resolve the currently pinned tag first so the scan below can stop as soon
# as it walks past the newest release that actually published its -skills
# asset. release-please pushes bare tags (no GitHub release/assets) the
# moment it opens a release PR, and they can pile up arbitrarily deep: at
# 2026-12-13 tags cua-driver-rs-v0.74.x..v0.75.4 existed while the newest
# published release was still v0.73.7, so scanning only the newest handful
# of tags missed the real pin and turned "nothing to update" into a failure.
CURRENT_TAG=$(
  sed -n "s/^[[:space:]]*tag = \"\(${TAG_PREFIX}[0-9.]*\)\";.*/\1/p" "$DEFAULT_NIX" | head -1
)
[ -n "$CURRENT_TAG" ] || {
  echo "cua-driver: no tag literal in $DEFAULT_NIX" >&2
  exit 1
}

NEW_TAG=
while read -r TAG; do
  if curl -fsIL --max-time 30 \
    "https://github.com/trycua/cua/releases/download/${TAG}/${TAG}-skills.tar.gz" \
    >/dev/null 2>&1; then
    NEW_TAG=$TAG
    break
  fi
  if [ "$TAG" = "$CURRENT_TAG" ]; then
    break
  fi
done < <(
  git ls-remote --tags "$UPSTREAM" |
    sed -n "s#.*refs/tags/\(${TAG_PREFIX}[0-9][0-9.]*\)\$#\1#p" |
    sort -Vr
)
[ -n "$NEW_TAG" ] || {
  echo "cua-driver: no ${TAG_PREFIX}* tag down to the current pin has a published release" >&2
  exit 1
}
export NEW_TAG

OLD_SRC_HASH=$(
  sed -n 's/^[[:space:]]*hash = "\(sha256-[^"]*\)".*/\1/p' "$DEFAULT_NIX" | head -1
)
OLD_SKILLS_HASH=$(
  sed -n 's/^[[:space:]]*skillsHash = "\(sha256-[^"]*\)".*/\1/p' "$DEFAULT_NIX" | head -1
)
[ -n "$OLD_SRC_HASH" ] && [ -n "$OLD_SKILLS_HASH" ] ||
  {
    echo "cua-driver: no hash literals in $DEFAULT_NIX" >&2
    exit 1
  }

# The verification build at the end can only reject the *rewritten* file, so
# every rewrite below must be undoable: a release whose dependency graph does
# not build would otherwise leave a bumped tag next to hashes that never
# compiled, and the scheduled run commits whatever is on disk regardless of the
# package's exit status (that is exactly how the 0.52.4 bump landed on main
# broken). Keep the committed file and restore it on any failure.
BACKUP_NIX=$(mktemp)
cp "$DEFAULT_NIX" "$BACKUP_NIX"
revert_on_exit() {
  local status=$?
  if [ "$status" -ne 0 ]; then
    cp "$BACKUP_NIX" "$DEFAULT_NIX"
    echo "cua-driver: the update does not build; restored $DEFAULT_NIX" >&2
  fi
  rm -f "$BACKUP_NIX"
  exit "$status"
}
trap revert_on_exit EXIT

# Compute a fixed-output hash with the package's own fetcher: build the
# fetcher with a dummy hash and read the real hash back from the "got:" line
# (the method nix-update uses internally; see the "tarball prefetch 哈希"
# section of the root AGENTS.md).
#
# `nix store prefetch-file` must NOT be used for the src archive: GitHub
# generates archive/refs/tags/*.tar.gz on the fly, and the host-side download
# sees a different byte-variant than the sandboxed build does (verified
# 2026-10-27 for this very tag: prefetch sha256-w8pz... vs build
# sha256-Fpryc..., each stable), so a prefetched hash fails the fixed-output
# check. Release assets are byte-stable, but the echo is used for both so
# there is only one mechanism.
fod_hash() {
  nix build --no-link --impure --expr "$1" 2>&1 |
    sed -n 's/.*got: *\(sha256-[A-Za-z0-9+/=]*\).*/\1/p' | head -n1
}

if [ "$NEW_TAG" = "$CURRENT_TAG" ]; then
  # No version change, but still verify the committed src hash against what
  # the fetcher downloads today: GitHub regenerates archive tarballs in place
  # (same commit, different bytes), which silently breaks every build. While
  # the hash holds this is a store hit; when it drifted, the failed build's
  # "got:" line carries the hash to pin instead (self-heal).
  if OUT=$(nix build --no-link ".#cua-driver.src" 2>&1); then
    exit 0
  fi
  DRIFTED_HASH=$(printf '%s\n' "$OUT" | sed -n 's/.*got: *\(sha256-[A-Za-z0-9+/=]*\).*/\1/p' | head -n1)
  [ -n "$DRIFTED_HASH" ] || {
    echo "cua-driver: src build failed without a hash mismatch:" >&2
    printf '%s\n' "$OUT" >&2
    exit 1
  }
  sed -i "s|$OLD_SRC_HASH|$DRIFTED_HASH|" "$DEFAULT_NIX"
  grep -q "hash = \"$DRIFTED_HASH\";" "$DEFAULT_NIX" ||
    {
      echo "cua-driver: src hash rewrite failed" >&2
      exit 1
    }
  # The committed hash is provably wrong (the fetcher answered a different
  # one), so this rewrite must survive even if the build after it fails: the
  # file cannot get worse than "cannot be fetched".
  trap - EXIT
  rm -f "$BACKUP_NIX"
  echo "cua-driver: GitHub regenerated the $CURRENT_TAG archive; refreshed src hash -> $DRIFTED_HASH"
  cd "$REPO_ROOT"
  nix build --no-link ".#cua-driver"
  exit 0
fi

echo "cua-driver: $CURRENT_TAG -> $NEW_TAG"

# Prefetch everything before touching the file so a network failure cannot
# leave a new tag next to stale hashes.
SRC_HASH=$(fod_hash '
  let
    pkgs = (builtins.getFlake "'"$REPO_ROOT"'").inputs.nixpkgs.legacyPackages.${builtins.currentSystem};
  in
    pkgs.fetchFromGitHub {
      owner = "trycua";
      repo = "cua";
      tag = builtins.getEnv "NEW_TAG";
      hash = "'"$DUMMY_HASH"'";
    }')
[ -n "$SRC_HASH" ] || {
  echo "cua-driver: src hash echo failed for $NEW_TAG" >&2
  exit 1
}

SKILLS_HASH=$(fod_hash '
  let
    pkgs = (builtins.getFlake "'"$REPO_ROOT"'").inputs.nixpkgs.legacyPackages.${builtins.currentSystem};
  in
    pkgs.fetchurl {
      url = "https://github.com/trycua/cua/releases/download/${builtins.getEnv "NEW_TAG"}/${builtins.getEnv "NEW_TAG"}-skills.tar.gz";
      hash = "'"$DUMMY_HASH"'";
    }')
[ -n "$SKILLS_HASH" ] || {
  echo "cua-driver: skills hash echo failed for $NEW_TAG" >&2
  exit 1
}

# Rewrite the tag; `version` is derived from it, so both URLs follow
# automatically.
sed -i "s|tag = \"$CURRENT_TAG\";|tag = \"$NEW_TAG\";|" "$DEFAULT_NIX"
grep -q "tag = \"$NEW_TAG\";" "$DEFAULT_NIX" || {
  echo "cua-driver: tag rewrite failed" >&2
  exit 1
}

[ "$SRC_HASH" = "$OLD_SRC_HASH" ] || sed -i "s|$OLD_SRC_HASH|$SRC_HASH|" "$DEFAULT_NIX"
grep -q "hash = \"$SRC_HASH\";" "$DEFAULT_NIX" ||
  {
    echo "cua-driver: src hash rewrite failed" >&2
    exit 1
  }
[ "$SKILLS_HASH" = "$OLD_SKILLS_HASH" ] || sed -i "s|$OLD_SKILLS_HASH|$SKILLS_HASH|" "$DEFAULT_NIX"
grep -q "skillsHash = \"$SKILLS_HASH\";" "$DEFAULT_NIX" ||
  {
    echo "cua-driver: skills hash rewrite failed" >&2
    exit 1
  }

# Build once so a bad hash or a broken new release fails here instead of
# waiting for CI.
cd "$REPO_ROOT"
nix build --no-link ".#cua-driver"
