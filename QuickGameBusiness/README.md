# QuickGameBusiness 游戏服务端示例

> [返回统一开发入口](../README.md)：快速开始、常用开发步骤与全部专题指南。

示例通过 `../QuickGameCore` 接入游戏框架，展示 **强类型协议、Excel 配置、玩家模型、PostgreSQL 持久化、跨实例归属和共享场景**。

## 当前能力

- TCP/TLS、WebSocket 与 KCP transport；命令行客户端当前使用 TCP，另两种监听按配置启用。
- Protobuf 长度检查、请求关联、重复 request ID 拒绝。
- HMAC 短期登录票据、区服绑定、双登录会话代次校验。
- 按玩家串行、跨玩家并行的有界运行时；队列满拒绝、取消语义、panic 隔离。
- 连接和出站队列上限、按连接限流、握手／空闲／写超时。
- 按模块 proto 注释生成强类型 handler 骨架、注册与总路由；启动时冻结路由。
- XLSX 策划配置生成、强类型查询、跨表校验、版本化快照和 SIGHUP 整包热更。
- pgx + sqlc 持久化：钱包／背包、玩家行锁、事务回滚、操作幂等与成功结果重放。
- Go 实体自动注册：普通字段独立列、复杂字段显式 JSONB、增量迁移、请求内缓存和自动事务保存。
- PostgreSQL 归属代次和租约：跨实例登录接管、旧实例写入隔离、续租及条件释放。
- 显式应用装配、启动失败回滚、健康检查、聚合状态、优雅停机。
- 服务端、离线票据工具、命令行客户端、Fyne 原生 GUI 客户端及真实 TCP 集成测试。

计数器使用内存状态。购买、资产和玩家资料使用 PostgreSQL。共享场景和跨节点推送通过独立的 gRPC 服务与业务进程交互。

## 快速运行

以下命令在 `QuickGameBusiness` 目录执行。入门构建使用 `make build-demo`，二进制位于 `../bin`。开发配置放在本目录的 `.env`，文件权限设为 `0600`。

需要 Go 1.26 或以上；普通构建不需要代码生成工具。首次构建需下载 `go.mod` 中的依赖。不配置数据库时仍可运行计数器与商品查询，持久命令返回 `STORAGE_UNAVAILABLE`。

### 1. 构建并启动服务端

在 `QuickGameBusiness` 目录执行一次构建，并准备本机开发配置：

```sh
make build-demo
if [ ! -f .env ]; then
  (umask 077; cp .env.example .env)
fi
grep -q '^GAME_AUTH_KEY=' .env || printf 'GAME_AUTH_KEY=%s\n' "$(openssl rand -hex 32)" >> .env
chmod 600 .env
```

`.env.example` 列出服务端运行参数及中文说明。复制为 `.env` 后可以按需修改或删去不需要覆盖的参数；文件未设置的项目使用 `config.Load()` 中的默认值。服务端、数据库工具、票据工具和 GUI 客户端读取 `.env`；命令行客户端只读取 `.env_client` 中的票据。系统环境变量优先于对应文件配置。`.env`、`.env_client` 和 `instances/*.env` 均已被 Git 忽略，不应提交。需要本机 PostgreSQL 时，运行 `python3 scripts/configure-podman-postgres.py` 将连接串写入 `.env`。

如需演示购买等持久业务，先配置 PostgreSQL，再初始化数据库和演示玩家：

```sh
go build -o ../bin/db ./cmd/db
../bin/db migrate
../bin/db init-player -realm 1 -player 42 -coins 1000
```

在终端一中启动服务端：

```sh
../bin/server
```

按 `Ctrl+C` 可优雅停机。也可使用 `./scripts/start-server.sh` 自动定位本目录、构建服务端并以前台运行。脚本会原样转发参数，例如 `./scripts/start-server.sh -debug`。使用脚本启动时，另一个终端可运行 `./scripts/stop-server.sh` 发送 `SIGTERM` 并等待退出。若启动终端被强制结束而留下记录，先确认服务进程已退出，再清理 `../bin/.server-run`。

### 启动多个本机实例

