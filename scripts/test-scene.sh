#!/bin/sh
set -eu

repo_root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)

exec python3 - "$repo_root" <<'PY'
import os
import pathlib
import sys

root = pathlib.Path(sys.argv[1])
values = {}
env_file = root / "QuickGameBusiness" / ".env"
if env_file.exists():
    for raw_line in env_file.read_text(encoding="utf-8").splitlines():
        line = raw_line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, value = line.split("=", 1)
        key, value = key.strip(), value.strip()
        if len(value) >= 2 and value[0] == value[-1] and value[0] in "\"'":
            value = value[1:-1]
        if key in {"GAME_DATABASE_URL", "GAME_ETCD_ENDPOINTS"}:
            values[key] = value

for source, target in (
    ("GAME_TEST_DATABASE_URL", "GAME_TEST_DATABASE_URL"),
    ("GAME_TEST_ETCD_ENDPOINTS", "GAME_TEST_ETCD_ENDPOINTS"),
):
    if source in os.environ:
        values[target] = os.environ[source]
for source, target in (
    ("GAME_DATABASE_URL", "GAME_TEST_DATABASE_URL"),
    ("GAME_ETCD_ENDPOINTS", "GAME_TEST_ETCD_ENDPOINTS"),
):
    if target not in values and source in values:
        values[target] = values[source]

missing = [name for name in ("GAME_TEST_DATABASE_URL", "GAME_TEST_ETCD_ENDPOINTS") if not values.get(name, "").strip()]
if missing:
    print("make test-scene 需要 GAME_TEST_DATABASE_URL 和 GAME_TEST_ETCD_ENDPOINTS（可由 QuickGameBusiness/.env 提供）。")
    raise SystemExit(2)

environment = os.environ.copy()
environment.update(values)
command = ["go", "-C", str(root / "QuickGameBusiness"), "test", "-v", "-tags=sceneacceptance", "-count=1"]
if environment.get("GAME_TEST_SCENE_UI") == "1":
    # 可见验收会暂停等待人工 CUA 操作，给桌面交互留出时间。
    command.extend(["-timeout=30m"])
command.append("./internal/sceneacceptance")
os.execvpe("go", command, environment)
PY
