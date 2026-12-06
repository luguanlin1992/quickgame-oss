# 共享场景与 Godot 客户端指南

本指南介绍旧单场景模式与多房间模式。多房间模式在一台本机上启动两个独立 scene-server、一个 demo 服务和两个 Godot 客户端；demo 通过 etcd 发现房间，客户端仅向 demo 请求列表和入场，永远不连接 etcd。需要跨 demo 在线推送时，可再启动两个 demo 并共享数据库、etcd 和推送命名空间。服务端地址应限制为受信任的内网或回环网络。

共享场景不保存坐标到数据库。scene-server 重启后，当前玩家需要重新进入场景；客户端用新的 `instance_id` 识别重启后的场景。

scene-server 与 Demo 共用 `GAME_PPROF` 布尔开关。开启时，每个 scene-server 实例都必须设置独立的 `GAME_SCENE_PPROF_ADDR`，值为 loopback IP 与有效端口；关闭时不会启动 pprof HTTP 服务。无参数默认实例从公共 `.env` 读取该地址。多房间模板分别使用 6061、6062 端口，通用 `room.env.example` 使用 6060。更新模板不会修改已经存在且未提交的 `instances/scene-server/room-*.env`，开启 pprof 前需手动为每个实例补充不同的地址。可使用 `go tool pprof 'http://127.0.0.1:6061/debug/pprof/profile?seconds=5'`、`go tool pprof 'http://127.0.0.1:6061/debug/pprof/heap'` 和 `curl -o scene-trace.out 'http://127.0.0.1:6061/debug/pprof/trace?seconds=5'` 采集数据，再用 `go tool trace scene-trace.out` 查看跟踪。

## 依赖与配置

- Go 1.26 或更新版本。
- PostgreSQL 与 etcd，地址可从运行 demo 的本机访问。
- Godot 4.6.3。默认路径为 `/Applications/Godot.app/Contents/MacOS/Godot`，也可通过 `GODOT` 指定。
- `make build` 生成服务端、数据库和签票工具。

在 `QuickGameBusiness` 中准备 `.env`，文件权限设为 `0600`。多房间模式至少配置 `GAME_AUTH_KEY`、`GAME_DATABASE_URL`、`GAME_ETCD_ENDPOINTS`、`GAME_ETCD_NAMESPACE`、`GAME_PUSH_RPC_KEY`，并设置 `GAME_SCENE_DISCOVERY=true`、至少 32 字节的独立 `GAME_SCENE_RPC_KEY`（与 `GAME_AUTH_KEY` 不同）；旧单实例模式还需配置 `GAME_SCENE_ADDR`。公共 `.env` 中的 `GAME_SCENE_RPC_KEY` 由 demo 与所有动态 scene-server 共用。`GAME_AUTH_KEY`、推送 RPC 密钥和场景 RPC 密钥都应为独立的高熵密钥，彼此不能复用。完整模板见 [QuickGameBusiness/.env.example](../../QuickGameBusiness/.env.example)。

炸弹混战战绩使用 PostgreSQL 保存；排行榜 Redis 仅作可丢弃缓存。按本机 Redis 修改 `.env` 中的 `GAME_LEADERBOARD_REDIS_URL`（例如 `redis://127.0.0.1:6379/0`）和独立的 `GAME_LEADERBOARD_NAMESPACE`（默认 `game:dev`）。不配置 Redis URL 时排行榜仍从 PostgreSQL 查询。启动前需应用 `db migrate`，规则默认引信 3 秒、每人最多 4 枚炸弹、每弹 10 点伤害、初始血量 100。

```sh
make build
cd QuickGameBusiness
chmod 600 .env
../bin/db migrate
```

不要把生产或个人 `.env` 提交到仓库。运行两个 demo 时用进程环境变量分别覆盖监听地址；环境变量优先于 `.env`。数据库和 etcd 配置保持一致。demo 示例有独立的历史 PostgreSQL schema，`player_id` 仍按正十进制文本保存；服务端使用有符号 `int64` PlayerID，并将有效正 ID 格式化为十进制文本。

