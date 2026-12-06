#!/usr/bin/env bash
set -euo pipefail

script_dir=$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
demo_dir=$(CDPATH= cd -- "$script_dir/.." && pwd)
repo_dir=$(CDPATH= cd -- "$demo_dir/.." && pwd)
binary="$repo_dir/bin/server"
source "$script_dir/process-control.sh"

instance=default
named_instance=0
if [ "$#" -gt 1 ]; then
  echo "用法：$0 [实例名]" >&2
  exit 2
elif [ "$#" -eq 1 ]; then
  instance="$1"
  named_instance=1
fi
case "$instance" in
  ''|[!a-zA-Z0-9]*|*[!a-zA-Z0-9_-]*) echo "无效实例名：${instance}（仅允许字母、数字、_、-，且须以字母或数字开头）" >&2; exit 2 ;;
esac
if [ "${#instance}" -gt 32 ]; then
  echo "实例名最长为 32 个字符" >&2
  exit 2
fi
if [ "$named_instance" -eq 1 ]; then
  binary="$repo_dir/bin/server-$instance"
  run_dir="$repo_dir/bin/.server-run-$instance"
else
  run_dir="$repo_dir/bin/.server-run"
fi

if [ ! -d "$run_dir" ]; then
  echo "server 当前未运行"
  exit 0
fi
if [ ! -f "$run_dir/pid" ] || [ ! -f "$run_dir/started" ]; then
  echo "server 启动记录不完整，未发送信号；请检查 $run_dir" >&2
  exit 1
fi
pid=$(cat "$run_dir/pid")
started=$(cat "$run_dir/started")
owner=$(cat "$run_dir/owner" 2>/dev/null || true)
owner_started=$(cat "$run_dir/owner-started" 2>/dev/null || true)
if ! process_identity_matches "$pid" "$binary" "$started"; then
  echo "server 已退出或 PID 已被其他进程使用，未发送信号"
  exit 0
fi

if ! kill -TERM "$pid" 2>/dev/null; then
  echo "无法向 server PID=$pid 发送 SIGTERM" >&2
  exit 1
fi
attempt=0
while [ "$attempt" -lt 40 ]; do
  if ! process_identity_matches "$pid" "$binary" "$started"; then
    if wait_for_run_dir_release "$run_dir" "$owner" "$owner_started"; then
      echo "server 已停止"
      exit 0
    fi
    echo "server 进程已退出，但启动记录未清理；请检查 $run_dir" >&2
    exit 1
  fi
  sleep 0.25
  attempt=$((attempt + 1))
done
echo "等待 server PID=$pid 退出超时；未发送 SIGKILL" >&2
exit 1
