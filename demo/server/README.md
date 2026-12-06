# 服务端启动说明

## 准备环境

- 安装 Go 1.26 或更新版本。
- 仓库内运行直接使用同一 checkout 的 Core，独立复制时按 [安装 Core 依赖](../README.md#安装-core-依赖) 设置发布版本。

## 本地启动

在 `demo/` 根目录执行以下命令。需要修改环境配置时，可先将 `server/.env.example` 复制为 `server/.env`。

```sh
make run
```

也可以在 `demo/server/` 中直接执行 `GOWORK=off go run ./cmd/server`。看到「游戏服务已启动」日志后，按日志中的监听地址连接[客户端](../client/README.md)。默认地址为 `ws://127.0.0.1:8080/ws`。按 `Ctrl+C` 停止服务。

## 独立帧同步服务

游戏服务继续用 `make run` 启动。在另一个终端从 `demo/` 运行：

```sh
make run-framesync
```

帧同步服默认在 `127.0.0.1:9697` 同时监听 TCP 和 UDP。两个入口共用房间列表、密码和输入帧。通过 `GAME_FRAME_SYNC_ADDR` 或 `-addr` 设置 WebSocket 监听地址。通过 `GAME_FRAME_SYNC_KCP_ADDR` 或 `-kcp-addr` 单独设置 KCP 监听地址，缺省时使用 WebSocket 的主机和端口。

客户端进入双人合作时向游戏服发送 `GetFrameSyncEndpoints`。配置了 `GAME_ETCD_ENDPOINTS` 时，帧同步进程把可供客户端连接的 WebSocket 和 KCP 地址注册到 etcd，游戏服每次查询当前在线实例。两边使用同一 `GAME_ETCD_NAMESPACE`，默认 `pj0/dev`，记录位于 `/<命名空间>/framesync/`。租约有效期为 15 秒，进程正常退出时主动撤销，续租失败后自动重试注册。etcd 不可用期间，合作大厅可以重试查询，已有房间继续在各自的帧同步进程里运行。

本地未配置 etcd 时，游戏服从 `.env` 或进程环境下发静态的 `GAME_FRAME_SYNC_WEBSOCKET_URL` 和 `GAME_FRAME_SYNC_KCP_URL`。开启发现时，把这两个对外地址设置在每个帧同步进程的环境中。帧同步进程从自身进程环境读取配置。

双人合作房间状态仅存内存。房间列表显示当前有空位且尚未过期的房间。房主可以选填密码，服务端在玩家入房前校验密码。两端各自从游戏服读取开战配置，确认配置版本一致并向帧同步进程发送就绪后开战。帧同步进程以每秒 20 帧广播操作，最多同步 12000 帧。等待两分钟或任一连接中断时回收房间。客户端计算怪潮、首领、技能和胜负，合作通关只显示本局结果。

WebSocket 以文本消息承载 JSON，KCP 以换行符分隔同样的 JSON 消息。KCP 客户端每 2 秒发送 `{"type":"ping"}`，服务端在 10 秒未收到消息时回收会话。客户端主动离开时发送 `{"type":"leave"}`。房间消息如下：

| 方向 | 消息 | 用途 |
| --- | --- | --- |
| 客户端 → 服务端 | `{"type":"list"}` | 用独立连接查询可加入房间。 |
| 服务端 → 客户端 | `{"type":"rooms","rooms":[{"code":"房间码","selection":"coop-v3:1001:版本摘要","requiresPassword":true}]}` | 返回房间标识、关卡信息和密码要求，随后关闭查询连接。 |
| 客户端 → 服务端 | `{"type":"create","selection":"coop-v3:1001:版本摘要","password":"可选密码"}` 或 `{"type":"join","code":"房间码","password":"房间密码"}` | 建房密码最多 24 个字符，省略或留空时允许直接加入。 |
| 服务端 → 房主 | `{"type":"waiting","code":"房间码"}` | 返回 12 位十六进制房间码。 |
| 服务端 → 双方 | `{"type":"prepare","selection":"coop-v3:1001:版本摘要"}` | 通知双方核对合作版本和开战配置。 |
| 客户端 → 服务端 | `{"type":"ready"}` | 配置校验通过后发送，双方就绪后开战。 |
| 服务端 → 双方 | `{"type":"start","slot":0,"lead":3,"code":"房间码"}` | 双方收到各自的席位和输入提前量，房间码用于生成共同的随机种子。 |
| 客户端 → 服务端 | `{"type":"input","frame":4,"input":17}` | 提交指定帧的无符号 16 位输入。每人每帧仅采纳首个输入，已广播或超出未来 8 帧窗口的输入丢弃。 |
| 服务端 → 双方 | `{"type":"frame","frame":4,"inputs":[17,0]}` | 按席位顺序发送输入；缺席补零。 |
| 服务端 → 客户端 | `{"type":"end","reason":"peer_left"}` 或 `{"type":"error","reason":"room_unavailable"}` | 通知房间终止或入房失败，随后关闭连接。密码错误时返回 `incorrect_password`。 |

### 房间日志

帧同步服用 `INFO` 记录房间创建 `room_created`、玩家加入 `player_joined`、开战 `room_started`、玩家退出 `player_left` 和房间销毁 `room_destroyed`。事件可按 `room_code` 串联，玩家事件带 `slot`（房主为 `0`，队友为 `1`）和 `transport`（`websocket` 或 `kcp`）。退出和销毁事件记录 `reason`，例如 `voluntary_leave`、`connection_closed`、`idle_timeout`、`waiting_timeout`、`prepare_timeout` 和 `service_shutdown`。建房事件用 `password_protected` 标记是否设有密码。

## 运行配置

配置优先级从高到低为命令行 `-addr`、进程环境变量、`-env-file` 指定的实例文件、工作目录中的 `.env`、代码默认值。默认 `.env` 可省略，`-env-file` 指定的文件必须存在。

| 变量 | 作用 |
| --- | --- |
| `GAME_WEBSOCKET_ADDR` | 监听地址，默认为 `127.0.0.1:8080`。 |
| `GAME_FRAME_SYNC_WEBSOCKET_URL` | 浏览器和模拟器使用的帧同步地址，本地静态模式默认为 `ws://127.0.0.1:9697/ws`。 |
| `GAME_FRAME_SYNC_KCP_URL` | iOS 和 macOS 原生包使用的帧同步地址，本地静态模式默认为 `kcp://127.0.0.1:9697`。 |
| `GAME_DATABASE_URL` | PostgreSQL 连接串。留空时，账号和角色保存在内存中，服务重启后清空。 |
| `GAME_CONFIG_DIR` | 全量 JSON 配置目录，默认 `../config/json`，相对于进程工作目录。 |
| `GAME_ETCD_ENDPOINTS`、`GAME_ETCD_NAMESPACE` | 帧同步发现使用的 etcd 地址和命名空间。地址留空时使用本地静态配置。 |

如果 8080 已被占用，可在 `demo/server/` 中执行下列命令，再把客户端地址改为 `ws://127.0.0.1:8081/ws`。

```sh
go run ./cmd/server -addr 127.0.0.1:8081
```

需要持久化时，先准备一个可连接的 PostgreSQL 数据库，再在 `server/.env` 中配置连接串。迁移账号需要建表、修改表结构和读写权限。服务启动时检查迁移版本和校验和，运行账号需要读取迁移表、读写业务表和使用玩家 ID 序列的权限。下列示例适用于未启用 TLS 的本地数据库，请替换用户名、密码和库名。

```dotenv
GAME_DATABASE_URL=postgres://user:password@127.0.0.1:5432/pj0?sslmode=disable
```

从 `server/` 执行迁移，再启动服务。

```sh
go run ./cmd/db migrate
go run ./cmd/server
```

迁移会保留旧版 `pj0_accounts` 的数据。使用实例环境文件时，为两条命令指定同一个 `-env-file`，迁移命令的参数放在 `migrate` 前。

快捷登录和密码登录沿用原有协议。启动入口通过公共 `bootstrap` 管理 WebSocket、配置快照、玩家实体和 PostgreSQL 生命周期。pj0 管理账号认证表，框架管理玩家与普通实体。迁移先执行 pj0 账号表迁移，再由框架在同一事务内执行项目实体迁移、回填旧角色和操作记录，并将历史文本玩家 ID 列转为 PostgreSQL `bigint`。Go 中的玩家 ID 使用 `int64`，现有账号沿用 realm 1 和原 `player_id` 数值。建角是同步命令，角色实体和成功响应同一事务提交。相同 `operation_id` 与请求会重放原响应，不同请求返回错误码 13。

新增或扩展玩家实体时，在 `server/models` 声明 Go struct 并为字段填写稳定 `json` 标签，然后运行 `make generate-models`。生成器创建实体注册和增量 SQL；不要改写旧版历史 SQL。`make generate` 也会运行模型生成器。

当前使用单区服、单实例会话管理和同步提交策略。内存联调保留相同的操作 ID 语义，重启后内存数据清空。

## 背包

- [道具表](../config/excel/Item.xlsx) 的 `maxStack` 控制每个格子的堆叠上限。`active` 控制是否允许发放。发放优先补满相同道具的已有堆叠，再按格号分配空格。空间不足时整笔发放失败。
- [背包基础表](../config/excel/Backpack.xlsx) 使用固定编号 `1`。默认初始容量为 20 格，初始道具是 3 张扩容券（道具 `1003`）。`rewards` 是道具编号到数量的映射，填 `{}` 时初始背包为空。
- [扩容表](../config/excel/BackpackExpansion.xlsx) 按扩容后的等级从 `1` 连续配置。默认每次增加 5 格，三档分别消耗 1、2、3 张扩容券，全部完成后共 35 格。`costs` 同样使用道具编号到数量的映射，至少包含一种道具。服务端校验道具引用、数量和整组道具所需格数，背包容量最多为 1000 格。编辑 Excel 后运行 `make generate-config`。
- 新角色和没有背包记录的旧角色查询时都会获得初始状态。首次成功修改时保存背包。此后容量与扩容等级取自存档，后续扩容使用请求固定的配置快照。调整已有扩容档位的成本时，要以旧角色的实际容量校核材料能否放下。调低堆叠上限时，已有数量保留，发放时只会补充低于新上限的堆叠。
- 服务端奖励业务可在玩家写命令中调用 `backpack.Grant(ctx, p, rewards)`，其中 `rewards` 为 `map[int32]int32`。例如 `map[int32]int32{1001: 5, 1003: 2}` 表示发放 5 瓶小型药水和 2 张扩容券。道具发放由服务端业务决定。
- 整理时按 `sortOrder` 和道具 ID 依次升序排列，同类道具按 `maxStack` 合并。超过当前堆叠上限的旧堆叠保留原数量。缺少配置的道具保留原堆叠，排在有配置的道具之后。

[背包协议](../proto/proto/backpack.proto) 已生成 Go 和 TypeScript 代码。

### 背包 GM

GM 默认关闭。在 `server/` 中运行 `go run ./cmd/server -gm` 启用本机调试。通过现有 WebSocket 登录并创建角色后，向同一连接发送 `GMExecute`（`1009001`），命令只修改该连接当前登录的角色。

| `action` | `params` 示例 | 行为 |
| --- | --- | --- |
| `backpack.addItem` | `1001 5` | 发放 5 个道具。遵循道具启用状态、堆叠上限和背包容量。 |
| `backpack.removeItem` | `1001 5` | 按格号扣除 5 个道具，清空的格子会释放。支持清理已停用或移除配置的旧道具。 |

参数依次为道具 ID 和数量，均须为正整数。空间或数量不足时整笔拒绝。请求还须提供唯一的 `operation_id`，超时重试沿用原 ID 和原参数。成功后可用 `GetBackpack` 读取最新背包。

用已登录的 Cocos `GameSocket` 调用时，从生成代码导入 `CommandGMExecute`、`GMExecuteRequestSchema` 和 `GMExecuteResponseSchema`。

```ts
const result = await socket.request(CommandGMExecute, GMExecuteRequestSchema, {
    operationId: 'backpack-gm-test-001',
    action: 'backpack.addItem',
    params: '1001 5',
}, GMExecuteResponseSchema);
```

后续模块在自己的目录实现 `RegisterGM(*gm.Registry) error`，用 `模块名.动作名` 注册处理函数，并在 `internal/app/app.go` 的 `setupGM` 中接入。注册后的动作沿用同一个登录校验、玩家同步写事务和幂等入口。

| 命令 | 模式 | 请求与响应 |
| --- | --- | --- |
| `1008001 GetBackpack` | R | 请求体为空。响应返回容量、扩容等级、已占用格子及下一档消耗。消耗由 `next_expansion.costs` 返回，类型为 `map<int32, int32>`。客户端通过 `item_names` 查询格子和消耗道具的名称。格号从 1 开始。 |
| `1008002 ExpandBackpack` | W | 发送本次的 `operation_id` 和查询时的 `expected_level`。服务端先验证等级，再检查所有材料是否足够。材料齐全时从多个堆叠扣除并扩容，返回操作后的背包状态。 |
| `1008003 MoveBackpackSlot` | W | 发送 `operation_id`、源格和目标格的格号、道具 ID、数量。空目标格只填格号。服务端校验两格内容后移动整叠或交换，格子内容已变化时返回最新背包。 |
| `1008004 OrganizeBackpack` | W | 发送 `operation_id`。服务端合并堆叠并排序，返回整理后的背包。 |
| `1008005 ChangeEquipment` | W | 发送部位、预期已穿戴的道具 ID、等级、品质和操作 ID。穿戴时还需提交源格；卸下时留空。返回最新背包和已穿戴装备。 |
| `1008006 GrowEquipment` | W | 发送操作 ID、强化或合成动作，以及目标装备所在的背包格或穿戴部位和预期装备状态。服务端校验条件并原子扣料，返回最新背包与穿戴状态。 |

登录且已建角后可调用。达到扩容上限时响应省略 `next_expansion`。超时后使用原请求重试会重放当时的响应。每次新的操作使用新 ID，同一 ID 携带不同参数会收到信封错误码 13。

移动和整理立即更新玩家状态，按 1 分钟的写回间隔保存到 PostgreSQL。同一玩家随后执行同步写操作时，会一并提交待保存的布局。服务正常关闭时也会写回，进程异常退出时未写回的布局可能丢失。

数据库迁移 `004_entities.sql` 新增 `player_backpacks`，按区服和玩家 ID 保存容量、扩容等级及 JSONB 格子数据。扩容的道具扣除、容量变更及幂等响应由框架在同一事务内提交。部署到现有数据库时，在 `server/` 目录运行 `go run ./cmd/db migrate` 后重启服务。

## 主线关卡进度

客户端调用 `GetCampaignProgress` 获取角色进度和 [主线关卡表](../config/excel/CampaignStage.xlsx) 中的关卡配置。点击出发时调用 `1010003 StartCampaignBattle`，发送本次开战的 `operation_id`。服务端校验角色和关卡解锁状态，下发关卡、怪物、技能、局内成长及初始属性快照。初始属性包含角色等级、已穿戴装备和天赋。旧存档等级为 0 时按 1 级计算。

单人开战响应附带 `run_id`。每个角色保留最近一场单人战斗的凭证，到达关卡配置的首领登场时间后可结算，期限为此后 24 小时。客户端击败关底首领后，使用凭证和本次结算的 `operation_id` 调用 `ClearCampaignStage`。服务端在同一个事务中发放奖励、保存进度并核销凭证。双人开战沿用统一基础配置，响应省略 `run_id`。

首通发放 `firstClearRewards` 并解锁下一单人关。普通重打发放 `repeatClearRewards`。`workshopRewards` 每个角色每关可领一次，首次通关时领取，旧角色也可在普通重打时补领。挑战仅在首通后开放，发放两倍重打奖励。客户端升级前保存的无凭证请求仍可结算一次性奖励。

结算未收到响应时，客户端保留原凭证和 `operation_id` 重试。明确收到背包已满或结算过早的响应时，保留原凭证并用新操作 ID 重试。

怪潮、伤害、局内升级和胜负由客户端计算。局内成长随战斗结束清空。配置字段见[战斗数值表](../config/README.md#战斗数值表)。部署到 PostgreSQL 时，在 `server/` 运行 `go run ./cmd/db migrate` 应用新增开战凭证与角色天赋字段的 `008_entities.sql`，再重启服务。

穿戴会从背包取出装备；同部位替换时，旧装备放回源格；背包满时不能直接卸下。背包与穿戴记录由同一事务提交。部署到 PostgreSQL 时，在 `server/` 运行 `go run ./cmd/db migrate` 后重启服务。迁移 `007_entities.sql` 为穿戴和关卡进度增加装备成长与工坊补给记录。背包格子的成长与道具存在同一个 JSONB 字段。缺少成长记录的旧装备按普通 1 级处理。

单人开战快照的 `weapon_attack` 给出主武器弹数、散射角度、单发命中上限和伤害倍率；双人关仍用统一基础配置。装备强化等级和品质共同参与初始属性计算。
