# 参与贡献

首次运行可从 [README](README.md#本地运行) 开始。Go 版本以 [Core 的 go.mod](QuickGameCore/go.mod) 为准。

## 验证修改

- 改动 Core、服务端或 CLI 后，在仓库根目录运行 `make test-demo smoke-demo`。
- 检查已提交的 Core 能否供仓库外项目使用时，运行 `make test-core-module`。它从指定 Git 提交打包 Core，默认使用 `HEAD`。
- 改动 `.proto`、实体定义或 Excel 配置后，通过 [Makefile](Makefile) 的生成目标更新产物，再运行 `make check-generated`。固定工具的安装命令见 [README](README.md#构建与验证)。
- 改动数据库、房间发现或玩家内部命令后，运行对应的 [真实依赖集成测试](deploy/local/README.md)。

提交 Pull Request 时，说明要解决的问题、行为变化和已执行的验证。协议字段、数据库迁移或运行配置有兼容性变化时，请一并说明升级步骤。涉及安全问题时，使用 [私下报告入口](SECURITY.md)。