命名实例使用独立配置、二进制和 PID 记录。先复制端口模板；脚本不会自动创建或覆盖配置文件：

```sh
[ -f instances/server-1.env ] || cp instances/server-1.env.example instances/server-1.env
[ -f instances/server-2.env ] || cp instances/server-2.env.example instances/server-2.env
chmod 600 instances/server-1.env instances/server-2.env
```

随后在两个终端分别启动：

```sh
./scripts/start-server.sh server-1 -debug
./scripts/start-server.sh server-2
```

每个实例分别使用 `bin/server-<实例名>` 和独立的运行记录，可用 `./scripts/stop-server.sh server-1` 或 `./scripts/stop-server.sh server-2` 单独停止。每份实例文件先于公共 `.env` 加载，进程环境变量优先级最高；因此端口可各自设置，认证密钥、数据库连接和其他共享配置可继续从公共 `.env` 读取。实例名限 32 个字母、数字、下划线或连字符，且必须以字母或数字开头。启动脚本管理 `-env-file` 参数，实例文件位置固定为 `instances/<实例名>.env`；直接运行 Go 程序时可显式传 `-env-file`，所选文件必须存在。

服务端默认监听以下地址：

- TCP 游戏协议：`127.0.0.1:9000`
- HTTP 管理端点：`127.0.0.1:9001`

也可以不提前构建，直接使用 Go 启动服务端：

```sh
go run ./cmd/server
```

### 2. 启动示例客户端

在终端二进入相同示例目录，签发测试玩家 `42` 在区服 `1` 的登录票据。票据有效期为 5 分钟，`ticket` 会自动将它写入 `.env_client`：

```sh
../bin/ticket -player 42 -realm 1 -ttl 5m
../bin/client -delta 7
```

客户端会依次执行登录、心跳、计数器增加、计数器查询和商品配置查询。常用参数如下：

```sh
../bin/client -addr 127.0.0.1:9000 -delta 7
```

如果只是本机测试多个玩家，可以使用测试登录，不需要逐个运行 `ticket` 或维护 `GAME_TOKEN`：

```sh
../bin/client -test-player 43 -delta 7
```

测试登录会从本地 `.env` 读取 `GAME_AUTH_KEY` 和 `GAME_REALM_ID`，在客户端进程内签发 5 分钟有效的临时票据；它不会新增服务端免认证入口，也不能与 `GAME_TOKEN` 同时使用。该模式仅适合受控的本机开发环境。

也可以启动 Fyne 原生桌面客户端：

```sh
make -C .. build-gui
../bin/gui-client
```

GUI 客户端不要求填写票据。窗口中填写服务地址、测试玩家 ID 和区服 ID；它会读取当前 `.env` 的 `GAME_AUTH_KEY`，在客户端进程内生成 5 分钟有效的测试登录票据。连接成功后，从协议下拉框选择请求，动态填写字段并点击“发送请求”；响应、服务端错误和推送会追加显示在请求记录区。非回环地址必须启用 TLS，可选填写 CA 文件。

购买命令需要服务端配置 PostgreSQL，并且必须提供唯一的 `-operation-id`：

```sh
../bin/client -buy-offer 1001 -quantity 1 -operation-id demo-buy-001
```

### 调试 GM 协议

开发调试时可用 `../bin/server -debug` 启动 GM 协议。GM 只作用于当前登录玩家，且仍在原有玩家事务、行锁和幂等边界内执行；不带 `-debug` 时请求会被拒绝。

协议号为 `1007001`，请求字段为 `action`、`params` 和 `operation_id`。当前支持：

- `action=addCoin`，`params` 填货币数量，例如 `100`。
- `action=addItem`，`params` 按空格填写物品 ID 和数量，例如 `1 2`。

同一次操作重试必须复用相同的 `operation_id`。GM 仅用于开发环境，不能将 debug 服务暴露到生产网络。

`ticket` 使用 `.env` 中的 `GAME_AUTH_KEY` 签发票据，并自动写入 `.env_client`；客户端只读取该文件，不会读取服务端密钥。若票据缺失或过期，重新运行 `ticket` 即可，无需重启服务端。修改服务端配置后需要重启服务端；`.env` 和 `.env_client` 是本机配置，已被 Git 忽略，不应提交到仓库。

