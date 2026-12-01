#!/usr/bin/env bash
# Supervised launcher for LobsterAI.
#
# LobsterAI runs its dsh engine as a child of Electron. Started from a terminal
# or over waypipe, when Electron dies on Ctrl-C or a disconnect the dsh child
# can be reparented and keep running. This launcher gives the app an owner:
# run it in its own session, and on exit TERM (then KILL) the whole process
# group so the dsh engine goes with it.
#
# Crashes that bypass this path are covered on the next start by the app's own
# dshOrphanReaper, which stops dsh runtimes a previous run left behind.
#
# Escape hatches:
#   LOBSTERAI_SUPERVISE=0 lobsterai   start without the watchdog
#   lobsterai --no-supervise          same
set +e # the wrapper may pass -e; this script decides its own error handling
set -uo pipefail

real=${LOBSTERAI_REAL_BIN:?LOBSTERAI_REAL_BIN is not set}

log() { printf 'lobsterai: %s\n' "$*" >&2; }

cleanup() {
	trap - EXIT INT TERM HUP
	[[ -n ${child:-} ]] || return 0
	kill -TERM -- "-$child" 2>/dev/null || return 0
	for _ in $(seq 1 25); do
		kill -0 -- "-$child" 2>/dev/null || return 0
		sleep 0.2
	done
	kill -KILL -- "-$child" 2>/dev/null || true
}

case ${1:-} in
--no-supervise)
	shift
	exec "$real" "$@"
	;;
esac

if [[ ${LOBSTERAI_SUPERVISE:-1} == 0 ]]; then
	exec "$real" "$@"
fi

setsid "$real" "$@" </dev/null &
child=$!
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 129' HUP
wait "$child" || rc=$?
exit "${rc:-0}"
