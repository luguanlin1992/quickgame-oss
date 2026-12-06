# QuickGame Demo

本示例从 pj0 迁移，包含账号登录与建角、背包和装备、角色天赋、单人关卡及双人合作。服务端通过 `github.com/luguanlin1992/quickgame-oss/QuickGameCore/bootstrap` 接入 Core，Cocos 客户端用 WebSocket 和 Protobuf 与游戏服务通信。

```text
client/                       Cocos Creator 3.8.8 项目
server/                       Go 服务源码（生成器由共享框架提供）
  cmd/server/                 游戏服务入口
  internal/platform/config/   服务启动配置
  internal/storage/postgres/  pj0 历史账号迁移与账号认证存储
  internal/projectmigration/  公共玩家实体迁移与旧数据回填
  models/                     由 Go 实体生成的玩家资料注册
  gen/                        生成的 Go 消息和配置类型
config/
  excel/                      Excel 源表
  json/                       生成的 JSON
  excelgen                    Excel 生成工具
  excelgen.json               Excel 工具路径配置
proto/
  proto/                      Protobuf 源文件
  protocolgen                 协议生成工具
  protocolgen.json            协议工具路径配置
```

## 安装 Core 依赖

仓库内的示例通过 [server/go.mod](server/go.mod) 引用同一仓库里的 Core 源码。复制 Demo 到仓库外时，在新项目的 `server/` 中执行以下命令，使用公开的固定版本。

```sh
core=github.com/luguanlin1992/quickgame-oss/QuickGameCore
GOWORK=off go mod edit -dropreplace="$core" -require="$core@v0.1.0"
GOWORK=off go mod tidy
```

## 启动联调

分步操作见 [服务端启动说明](server/README.md)和[客户端启动说明](client/README.md)。

需要 Go 1.26 或更新版本、Node.js 22 或更新版本，以及 Cocos Creator 3.8.8。在 `demo/` 根目录执行：

```sh
(cd client && npm ci)
make run
```

在 Cocos Dashboard 导入 `demo/client`，用 Creator 3.8.8 打开 `assets/scenes/Main.scene` 后运行浏览器预览。场景默认连接 `ws://127.0.0.1:8080/ws`。修改监听端口时，按服务端启动日志同步调整场景中 `AccountPanel` 组件的连接地址。按 `Ctrl+C` 停止服务。

- **密码登录**需要用户名和密码。首次登录会创建账号，之后使用相同密码。
- **快捷登录**只需要用户名。两种登录方式各有独立的账号，同名用户的角色分开保存。
- 新账号登录后只需填写角色名字。每个账号可以创建一个角色，再次登录会直接显示已有角色。