## Godot 地图编辑器与房间地图

Godot 工程已启用“地图编辑器”插件。打开 `client/godot` 项目后，可在编辑器右侧停靠栏使用地图面板；若面板未出现，在“项目 → 项目设置 → 插件”中启用“地图编辑器”。面板可新建 1–512 格宽高的地图，选择空地、硬障碍、软障碍或橡皮擦，点击或拖动画格，并通过“打开 JSON”“保存 JSON”读写地图。地图编辑只生成服务端可加载的 JSON，不会在运行时热更新房间。

地图文件为 UTF-8 JSON，字段固定为 `version`、`width`、`height`、`tile_size`、`tiles`。当前版本为 `1`，格子尺寸固定为 `64` 像素；`tiles` 按 y 从上到下、每行按 x 从左到右排列，`0` 表示空地、`1` 表示不可破坏障碍、`2` 表示可破坏障碍。宽、高分别不得超过 512。场景服务启动时会校验地图，并要求空地格至少达到该房间的 `GAME_SCENE_MAX_PLAYERS`，以便每名成员获得独立出生格；不足时服务启动失败。示例地图及格子格式见 [maps/README.md](../../QuickGameBusiness/maps/README.md)。

地图路径通过每个 scene-server 实例自己的 `GAME_SCENE_MAP_FILE` 设置，相对 `QuickGameBusiness` 进程工作目录解析。例如 `maps/room-1.json` 指向 `QuickGameBusiness/maps/room-1.json`。房间 1 和房间 2 的模板分别指向不同地图，地图尺寸、障碍与局内可变状态相互独立。修改地图后需重启对应 scene-server 才会加载新文件。

炸弹的 `BlastRange` 是策划配置的每个方向最大格数，允许值为 `1–32`，默认值为 `3`；它不是客户端显示宽度。爆炸遇到硬障碍会停止，遇到软障碍会摧毁该格并停止本次传播。客户端使用服务端发送的局部 AOI 区块绘制地形与实体，视图随玩家移动；房间静止时不会生成场景补丁或空闲推送。若推送丢失导致流序号 `base_seq` 断档、区块修订非法或回退，或连续两次心跳确认客户端落后，客户端会请求完整局部快照重新同步。区块修订号允许向前跳号，服务端会对跨越多个修订的变化发送完整区块。

## 本机端口

| 服务 | 客户端 A / demo 1 | 客户端 B / demo 2 | 用途 |
|---|---:|---:|---|
| scene-server | `127.0.0.1:9021` | `127.0.0.1:9022` | demo 到各房间的认证 gRPC |
| demo 游戏 TCP | `127.0.0.1:9100` | `127.0.0.1:9200` | Godot 客户端连接 |
| demo 管理 HTTP | `127.0.0.1:9101` | `127.0.0.1:9201` | `/healthz`、`/readyz`、`/debug/stats` |
| 推送 RPC | `127.0.0.1:9102` | `127.0.0.1:9202` | 同机 demo 节点间推送 |

如端口已占用，可换成其他空闲回环端口，并同步修改推送 advertise 地址及客户端连接端口。

## 启动多房间服务

先在 `QuickGameBusiness` 准备公共 `.env`：设置数据库、etcd 和推送配置；仅 demo 设置 `GAME_SCENE_DISCOVERY=true`。生成一个至少 32 字节的 `GAME_SCENE_RPC_KEY`，由 demo 与所有房间共同使用，并确保它不同于认证密钥。然后复制房间模板：

```sh
mkdir -p instances/scene-server
cp instances/scene-server/room-1.env.example instances/scene-server/room-1.env
cp instances/scene-server/room-2.env.example instances/scene-server/room-2.env
chmod 600 instances/scene-server/room-*.env
openssl rand -hex 32 # 将结果写入公共 .env 的 GAME_SCENE_RPC_KEY
```

