# QuickGameCore

`github.com/luguanlin1992/quickgame-oss/QuickGameCore` 是游戏服务端核心库。项目可通过 Go module 引用框架，再注册自己的状态、协议和存储实现。

Core 提供可复用的运行时、框架协议、基础迁移和生成工具。具体玩法、业务协议、实体和 SQL、配置源表与生成产物由各业务项目维护。依赖方向是业务项目 → Core。Core 的依赖测试覆盖命令、内部包、生成包和测试代码。

| 目录 | 职责 |
| --- | --- |
| `bootstrap/` | 装配可运行的游戏服务 |
| `server/` | 监听、健康检查和停机，以及 `auth` 票据、`session` 会话、`transport` 网络接入 |
| `player/` | 玩家服务，以及 `actor` 串行执行、`admission` 准入、`dispatch` 路由、`ownership` 归属、`playercmd` 异步命令 |
| `gamedata/` | 策划配置的加载、校验、只读快照与整包热更新 |
| `storage/` | 玩家数据持久化，包含 `entity` 实体映射、`modeldata` 玩家模型编解码、`persistence` 存储接口与适配器 |
| `cluster/` | `discovery` 服务发现和 `notification` 跨节点通知 |
| `protocol/` | `api/framework` 通用协议源文件、`wire` 帧编解码和客户端请求关联 |
| `gen/` | 框架 Protobuf 和 gRPC 生成代码 |
| `cmd/` | Excel、配置、实体和协议生成器的命令入口 |
| `internal/` | 生成器实现和框架依赖检查 |

Go 包按所在目录导入。例如，游戏命令注册使用 `github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch`，实体操作使用 `github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity`。通用 Protobuf 仍从 `github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1` 导入。

在本目录可执行 `GOWORK=off go test ./...`。完整应用接入可参考[最小独立示例](../QuickGameBusiness/examples/minimal/README.md)。

## 在新游戏项目中调用共享生成器

在消费项目的 Go module 根目录运行以下命令。项目在 `go.mod` 引用框架后，可直接调用配置表和协议生成器，无需复制生成器源码；Excel 配置文件由项目自行定义：

```sh
go run github.com/luguanlin1992/quickgame-oss/QuickGameCore/cmd/excelgen -config config/excelgen.json
go run github.com/luguanlin1992/quickgame-oss/QuickGameCore/cmd/protocolgen -config protocolgen.json -protoc /path/to/protoc
```

`excelgen` 支持 `-mode both|json|go` 和工作簿文件名参数；`protocolgen` 支持 `-check` 只读核对产物。协议配置中可分别指定项目根、服务端、协议源和客户端目录，以及 `protoc`、`protoc-gen-go` 和可选的 `protoc-gen-es` 路径；`protoc_version` 与 `protoc_gen_go_version` 可固定前两者的版本，ES 插件版本由客户端 npm lockfile 管理。工具按配置检查输出路径和生成清单，旧式单 module 配置继续使用框架固定的 protoc 35.0 与 protoc-gen-go v1.36.6。新项目的目录示例见[最小独立示例](../QuickGameBusiness/examples/minimal/README.md)。

## 新游戏使用默认启动装配

新项目可以直接使用 `github.com/luguanlin1992/quickgame-oss/QuickGameCore/bootstrap` 装配玩家实体、配置快照、项目登录命令、PostgreSQL 与 WebSocket。项目保留自己的 Go module、Excel 文件、协议、实体、迁移和业务 handler；无需复制框架源码。仓库开发使用本地 `replace`。正式发布后，外部项目使用固定版本依赖。 [多项目接入指南](../docs/core/多项目接入指南.md#新建独立项目)

典型项目入口将生成结果和部署参数传给 `bootstrap.Open`：

```go
app, err := bootstrap.Open(ctx, bootstrap.Options[state.Player, *configdata.Snapshot]{
    Player: player.Options[state.Player]{Router: routes, NewState: newPlayer},
    EntityRegistry: registry,
    NewEntityState: newEntityBackedPlayer,
    ConfigFS: configFS,
    LoadSnapshot: configdata.LoadSnapshot,
    Login: loginRegistry,
    PublicCommands: publicCommands,
    SyncCommands: syncCommands,
    DatabaseURL: databaseURL,
    ProjectMigrations: projectmigration.Files,
    Server: server.Options{WebSocketAddr: "127.0.0.1:8080"},
})
```

上例中的实体注册、状态工厂、登录处理和命令编号由项目提供。持久化部署须先用显式迁移命令建表，`bootstrap.Open` 在启动时检查迁移版本。纯内存开发可显式设置 `DevelopmentMemory: true`。普通 `W` 默认延迟写回，扫描周期为一分钟。`SyncCommands` 由项目指定，这些命令会同步提交本次变更和该玩家先前待写回的状态。

使用 `cmd/excelgen` 生成完整 Go 配置快照后，以 `configdata.LoadSnapshot` 和项目 JSON 的 `fs.FS` 提供给入口。模型由 `cmd/modelgen` 从 Go 实体声明生成注册代码和增量 SQL。协议由 `cmd/protocolgen` 生成消息与路由。项目在 handler 中通过 `entity.Get[T](p.Entities)` 读写请求实体工作副本。WebSocket `/ws` 使用四字节大端长度帧和 Protobuf v1 Envelope。命令注册、配置、迁移和完整启动示例见[多项目接入指南](../docs/core/多项目接入指南.md)。

