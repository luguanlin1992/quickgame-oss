#!/usr/bin/env bash
# 在临时仓库副本中验证命名实例独立构建和停止，不接触工作区内运行的默认实例。
set -euo pipefail
source_root=$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
temp_root=$(mktemp -d)
cleanup() { if [ -n "${runner_pid:-}" ]; then kill -TERM "$runner_pid" 2>/dev/null || true; wait "$runner_pid" 2>/dev/null || true; fi; rm -rf "$temp_root"; }
trap cleanup EXIT
mkdir -p "$temp_root/QuickGameBusiness/scripts" "$temp_root/QuickGameBusiness/instances/scene-server" "$temp_root/bin" "$temp_root/fake-bin"
cp "$source_root/scripts/start-scene-server.sh" "$source_root/scripts/stop-scene-server.sh" "$source_root/scripts/process-control.sh" "$temp_root/QuickGameBusiness/scripts/"
printf 'legacy-binary-must-remain\n' > "$temp_root/bin/scene-server"
printf 'GAME_SCENE_ROOM_ID=alpha\nGAME_SCENE_ROOM_NAME=Alpha\nGAME_SCENE_REALM_ID=1\n' > "$temp_root/QuickGameBusiness/instances/scene-server/alpha.env"
real_go=$(command -v go)
cat > "$temp_root/dummy.go" <<'GO'
package main
import (
	"os"
	"time"
)
func main() {
	if os.Getenv("GAME_SCENE_INSTANCE_CONFIG") != "" { _ = os.WriteFile(os.Getenv("INSTANCE_CONFIG_MARKER"), []byte("set"), 0600) }
	for { time.Sleep(time.Hour) }
}
GO
cat > "$temp_root/fake-bin/go" <<'GO'
#!/usr/bin/env bash
set -euo pipefail
out=
while [ "$#" -gt 0 ]; do if [ "$1" = "-o" ]; then shift; out="$1"; fi; shift; done
"$REAL_GO" build -o "$out" "$DUMMY_GO"
GO
chmod +x "$temp_root/fake-bin/go"
cat > "$temp_root/fake-bin/ps" <<'PS'
#!/usr/bin/env bash
set -euo pipefail
pid=
format=
while [ "$#" -gt 0 ]; do case "$1" in -p) shift; pid="$1";; -o) shift; format="$1";; esac; shift; done
kill -0 "$pid" 2>/dev/null || exit 1
case "$format" in lstart=*) echo "Mon Oct 20 00:00:00 2026";; command=*) echo "$EXPECTED_BINARY";; *) exit 1;; esac
PS
chmod +x "$temp_root/fake-bin/ps"
export REAL_GO="$real_go" DUMMY_GO="$temp_root/dummy.go" EXPECTED_BINARY="$temp_root/bin/scene-server-alpha" INSTANCE_CONFIG_MARKER="$temp_root/instance-config-marker" PATH="$temp_root/fake-bin:$PATH"
"$temp_root/QuickGameBusiness/scripts/start-scene-server.sh" alpha >"$temp_root/start.log" 2>&1 &
runner_pid=$!
run_dir="$temp_root/bin/.scene-server-alpha-run"
attempt=0
while [ ! -f "$run_dir/started" ] && [ "$attempt" -lt 100 ]; do sleep 0.1; attempt=$((attempt + 1)); done
if [ ! -f "$run_dir/started" ]; then cat "$temp_root/start.log" >&2; echo "命名实例未建立启动记录" >&2; exit 1; fi
[ -x "$temp_root/bin/scene-server-alpha" ] || { echo "命名实例二进制未生成" >&2; exit 1; }
[ "$(cat "$temp_root/bin/scene-server")" = "legacy-binary-must-remain" ] || { echo "命名构建覆盖默认二进制" >&2; exit 1; }
before=$(cksum "$temp_root/bin/scene-server-alpha")
if "$temp_root/QuickGameBusiness/scripts/start-scene-server.sh" alpha >"$temp_root/restart.log" 2>&1; then echo "重复启动命名实例意外成功" >&2; exit 1; fi
after=$(cksum "$temp_root/bin/scene-server-alpha")
[ "$before" = "$after" ] || { echo "重复启动覆盖了正在运行实例的二进制" >&2; exit 1; }
"$temp_root/QuickGameBusiness/scripts/stop-scene-server.sh" alpha
wait "$runner_pid" || true
runner_pid=
[ ! -d "$run_dir" ] || { echo "命名实例停止后记录目录仍存在" >&2; exit 1; }
rm -f "$INSTANCE_CONFIG_MARKER"
export GAME_SCENE_INSTANCE_CONFIG="$temp_root/should-not-leak.env" EXPECTED_BINARY="$temp_root/bin/scene-server"
"$temp_root/QuickGameBusiness/scripts/start-scene-server.sh" >"$temp_root/legacy-start.log" 2>&1 &
runner_pid=$!
legacy_run_dir="$temp_root/bin/.scene-server-run"
attempt=0
while [ ! -f "$legacy_run_dir/started" ] && [ "$attempt" -lt 100 ]; do sleep 0.1; attempt=$((attempt + 1)); done
if [ ! -f "$legacy_run_dir/started" ]; then cat "$temp_root/legacy-start.log" >&2; echo "默认实例未建立启动记录" >&2; exit 1; fi
[ ! -e "$INSTANCE_CONFIG_MARKER" ] || { echo "无参数启动继承了 GAME_SCENE_INSTANCE_CONFIG" >&2; exit 1; }
"$temp_root/QuickGameBusiness/scripts/stop-scene-server.sh"
wait "$runner_pid" || true
runner_pid=
echo "命名实例隔离与停止检查通过"
