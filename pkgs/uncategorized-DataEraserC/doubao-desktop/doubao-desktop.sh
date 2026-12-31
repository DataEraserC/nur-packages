#!@bash@/bin/bash
# shellcheck disable=SC2239
# Wine launcher for the official Doubao desktop client for Windows.
#
# The vendor ships only a Windows build (a Chromium app) and its installer is
# served behind a login-gated API, so this package cannot fetch it at build
# time. Instead it manages a private Wine prefix and installs/launches the
# installer the user supplies. See AGENTS.md for the packaging decision.
set -euo pipefail

data="${XDG_DATA_HOME:-$HOME/.local/share}/doubao-desktop"
prefix="${DOUBAO_WINEPREFIX:-$data/prefix}"
installer="${DOUBAO_INSTALLER:-$data/installer/Doubao-setup.exe}"

export WINEPREFIX="$prefix"
export WINEARCH=win64
export WINEDLLOVERRIDES="${WINEDLLOVERRIDES:+$WINEDLLOVERRIDES,}mscoree,mshtml="
export WINEFSYNC=1
export WINEDEBUG="${WINEDEBUG:--all}"

# Mutter regenerates the XWayland auth file when XWayland restarts; a long-lived
# shell keeps the old path, which makes winex11 fail and Wine silently fall
# back to the Wayland driver (white window here). Follow the newest file.
if [ -n "${DISPLAY:-}" ] && [ -n "${XDG_RUNTIME_DIR:-}" ]; then
	newest="$(ls -t "$XDG_RUNTIME_DIR"/.mutter-Xwaylandauth.* 2>/dev/null | head -n1 || true)"
	if [ -n "$newest" ] && { [ -z "${XAUTHORITY:-}" ] || [ ! -e "$XAUTHORITY" ] || [ "$newest" -nt "$XAUTHORITY" ]; }; then
		export XAUTHORITY="$newest"
	fi
fi

mkdir -p "$data" "$(dirname "$installer")"

# A stale win32 prefix makes every wine call fail with
# "WINEARCH set to win64 but ... is a 32-bit installation"; the vendor
# installer is x86-64, so keep such a prefix aside and start clean.
if [ -d "$prefix" ] && { [ ! -f "$prefix/system.reg" ] || ! grep -q '^#arch=win64' "$prefix/system.reg"; }; then
	backup="$prefix.incompatible.$(date +%s)"
	echo "现有 Wine 前缀不是 win64，已移至：$backup" >&2
	mv "$prefix" "$backup"
fi

if [ ! -d "$prefix" ]; then
	echo "初始化 Wine 前缀：$prefix" >&2
	wineboot --init >/dev/null 2>&1 || true
	# The UI is Chinese; without a CJK font Chromium falls back to tofu. Point
	# DOUBAO_CJK_FONT at a .ttf/.ttc to seed one into the prefix.
	if [ -n "${DOUBAO_CJK_FONT:-}" ] && [ -f "$DOUBAO_CJK_FONT" ]; then
		mkdir -p "$prefix/drive_c/windows/Fonts"
		cp -f "$DOUBAO_CJK_FONT" "$prefix/drive_c/windows/Fonts/" || true
	fi
fi

find_exe() {
	local app
	for pattern in '*/Application/app/Doubao.exe' '*/Application/Doubao.exe'; do
		app="$(find "$prefix/drive_c" -ipath "$pattern" -type f 2>/dev/null | head -n1 || true)"
		if [ -n "$app" ]; then
			printf '%s\n' "$app"
			return
		fi
	done
	find "$prefix/drive_c" -iname 'Doubao.exe' -type f 2>/dev/null | head -n1 || true
}

exe="$(find_exe)"
if [ -z "$exe" ] && [ -f "$installer" ]; then
	echo "未检测到豆包，正在用 Wine 静默安装：$installer" >&2
	# Squirrel/NSIS installers both accept /S for a silent per-user install.
	wine "$installer" /S || wine "$installer" || true
	# The installer auto-launches Doubao without the Chromium flags below; stop
	# that instance so the first launch gets the software-rendering flags too.
	wineserver -k >/dev/null 2>&1 || true
	wineserver -w >/dev/null 2>&1 || true
	exe="$(find_exe)"
fi

if [ -z "$exe" ]; then
	echo "找不到 Doubao.exe。" >&2
	echo "请把官方 Windows 安装包放到：$installer" >&2
	echo "（或设置 DOUBAO_INSTALLER 指向它。安装包需登录豆包官网获取，无法在 Nix 构建期下载。）" >&2
	exit 1
fi

# bdticket.dll's embedded LMDB opens data.mdb with a 10 MB mapsize, but Wine
# builds the section at the file's real size (8 KB right after install) and then
# rejects the 10 MB view with STATUS_INVALID_VIEW_SIZE, which surfaces as
# EACCES(5). StorageKit never signals ready, every "save private key" fails
# without any I/O, and the client's native auto check-in never runs. Growing the
# file before launch makes section and view the same size; Windows allows the
# oversized view and needs no help here.
#
# Only an existing store is grown: LMDB has to write the initial 8 KB skeleton
# itself (a pre-created 10 MB zero file is rejected as MDB_INVALID), so the very
# first launch after install still fails once and this fixes the next one.
for store in "$prefix"/drive_c/users/*/AppData/Local/Doubao/"User Data"/bdticket/BDTicketData/data.mdb; do
	[ -f "$store" ] || continue
	if [ "$(stat -c%s "$store")" -ge 10485760 ]; then
		continue
	fi
	[ -e "$store.bak" ] || cp -a "$store" "$store.bak" 2>/dev/null || true
	truncate -s 10485760 "$store" 2>/dev/null || true
done

cd "$(dirname "$exe")"

# Chromium under Wine renders a blank white window with default GPU
# compositing; software rendering and low-memory flags are the verified
# combination for this client.
flags=(
	--disable-gpu
	--disable-gpu-compositing
	--enable-low-end-device-mode
	--js-flags=--max-old-space-size=768
	--renderer-process-limit=4
	--disk-cache-size=268435456
)

# Wine reports 96 DPI, so on a HiDPI X11 session Chromium would render at
# device-scale-factor=1 and use tiny text. Xft.dpi carries the desktop scale.
dpi=""
while read -r key value _; do
	if [ "$key" = "Xft.dpi:" ]; then
		dpi="${value%%.*}"
		break
	fi
done <<<"$(xrdb -query 2>/dev/null || true)"
if [[ "$dpi" =~ ^[0-9]+$ ]] && [ "$dpi" -gt 96 ]; then
	pct=$((dpi * 100 / 96))
	if [ $((pct % 100)) -eq 0 ]; then
		scale=$((pct / 100))
	else
		scale="$(printf '%d.%02d' $((pct / 100)) $((pct % 100)))"
	fi
	flags+=("--force-device-scale-factor=$scale")
fi

exec wine "$exe" "${flags[@]}" "$@"
