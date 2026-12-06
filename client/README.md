# QuickGame 客户端

| 入口 | 用途 |
| --- | --- |
| `cmd/client` | 登录、心跳、计数器、商店、资料和社交请求 |
| `cmd/gui-client` | Fyne 桌面协议调试，可发送请求并查看响应和推送 |
| `cmd/loadtest` | 多连接的心跳和计数器压测 |
| [godot](godot/project.godot) | 共享场景、房间列表和地图编辑器 |

按[根目录快速开始](../README.md#本地运行)启动服务端。在 `QuickGameBusiness` 目录执行以下命令。构建从客户端模块读取源码，运行时从当前目录读取开发配置和票据：

```sh
make -C .. build-demo
../bin/client -delta 7

make -C .. build-gui
../bin/gui-client
```

命令行客户端使用 `GAME_TOKEN` 或服务端票据工具生成的 `.env_client`。Fyne 的本机测试登录从 `.env` 或环境变量读取开发密钥，并需要系统桌面构建依赖。根目录 `make build` 会构建全部 Go 客户端。

在 Godot 4 中打开 `client/godot/project.godot`。房间服务、票据和测试地址的配置见[共享场景与 Godot 客户端指南](../docs/client/共享场景与Godot客户端指南.md)。从 QuickGame 根目录运行 `client/godot/tests/run_headless.sh` 可执行无界面测试。
