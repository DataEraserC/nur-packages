#!/usr/bin/env bash
# Launcher that keeps the shared `--type=service` backend out of the caller's
# process tree for ACP sessions.
#
# Without this launcher the first `doubao acp serve` of a multi-instance
# instance (or of the global account) spawns the shared backend as its child.
# If the ACP client later kills the connection's whole process tree, or the
# owner exits abnormally, the backend dies and every other `acp serve` attached
# to the same state directory disconnects mid-turn. Starting the backend
# detached first keeps it alive while any `acp serve` client is still
# attached; the backend exits on its own when the last client leaves.
#
# The detached backend must not inherit the ACP client's TMPDIR (codeg points
# it at a per-connection scratch directory that is removed when the connection
# is idle-swept). The backend publishes its Mojo endpoint inside TMPDIR, so
# reusing a client-owned directory leaves /tmp/dcli-<uid>/js-service.sock
# advertising a path that no longer exists. Give the backend a stable,
# per-state-directory TMPDIR inside the same `/tmp/dcli-<uid>` tree that is
# already isolated by multi-instance for each instance.
#
# This executable belongs to the doubao-cli package and uses that package's
# own `bin/doubao`, so it works inside multi-instance, under any other sandbox,
# and as a plain global command.
#
# Usage:
#   doubao-acp-shared [doubao args...]
#
# Examples:
#   doubao-acp-shared acp serve
#   doubao-acp-shared acp serve --model person-deepseek-v4-1-flash-261017
set -euo pipefail

doubao=@doubao@
setsid=@setsid@
mkdir=@mkdir@

if [ "${1:-}" = "--acp" ] || { [ "${1:-}" = "acp" ] && [ "${2:-}" = "serve" ]; }; then
	# Detach the shared backend: the subshell exits at once, so the service
	# process is reparented away from this connection before the ACP server
	# starts. A backend that is already running answers with exit 7 within
	# milliseconds, which is expected and discarded.
	service_tmp="/tmp/dcli-${EUID}/doubao-acp-service"
	(
		umask 077
		"$mkdir" -p "$service_tmp" 2>/dev/null || true
		export TMPDIR="$service_tmp" TMP="$service_tmp" TEMP="$service_tmp"
		"$setsid" "$doubao" --type=service </dev/null >/dev/null 2>&1 &
	)
fi

exec "$doubao" "$@"