每个文件需配置唯一 `GAME_SCENE_ROOM_ID`、展示名 `GAME_SCENE_ROOM_NAME`、区服 `GAME_SCENE_REALM_ID` 和 `GAME_SCENE_ADDR`。地图通过各自模板中的 `GAME_SCENE_MAP_FILE` 独立配置；示例指向 `maps/room-1.json` 与 `maps/room-2.json`。模板将 `GAME_SCENE_DISCOVERY=false` 固定为房间进程配置；只有 demo 启用发现。房间与 demo 通过共享 `GAME_SCENE_RPC_KEY` 认证，实例文件不覆盖该键，并从公共 `.env` 继承 etcd endpoints、namespace 和认证。配置文件及密钥不要提交。

在终端一启动房间 1：

```sh
./scripts/start-scene-server.sh room-1
```

在终端二启动房间 2：

```sh
./scripts/start-scene-server.sh room-2
```

启动脚本以前台方式运行，按名称读取 `instances/scene-server/<名称>.env`，并为每个实例使用独立二进制和 PID 记录。重复启动不会覆盖运行实例。停止时分别运行 `./scripts/stop-scene-server.sh room-1` 和 `./scripts/stop-scene-server.sh room-2`；无参 `./scripts/stop-scene-server.sh` 只停止旧模式的默认实例。

