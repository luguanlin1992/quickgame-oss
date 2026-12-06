# 客户端协作约定

## 图片资源

- 新生成或引入的图片按功能和用途归类。通过 Cocos `resources.load` 加载的图片放入 `assets/resources/` 下对应的子目录，禁止直接放在该目录根部。
- 营地插画放在 `assets/resources/camp/`，主线选关地图放在 `assets/resources/campaign/maps/`。新增资源优先复用同用途的目录，文件名用小写英文和连字符。
- 仅供评审的截图、草稿和候选图留在游戏资源目录之外。将实际使用的版本导入 Cocos 项目。
- 移动资源时将对应的 `.meta` 一并移动以保留 UUID。同步更新按路径加载的引用，并在 Cocos 预览中确认资源可加载。
