package config

import (
	"os"
)

// LoadDatabaseURL 不要求游戏认证密钥，可复用于离线迁移工具。
func LoadDatabaseURL() (string, error) {
	return os.Getenv("GAME_DATABASE_URL"), nil
}
