#!/usr/bin/env bash
set -euo pipefail
script_dir=$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
demo_dir=$(CDPATH= cd -- "$script_dir/.." && pwd)
repo_dir=$(CDPATH= cd -- "$demo_dir/.." && pwd)
source "$script_dir/process-control.sh"
if [ "$#" -eq 0 ]; then
  binary="$repo_dir/bin/scene-server"; run_dir="$repo_dir/bin/.scene-server-run"
else
  if [ "$#" -ne 1 ] || ! [[ "$1" =~ ^[A-Za-z0-9_-]{1,48}$ ]]; then echo "用法：$0 [实例名]" >&2; exit 2; fi
  binary="$repo_dir/bin/scene-server-$1"; run_dir="$repo_dir/bin/.scene-server-$1-run"
fi
if [ ! -d "$run_dir" ]; then echo "scene-server 当前未运行"; exit 0; fi
if [ ! -f "$run_dir/pid" ] || [ ! -f "$run_dir/started" ]; then echo "scene-server 启动记录不完整，未发送信号：$run_dir" >&2; exit 1; fi
pid=$(cat "$run_dir/pid"); started=$(cat "$run_dir/started")
owner=$(cat "$run_dir/owner" 2>/dev/null || true); owner_started=$(cat "$run_dir/owner-started" 2>/dev/null || true)
if ! process_identity_matches "$pid" "$binary" "$started"; then echo "scene-server 已退出或 PID 已被其他进程使用，未发送信号"; exit 0; fi
kill -TERM "$pid"
for attempt in $(seq 1 40); do
  if ! process_identity_matches "$pid" "$binary" "$started"; then
    if wait_for_run_dir_release "$run_dir" "$owner" "$owner_started"; then echo "scene-server 已停止"; exit 0; fi
    echo "进程已退出但启动记录未清理：$run_dir" >&2; exit 1
  fi
  sleep 0.25
done
echo "等待 scene-server PID=$pid 退出超时；未发送 SIGKILL" >&2
exit 1
