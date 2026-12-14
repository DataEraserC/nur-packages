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
	app="$(find "$prefix/drive_c" -ipath '*/Application/Doubao.exe' -type f 2>/dev/null | head -n1 || true)"
	if [ -n "$app" ]; then
		printf '%s\n' "$app"
	else
		find "$prefix/drive_c" -iname 'Doubao.exe' -type f 2>/dev/null | head -n1 || true
	fi
}

exe="$(find_exe)"
if [ -z "$exe" ] && [ -f "$installer" ]; then
	echo "未检测到豆包，正在用 Wine 静默安装：$installer" >&2
	# Squirrel/NSIS installers both accept /S for a silent per-user install.
	wine "$installer" /S || wine "$installer" || true
	exe="$(find_exe)"
fi

if [ -z "$exe" ]; then
	echo "找不到 Doubao.exe。" >&2
	echo "请把官方 Windows 安装包放到：$installer" >&2
	echo "（或设置 DOUBAO_INSTALLER 指向它。安装包需登录豆包官网获取，无法在 Nix 构建期下载。）" >&2
	exit 1
fi

exec wine "$exe" "$@"
