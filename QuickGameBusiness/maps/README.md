# 场景地图示例

本目录的 JSON 可直接由 Godot 地图编辑器打开，也符合 scene-server 的 `LoadMap` 格式。`room-1.json` 与 `room-2.json` 都是 64×64 格、每格 64 像素；room-1 含 3605 个空地格，room-2 含 3722 个空地格，其余格子为不可破坏或可破坏障碍。两份地图的障碍布局不同，均可满足默认每房间 32 人配置，也覆盖已支持的 192 人配置上限。若将 `GAME_SCENE_MAX_PLAYERS` 设为高于地图空地数的值，scene-server 会拒绝启动。

Godot 工程默认启用“地图编辑器”插件。打开 `client/godot` 项目后，在编辑器右侧面板使用“打开 JSON”载入此目录中的地图；也可在“项目 → 项目设置 → 插件”中启用“地图编辑器”。完成编辑后使用“保存 JSON”保存，再重启引用该文件的 scene-server。

JSON 格式固定包含 `version`、`width`、`height`、`tile_size` 和 `tiles`：

- `version` 固定为 `1`，`tile_size` 固定为 `64`。
- `tiles` 按 y 从上到下排列，每一行按 x 从左到右排列。
- `0` 是空地，`1` 是不可破坏障碍，`2` 是可破坏障碍。
- 宽与高各为 1–512；每行格子数必须等于 `width`，行数必须等于 `height`。

每个房间通过自己的 `GAME_SCENE_MAP_FILE` 选图。相对路径按 `QuickGameBusiness` 工作目录解析，两个模板分别使用 `maps/room-1.json` 和 `maps/room-2.json`。地图文件在进程启动时读取并固定，运行中修改文件不会热重载。
