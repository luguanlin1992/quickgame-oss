package app

import (
	"errors"
	"os"
	"path/filepath"

	generated "example.local/demo/gen/tables"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/gamedata"
)

// loadGameData 读取外部清单或单文件包。空路径表示使用内嵌配置。
func loadGameData(path string) ([]byte, error) {
	if path == "" {
		return generated.ReadDefault()
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(filepath.Dir(resolved))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return gamedata.ReadPackage(root.FS(), filepath.Base(resolved))
}

// ReloadGameData 从启动时指定的路径重新加载整套配置，失败保留旧快照。
// 读取与发布串行，避免并发重载旧文件覆盖较新候选；允许显式回滚到旧包。
func (a *App) ReloadGameData() error {
	a.dataMu.Lock()
	defer a.dataMu.Unlock()
	if a.cfg.GameDataFile == "" {
		return errors.New("GAME_DATA_FILE is not configured; embedded data cannot be reloaded")
	}
	data, err := loadGameData(a.cfg.GameDataFile)
	if err != nil {
		return err
	}
	if err := a.tables.Reload(data); err != nil {
		return err
	}
	a.log.Info("策划配置已发布", "config_version", a.tables.Current().Version())
	return nil
}