### 3. 检查服务状态并停止

服务端启动后，可以在终端二检查就绪状态和运行统计：

```sh
curl --fail http://127.0.0.1:9001/readyz
curl --fail http://127.0.0.1:9001/debug/stats
```

按 `Ctrl+C` 可优雅停止服务端；也可在另一个终端运行 `./scripts/stop-server.sh`。停止脚本只向该启动脚本记录且仍匹配 `../bin/server` 与启动时间的进程发送 `SIGTERM`，等待服务退出最多 10 秒，之后最多再等 3 秒清理启动记录；超时会报告且不会强制杀进程。重复停止会提示服务未运行。异常强制结束启动终端后若留下 `../bin/.server-run`，确认对应进程已不存在后再手动删除该记录目录。客户端每次启动都会新建连接；同一玩家再次运行客户端可以读到进程内保留的计数器状态，但新连接会使旧连接的后续玩家命令失效。

`GAME_AUTH_KEY` 保存在本机 `.env` 中。若重新生成密钥，需要重启服务端并重新签发票据。生产环境应通过受控密钥系统提供密钥，不能把票据工具开放为公共免认证 API。票据在过期前可重放登录，P0 暂未实现单次票据消费或撤销机制。

## 共享场景与 Godot 客户端

本地可用一个 `scene-server` 和两个 demo 进程验证同区服共享场景。三个服务需要相同的 `GAME_SCENE_ADDR` 与独立 `GAME_SCENE_RPC_KEY`；启用 demo 场景还要求 PostgreSQL、etcd 推送和同一 namespace。两个 demo 需分别配置不同的 TCP、管理 HTTP 和推送 RPC 端口。

真实多进程验收从仓库根目录运行 `make test-scene`。入口只读取或接受 `GAME_TEST_DATABASE_URL`、`GAME_TEST_ETCD_ENDPOINTS`，每次创建随机数据库 schema 与 etcd namespace；缺少依赖时直接失败。验收包括两个 demo 进程的入场、移动、离场、故障恢复，以及炸弹战斗、PostgreSQL 结算、排行榜查询、miniredis 清缓存回填与自动重开。排行榜缓存由测试内隔离的 miniredis 承接，不连接正式 Redis；该命令也不启动 Godot 图形客户端。跨进程 ACK 前的检查是短暂状态观察，严格的提交后 ACK 语义由 app 单元测试验证。依赖准备、端口表、签票、三服务及双客户端启动步骤见[共享场景与 Godot 客户端指南](../docs/client/共享场景与Godot客户端指南.md)。

Godot 客户端默认使用手动票据模式，支持通过 `GAME_TOKEN`、`GAME_TOKEN_FILE` 或 `.env_client` 预填票据，优先级依次为环境变量、显式票据文件、`.env_client`。选择“本机测试登录”后可填写玩家 ID，并由客户端从 `.env` 读取本机 `GAME_AUTH_KEY` 与 `GAME_REALM_ID`，在进程内签发 5 分钟票据；该密钥仅供本机开发，不会进入 Godot 工程或发行包。完整操作见[共享场景与 Godot 客户端指南](../docs/client/共享场景与Godot客户端指南.md)。

共享场景支持服务端权威炸弹混战。Godot 中按空格放弹（本局存活且参战时才发送），可查看血量、倒计时、阶段、已确认战果及同区服前十榜单；战后自动重开由新场景快照驱动。默认规则为 3 秒引信、每人最多 4 枚、每弹伤害 10、初始血量 100。排行榜以 PostgreSQL 为准，Redis 仅缓存；可通过 `GAME_LEADERBOARD_REDIS_URL` 与 `GAME_LEADERBOARD_NAMESPACE` 配置（命名空间默认 `game:dev`），键格式为 `<namespace>:leaderboard:<realm_id>`。清除本机专用 Redis 中对应键后重新查询，可验证 PostgreSQL 恢复与缓存回填。完整步骤见[共享场景与 Godot 客户端指南](../docs/client/共享场景与Godot客户端指南.md)。

## 客户端容量压测

