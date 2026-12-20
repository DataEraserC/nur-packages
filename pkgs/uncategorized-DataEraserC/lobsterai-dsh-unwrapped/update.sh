#!/usr/bin/env nix-shell
#!nix-shell -i bash -p bash -p cacert -p curl -p git -p jq -p nodejs_24 -p nix -p nix-update -p patch -p prefetch-npm-deps -p python3
# shellcheck shell=bash
set -euo pipefail

# Upstream .npmrc sets engine-strict=true and package.json requires node >=24.22.3,
# while nixpkgs nodejs_24 is 24.22.2; override the engine gate for lockfile work.
export npm_config_engine_strict=false
# Keep generated lockfiles on the registry already used by the committed files,
# independent of the operator's ~/.npmrc mirror.
export npm_config_registry=https://registry.npmjs.org

# LobsterAI publishes source only (no tag carries a package-lock.json), so the
# lockfiles in this directory are generated here and tied to the version. Since
# 2026.11.27 the app embeds the dsh (DeepSeek Harness) runtime instead of
# OpenClaw: this script owns the app/skills lockfiles plus the dsh runtime pin
# (npm tarball hash, dsh dependency lockfile + fetchNpmDeps hash, pnpm pin).

DIR=$(cd -- "$(dirname -- "$(readlink -f "$0")")" && pwd)
ROOT=$(git -C "$DIR" rev-parse --show-toplevel 2>/dev/null || printf '%s' "$DIR/../../..")
ATTR=${UPDATE_NIX_ATTR_PATH:-uncategorized-DataEraserC.lobsterai-dsh-unwrapped}
FLAT=${ATTR##*.}
SKILLS=(imap-smtp-email pptx)
TAG_RE='^[0-9]{4}\.[0-9]{1,2}\.[0-9]{1,2}$'

die() {
	printf 'lobsterai-dsh: %s\n' "$*" >&2
	exit 1
}

latest_tag() {
	git ls-remote --tags --refs https://github.com/netease-youdao/LobsterAI |
		sed -n 's#.*refs/tags/\(.*\)$#\1#p' |
		grep -E "$TAG_RE" |
		sort -t. -k1,1n -k2,2n -k3,3n |
		tail -n1
}

old_version=$(sed -n 's/^  version = "\([^"]*\)";$/\1/p' "$DIR/default.nix")
[ -n "$old_version" ] || die "cannot read version from default.nix"
new_version=$(latest_tag)
[ -n "$new_version" ] || die "cannot read the tag list from GitHub"

deps_ok() {
	for attr in npmDeps skillEmail.npmDeps skillPptx.npmDeps; do
		nix build --no-link ".#$FLAT.$attr" >/dev/null 2>&1 || return 1
	done
}

if [ "$new_version" = "$old_version" ] && (cd "$ROOT" && deps_ok); then
	echo "lobsterai-dsh: already at $old_version"
	exit 0
fi
if [ "$new_version" = "$old_version" ]; then
	echo "lobsterai-dsh: $old_version is incomplete, redoing its lockfiles and hashes"
else
	echo "lobsterai-dsh: $old_version -> $new_version"
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

curl -fsSL -o "$work/src.tar.gz" \
	"https://github.com/netease-youdao/LobsterAI/archive/refs/tags/$new_version.tar.gz"
tar -xzf "$work/src.tar.gz" -C "$work" --strip-components=1

for skill in "${SKILLS[@]}"; do
	[ -f "$work/SKILLs/$skill/package.json" ] ||
		die "$new_version no longer ships SKILLs/$skill: drop it from the package"
done

patch -p1 --dry-run --batch --forward --no-backup-if-mismatch -d "$work" \
	<"$DIR/tray-linux-context-menu.patch" >/dev/null ||
	die "tray-linux-context-menu.patch no longer applies to $new_version"

(cd "$ROOT" && nix-update "$FLAT" --version "$new_version" --src-only --flake)

regenerate() {
	cp "$2" "$1/package-lock.json"
	(cd "$1" && npm install --package-lock-only --ignore-scripts --no-audit --no-fund --loglevel=error) ||
		die "npm install failed for $1"
	cp "$1/package-lock.json" "$2"
	[ -z "$(tail -c1 "$2")" ] || die "$2 does not end with a newline"
}

regenerate "$work" "$DIR/package-lock.json"
for skill in "${SKILLS[@]}"; do
	mkdir -p "$DIR/skills/$skill"
	regenerate "$work/SKILLs/$skill" "$DIR/skills/$skill/package-lock.json"
done

app_hash=$(prefetch-npm-deps "$DIR/package-lock.json")
email_hash=$(prefetch-npm-deps "$DIR/skills/imap-smtp-email/package-lock.json")
pptx_hash=$(prefetch-npm-deps "$DIR/skills/pptx/package-lock.json")

python3 - "$DIR" "$app_hash" "$email_hash" "$pptx_hash" <<'PY'
import re
import sys

directory, app, email, pptx = sys.argv[1:]


def rehash(path, blocks):
    text = open(path).read()
    for marker, new_hash in blocks:
        start = text.find(marker)
        if start < 0 or text.find(marker, start + 1) >= 0:
            sys.exit(f"{path}: {marker!r} must appear exactly once")
        match = re.compile(r'hash = "sha256-[^"]*";').search(text, start)
        if match is None:
            sys.exit(f"{path}: no hash after {marker!r}")
        text = text[: match.start()] + f'hash = "{new_hash}";' + text[match.end() :]
    open(path, "w").write(text)


rehash(
    f"{directory}/default.nix",
    [
        ("skillEmail = mkSkill {", email),
        ("skillPptx = mkSkill {", pptx),
        ("appDeps = fetchNpmDeps {", app),
    ],
)
PY

# --- dsh runtime -------------------------------------------------------------
# The app ships @deepseek-ai/dsh at the version pinned in its package.json `dsh`
# field. When it changes, re-derive the runtime inputs: tarball hash, a pure
# production lockfile (devDeps/scripts dropped, zod pinned to the single version
# every bundled package already resolves) and the pnpm pin.
runtime_nix="$DIR/lobsterai-dsh-runtime.nix"
dsh_version=$(jq -r '.dsh.version // ""' "$work/package.json")
[ -n "$dsh_version" ] || die "$new_version has no dsh.version in package.json"
dsh_pnpm=$(jq -r '.dsh.pnpm // ""' "$work/package.json")
[ -n "$dsh_pnpm" ] || die "$new_version has no dsh.pnpm in package.json"

runtime_dsh_version=$(sed -n 's/^  dshVersion = "\([^"]*\)";$/\1/p' "$runtime_nix")
runtime_pnpm_version=$(sed -n 's/^  pnpmVersion = "\([^"]*\)";$/\1/p' "$runtime_nix")

if [ "$dsh_version" != "$runtime_dsh_version" ] || [ "$dsh_pnpm" != "$runtime_pnpm_version" ]; then
	echo "lobsterai-dsh: dsh runtime $runtime_dsh_version/$runtime_pnpm_version -> $dsh_version/$dsh_pnpm"
	dsh_tarball_url="https://registry.npmjs.org/@deepseek-ai/dsh/-/dsh-$dsh_version.tgz"
	pnpm_tarball_url="https://registry.npmjs.org/pnpm/-/pnpm-$dsh_pnpm.tgz"
	dsh_hash=$(nix store prefetch-file --json "$dsh_tarball_url" | jq -r '.hash')
	pnpm_hash=$(nix store prefetch-file --json "$pnpm_tarball_url" | jq -r '.hash')

	dshwork="$work/dsh"
	mkdir -p "$dshwork"
	curl -fsSL -o "$dshwork/dsh.tgz" "$dsh_tarball_url"
	tar -xzf "$dshwork/dsh.tgz" -C "$dshwork"
	mv "$dshwork/package" "$dshwork/pkg"
	# Drop devDependencies/scripts and pin zod to the version the bundled
	# packages resolve, so only one zod survives in the runtime.
	node -e '
		const fs = require("fs");
		const p = process.argv[1];
		const j = JSON.parse(fs.readFileSync(p, "utf8"));
		delete j.devDependencies; delete j.scripts;
		j.dependencies = j.dependencies || {}; j.dependencies.zod = "4.6.6";
		fs.writeFileSync(p, JSON.stringify(j, null, 2) + "\n");
	' "$dshwork/pkg/package.json"
	(cd "$dshwork/pkg" && npm install --package-lock-only --ignore-scripts --no-audit --no-fund --loglevel=error) ||
		die "npm install failed for dsh runtime"
	dsh_deps_hash=$(prefetch-npm-deps "$dshwork/pkg/package-lock.json")

	cp "$dshwork/pkg/package.json" "$DIR/dsh-package.json"
	cp "$dshwork/pkg/package-lock.json" "$DIR/dsh-package-lock.json"

	python3 - "$runtime_nix" "$dsh_version" "$dsh_pnpm" "$dsh_hash" "$pnpm_hash" "$dsh_deps_hash" <<'PY'
import re
import sys

path, dsh_version, pnpm_version, dsh_hash, pnpm_hash, deps_hash = sys.argv[1:]
text = open(path).read()
text = re.sub(r'^  dshVersion = "[^"]*";$', f'  dshVersion = "{dsh_version}";', text, count=1, flags=re.M)
text = re.sub(r'^  pnpmVersion = "[^"]*";$', f'  pnpmVersion = "{pnpm_version}";', text, count=1, flags=re.M)
# tarball hashes: first two `hash = ...` are dsh, pnpm; deps hash follows `name = ...npm-deps`.
text = re.sub(r'(dsh-\$\{dshVersion\}\.tgz";\n\s+hash = )"sha256-[^"]*"', rf'\1"{dsh_hash}"', text)
text = re.sub(r'(pnpm-\$\{pnpmVersion\}\.tgz";\n\s+hash = )"sha256-[^"]*"', rf'\1"{pnpm_hash}"', text)
text = re.sub(r'(lobsterai-dsh-runtime-\$\{dshVersion\}-npm-deps";[\s\S]*?hash = )"sha256-[^"]*"', rf'\1"{deps_hash}"', text)
open(path, "w").write(text)
PY
	# Rehash zod in dsh-package.json if upstream moved it; harmless otherwise.
else
	echo "lobsterai-dsh: dsh runtime already pins $dsh_version/$dsh_pnpm"
fi

for attr in npmDeps skillEmail.npmDeps skillPptx.npmDeps; do
	echo "lobsterai-dsh: verifying .#$FLAT.$attr"
	(cd "$ROOT" && nix build --no-link ".#$FLAT.$attr")
done

echo "lobsterai-dsh: $new_version ready, run 'nix build .#$FLAT' before committing"
