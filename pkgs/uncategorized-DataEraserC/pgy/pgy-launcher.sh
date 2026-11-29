#!@bash@/bin/bash
set -euo pipefail
if [ "$#" -eq 0 ]; then
  set -- --help
fi
case "$1" in
  pgyvisitor|pgyvpn_svr|pgystarnet)
    cmd="$1"
    shift
    exec "$(dirname "$(readlink -f "$0")")/$cmd" "$@"
    ;;
  -h|--help|help)
    echo "用法: pgy <命令> [参数...]"
    echo "命令:"
    echo "  pgyvisitor    PgyVisitor 客户端"
    echo "  pgyvpn_svr    PgyVPN 守护进程"
    echo "  pgystarnet    星状网络工具"
    exit 0
    ;;
  *)
    echo "pgy: 未知命令 “$1”" >&2
    echo "用法: pgy <命令> [参数...]" >&2
    echo "可用命令: pgyvisitor pgyvpn_svr pgystarnet" >&2
    exit 1
    ;;
esac