启动服务端后，构建并运行压测工具：

```sh
go -C ../client build -o ../bin/loadtest ./cmd/loadtest
../bin/loadtest -clients 5000 -ramp 100 -duration 5m -scenario ping -interval 5s
../bin/loadtest -clients 5000 -ramp 100 -duration 5m -scenario counter -interval 200ms -output /tmp/loadtest.json
```

压测使用独立玩家票据，报告实际在线、登录和请求成功率、成功吞吐量、P95/P99 延迟与错误分类。默认从 `.env` 读取签票密钥；所有登录尝试结束后开始保压计时。服务端默认连接上限已设为 5000，修改配置后需重启。完整参数、指标口径与分档测试方法见 [压测使用指南](../docs/client/压测使用指南.md)。

## 配置

服务端先从 `.env` 加载配置，再由 `config.Load()` 为缺失项应用默认值；同名进程环境变量优先于 `.env`。中文参数说明和默认配置模板见[.env.example](.env.example)。密钥、数据库连接信息和 TLS 私钥应保存在未提交的 `.env` 或受控密钥系统中。命令行客户端票据由 `ticket` 写入单独的 `.env_client`；GUI 客户端直接从 `.env` 读取 `GAME_AUTH_KEY` 进行本地测试登录。

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `GAME_AUTH_KEY` | 无，必填 | 至少 32 字节，应使用高熵随机值 |
| `GAME_DATA_FILE` | 空，使用内嵌配置 | 外部配置清单路径（如 `configs/dist/_manifest.json`），兼容旧版单文件包。启动时校验，SIGHUP 可重载 |
| `GAME_DATABASE_URL` | 空 | PostgreSQL 连接串；请保存在忽略的 `.env` 或密钥系统 |
| `GAME_REALM_ID` | `1` | 正整数区服 ID |
| `GAME_TCP_ADDR` | `127.0.0.1:9000` | 字面 IP；非回环地址必须配置 TLS |
| `GAME_WEBSOCKET_ADDR` | 空，关闭 | 独立 WebSocket listener；客户端连接 `ws[s]://地址/ws`，binary message 内放一个 wire 帧；非回环地址必须配置 TLS |
| `GAME_KCP_ADDR` | 空，关闭 | 独立 KCP listener；使用 TCP wire 帧，非回环地址必须配置 TLS |
| `GAME_HTTP_ADDR` | `127.0.0.1:9001` | 管理端点，仅允许回环地址 |
| `GAME_PPROF` | `false` | 临时开启管理端 pprof；会暴露进程内部信息，确认端口仅本机可访问 |
| `GAME_TLS_CERT` / `GAME_TLS_KEY` | 空 | PEM 证书与私钥，必须成对配置 |
| `GAME_MAX_CONNECTIONS` | `5000` | 同时在线连接上限 |
| `GAME_MAX_PLAYERS` | `10000` | 玩家及回收占位总上限 |
| `GAME_PLAYER_IDLE_TIMEOUT` | `5m` | 有效连接关闭后的玩家保留期 |
| `GAME_PLAYER_SWEEP_INTERVAL` | `10s` | 单维护循环扫描间隔 |
| `GAME_DISCARD_TRANSIENT_ON_IDLE` | `false` | 显式允许回收丢弃临时状态 |
| `GAME_MAX_QUEUED` | `10000` | 全进程等待命令条数上限 |
| `GAME_MAX_QUEUED_BYTES` | `67108864` | 全进程等待载荷字节预算 |
| `GAME_DB_MAX_CONNS` | `16` | PostgreSQL 连接上限 |
| `GAME_DB_MAX_INFLIGHT` | `12` | 玩家数据库请求并发上限，必须小于连接数 |
| `GAME_MAX_FRAME_BYTES` | `262144` | Envelope 最大体积，不含 4 字节帧头 |
| `GAME_MAILBOX_SIZE` / `GAME_MAILBOX_BYTES` | `64` / `1048576` | 每玩家等待队列条数／字节预算 |
| `GAME_OUTBOUND_MESSAGES` / `GAME_OUTBOUND_BYTES` | `64` / `1048576` | 每连接出站预算，字节数含在途帧及帧头 |
| `GAME_REQUESTS_PER_SECOND` / `GAME_REQUEST_BURST` | `50` / `100` | 每连接令牌桶 |
| `GAME_HANDSHAKE_TIMEOUT` | `5s` | 连接建立后完成登录的绝对时间预算 |
| `GAME_IDLE_TIMEOUT` / `GAME_WRITE_TIMEOUT` | `60s` / `5s` | 认证后读取及发送超时 |
| `GAME_REQUEST_TIMEOUT` / `GAME_SHUTDOWN_TIMEOUT` | `3s` / `30s` | 单请求及总停机预算 |

