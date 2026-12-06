# QuickGame

QuickGame 是一个 Go 多人游戏服务端框架，提供玩家运行时、网络传输、持久化，以及 Protobuf、Excel 配置和玩家模型生成工具。仓库包含可运行的游戏业务示例和 CLI、Fyne、Godot 客户端。

- **在线试玩**。在浏览器中体验 Cocos Web Demo。 [打开试玩](https://139.159.209.101:50005/)
- **本地试跑**。在仓库根目录执行 `make smoke-demo`，自动验证登录、心跳和计数器读回 `7`。需要 Go 1.26 或以上、Make 和 Python 3，使用内存存储。
- **接入自己的游戏**。从最小示例了解如何注册业务协议、玩家状态和配置表，并在独立 Go 模块中引用 Core。 [最小示例](QuickGameBusiness/examples/minimal/README.md) · [多项目接入指南](docs/core/多项目接入指南.md)

## 本地运行

需要 Go 1.26 或以上。默认使用进程内状态，可以直接体验登录、心跳和计数器。在 QuickGame 根目录构建服务端、签票工具和命令行客户端：

```sh
make build-demo
```

两个终端都从 QuickGame 根目录开始。

终端一准备开发密钥并以前台运行服务端：

```sh
cd QuickGameBusiness
if [ ! -f .env ]; then
  (umask 077; cp .env.example .env)
fi
if ! grep -q '^GAME_AUTH_KEY=' .env; then
  printf 'GAME_AUTH_KEY=%s\n' "$(openssl rand -hex 32)" >> .env
fi
../bin/server
```

终端二签发短期票据并运行客户端：

```sh
cd QuickGameBusiness
../bin/ticket -player 42 -realm 1 -ttl 5m
../bin/client -delta 7
```

服务端默认监听游戏 TCP `127.0.0.1:9000`、管理 HTTP `127.0.0.1:9001`。可访问 `http://127.0.0.1:9001/readyz` 检查就绪状态，按 `Ctrl+C` 停止服务。商店购买和玩家资产持久化需要 PostgreSQL，Godot 完整场景需要另启场景服务。详见[完整服务端示例](QuickGameBusiness/README.md)和[场景联调指南](docs/client/共享场景与Godot客户端指南.md)。

## 快速开发

以下路径均相对于 `QuickGameBusiness`；本节所有 `make` 命令在**QuickGame 根目录**执行。配置和模型单独生成不需要 protoc；修改协议或运行完整生成／检查前，先准备“构建与验证”中列出的工具。

### 1. 配置表：声明结构、填数据、生成并读取

- 在 `configs/schema/game.json` 声明表和字段，在 `configs/source/<表名>.xlsx` 填数据。
- 执行 `make generate-config`，生成强类型 Go 查询代码、逐表 JSON 和版本清单。
- handler 通过 `tables.FromContext(ctx)` 获取本次请求固定的快照，再用 `snapshot.Offers(id)` 等方法查询。
- 数值热更需要设置 `GAME_DATA_FILE` 指向外部清单 `configs/dist/_manifest.json`。发布整套配置后向服务发送 SIGHUP。修改表结构则需重新生成、编译。

demo 使用 Excel 工作簿作为配置源；独立项目仍可用 `gamegen -format csv` 兼容旧 CSV 流程。新增表、字段约束及热更步骤见[策划配置开发指南](docs/business/策划配置开发指南.md)。

### 2. 持久数据：定义 Go 实体，由框架自动保存

- 在 `QuickGameBusiness/models` 新增带 `//entity:player table=表名` 的 Go struct，字段以稳定 `json` 标签映射数据库列。
- 执行 `make generate-storage` 生成注册代码、增量迁移和 sqlc 产物，发布时通过 `db migrate` 执行迁移。
- 业务通过 `entity.Get[models.Profile](p.Entities)` 获取实体并修改字段，不写 SQL、不调用 Save。
- 框架在请求工作副本中校验并检测变化。Demo 的资料、钱包、背包和购买先提交内存，默认每 1 分钟扫描保存脏数据与幂等响应；关键命令可显式同步持久化，只读请求的修改不会保存。

普通标量是独立列，复杂字段显式使用 `db:"jsonb"`；钱包／背包现有关系表仍参与同一事务。当前支持玩家单例实体、请求工作副本与跨请求玩家缓存，字段重命名或类型变化需显式迁移设计。完整接入及旧 Profile 升级步骤见[Go 实体与分布式归属指南](docs/business/自动模型与分布式归属指南.md)。

### 3. 协议：按业务模块定义，注释携带编号与模式

- 在 `api/client/v1/<模块>.proto` 定义同名的 `XXXRequest` / `XXXResponse`。
- 两个消息上都写 `// 1000100_N_协议说明`。`N` 为普通内存操作，`R` 为持久化读取，`W` 为持久化写入；`W` 请求必须包含普通单值 `string operation_id`。
- 在QuickGame 根目录执行 `make generate-protocol`，同时生成消息、`CommandXXX` 常量、模块注册、总路由和缺失的业务函数骨架。
- 请求和响应共用编号；无返回数据也声明空 Response 并返回有效实例。编号 `1` 保留给框架登录。

`gen/` 和 `*_gen.go` 不得手工修改。业务骨架创建后归开发者维护，后续生成不覆盖已有实现。生成器从 `protocolgen.json` 获取项目路径，不需要为每条协议配置路由。

### 4. 业务逻辑：填写生成的 handler

例如 `counter.proto` 中的 `CounterResetRequest` 对应 `internal/game/counter` 包的 `CounterReset` 函数。新协议会生成 `counterreset_handler.go`；已有函数可以继续放在 `handler.go` 中。填写业务代码即可，无需再写 Register 或修改中央 Routes。

普通内存 handler 不自动回滚，应先校验再修改。玩家状态只能在 actor 内访问，不得启动 goroutine 修改它或将状态指针留给后台任务。无状态命令可在 N 请求上显式添加 `// @stateless`，由开发者保证不依赖或保留临时玩家状态。完整示例、配置和错误处理见[开发指南](docs/business/开发指南.md)。

### 5. 验证与跨节点通知

新增业务应覆盖正常、非法输入、玩家隔离场景；持久写入还应覆盖回滚和幂等重放。在根目录运行 `make check build`；真实数据库验收单独运行 `make test-db`，真实共享场景多进程验收运行 `make test-scene`。

需要向指定在线玩家推送时，后台使用 `notification.Service.Send`，handler 使用 `notification.Defer` 收集事务后通知。两节点运行和调用示例见[跨节点推送指南](docs/core/跨节点推送指南.md)。

需要验证跨 demo 共享场景或运行两个 Godot 客户端时，参阅[共享场景与 Godot 客户端指南](docs/client/共享场景与Godot客户端指南.md)。Godot 可选择本机测试登录并在进程内签发短期票据，无需手工提取票据；真实 PostgreSQL/etcd 多进程验收使用 `make test-scene`，缺少依赖时会直接失败。

需要让在线或离线玩家执行可容忍回档的内部互动命令时，先阅读[玩家内部命令开发指南](docs/core/玩家内部命令开发指南.md)。该功能默认关闭，启用需要 Redis Streams、PostgreSQL owner 和 etcd/RPC；`Accepted`、目标 `Applied` 与后续数据库保存是不同阶段。带真实测试依赖的任务验收使用 `make test-commands`。

## 仓库结构与文档

| 目录 | 内容 |
| --- | --- |
| [QuickGameCore](QuickGameCore/README.md) | 可复用的 Go 游戏服务端核心库，包含玩家运行时、会话、网络传输、持久化契约和代码生成器 |
| [QuickGameBusiness](QuickGameBusiness/README.md) | 游戏服务端示例，包含登录、计数器、商店、玩家资料、社交及共享场景 |
| [client](client/README.md) | 命令行客户端、Fyne 桌面客户端和 Godot 场景客户端 |
| [demo](demo/README.md) | 包含单人闯关与双人合作的 Cocos Web 示例，使用同仓库的 Core |

按核心库、业务服务端和客户端查阅专题指南。 [文档索引](docs/README.md)

## 构建与验证

从 QuickGame 根目录运行：

```sh
make test-demo        # 核心库、服务端示例和命令行客户端测试
make smoke-demo       # 启动临时服务并验证 CLI 读回计数器
make test-core-module # 从 HEAD 打包 Core，在仓库外验证最小示例
make build-gui  # 单独构建 Fyne 桌面客户端，需要系统桌面构建依赖
make build      # 构建全部 Go 程序，二进制输出到 bin/
make test       # 包含桌面客户端的完整 Go 测试
make vet
```

`make check` 还执行竞态测试和生成一致性检查。普通构建使用已有生成产物。重新生成或检查产物需要 protoc 35.0、protoc-gen-go v1.36.6、protoc-gen-go-grpc v1.5.1 及 sqlc v1.31.1：

```sh
make tools storage-tools
make check
```

可通过本地 Compose 启动依赖，运行 `make test-db`、`make test-scene`、`make test-commands` 验证数据库、共享场景与玩家命令。 [本地集成测试](deploy/local/README.md)

Godot 项目可运行 `client/godot/tests/run_headless.sh`，其他 Godot 安装位置由 `GODOT` 指定。

## 贡献与许可

提交变更前请查看 [贡献指南](CONTRIBUTING.md)，安全问题请按 [安全政策](SECURITY.md) 私下报告。维护者可按 [发布清单](docs/core/发布清单.md) 验证 Go 版本分发。

QuickGame 自有源码采用 [MIT 许可证](LICENSE)。第三方源码及素材的授权范围见 [第三方许可与素材](THIRD_PARTY_NOTICES.md)。