demo 从公共 `.env` 读取 `GAME_SCENE_DISCOVERY=true`，并使用与房间相同的 `GAME_ETCD_ENDPOINTS` 和 `GAME_ETCD_NAMESPACE`。一个 demo 可服务多个房间；下方使用两个 demo 演示跨节点推送，单 demo 模式可跳过第二个 demo 与第二组客户端。需要演示跨 demo 推送时，再按 [demo 多实例说明](../../QuickGameBusiness/README.md#启动多个本机实例)配置两组不同端口。

终端三启动 demo 1：

```sh
./scripts/start-server.sh server-1
```

终端四启动 demo 2：

```sh
./scripts/start-server.sh server-2
```

确认两个 demo 都报告就绪：

```sh
curl --fail http://127.0.0.1:9101/readyz
curl --fail http://127.0.0.1:9201/readyz
```

## 启动两个 Godot 客户端

日常本机测试不必手动签发或提取票据。在 Godot 窗口选择“本机测试登录”，填写测试玩家 ID 和区服后点击“连接”。客户端只在该模式读取 `QuickGameBusiness/.env` 中的 `GAME_AUTH_KEY`、`GAME_REALM_ID`，进程环境变量优先；区服默认值为 `1`。认证密钥只用于本机进程内签发 5 分钟票据，不显示在界面、不写日志或工程文件，也不要将它打包进客户端。测试玩家 ID 必须是 `1` 到 `9223372036854775807` 的十进制整数，区服 ID 必须是 `1` 到 `4294967295`。

例如在两个终端启动客户端：

```sh
GAME_SCENE_DEMO_HOST=127.0.0.1 GAME_SCENE_DEMO_PORT=9100 GAME_TEST_PLAYER=41001 \
  GAME_UI_WINDOW_TITLE="共享场景客户端 A" \
  /Applications/Godot.app/Contents/MacOS/Godot --path ../client/godot &
godot_a_pid=$!
GAME_SCENE_DEMO_HOST=127.0.0.1 GAME_SCENE_DEMO_PORT=9200 GAME_TEST_PLAYER=41002 \
  GAME_UI_WINDOW_TITLE="共享场景客户端 B" \
  /Applications/Godot.app/Contents/MacOS/Godot --path ../client/godot &
godot_b_pid=$!
wait
```

“手动票据”模式保留 `GAME_TOKEN`、`GAME_TOKEN_FILE` 和 demo 目录 `.env_client` 的预填兼容，按去除首尾空白后的非空 `GAME_TOKEN`、显式 `GAME_TOKEN_FILE`、`.env_client` 顺序回退。选择本机测试登录时不会采用手动票据；非空 `GAME_TOKEN` 与测试登录互斥，清除它或切回手动模式即可。Godot 项目自动定位 `res://../../QuickGameBusiness/.env`（即 `QuickGameBusiness/.env`），只提取所需密钥与区服键；导出工程没有该文件时，环境变量或手动票据仍可使用。客户端只接受 loopback 地址。`GAME_SCENE_DEMO_HOST`、`GAME_SCENE_DEMO_PORT`、`GAME_TEST_PLAYER`、`GAME_REALM_ID` 和 `GAME_UI_WINDOW_TITLE` 可用于本机预填。

## 刷新房间与换房

登录后先点“刷新房间”。列表显示 demo 当前探测到的健康房间名称和人数；选中房间后点“进入场景”。Godot 只发送房间 ID，不携带地址、密钥或 etcd 信息。空列表时不能入场，刷新失败会清除过期选项并显示错误。进入场景期间选房和刷新会锁定；点“离开场景”后可刷新并选择其他房间。房间刚好在刷新后下线时，入场会返回错误，重新刷新即可。

两个客户端选择同一房间后，人数应显示为 2，两个玩家都能在同一地图中看见。按住 WASD 或方向键移动时，两端角色位置应同步；松开按键或让窗口失焦后，角色应停止。两名玩家都进入后对局开始，按空格放弹；客户端只在权威快照表明本局仍存活参战时发送请求，最终放置与命中仍由服务端判定。在地址、票据等 `LineEdit` 或 `TextEdit` 获得输入焦点时，空格只输入文字，不会放弹。地图视图跟随玩家显示 AOI 范围内的地形和实体，并绘制服务端下发的 `BlastRange` 十字爆炸、炸弹倒计时、玩家血量和当前阶段。房间静止时没有场景推送；跨区块移动时只加载新进入的区块并移除离开的区块。客户端若发现流序号断档、区块修订非法/回退，或连续心跳落后，会重新请求局部完整快照；区块修订号向前跳号时由服务端提供完整区块。战果仅在服务端确认持久化后显示；观战者显示观战结果，不标为本局失败。3 秒展示结束后由服务端快照驱动自动重开，在场玩家无需重新入场。点击“刷新排行榜”可查看本区服胜场前十。点击“离开场景”会使玩家从两个窗口消失；关闭一个客户端窗口后，另一个窗口应在成员超时后移除离线玩家。

### 验证排行榜缓存恢复

同一对局结束并确认战绩后，先在 Godot 客户端点击“刷新排行榜”，确认玩家与胜场出现。开发 Redis 使用默认命名空间时可清除区服 1 的单个榜单键：

```sh
redis-cli DEL 'game:dev:leaderboard:1'
```

再点一次“刷新排行榜”，应从 PostgreSQL 返回相同前十并重建 Redis 键。也可暂时停止 Redis 后查询，接口会回退到 PostgreSQL；恢复 Redis 后的下次查询会重新填充缓存。若修改过命名空间或区服 ID，键格式为 `<GAME_LEADERBOARD_NAMESPACE>:leaderboard:<realm_id>`。仅在专用本机开发 Redis 上执行删除。

重启某个 scene-server 会丢弃该房间的内存位置；其他房间继续服务。demo 的下一次列表刷新会移除已失效房间，租约过期后同 ID 房间重新出现。旧成员凭据绑定旧进程 incarnation，不能进入重启后的同名房间；玩家需刷新并重新入场。

## 故障排查与关闭

- demo 的 `/readyz` 未成功：检查数据库迁移、etcd 可达性、推送 namespace 是否相同，以及推送 RPC advertise 地址是否与监听地址一致。
- 房间列表为空或刷新失败：检查 demo 的 `GAME_SCENE_DISCOVERY=true`、etcd endpoint/namespace/认证配置，以及 scene-server 的房间 ID、区服、地址和密钥；检查 demo 日志中的目录读取或 Health 探测错误。客户端只连接 demo，排查时不需要也不应让客户端连接 etcd。
- demo 无法入场：确认所选房间仍登记、房间区服与登录区服一致，demo 到该房间地址可达，并且两端 `GAME_SCENE_RPC_KEY` 相同。
- Godot 连接失败：确认客户端端口属于运行中的 demo，检查测试密钥与服务端一致、区服一致；手动票据模式下确认票据未过期。
- 同房玩家互不可见：确认双方选中相同 `room_id` 和区服，并检查 demo 的房间路由与场景服务密钥。不同房间中的玩家互不可见是预期行为。
- 重启 scene-server 后出现旧成员：等待 demo 的健康轮询恢复，再重新进入场景。进程重启会丢失场景内存状态。

关闭 Godot 窗口后，在启动客户端的终端显式等待两个进程结束：

```sh
kill "$godot_a_pid" "$godot_b_pid" 2>/dev/null || true
wait "$godot_a_pid" "$godot_b_pid" 2>/dev/null || true
```

按 `Ctrl+C` 依次停止两个 demo 和 scene-server；也可分别在另一个终端运行 `./scripts/stop-server.sh server-1`、`./scripts/stop-server.sh server-2` 停止 demo。停止命名 scene-server 时分别运行 `./scripts/stop-scene-server.sh room-1` 与 `./scripts/stop-scene-server.sh room-2`；无参只停止默认实例。停止脚本会校验 PID、二进制路径和启动时间后发送 `SIGTERM`，等待服务退出最多 10 秒，再最多等待 3 秒清理启动记录。正常停止会自动清理记录，可再次启动；若终端被强制结束而留下 `../bin/.scene-server-run` 或相应 `.scene-server-<实例名>-run`，确认服务进程已不存在后再手动删除记录目录。不要覆盖或删除项目原有 `.env`。停止全部服务后可运行 `make test-scene` 执行共享场景、双房间与战斗验收。

## 真实多进程验收

在仓库根目录运行 `make test-scene`。入口只映射 `GAME_TEST_DATABASE_URL` 与 `GAME_TEST_ETCD_ENDPOINTS`；未设置时可从 `QuickGameBusiness/.env` 安全读取对应项。测试不会打印配置值，使用随机 PostgreSQL schema、etcd namespace、端口及测试密钥，并在退出时清理 schema 与所有子进程。缺少依赖会直接失败，不会标记 Skip。

Godot 协议、状态、连接和环境预填的无窗口测试可运行：

```sh
GODOT=/Applications/Godot.app/Contents/MacOS/Godot client/godot/tests/run_headless.sh
```

`make test-scene` 会运行真实进程验收，包含两个 demo 的入场、移动、离场和故障恢复、双房间可见与隔离、停止/重启房间后的成员失效，以及战斗结算。该命令需要专用测试数据库和 etcd；入口使用 `GAME_TEST_DATABASE_URL` 与 `GAME_TEST_ETCD_ENDPOINTS`（未设置时按脚本说明从 `.env` 读取），测试使用随机 PostgreSQL schema、etcd namespace、端口和密钥，并在结束时清理。只对可丢弃的验收依赖运行。若环境禁止 loopback socket bind，测试会跳过并报告未验证。它不启动 Godot 图形客户端，也不验证正式 Redis 服务。跨进程验收在结算时观察短暂的 `SETTLING` 状态和 PostgreSQL 尚无结果；严格验证“PostgreSQL 持久化确认前不 ACK、不发布”的语义由 `internal/app/battle_test.go` 覆盖。

需要同时启动真实服务与两个可见 Godot 窗口供桌面交互验收时，运行 `GAME_TEST_SCENE_UI=1 make test-scene`。测试先执行完整多进程故障验收，然后用新的 scene-server 与健康 demo 进程启动两个不同玩家的客户端；窗口标题为“共享场景客户端 A/B”，测试玩家票据在 Godot 进程内签发。进程会等待 CUA 操作，完成后按终端输出创建 `stop-scene-ui` 文件结束并清理。UI 模式测试超时为 30 分钟。
