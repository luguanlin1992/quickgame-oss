#!/usr/bin/env bash
set -euo pipefail

# 从脚本位置定位 demo，确保各实例都在相同工作目录下解析策划资源。
script_dir=$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
demo_dir=$(CDPATH= cd -- "$script_dir/.." && pwd)
repo_dir=$(CDPATH= cd -- "$demo_dir/.." && pwd)
source "$script_dir/process-control.sh"

instance=default
named_instance=0
if [ "$#" -gt 0 ]; then
  case "$1" in
    -*) ;;
    *) instance="$1"; named_instance=1; shift ;;
  esac
fi
case "$instance" in
  ''|[!a-zA-Z0-9]*|*[!a-zA-Z0-9_-]*) echo "无效实例名：${instance}（仅允许字母、数字、_、-，且须以字母或数字开头）" >&2; exit 2 ;;
esac
if [ "${#instance}" -gt 32 ]; then
  echo "实例名最长为 32 个字符" >&2
  exit 2
fi
for arg in "$@"; do
  case "$arg" in
    -env-file|--env-file|-env-file=*|--env-file=*) echo "-env-file 由启动脚本管理；命名实例请编辑 instances/$instance.env" >&2; exit 2 ;;
  esac
done

if [ "$named_instance" -eq 1 ]; then
  env_file="$demo_dir/instances/$instance.env"
  if [ ! -f "$env_file" ]; then
    echo "实例配置不存在：${env_file}（请从对应 .env.example 复制）" >&2
    exit 1
  fi
  binary="$repo_dir/bin/server-$instance"
  run_dir="$repo_dir/bin/.server-run-$instance"
else
  binary="$repo_dir/bin/server"
  run_dir="$repo_dir/bin/.server-run"
fi
build_tmp="$repo_dir/bin/.server-$instance.build.$$"

mkdir -p "$repo_dir/bin"
if ! mkdir "$run_dir" 2>/dev/null; then
  if [ ! -f "$run_dir/pid" ]; then
    if [ ! -f "$run_dir/owner" ] || [ ! -f "$run_dir/owner-started" ]; then
      echo "server 正在建立启动记录或记录不完整，未删除记录；请检查 $run_dir" >&2
      exit 1
    fi
    owner_pid=$(cat "$run_dir/owner")
    owner_start=$(cat "$run_dir/owner-started")
    if [ -z "$owner_start" ]; then
      echo "server 启动记录尚未完整写入，未删除记录；请检查 $run_dir" >&2
      exit 1
    fi
    if process_start_matches "$owner_pid" "$owner_start"; then
      echo "server 正在构建或启动，PID=$owner_pid" >&2
      exit 1
    fi
    echo "server 启动记录不完整或持有者已退出，未覆盖记录；请确认没有服务后检查 $run_dir" >&2
    exit 1
  elif [ ! -f "$run_dir/started" ]; then
    echo "server 正在登记服务进程或记录不完整，未删除记录；请检查 $run_dir" >&2
    exit 1
  else
    old_pid=$(cat "$run_dir/pid")
    old_start=$(cat "$run_dir/started")
    if process_identity_matches "$old_pid" "$binary" "$old_start"; then
      echo "server 已在运行，PID=$old_pid" >&2
      exit 1
    fi
    echo "server PID 记录已过期或身份不符，未覆盖记录；请确认没有服务后检查 $run_dir" >&2
    exit 1
  fi
  echo "server 启动记录已被其他操作占用，未覆盖记录；请稍后重试" >&2
  exit 1
fi
printf '%s\n' "$$" > "$run_dir/owner"
owner_started=$(ps -p "$$" -o lstart= 2>/dev/null | sed 's/^ *//;s/ *$//' || true)
if [ -z "$owner_started" ]; then
  rm -rf "$run_dir"
  echo "无法读取 server 启动 wrapper 的启动时间" >&2
  exit 1
fi
printf '%s\n' "$owner_started" > "$run_dir/owner-started"

child_pid=
received_signal=
cleanup() {
  rm -f "$build_tmp"
  if [ "$(cat "$run_dir/owner" 2>/dev/null || true)" = "$$" ]; then
    if [ -z "$child_pid" ] || [ "$(cat "$run_dir/pid" 2>/dev/null || true)" = "$child_pid" ]; then
      rm -rf "$run_dir"
    fi
  fi
}
forward_signal() {
  local signal="$1"
  if [ -n "$child_pid" ]; then
    kill -s "$signal" "$child_pid" 2>/dev/null || true
  fi
}
handle_signal() {
  received_signal="$1"
  if [ "$1" = INT ]; then
    # Ctrl+C 由 wrapper 捕获后转发 SIGTERM；Go 服务对两种信号都执行优雅停机。
    forward_signal TERM
  else
    forward_signal "$1"
  fi
}
trap cleanup EXIT
trap 'handle_signal INT' INT
trap 'handle_signal TERM' TERM

cd "$demo_dir"
go build -o "$build_tmp" ./cmd/server
if [ -n "$received_signal" ]; then
  exit 0
fi
mv -f "$build_tmp" "$binary"
(
  if [ "$named_instance" -eq 1 ]; then
    exec "$binary" -env-file "$env_file" "$@"
  fi
  exec "$binary" "$@"
) &
child_pid=$!
printf '%s\n' "$child_pid" > "$run_dir/pid"
started=$(ps -p "$child_pid" -o lstart= 2>/dev/null | sed 's/^ *//;s/ *$//' || true)
if [ -z "$started" ]; then
  echo "无法读取 server 进程启动时间，停止启动以保护 PID 记录" >&2
  forward_signal TERM
  wait "$child_pid" || true
  exit 1
fi
printf '%s\n' "$started" > "$run_dir/started"

while :; do
  if wait "$child_pid"; then
    exit_code=0
  else
    exit_code=$?
  fi
  if ! process_identity_matches "$child_pid" "$binary" "$started"; then
    break
  fi
done
exit "$exit_code"
