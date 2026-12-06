#!/bin/sh
# 生成 Go protobuf fixture，运行 Godot 协议/状态用例，再由 Go 独立检查字节往返。
set -eu

TASK5_PROJECT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
TASK5_CLIENT_DIR="$(CDPATH= cd -- "$TASK5_PROJECT_DIR/.." && pwd)"
GODOT=${GODOT:-/Applications/Godot.app/Contents/MacOS/Godot}
TASK5_TMP_DIR="$(mktemp -d /tmp/godot-scene-client.XXXXXX)"
trap 'rm -rf "$TASK5_TMP_DIR"' EXIT HUP INT TERM

run_godot() {
	TASK5_LOG_FILE="$TASK5_TMP_DIR/godot.log"
	set +e
	"$GODOT" --headless --log-file "$TASK5_LOG_FILE" --path "$TASK5_PROJECT_DIR" "$@" >"$TASK5_TMP_DIR/stdout" 2>&1
	TASK5_STATUS=$?
	set -e
	cat "$TASK5_TMP_DIR/stdout"
	if [ -f "$TASK5_LOG_FILE" ]; then cat "$TASK5_LOG_FILE"; fi
	if [ "$TASK5_STATUS" -ne 0 ] || rg -q 'SCRIPT ERROR|Parse Error|Compile Error|Failed to load script' "$TASK5_TMP_DIR/stdout" "$TASK5_LOG_FILE" 2>/dev/null; then
		exit 1
	fi
}

# 干净检出没有全局 class_name 缓存，先导入工程再运行依赖这些类的脚本。
run_godot --editor --import

(
	cd "$TASK5_CLIENT_DIR"
	go run ./godot/tools/fixture
)
run_godot --script tests/protocol_test.gd
(
	cd "$TASK5_CLIENT_DIR"
	go run ./godot/tools/fixture verify
)
run_godot --script tests/state_test.gd
run_godot --script tests/map_editor_test.gd
run_godot --script tests/rooms_ui_test.gd
TASK5_TICKET_FILE="$TASK5_TMP_DIR/fixture-ticket"
(umask 077; printf '%s' 'fixture-file-ticket' > "$TASK5_TICKET_FILE"; chmod 600 "$TASK5_TICKET_FILE")
GAME_SCENE_DEMO_HOST=127.0.0.1 GAME_SCENE_DEMO_PORT=19001 GAME_TOKEN= GAME_TOKEN_FILE="$TASK5_TICKET_FILE" run_godot --script tests/environment_test.gd
TASK5_AUTH_FIXTURE="$TASK5_TMP_DIR/ticket-fixture.json"
(cd "$TASK5_CLIENT_DIR" && GAME_GODOT_TICKET_FIXTURE="$TASK5_AUTH_FIXTURE" go run ./godot/tools/fixture ticket)
GAME_GODOT_TICKET_FIXTURE="$TASK5_AUTH_FIXTURE" run_godot --script tests/ticket_test.gd
(cd "$TASK5_CLIENT_DIR" && GAME_GODOT_TICKET_FIXTURE="$TASK5_AUTH_FIXTURE" go run ./godot/tools/fixture verify-ticket)
run_godot --script tests/connection_test.gd
run_godot --quit-after 3
