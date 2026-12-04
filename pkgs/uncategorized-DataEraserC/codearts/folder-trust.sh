#!/usr/bin/env bash
# folder-trust: the agent-owned, idempotent folder-trust command.
#
# The kernel's folder-trust gate hard-exits with "Folder not trusted"
# (exit 1) when stdin is not a TTY, and the settings reader writes the
# default store (empty trustedFolders) itself on first run — so a fresh
# headless spawn can never answer the prompt. This command trusts exactly
# the directory it is run in ($PWD); it is meant to be invoked by a client
# that opens a project for the user (WebMux's declared `pretrust` argv),
# never automatically by the launcher: without a request the kernel keeps
# its own prompt or error, exactly like upstream.
#
# Run inside any per-account sandbox (multi-instance), $HOME is the
# instance's own bind-mounted state, so no host-side writer needs to know
# the store's real path. Idempotent: an already trusted directory is left
# untouched, and jq trouble leaves the original store for the kernel.
#
# Both channels share this script and the same ~/.codeartsdoer store root.
set -eu
settings="$HOME/.codeartsdoer/cli-data/settings.json"
if [ ! -f "$settings" ]; then
	mkdir -p "${settings%/*}"
	printf '{"security":{"trustedFolders":["%s"]}}\n' "$PWD" >"$settings"
	chmod 600 "$settings"
elif command -v jq >/dev/null 2>&1 && ! jq -e --arg dir "$PWD" \
	'.security.trustedFolders | index($dir)' "$settings" >/dev/null 2>&1; then
	if jq --arg dir "$PWD" \
		'.security.trustedFolders = ((.security.trustedFolders // []) + [$dir] | unique)' \
		"$settings" >"$settings.tmp" 2>/dev/null; then
		mv "$settings.tmp" "$settings"
	else
		rm -f "$settings.tmp"
	fi
fi
