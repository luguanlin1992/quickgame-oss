#!/usr/bin/env bash
set -euo pipefail

script_dir=$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
demo_dir=$(CDPATH= cd -- "$script_dir/.." && pwd)
repo_dir=$(CDPATH= cd -- "$demo_dir/.." && pwd)
source "$script_dir/process-control.sh"

# 无参数路径保持历史二进制、锁目录和默认 .env 行为。
if [ "$#" -eq 0 ]; then
  unset GAME_SCENE_INSTANCE_CONFIG
  binary="$repo_dir/bin/scene-server"
  run_dir="$repo_dir/bin/.scene-server-run"
  instance_config=
else
  if [ "$#" -ne 1 ] || ! [[ "$1" =~ ^[A-Za-z0-9_-]{1,48}$ ]]; then
    echo "用法：$0 [实例名（仅字母、数字、下划线和连字符）]" >&2
    exit 2
  fi
  instance_name="$1"
  binary="$repo_dir/bin/scene-server-$instance_name"
  run_dir="$repo_dir/bin/.scene-server-$instance_name-run"
  instance_config="$demo_dir/instances/scene-server/$instance_name.env"
  if [ ! -f "$instance_config" ]; then
    echo "实例配置不存在：$instance_config" >&2
    exit 1
  fi
  export GAME_SCENE_INSTANCE_CONFIG="$instance_config"
fi

mkdir -p "$repo_dir/bin"
if ! mkdir "$run_dir" 2>/dev/null; then
  if [ -f "$run_dir/pid" ] && [ -f "$run_dir/started" ]; then
    old_pid=$(cat "$run_dir/pid"); old_start=$(cat "$run_dir/started")
    if process_identity_matches "$old_pid" "$binary" "$old_start"; then
      echo "scene-server 已在运行，PID=$old_pid" >&2; exit 1
    fi
  fi
  echo "scene-server 启动记录已存在或不完整，未覆盖：$run_dir" >&2
  exit 1
fi
printf '%s\n' "$$" > "$run_dir/owner"
owner_started=$(ps -p "$$" -o lstart= 2>/dev/null | sed 's/^ *//;s/ *$//' || true)
if [ -z "$owner_started" ]; then rm -rf "$run_dir"; echo "无法读取启动 wrapper 时间" >&2; exit 1; fi
printf '%s\n' "$owner_started" > "$run_dir/owner-started"
child_pid=
received_signal=
cleanup() {
  if [ "$(cat "$run_dir/owner" 2>/dev/null || true)" = "$$" ] && { [ -z "$child_pid" ] || [ "$(cat "$run_dir/pid" 2>/dev/null || true)" = "$child_pid" ]; }; then rm -rf "$run_dir"; fi
}
forward_signal() { [ -z "$child_pid" ] || kill -TERM "$child_pid" 2>/dev/null || true; }
handle_signal() { received_signal=1; forward_signal; }
trap cleanup EXIT
trap handle_signal INT TERM

# 在互斥记录已建立后才编译；构建到临时文件，避免改写任何正在运行的实例映像。
tmp_binary="$binary.build.$$"
rm -f "$tmp_binary"
cd "$demo_dir"
if ! go build -o "$tmp_binary" ./cmd/scene-server; then rm -f "$tmp_binary"; exit 1; fi
if [ -n "$received_signal" ]; then rm -f "$tmp_binary"; exit 0; fi
chmod 700 "$tmp_binary"
mv -f "$tmp_binary" "$binary"
(
  exec "$binary"
) &
child_pid=$!
printf '%s\n' "$child_pid" > "$run_dir/pid"
started=$(ps -p "$child_pid" -o lstart= 2>/dev/null | sed 's/^ *//;s/ *$//' || true)
if [ -z "$started" ]; then forward_signal; wait "$child_pid" || true; echo "无法读取服务进程启动时间" >&2; exit 1; fi
printf '%s\n' "$started" > "$run_dir/started"
while :; do
  if wait "$child_pid"; then exit_code=0; else exit_code=$?; fi
  if ! process_identity_matches "$child_pid" "$binary" "$started"; then break; fi
done
exit "$exit_code"
