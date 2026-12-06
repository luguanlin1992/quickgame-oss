# Excel 配置生成工具

`excelgen` 从 [excel/](excel/) 读取 `.xlsx`，将 JSON 写入 [json/](json/)，并在 [server/gen/configdata](../server/gen/configdata/) 生成 Go 类型和加载函数。表格格式沿用 `quick-game-lzxxl` 中 `FrameMain.java` 调用的转换规则。

## 生成配置

从 `demo/` 执行 `make build-excelgen` 后，在 `config/` 目录执行以下命令。

```sh
./excelgen                                   # 生成全部表的 JSON 和 Go 代码
./excelgen 配置_FeatureShowcase.xlsx          # 仅生成指定工作簿
./excelgen -mode json Item.xlsx               # 仅生成 JSON
./excelgen -mode go Item.xlsx                 # 仅生成 Go 代码
./excelgen -config ./excelgen.json            # 显式指定路径配置
```

位置参数是 `excel_dir` 下的文件名，可一次指定多张表。选项放在文件名之前。默认模式为 `both`。

## 路径配置

默认读取可执行文件旁的 [excelgen.json](excelgen.json)。相对路径以配置文件所在目录为基准。

| 字段 | 默认值 | 用途 |
| --- | --- | --- |
| `excel_dir` | `excel` | 工作簿目录。公共类型放在此目录下的 `template/` |
| `json_dir` | `json` | JSON 输出目录 |
| `go_dir` | `../server/gen/configdata` | Go 源码输出目录 |
| `go_package` | `configdata` | 生成代码的包名 |

## 填写工作簿

只读取首张工作表。可从 [Item.xlsx](excel/Item.xlsx) 入门，完整示例带有「填写说明」。[完整示例](excel/配置_FeatureShowcase.xlsx) · [公共类型模板](excel/template/ShowcaseTypes.xlsx)

| 行 | 填写内容 |
| --- | --- |
| 1 | 字段名，整张表内唯一 |
| 2 | 字段类型 |
| 3 | 所属的上级索引字段。根层留空 |
| 4 | 使用端，填写 `all`、`server` 或 `client` |
| 5 | 字段说明 |
| 6 起 | 数据。遇到首列为空的行即停止读取 |

- 基础类型为 `int`、`long`、`bool`、`str`。数组写作 `arr:T`，映射写作 `data/map:K:V` 或 `map:K:V`，映射键支持 `int`、`long`、`str`。数组和对象单元格使用标准 JSON。
- 公共模板每行定义一个类型。首列是类型名，其余列按 `类型:字段名:说明` 填写，例如 `arr:bool:enabled:开启状态列表`。主表可以直接使用类型名，也可以写成 `arr:ShowcaseReward`。
- 归属可形成多层索引，例如 `id → level → tier`。每层只选一个下一级索引，末层取该层第一个字段作键。多个独立集合可以各占一列，单元格填 JSON 数组或对象。
- JSON 保留所有端的字段并省略空单元格。同一索引路径上的重复记录保留各字段首次出现的非空值。Go 记录字段保留 `all` 和 `server`，并沿用 JSON 的索引路径。
- Excel 数字单元格和公式缓存中的数字按参考规则取整数。超出 Excel 精确表示范围的整数请按文本输入。要让数字或布尔值在 JSON 中保留为字符串，在单元格内容中写上双引号，例如 `"00100"`。

`配置_FeatureShowcase.xlsx` 生成 [FeatureShowcase.json](json/FeatureShowcase.json)、兼容用的 `LoadFeatureShowcase(dir)` 和完整配置快照入口 `LoadSnapshot(fsys)`。默认服务使用完整入口一次校验和加载全部服务端 JSON；修改工作簿后运行 `make generate-config` 更新类型、逐表加载器、快照查询和 JSON。

## 背包配置

