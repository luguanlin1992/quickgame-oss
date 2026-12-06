# 策划配置表全特性示例

示例用关卡和奖励演示 `excelgen` 的工作簿语法，用商品和道具演示 `gamegen` 的 schema 约束。以下命令从本目录执行，即仓库根目录下的 `QuickGameBusiness/examples/config-tables`。生成产物写入本目录的 `.generated/`。

## excelgen

打开[关卡表](excelgen/source/关卡_Stages.xlsx)、[奖励结构模板](excelgen/source/template/Rewards.xlsx)和[客户端界面表](excelgen/source/界面_ClientMenu.xlsx)。数据工作簿的首张工作表前五行依次为字段名、类型、归属、使用端和说明，从第六行填写数据。模板放在 `source/template/`，每行先写模板名，之后每格填写 `类型:字段名:说明`。

### 三级索引的填表与查询

关卡表最左侧 A、B、C 三列依次是关卡 `id`、难度 `difficulty`、玩法 `variant`。第 3 行的 A3 留空，表示 `id` 是根索引。B3 填 `id`，C3 填 `difficulty`，生成器据此建立 `id → difficulty → variant` 的索引路径。D3、E3 填 `difficulty`，因此启用状态和活动次数都属于同层的玩法记录。

| Excel 行 | 关卡 `id` | 难度 `difficulty` | 玩法 `variant` | 是否启用 | 同一活动的次数上限 |
| --- | --- | --- | --- | --- | --- |
| 6 | 101 | 1 | `normal` | 是 | 2 |
| 7 | 101 | 1 | `challenge` | 否 |  |
| 8 | 101 | 2 | `normal` | 是 | 4 |
| 9 | 102 | 1 | `normal` | 是 | 6 |

同名的 `normal` 可以出现在不同难度和不同关卡下。修改查询的难度或关卡参数，会读到对应的次数上限。

```sh
go run github.com/luguanlin1992/quickgame-oss/QuickGameCore/cmd/excelgen -config excelgen/excelgen.json
go test ./.generated/excelgen/tables
```

生成的 `.generated/excelgen/data/Stages.json` 依次按关卡、难度和玩法嵌套。用 `LoadStages(dir)` 可读取按关卡编号组织的整张表，用 `LookupStages` 可直接查询完整路径。

```go
snapshot, err := tables.LoadSnapshot(os.DirFS(".generated/excelgen/data"))
if err != nil {
    return err
}
const eventID = 9007199254740993

normal, _ := snapshot.LookupStages(101, 1, "normal")
hard, _ := snapshot.LookupStages(101, 2, "normal")
cave, _ := snapshot.LookupStages(102, 1, "normal")
fmt.Println(normal.Limits[eventID], hard.Limits[eventID], cave.Limits[eventID]) // 2 4 6

challenge, found := snapshot.LookupStages(101, 1, "challenge")
fmt.Println(found, challenge.Enabled) // true false

_, found = snapshot.LookupStages(102, 2, "normal")
fmt.Println(found) // false
```

快照查询返回数据副本。修改 `normal.Limits[eventID]` 后，用原路径再次查询仍会得到 `2`。

### 其他工作簿特性

| 特性 | 工作簿中的例子 |
| --- | --- |
| 四种基本类型 | `id` 是 `int`，`serial` 是 `long`，`name` 是 `str`，`enabled` 是 `bool` |
| 大整数 | `关卡_Stages.xlsx` 的 H6 用文本录入 `9223372036854775807`，Go 中读为原值 |
| 结构模板 | J6 用 JSON 对象填入 `Reward`，模板定义道具编号、数量和绑定状态 |
| 数组 | I6 的 `arr:str` 是标签列表，M6 的 `arr:Reward` 是通关奖励列表 |
| 映射 | K6 的 `map:int:Reward` 按道具编号索引，L6 的 `map:str:int` 按道具代码索引，E6 的 `data/map:long:int` 按活动编号索引 |
| 使用端 | `all` 和 `server` 字段进入服务端 Go 类型。G 列的 `clientLabel` 保留在 JSON 中。B 列的 `difficulty` 也标为 `client`，服务端仍可用它作索引 |
| 纯客户端表 | `界面_ClientMenu.xlsx` 只生成 `ClientMenu.json` |
| 空值 | 第 7 行只填索引和玩法字段，沿用同一关卡和难度已填写的字段。E7 写 `{}`，M8 写 `[]`，J9 的入场奖励留空 |