KCP 客户端使用 `kcp.DialWithOptions(addr, nil, 0, 0)` 建立连接；配置 TLS 时再将连接交给 `tls.Client`。WebSocket 默认采用同源校验，框架装配 API 可显式提供 Origin 校验回调以支持受控开发环境。停机时框架会排空已入队响应，并为已写入 KCP 的会话保留有界发送时间；这不代表 UDP 端到端确认。KCP 客户端静默断开时，服务端会在连接空闲读超时后回收会话。
| `GAME_CLIENT_TIMEOUT` | `5s` | CLI/GUI 客户端等待单次响应的时限；断点调试时可设为 `30m` |

scene-server 与 Demo 共用 `GAME_PPROF` 开关。开启后，每个 scene-server 实例必须设置独立的 `GAME_SCENE_PPROF_ADDR`（loopback IP 与有效端口）。多房间示例 room-1 使用 `127.0.0.1:6061`、room-2 使用 `127.0.0.1:6062`；通用 `room.env.example` 使用 `127.0.0.1:6060`。通过无参数默认实例启动 scene-server 时，在公共 `.env` 设置 `GAME_SCENE_PPROF_ADDR`。已经存在且未提交的 `instances/scene-server/room-*.env` 不会随模板更新自动修改，开启 pprof 前需手动补上各自不同的地址。关闭开关时 scene-server 不启动 pprof HTTP listener。

### 临时采集 pprof

首次使用需先运行包含 `GAME_PPROF` 支持的二进制；`./scripts/start-server.sh` 会自动构建。之后修改 `.env` 中的 `GAME_PPROF` 值，只需重启服务即可生效。将其改为 `true` 并重启后验证端点：

```sh
curl http://127.0.0.1:9001/debug/pprof/
```

采集 CPU（先采 5 秒，进入交互界面后可输入 `top` 查看热点）和 heap：

```sh
go tool pprof 'http://127.0.0.1:9001/debug/pprof/profile?seconds=5'
go tool pprof 'http://127.0.0.1:9001/debug/pprof/heap'
```

采集运行跟踪：

```sh
curl -o trace.out 'http://127.0.0.1:9001/debug/pprof/trace?seconds=5'
go tool trace trace.out
```

scene-server 使用对应实例的 pprof 地址采集：

```sh
go tool pprof 'http://127.0.0.1:6061/debug/pprof/profile?seconds=5'
go tool pprof 'http://127.0.0.1:6061/debug/pprof/heap'
curl -o scene-trace.out 'http://127.0.0.1:6061/debug/pprof/trace?seconds=5'
go tool trace scene-trace.out
```

pprof 会暴露堆内容、源码路径和进程命令行。确认管理端口没有经端口转发、反向代理或 sidecar 暴露；采样结束后恢复为 `GAME_PPROF=false` 并重启服务关闭端点，无需重新构建。

TLS 客户端示例：`../bin/client -tls -addr 127.0.0.1:9000 -ca your-ca.pem -server-name game.example.com`。客户端始终验证服务端证书，没有跳过校验的开关。

## 工程结构