[Item.xlsx](excel/Item.xlsx) 定义道具及每格堆叠上限。[Backpack.xlsx](excel/Backpack.xlsx) 定义初始容量和初始道具。[BackpackExpansion.xlsx](excel/BackpackExpansion.xlsx) 每行配置一个扩容等级的新增格数和消耗道具。`rewards` 和 `costs` 都使用 `map:int:int`，在单元格填入 JSON 对象。例如 `{"1001":5,"1003":2}` 表示道具 1001 有 5 件、道具 1003 有 2 件。修改后运行 `make generate-config`。规则与接入方式见[服务端背包说明](../server/README.md#背包)。

道具表中的 `sortOrder` 控制一键整理顺序。数值越小越靠前，同值按道具 ID 升序。现有道具按 ID 顺序填入 10 至 60。

## 关卡表

[CampaignStage.xlsx](excel/CampaignStage.xlsx) 每行配置一个关卡，`id` 为唯一的正整数。关卡类型列 `mapType` 填 `solo` 表示单人主线，填 `coop` 表示双人合作。单人关卡编号从 1 连续填写，合作关卡可用独立编号。单人解锁按 `solo` 关卡顺序推进，`coop` 关卡从营地的「双人合作」直接选择，`firstClearRewards` 填 `{}`。新增关卡类型时，在游戏服配置校验和客户端关卡入口接入对应规则。`name` 是关卡显示名称。`firstClearRewards` 使用 `map:int:int`，键是 [Item.xlsx](excel/Item.xlsx) 中启用的道具编号，值是发放数量。例如 `{"1001":2,"1002":100}` 表示发放 2 瓶小型药水和 100 金币。

| 字段 | 用途 |
| --- | --- |
| `waves` | 普通怪刷怪阶段，填写 JSON 数组。`atMs` 是阶段开始时间，`intervalMs` 是每批间隔，`amount` 是每批数量，`monsterId` 引用怪物表中一条普通怪记录。 |
| `durationMs` | 停止刷普通怪并生成首领的局内时间。 |
| `bossMonsterId` | 引用怪物表中一条 `kind` 为 `boss` 的记录。 |
| `bossFirstWarningMs` | 首领登场到首次砸地预警的时间。 |
| `bossWarningMs` | 每次砸地预警到落地的时间。 |
| `bossRecoveryMs` | 每次砸地落地后到下一次预警的时间。 |

时间统一用整数毫秒。首段的 `atMs` 填 `0`，后续阶段按时间递增且早于 `durationMs`。每段开始时立即刷第一批，之后按间隔重复刷到下一段或首领登场。例如 `[{"atMs":0,"intervalMs":950,"amount":1,"monsterId":1}]` 表示从开局起每 0.95 秒刷 1 只编号为 1 的感染者。

主线第 4–10 关的首领在 165 秒登场，通关用时还取决于局内强化和击杀首领的速度。双人据点的配置编号为 1001，仍从独立合作入口进入。

改表后在项目根目录执行 `make generate-config` 并重启服务。重新进入主线或点击「刷新进度」可更新关卡列表；点击出发或重新挑战时，服务端会下发本场使用的最新关卡和战斗配置。

## 战斗数值表

| 工作簿 | 用途 |
| --- | --- |
| [BattleAttribute.xlsx](excel/BattleAttribute.xlsx) | 定义属性编号、名称和单位。 |
| [PlayerLevel.xlsx](excel/PlayerLevel.xlsx) | 角色等级对应的完整基础属性，从 1 连续填写。超过最高配置等级时沿用最后一档。 |
| [Equipment.xlsx](excel/Equipment.xlsx) | 装备部位和属性增量。编号直接使用 [Item.xlsx](excel/Item.xlsx) 中启用且不可堆叠的装备道具 ID。部位为 `weapon`、`shield`、`armor`，每个部位只穿一件。 |
| [BattleProgression.xlsx](excel/BattleProgression.xlsx) | 固定填一行，编号为 1，配置局内升级经验、每级自动获得的属性和双人选技能间隔。双人首次在 2 级选技能，之后每升 `coopSkillChoiceInterval` 级选一次。当前填 2，填 1 为每级选择。旧表缺少该字段或填 0 时按 1 处理。 |
| [BattleSkill.xlsx](excel/BattleSkill.xlsx) | 配置技能名称、描述、最大等级、伤害、范围、冷却及强化属性。除主炮外，技能可通过将 `maxRank` 设为 0 禁用。 |
| [BattleTalent.xlsx](excel/BattleTalent.xlsx) | 单人天赋的名称、说明、等级上限和每级属性增量。角色存档按代码保存已分配等级，编辑现有天赋时保留代码。 |
| [BattleMonster.xlsx](excel/BattleMonster.xlsx) | 按唯一 `id` 配置怪物生命、移速、攻击伤害、冰冻减速和击杀经验。首领砸地伤害和范围按本表的基础值加关卡编号乘每关增量，预警节奏取关卡表。 |

同一个 `kind` 可以配置多个 `id`，每行独立填写数值。`walker` 是感染者，`runner` 是追猎兽，`brute` 是重甲卫士，`boss` 是首领。毒囊怪 `spitter` 向固定落点吐酸，冲锋兽 `charger` 沿预警路线突进，裂殖体 `splitter` 死亡时生成两只追猎兽（使用编号最小的 `runner` 配置，受场上怪物数量上限约束）。`xp` 是该记录提供的局内经验，填 `0` 表示无经验。普通怪掉落经验晶体，拾取后给存活玩家增加经验。首领击杀经验在胜利时直接发给存活玩家。

属性映射以数字编号为键。1 是生命上限，2 是攻击，3 是移速，4 是射击间隔（毫秒），5 是拾取范围，6 是护甲。保留这六种内置属性的编号和代码。新增属性可通过表格定义、下发和显示，新增战斗效果时需要实现对应的结算逻辑。射击间隔增量可以为负，实际间隔最少 1 毫秒。

技能的 `code` 对应客户端已有的效果；新增一种效果需要实现客户端逻辑。技能参数填在 `params` 的 JSON 对象里。伤害按「基础伤害 + 每级伤害 × 技能等级 + 攻击 × 攻击系数」四舍五入，未配置的伤害项视为 0。常用键为 `damage`、`damagePerRank` 和 `attackBps`（万分比，10000 为 100%）。主炮默认使用 100% 攻击力；副炮可配置 `attackPerRankBps`；闪电另外使用 `falloff` 和 `minDamage` 计算跳跃衰减和最低伤害。时间参数以 `Ms` 结尾，单位为毫秒。被动技能的 `attributes` 是每次选中的属性增量；`heal` 表示本次恢复的生命，`fireReductionBps` 表示在当前射击间隔上再缩短的比例。

轨道光束（`rail`）的 `range` 是射程，`radius` 和 `radiusPerRank` 控制半宽。烈焰地带（`fire`）的 `durationMs` 和 `tickMs` 控制持续时间和灼烧间隔。回旋飞刃（`returnBlade`）的 `range` 是最远飞行距离，`projectileSpeed` 控制往返速度，同一目标去程和回程各可受伤一次。

默认角色 1 级时有 100 生命、24 攻击，穿木剑（1004）后攻击变为 30；默认局内每升一级增加 3 点生命上限和 1 点攻击。第 1、2、3 关分别提供木剑、霰火铳与木盾、贯星枪与皮甲，以及强化零件。修改 Excel 后运行 `make generate-config` 并重启服务；再次进入或重新挑战时会获取最新开战配置。

### 伤害结算

```text
技能单次伤害 = round(damage + damagePerRank × 技能等级
                 + 当前攻击 × (attackBps + attackPerRankBps × 技能等级) ÷ 10000)
主炮每枚弹丸 = max(1, round(主炮技能伤害 × 武器 damageBps ÷ 10000))
闪电第 n 跳 = max(minDamage, 技能单次伤害 − falloff × n)，首个目标 n = 0
首领砸地原始伤害 = slamDamage + 关卡编号 × slamDamagePerStage
玩家实际扣血 = min(当前生命, max(1, 敌方原始伤害 − 当前护甲))
```

怪物近战、冲锋和吐酸使用怪物表的 `damage`。正伤害命中时，受击保护或已充能的相位护盾可挡下这次伤害。副炮单独计算每枚弹丸，烈焰每次灼烧分别结算。战术炸弹使用成长表的 `bombDamage`，作用范围为 `bombRadius`。成长表的 `modifiers` 还可调整精英生命倍率 `eliteHealthBps`、高难普通怪和首领生命倍率 `challengeHealthBps`、`challengeBossHealthBps`、怪物常规伤害倍率 `challengeDamageBps`、首领预警间隔倍率 `challengeBossRecoveryBps` 和每批额外怪物数 `challengeWaveExtra`。怪物生命和常规伤害应用倍率后向上取整。


## 装备工坊

[Equipment.xlsx](excel/Equipment.xlsx) 的 `attributes` 为普通 1 级属性，`levelAttributes` 为每次强化增量，`qualityAttributes` 为每次提升品质的增量。三者相加后用于详情和开战快照。武器的 `weaponMode` 可填 `single`（单发）、`scatter`（散射）或 `pierce`（穿透）。

`weaponParams` 配置普通品质的弹丸数 `projectileCount`、散射角间距 `spreadMilli`（毫弧度）、每枚弹丸的命中上限 `hitLimit`、每枚弹丸伤害倍率 `damageBps`、射击间隔倍率 `intervalBps` 和散射射程 `range`。每提升一档品质，可用 `projectileCountPerQuality` 增加弹丸数，或用 `hitLimitPerQuality` 增加命中上限。射击间隔乘武器间隔倍率，再乘每级快速装填的剩余间隔比例。倍率均为万分比。

[CampaignStage.xlsx](excel/CampaignStage.xlsx) 的 `workshopRewards` 使用与首通奖励相同的道具数量映射。每名角色每关只领一次；合作关留空或填 `{}`。新增道具和装备时使用同一个 ID 配置道具表和装备表，装备堆叠上限填 1。改表后运行 `make generate-config`。

`repeatClearRewards` 使用相同的映射。已首通的单人关在凭有效开战凭证结算时发放重打奖励，挑战模式发放两倍。合作关填 `{}`。旧角色在普通重打时仍可领取此前未领的工坊补给。
