# Protobuf 协议生成工具

`protocolgen` 由 `github.com/luguanlin1992/quickgame-oss/QuickGameCore` 模块提供，从 [proto/](proto/) 读取 `.proto`，按游戏项目的协议编号约定生成 Go 消息、命令常量和路由，以及 Cocos 使用的 TypeScript 消息和命令常量。

## 安装依赖并生成

需要 `protoc`、Go 1.26 或更新版本、Node.js 22 或更新版本。安装 `protoc` 后，在本目录执行以下命令。

```sh
(cd ../client && npm ci)                     # 安装 protoc-gen-es 和客户端运行时依赖
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.6
export PATH="$(go env GOPATH)/bin:$PATH"
make -C .. build-protocolgen
./protocolgen                                # 生成全部协议
./protocolgen -check                         # 只读检查产物是否缺失或过期
./protocolgen -config ./protocolgen.json      # 显式指定路径配置
```

## 路径配置

默认读取可执行文件旁的 [protocolgen.json](protocolgen.json)。各路径的相对基准如下。

| 字段 | 当前值 | 相对基准或用途 |
| --- | --- | --- |
| `project_root` | `..` | 配置文件所在目录 |
| `proto_root` | `proto` | 配置文件所在目录。协议源目录必须在项目内 |
| `server_dir` | `server` | 项目根目录。该目录必须包含 `go.mod` |
| `client_dir` | `client/assets/scripts/generated` | 项目根目录。TypeScript 输出目录 |
| `business_dir`、`routes_dir` | `internal/game` | 服务端目录。业务骨架和路由注册输出目录 |
| `module` | `pj0.local/server` | Go 模块名，与 `server/go.mod` 一致 |
| `routes_package` | `game` | 汇总路由所在的 Go 包名 |
| `state_import`、`state_type` | `pj0.local/server/internal/game/state`、`Player` | Go 业务处理函数使用的状态类型 |
| `protoc`、`protoc_gen_go` | `protoc`、`protoc-gen-go` | 仅填命令名时查 `PATH`。相对工具路径以配置文件所在目录为基准 |
| `protoc_gen_es` | `../client/node_modules/.bin/protoc-gen-es` | 同上，默认使用 Cocos 项目的 npm 依赖；`client_dir` 与此项可一起省略以仅生成 Go |
| `protoc_version`、`protoc_gen_go_version` | `libprotoc 36.2`、`protoc-gen-go v1.36.6` | 显式固定本项目生成工具版本 |
| `manifest` | `proto/.protocolgen-manifest.json` | 相对项目根目录；记录 Go 与 TypeScript 生成文件的归属和哈希 |
| `exclude` | `["envelope.proto"]` | 相对协议源目录。仅跳过业务路由扫描，仍生成消息代码 |

## 添加业务协议

1. 在 `proto/` 下添加业务 `.proto` 文件，参考现有心跳协议。`go_package` 的导入路径须位于本项目模块的 `gen/` 下。[心跳示例](proto/ping.proto)
2. 将顶层 `FooRequest` 和 `FooResponse` 放在同一文件，各写一行 `协议号_模式_说明`。同一对消息使用相同编号和模式。编号共七位，前四位是文件独占的模块号，后三位是模块内编号 `001` 到 `999`。
3. 模式 `N` 表示内存业务，`R` 表示持久化读取，`W` 表示持久化写入。`W` 请求需要一个普通单值 `string operation_id` 字段。无状态的 `N` 请求可以添加 `@stateless`。建角使用 `W`。客户端为每次建角生成独立的操作 ID，结果未确认时用相同 ID 和请求内容重试。
4. 运行 `./protocolgen`。工具会为缺失的处理函数生成业务骨架，已有处理函数会保留。实现骨架后，可从项目根目录执行 `make check`。

Go 消息和命令常量输出位置由 `go_package` 决定。Go 注册代码输出到业务目录及路由目录，TypeScript 输出到 `client_dir`。协议变更应从 `.proto` 源文件开始，再重新运行生成工具。

背包模块支持查询 `1008001`、扩容 `1008002`、移动格子 `1008003` 、一键整理 `1008004` 和穿戴/卸下装备 `1008005`。[协议定义](proto/backpack.proto) · [接入说明](../server/README.md#背包)

GM 调试入口使用写协议 `1009001`，具体动作由所属业务模块注册。[协议定义](proto/gm.proto) · [背包 GM 用法](../server/README.md#背包-gm)

主线支持查询进度 `1010001`、通关结算 `1010002` 和发起战斗 `1010003`。发起战斗和通关结算使用写协议，单人通关结算提交开战响应中的 `run_id`。[协议定义](proto/campaign.proto)
