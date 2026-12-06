package clientconfig

import (
	"fmt"
	"os"
	"time"
)

const defaultTimeout = 5 * time.Second

// LoadTimeout 读取客户端等待单次响应的时限；配置缺失时保持 5 秒默认值。
// 调试服务端时可在 .env_client 中设置 GAME_CLIENT_TIMEOUT，例如 30m。
func LoadTimeout() (time.Duration, error) {
	raw, ok := os.LookupEnv("GAME_CLIENT_TIMEOUT")
	if !ok || raw == "" {
		return defaultTimeout, nil
	}
	timeout, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("GAME_CLIENT_TIMEOUT must be a duration: %w", err)
	}
	if timeout <= 0 {
		return 0, fmt.Errorf("GAME_CLIENT_TIMEOUT must be positive")
	}
	return timeout, nil
}