整目录生成默认使用 `-mode both`。需要单独生成时可传 `-mode json` 或 `-mode go`。在命令末尾指定 `关卡_Stages.xlsx` 可以单独更新该表的产物。修改表结构后请重新运行整目录生成，以刷新快照。

## gamegen

打开[道具表](gamegen/source/Items.xlsx)、[商品表](gamegen/source/Offers.xlsx)和[表结构](gamegen/schema.json)。前五行沿用相同的排版，字段名和类型按 schema 顺序填写。第 3 至 5 行供策划阅读，实际结构和约束由 schema 定义。

| 特性 | 工作簿和 schema 中的例子 |
| --- | --- |
| 唯一主键 | `Items.ID` 和 `Offers.ID` 都声明为 `int64` 主键，并设置 `min: 1` |
| 跨表引用 | `Offers.ItemID` 引用 `Items.ID`，两个表通过 `1` 和 `9223372036854775807` 关联 |
| 包含边界的范围 | `Offers.Price` 设置 `min: 0`、`max: 100`，两条数据正好取上下界 |
| 必填和可空文本 | `Items.Name` 声明 `required: true`。`Items.Note` 的 C6 留空，C8 保留文本两端的空格 |
| 布尔值 | `Offers.Enabled` 演示 `true` 和 `false` |
| 空行和精确整数 | `Items.xlsx` 第 7 行全空，导入时会跳过。第 8 行以文本录入 19 位 ID |
| CSV 兼容 | [Items.csv](gamegen/source/Items.csv) 和 [Offers.csv](gamegen/source/Offers.csv) 与 Excel 内容等价，`Items.csv` 还演示了按字段名匹配不同的列顺序 |

先用 Excel 生成，再用 CSV 检查同一份产物。把 `-dist` 指向 Go 包的 `data/_manifest.json`，让外部加载和 Go 内嵌共用一套文件。

```sh
go run github.com/luguanlin1992/quickgame-oss/QuickGameCore/cmd/gamegen -format xlsx \
  -schema gamegen/schema.json -source gamegen/source \
  -out .generated/gamegen/tables -dist .generated/gamegen/tables/data/_manifest.json

go run github.com/luguanlin1992/quickgame-oss/QuickGameCore/cmd/gamegen -format csv -check \
  -schema gamegen/schema.json -source gamegen/source \
  -out .generated/gamegen/tables -dist .generated/gamegen/tables/data/_manifest.json

go test ./.generated/gamegen/tables
```

`.generated/gamegen/tables/data/` 包含 `Items.json`、`Offers.json` 和 `_manifest.json`。用 `tables.Load(tables.Default())` 可以读取内嵌配置。读取磁盘上的同一套配置时，先调用 `gamedata.ReadPackage(os.DirFS(".generated/gamegen/tables/data"), "_manifest.json")`，再将返回的字节交给 `tables.Load`。

用 `snapshot.Offers(1002)` 可查到价格为 100 的未上架商品，再用 `snapshot.Items(offer.ItemID)` 查到它引用的徽章。用 `snapshot.Version()` 获取整套内容版本。业务发布与热更新步骤见[策划配置开发指南](../../../docs/business/策划配置开发指南.md)。

可在工作簿副本中试改 `Offers.xlsx` 的 C6 为 `101`、B6 为不存在的道具编号，或把 A7 改为 `1001`。也可清空 `Items.xlsx` 的 B6。将生成命令的 `-source` 指向副本目录，错误会指出对应文件、行、列和字段。
