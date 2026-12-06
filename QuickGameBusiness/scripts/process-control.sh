#!/usr/bin/env bash

# 校验 PID 当前仍对应预期二进制及记录的启动时间，降低 PID 复用误操作风险。
process_identity_matches() {
  local pid="$1" binary="$2" expected_start="$3" command_line actual_start
  case "$pid" in ''|*[!0-9]*) return 1 ;; esac
  [ -n "$expected_start" ] || return 1
  command_line=$(ps -p "$pid" -o command= 2>/dev/null) || return 1
  case "$command_line" in "$binary"|"$binary "*) ;; *) return 1 ;; esac
  actual_start=$(ps -p "$pid" -o lstart= 2>/dev/null) || return 1
  actual_start=$(printf '%s' "$actual_start" | sed 's/^ *//;s/ *$//')
  [ "$actual_start" = "$expected_start" ]
}

# 启动锁尚未写入服务 PID 时，用锁持有者 PID 与启动时间识别构建中的实例。
process_start_matches() {
  local pid="$1" expected_start="$2" actual_start
  case "$pid" in ''|*[!0-9]*) return 1 ;; esac
  [ -n "$expected_start" ] || return 1
  actual_start=$(ps -p "$pid" -o lstart= 2>/dev/null) || return 1
  actual_start=$(printf '%s' "$actual_start" | sed 's/^ *//;s/ *$//')
  [ "$actual_start" = "$expected_start" ]
}

# 服务 PID 退出后，等待启动 wrapper 清理目录；若目录已属于新启动实例则也算完成。
wait_for_run_dir_release() {
  local run_dir="$1" expected_owner="$2" expected_start="$3"
  local attempt current_owner current_start
  attempt=0
  while [ "$attempt" -lt 30 ]; do
    if [ ! -d "$run_dir" ]; then
      return 0
    fi
    current_owner=$(cat "$run_dir/owner" 2>/dev/null || true)
    current_start=$(cat "$run_dir/owner-started" 2>/dev/null || true)
    if [ -n "$current_owner" ] && { [ "$current_owner" != "$expected_owner" ] || [ "$current_start" != "$expected_start" ]; }; then
      return 0
    fi
    sleep 0.1
    attempt=$((attempt + 1))
  done
  return 1
}

