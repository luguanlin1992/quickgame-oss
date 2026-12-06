# 本地集成测试

Compose 会启动 PostgreSQL、etcd 与 Redis，并仅在本机开放端口。这里的连接串和账号只用于开发测试。内存模式的 CLI 快速体验见 [项目首页](../../README.md#本地运行)。

从仓库根目录用两个终端执行。第一个终端保持前台运行，等待依赖就绪。

```sh
docker compose -f deploy/local/compose.yaml up
```

第二个终端运行测试。

```sh
docker compose -f deploy/local/compose.yaml ps
export GAME_TEST_DATABASE_URL='postgres://quickgame:quickgame-local@127.0.0.1:15432/quickgame_test?sslmode=disable'
export GAME_TEST_ETCD_ENDPOINTS='http://127.0.0.1:12379'
export GAME_TEST_REDIS_URL='redis://127.0.0.1:16379/0'
make test-db test-scene test-commands
```

测试结束后在第一个终端按 `Ctrl+C`，再运行 `docker compose -f deploy/local/compose.yaml down --volumes` 清理这套测试容器和数据。环境也可用兼容的 `podman compose` 启动。
