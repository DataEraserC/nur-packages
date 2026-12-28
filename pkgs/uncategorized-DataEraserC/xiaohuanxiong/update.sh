#!/usr/bin/env nix-shell
#!nix-shell -i bash -p bash -p curl -p gnused -p nix -p python3
# shellcheck shell=bash
set -euo pipefail

# The download page is rendered client-side, but the "download" button target
# redirects to the CDN URL of the latest build for that platform, and that URL
# embeds the version. Using the redirect avoids scraping a JS bundle.
FILE="$(dirname "$(readlink -f "$0")")/default.nix"
ATTR="${UPDATE_NIX_ATTR_PATH:-xiaohuanxiong}"

# The download endpoint sits behind a CDN/WAF that can return transient 403s
# or time out for shared CI IPs. Use a GET without following the redirect,
# alternate between the bare and www hosts, retry with backoff, and leave
# curl's stderr/status visible so the next failure is diagnosable (the
# earlier version discarded both and only logged "failed to resolve").
latest_url() {
	local platform="$1" max_attempts=8 attempt host raw status location delay
	for attempt in $(seq 1 "$max_attempts"); do
		if [ $((attempt % 2)) -eq 1 ]; then
			host="https://xiaohuanxiong.com"
		else
			host="https://www.xiaohuanxiong.com"
		fi
		raw="$(curl -sS --http1.1 --connect-timeout 10 --max-time 30 \
			-A 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36' \
			-H 'Accept: text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8' \
			-H 'Accept-Language: zh-CN,zh;q=0.9,en;q=0.8' \
			-H "Referer: ${host}/download" \
			-D - -o /dev/null -w '\n__HTTP_CODE__:%{http_code}\n' \
			"${host}/download/catalog?platform=${platform}" || true)"
		status="$(printf '%s\n' "$raw" | tr -d '\r' | sed -n 's/^__HTTP_CODE__://p' | tail -n 1)"
		location="$(printf '%s\n' "$raw" | tr -d '\r' | sed -n 's/^[Ll]ocation: //p' | head -n 1)"
		if [ -n "$location" ]; then
			printf '%s\n' "$location"
			return 0
		fi
		echo "xiaohuanxiong: failed to resolve ${platform} download URL (attempt ${attempt}/${max_attempts}, host ${host#https://}, HTTP ${status:-none})" >&2
		if [ "$attempt" -lt "$max_attempts" ]; then
			delay=$((attempt * 5))
			[ "$delay" -gt 30 ] && delay=30
			sleep "$delay"
		fi
	done
	return 1
}

URL_X64="$(latest_url linux-x64)"
URL_ARM64="$(latest_url linux-arm64)"
NEW_VERSION="$(printf '%s' "$URL_X64" | sed -n 's#.*-\([0-9][0-9.]*\)-amd64\.deb$#\1#p')"

[ -n "$NEW_VERSION" ] || {
	echo "Failed to detect new version"
	exit 1
}
echo "detected version: $NEW_VERSION"

OLD_VERSION=$(sed -n 's/^  version = "\([^"]*\)";/\1/p' "$FILE")
if [ "$NEW_VERSION" = "$OLD_VERSION" ]; then
	echo "xiaohuanxiong already at $NEW_VERSION"
	exit 0
fi

python3 - "$FILE" "$NEW_VERSION" "$URL_X64" "$URL_ARM64" <<'PYEOF'
import json
import os
import re
import subprocess
import sys
import tempfile
import time

path, new_ver, url_x64, url_arm64 = sys.argv[1:]
content = open(path).read()

for url, arch, name in (
    (url_x64, "x86_64-linux", f"xiaohuanxiong-{new_ver}-amd64.deb"),
    (url_arm64, "aarch64-linux", f"xiaohuanxiong-{new_ver}-arm64.deb"),
):
    # The CDN file name is CJK, which Nix rejects as a store path name.
    for attempt in range(1, 6):
        try:
            h = subprocess.run(
                ["nix", "store", "prefetch-file", "--name", name, "--json", url],
                capture_output=True, text=True, check=True,
            )
            break
        except subprocess.CalledProcessError as e:
            if attempt == 5:
                raise
            print(
                f"xiaohuanxiong: prefetch failed for {name} (attempt {attempt}/5): {e.stderr.strip()}",
                file=sys.stderr,
            )
            time.sleep(min(attempt * 10, 30))
    new_hash = json.loads(h.stdout)["hash"]
    content, n = re.subn(rf'{arch} = "sha256-[^"]+"', f'{arch} = "{new_hash}"', content)
    assert n == 1, f"{arch} hash line not found"

content, n = re.subn(r'version = "[^"]+"', f'version = "{new_ver}"', content, count=1)
assert n == 1, "version line not found"

# Replace atomically: parallel update scripts evaluate the flake while this
# file is being rewritten, and an in-place truncate shows them a syntax error.
fd, tmp = tempfile.mkstemp(dir=os.path.dirname(path), prefix=os.path.basename(path) + ".")
try:
    with os.fdopen(fd, "w") as f:
        f.write(content)
    os.replace(tmp, path)
finally:
    if os.path.exists(tmp):
        os.unlink(tmp)
print(f"xiaohuanxiong updated to {new_ver}")
PYEOF

nix build --no-link ".#${ATTR}.src"
