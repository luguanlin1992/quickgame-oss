package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"
)

// WritebackConfig 控制普通状态写回；零结构在程序化构造配置时采用默认值。
type WritebackConfig struct {
	Interval   time.Duration
	BatchSize  int
	Timeout    time.Duration
	MaxPending int // 每玩家尚未保存的幂等记录上限，达到时先尝试保存。
	MaxBytes   int // 每玩家缓存序列化预算，不等同于精确堆内存大小。
}

// Resolve 返回完整配置；部分指定配置必须全部为正值，避免误把显式零解释为默认。
func (c WritebackConfig) Resolve() (WritebackConfig, error) {
	if c == (WritebackConfig{}) {
		c = WritebackConfig{Interval: time.Minute, BatchSize: 32, Timeout: 2 * time.Second, MaxPending: 1024, MaxBytes: 8 << 20}
	}
	if c.Interval <= 0 || c.BatchSize <= 0 || c.Timeout <= 0 || c.MaxPending <= 0 || c.MaxBytes <= 0 {
		return c, errors.New("writeback settings must be positive")
	}
	return c, nil
}
func loadWriteback() (WritebackConfig, error) {
	c, _ := (WritebackConfig{}).Resolve()
	for name, dst := range map[string]*time.Duration{"GAME_WRITEBACK_INTERVAL": &c.Interval, "GAME_WRITEBACK_TIMEOUT": &c.Timeout} {
		if v, ok := os.LookupEnv(name); ok {
			d, err := time.ParseDuration(v)
			if err != nil {
				return c, fmt.Errorf("%s must be a duration", name)
			}
			*dst = d
		}
	}
	for name, dst := range map[string]*int{"GAME_WRITEBACK_BATCH_SIZE": &c.BatchSize, "GAME_WRITEBACK_MAX_PENDING": &c.MaxPending, "GAME_WRITEBACK_MAX_BYTES": &c.MaxBytes} {
		if v, ok := os.LookupEnv(name); ok {
			d, err := strconv.Atoi(v)
			if err != nil {
				return c, fmt.Errorf("%s must be an integer", name)
			}
			*dst = d
		}
	}
	// 环境明确给出全零也必须拒绝，不能退回默认值。
	if c.Interval <= 0 || c.BatchSize <= 0 || c.Timeout <= 0 || c.MaxPending <= 0 || c.MaxBytes <= 0 {
		return c, errors.New("writeback settings must be positive")
	}
	return c, nil
}