双人合作另开终端运行 `make run-framesync`，再从营地进入「双人合作」。详细配置见[独立帧同步服务](server/README.md#独立帧同步服务)。

### 服务端运行配置

`make run` 从 `server/` 启动并自动读取该目录的 `.env`。变量示例见 [server/.env.example](server/.env.example)。配置优先级从高到低依次为命令行 `-addr`、进程环境变量、`-env-file` 指定的实例文件、当前目录 `.env`、代码默认值。默认 `.env` 可以省略，显式选择的文件必须存在。`.env` 已加入 Git 忽略，可在本机填写数据库口令。

| 变量 | 用途 |
| --- | --- |
| `GAME_WEBSOCKET_ADDR` | WebSocket 监听地址，默认为 `127.0.0.1:8080`。 |
| `GAME_DATABASE_URL` | PostgreSQL 连接串。填写后使用 PostgreSQL，首次启用或升级时先执行数据库迁移。留空时使用内存存储，服务重启后清空。 |
| `GAME_ETCD_ENDPOINTS` | 帧同步服务发现使用的 etcd，多个 HTTP 或 HTTPS 地址用逗号分隔。留空时使用本地静态地址。 |
| `GAME_ETCD_NAMESPACE` | 游戏服和帧同步服共用的 etcd 命名空间，默认 `pj0/dev`。 |

启用或升级 PostgreSQL 前，在 `server/` 下运行 `go run ./cmd/db migrate`，再启动服务。迁移会保留原 PostgreSQL 中的账号、密码哈希和角色名，并为账号分配稳定的玩家 ID。此前使用内存模式的账号需要重新登录并建角。持久化测试在测试库中创建并清理独立 schema。

```sh
cd server
PJ0_TEST_DATABASE_URL='postgres://user:password@127.0.0.1:5432/pj0_test?sslmode=disable' \
  go test ./internal/app -run TestPostgresAccountSurvivesRestart -count=1
```

服务端使用共享 `bootstrap` 装配 Cocos WebSocket、玩家路由、配置快照和实体存储。每条二进制消息继续使用四字节大端长度和 Protobuf `Envelope`，现有 Cocos 命令号、请求响应配对、`/ws` 路径和 `operation_id` 不变。pj0 保留密码与快捷账号认证；建角通过同步 `W` 命令提交角色实体与幂等响应。普通玩家实体由框架管理。

## Excel 配置生成

表格规则、目录和参数详见 [Excel 配置工具说明](config/README.md)。

将 `.xlsx` 放在 `config/excel`。入门示例为 `Item.xlsx`。完整示例为 [配置_FeatureShowcase.xlsx](config/excel/配置_FeatureShowcase.xlsx)，包含三层索引和填写说明，引用 [ShowcaseTypes.xlsx](config/excel/template/ShowcaseTypes.xlsx) 中的公共类型。工具按 `quick-game-lzxxl` 的 `FrameMain.java` 调用的转换逻辑读取首张工作表。

| 行 | 内容 |
| --- | --- |
| 1 | 字段名 |
| 2 | 字段类型 |
| 3 | 归属，根层字段留空 |
| 4 | 使用端，例如 `all`、`server`、`client` |
| 5 | 字段说明 |
| 6 起 | 配置数据，首列留空即结束 |

JSON 保留所有端的字段，按键列组织记录，支持按归属嵌套。工具省略空单元格，将数字、布尔值、数组和对象写成对应的 JSON 值。需要保留字面值为数字或布尔值的字符串时，在 Excel 单元格中加双引号。数组和对象使用标准 JSON 语法。Go 记录只包含 `all` 和 `server` 字段，沿用 JSON 的索引路径。生成的加载器兼容数字写入字符串字段、带引号的整数和布尔值。支持的字段类型包括 `int`、`long`、`bool`、`str`、`arr:T`、`data/map:K:V` 和 `excel/template` 中定义的公共结构。

```sh
make build-excelgen
./config/excelgen
./config/excelgen -mode json
./config/excelgen -mode go
./config/excelgen -mode json Item.xlsx
./config/excelgen 配置_FeatureShowcase.xlsx
```

工具默认读取可执行文件旁的 [excelgen.json](config/excelgen.json)，也接受 `-config`。输入和输出路径相对于该配置文件所在目录。

默认服务启动时通过生成的 `LoadSnapshot` 一次读取 JSON 目录下的全部服务端配置，并固定配置版本供每条命令使用。可用 `GAME_CONFIG_DIR` 指定目录；默认值 `../config/json` 相对于服务进程工作目录。逐表 `LoadItem` 等加载器继续保留，供旧调用代码使用。

## 协议生成

依赖安装、路径配置和新增协议流程详见 [协议工具说明](proto/README.md)。

协议配置固定 `libprotoc 36.2` 和 `protoc-gen-go v1.36.6`，可在 [protocolgen.json](proto/protocolgen.json) 中调整工具路径和版本。安装 Cocos 项目的 npm 依赖后即可使用 `protoc-gen-es`；该插件版本由 npm lockfile 固定。

```sh
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.6
export PATH="$(go env GOPATH)/bin:$PATH"
make build-protocolgen
./proto/protocolgen
./proto/protocolgen -check
```

业务 `.proto` 文件的请求和响应须在同一文件，使用 `FooRequest`、`FooResponse` 命名，并分别写 `协议号_N/R/W_说明` 注释。每个文件对应一个四位模块号，后三位是模块内编号。工具生成 Go 和 TypeScript 消息、命令常量及 Go 路由注册，首次生成时补充缺少的业务骨架。

工具默认读取可执行文件旁的配置文件，也接受 `-config`。项目根目录、协议源和含目录的工具路径相对于配置文件所在目录。服务端目录和客户端输出相对于项目根目录，业务和路由目录相对于服务端目录。Go 消息输出由各协议的 `go_package` 指定。

`make tools` 编译 Excel 和协议生成器。`make generate` 重新生成配置、实体迁移和协议，`make check` 运行 Go、TypeScript 测试并检查协议和模型生成产物。
