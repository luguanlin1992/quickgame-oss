# QuickGame 文档

首次运行可从[项目快速开始](../README.md#本地运行)进入。以下指南按核心库、业务服务端和客户端组织。

## 核心库

对应 [QuickGameCore](../QuickGameCore/README.md)。

| 指南 | 内容 |
| --- | --- |
| [Core 发布清单](core/发布清单.md) | 核对公开范围、Go 模块标签和独立下载 |
| [多项目接入](core/多项目接入指南.md) | 在独立 Go 模块中装配服务、接入协议和代码生成器 |
| [玩家内部命令](core/玩家内部命令开发指南.md) | 注册内部命令，理解投递、执行和写回语义 |
| [跨节点推送](core/跨节点推送指南.md) | 向其他节点上的在线玩家发送通知 |
| [pprof 排查手册](core/pprof排查手册.md) | 采集和分析 Go 服务的 CPU、堆及 goroutine 数据 |

## 业务服务端

对应 [QuickGameBusiness](../QuickGameBusiness/README.md)。独立接入可参考[最小示例](../QuickGameBusiness/examples/minimal/README.md)。

| 指南 | 内容 |
| --- | --- |
| [业务开发](business/开发指南.md) | 新增协议和处理函数，理解玩家状态与会话约束 |
| [策划配置](business/策划配置开发指南.md) | 编辑 Excel、生成配置包、查询与热更新 |
| [持久化开发](business/持久化开发指南.md) | 配置数据库，处理事务、幂等和写回 |
| [实体与分布式归属](business/自动模型与分布式归属指南.md) | 定义玩家实体、升级数据与验证跨实例归属 |
| [登录与购买流程](business/登录与购买服务端流程.md) | 跟踪票据登录和购买请求的调用链 |
| [跨玩家异步业务接入](business/跨玩家异步业务接入清单.md) | 以点赞示例演示异步业务的接入步骤 |

## 客户端

对应 [client](../client/README.md)。

| 指南 | 内容 |
| --- | --- |
| [共享场景与 Godot 客户端](client/共享场景与Godot客户端指南.md) | 启动场景服务和 Godot 客户端，验证多房间联调 |
| [压测使用](client/压测使用指南.md) | 运行命令行压测工具，查看吞吐与延迟指标 |