```text
cmd/server/                  应用启动与信号处理
../client/cmd/client/                  可运行协议示例
../client/cmd/gui-client/              Fyne 原生桌面协议调试客户端
../client/cmd/loadtest/                多客户端压测
cmd/ticket/                  受信任票据签发工具
cmd/db/                      数据库迁移和演示玩家初始化
internal/app/                示例资源装配与配置热更
internal/player/             示例状态与公共玩家服务的薄装配层
internal/game/               按状态归属组织的业务示例：内存、持久化和跨玩家效果
internal/storage/postgres/   示例 pgx/sqlc 实现及历史迁移
internal/platform/config/   服务端环境变量解析与校验
internal/platform/dotenv/   服务端工具和客户端共用的本机配置文件加载
api/client/v1/               本项目业务协议
models/、configs/            本项目 Go 实体与策划源数据
gen/                         本项目生成结果
../QuickGameCore/player/、server/ 等     公共框架包，通过 require/replace 引用
../QuickGameCore/cmd/gamegen/           公共配置生成工具
../QuickGameCore/cmd/modelgen/          公共模型生成工具
```

采用公共框架 module `github.com/luguanlin1992/quickgame-oss/QuickGameCore` 与示例 module `example.local/demo` 分离；示例通过 `require/replace` 引用公共框架，不复制基础设施。

## 开发与验证

```sh
make check
make build
go -C ../QuickGameCore test ./protocol/wire -run '^$' -fuzz FuzzRead -fuzztime 5s
```

网络测试只监听 `127.0.0.1` 的随机端口。如果执行环境禁止绑定端口，需要授予本地测试相应权限，不能将未执行的集成测试视作通过。

协议再生成需要 `protoc 35.0` 和固定的 Go 插件：

```sh
make -C .. tools
make -C .. storage-tools
make generate
```

业务开发方式与并发约束见 [开发指南](../docs/business/开发指南.md)；公共框架边界与新项目接入见 [多项目接入指南](../docs/core/多项目接入指南.md)。

协议注释驱动的自动注册、业务骨架、Excel 配置和 PostgreSQL 事务工作单元已实现。协议开发流程见[开发指南](../docs/business/开发指南.md)：在业务 proto 中写同号 N/R/W 请求响应，运行 `make generate-protocol`，随后填写业务函数。

数据库初始化、购买演示、新增持久数据与业务 handler 的步骤见 [持久化开发指南](../docs/business/持久化开发指南.md)。现阶段只需要已有 PostgreSQL，无需增加其他容器。

新增 Go 实体、玩家资料示例、两实例启动和升级要求见 [自动模型与分布式归属指南](../docs/business/自动模型与分布式归属指南.md)。数据库模式下登录会接管归属并重置临时计数器；持久资产与资料保留。

策划新增表、修改数值、热更和业务读取示例见 [策划配置开发指南](../docs/business/策划配置开发指南.md)。仅生成配置可执行 `make generate-config`，不需要 protoc。

## 生命周期与容量治理

玩家有效连接断开后默认保留 5 分钟，重连取消回收。仅无等待和在途命令的玩家可以回收；租约按玩家、节点和 epoch 条件释放，清理失败保留占位重试。每轮最多尝试 32 个候选，整轮默认最多 2 秒，因此宽限期是最早回收时刻，不是严格完成时限。

普通 `dispatch.Register` 的内存 handler 执行前会标记状态需保留，即使业务返回错误也不会自动丢弃。Ping 使用 `RegisterStateless`；Counter 默认会阻止自动回收，仍受玩家数上限约束。只有明确设置 `GAME_DISCARD_TRANSIENT_ON_IDLE=true` 才允许到期丢弃临时状态，回收后重新登录 Counter 从零开始。持久资产和资料从数据库恢复。数据库模式每次登录接管原有的临时状态重置语义保持不变。

`/debug/stats` 的 players 提供等待/在途、回收和分原因拒绝计数；lifecycle 区分在线、离线、回收中、临时状态保留和 panic 隔离；admission 提供数据库准入占用与拒绝；database 提供连接池占用、等待次数和累计获取耗时（毫秒）。database 和 config_version 现位于 `application` 下。各子快照分别采样，不代表跨组件原子快照。排队字节预算不含对象、协程栈、解码数据或执行中命令，不能当作进程总内存上限。

队列或数据库准入满时返回 Busy，客户端应退避重试；登录等待失败会关闭该会话，需重连。已经返回结果未知的持久写入，必须使用相同 operation ID 查询或重试。panic 隔离不自动恢复。
