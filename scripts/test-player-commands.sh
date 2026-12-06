#!/bin/sh
set -eu

# 测试连接由调用方显式指定；每个集成夹具仍使用随机 schema/namespace。
python3 - <<'PY'
import os
from urllib.parse import urlparse

for variable in ("GAME_TEST_DATABASE_URL", "GAME_TEST_ETCD_ENDPOINTS", "GAME_TEST_REDIS_URL"):
    if not os.environ.get(variable):
        raise SystemExit(f"缺少必需环境变量 {variable}；test-commands 不接受集成测试 Skip。")

redis_url = urlparse(os.environ["GAME_TEST_REDIS_URL"])
if redis_url.scheme not in {"redis", "rediss"} or not redis_url.hostname:
    raise SystemExit("GAME_TEST_REDIS_URL 必须是有效的 redis:// 或 rediss:// URL")

database_url = urlparse(os.environ["GAME_TEST_DATABASE_URL"])
if database_url.scheme not in {"postgres", "postgresql"} or not database_url.hostname:
    raise SystemExit("GAME_TEST_DATABASE_URL 必须是有效的 PostgreSQL URL")

endpoints = [part.strip() for part in os.environ["GAME_TEST_ETCD_ENDPOINTS"].split(",")]
if not endpoints or any(urlparse(value).scheme not in {"http", "https"} or not urlparse(value).hostname for value in endpoints):
    raise SystemExit("GAME_TEST_ETCD_ENDPOINTS 必须是逗号分隔的 http(s) URL")
PY

go -C QuickGameCore test -race -count=1 ./player/playercmd/... ./player ./player/dispatch ./player/ownership
go -C QuickGameBusiness test -race -count=1 ./internal/storage/postgres -run 'TestTryAcquireIdle|TestOwnerTakeover'
go -C QuickGameBusiness test -race -count=1 ./internal/app -run '^TestCommandsTwoNodeLikeLifecycle$'
go -C QuickGameBusiness test -count=1 -run '^TestPlayerCommandCapacityMeasurements$' ./internal/app
