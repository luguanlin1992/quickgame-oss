package config

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	redis "github.com/redis/go-redis/v9"
)

// CommandOptions 配置可选的 Redis 玩家内部命令队列及有界消费者。
type CommandOptions struct {
	Enabled                                               bool
	RedisURL, Namespace                                   string
	MaxBodyBytes, MaxMessages, MaxFailedMessages          int
	Workers, BatchSize                                    int
	EnqueueTimeout, DeliveryTimeout, ReadBlock, ClaimIdle time.Duration
	RetryMin, RetryMax                                    time.Duration
	MaxAttempts                                           int64
	MaxAge                                                time.Duration
}

func loadCommands() (CommandOptions, error) {
	o := CommandOptions{
		Namespace: "game:dev", MaxBodyBytes: 16 << 10, MaxMessages: 100000, MaxFailedMessages: 10000,
		Workers: 8, BatchSize: 16, EnqueueTimeout: 2 * time.Second, DeliveryTimeout: 3 * time.Second,
		ReadBlock: time.Second, ClaimIdle: 30 * time.Second, RetryMin: time.Second,
		RetryMax: 30 * time.Second, MaxAttempts: 100, MaxAge: 24 * time.Hour,
	}
	if raw, ok := os.LookupEnv("GAME_COMMAND_ENABLED"); ok {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return o, errors.New("GAME_COMMAND_ENABLED must be boolean")
		}
		o.Enabled = v
	}
	if v, ok := os.LookupEnv("GAME_COMMAND_REDIS_URL"); ok {
		o.RedisURL = v
	}
	if v, ok := os.LookupEnv("GAME_COMMAND_NAMESPACE"); ok {
		o.Namespace = v
	}
	ints := map[string]*int{
		"GAME_COMMAND_MAX_BODY_BYTES": &o.MaxBodyBytes, "GAME_COMMAND_MAX_MESSAGES": &o.MaxMessages,
		"GAME_COMMAND_MAX_FAILED_MESSAGES": &o.MaxFailedMessages, "GAME_COMMAND_WORKERS": &o.Workers,
		"GAME_COMMAND_BATCH_SIZE": &o.BatchSize,
	}
	for name, dst := range ints {
		if raw, ok := os.LookupEnv(name); ok {
			n, err := strconv.Atoi(raw)
			if err != nil {
				return o, errors.New(name + " must be an integer")
			}
			*dst = n
		}
	}
	for name, dst := range map[string]*int64{"GAME_COMMAND_MAX_ATTEMPTS": &o.MaxAttempts} {
		if raw, ok := os.LookupEnv(name); ok {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return o, errors.New(name + " must be an integer")
			}
			*dst = n
		}
	}
	durations := map[string]*time.Duration{
		"GAME_COMMAND_ENQUEUE_TIMEOUT": &o.EnqueueTimeout, "GAME_COMMAND_DELIVERY_TIMEOUT": &o.DeliveryTimeout,
		"GAME_COMMAND_READ_BLOCK": &o.ReadBlock, "GAME_COMMAND_CLAIM_IDLE": &o.ClaimIdle,
		"GAME_COMMAND_RETRY_MIN": &o.RetryMin, "GAME_COMMAND_RETRY_MAX": &o.RetryMax,
		"GAME_COMMAND_MAX_AGE": &o.MaxAge,
	}
	for name, dst := range durations {
		if raw, ok := os.LookupEnv(name); ok {
			d, err := time.ParseDuration(raw)
			if err != nil {
				return o, errors.New(name + " must be a duration")
			}
			*dst = d
		}
	}
	return o, nil
}

// Validate 在启用时要求命令功能依赖完整，并拒绝无法有界运行的预算。
func (o CommandOptions) Validate(hasDatabase, pushEnabled bool) error {
	if !o.Enabled {
		return nil
	}
	if !hasDatabase || !pushEnabled || strings.TrimSpace(o.RedisURL) == "" {
		return errors.New("enabled player commands require database, etcd/RPC and Redis configuration")
	}
	if !validCommandNamespace(o.Namespace) {
		return errors.New("invalid player command namespace")
	}
	parsed, err := redis.ParseURL(o.RedisURL)
	if err != nil || parsed == nil || parsed.Addr == "" {
		return errors.New("invalid player command Redis URL")
	}
	if o.MaxBodyBytes <= 0 || o.MaxBodyBytes > 16<<20 || o.MaxMessages <= 0 || o.MaxFailedMessages <= 0 || o.Workers <= 0 || o.Workers > 1024 || o.BatchSize <= 0 || o.BatchSize > 1024 || o.EnqueueTimeout <= 0 || o.DeliveryTimeout <= 0 || o.ReadBlock <= 0 || o.ClaimIdle <= o.DeliveryTimeout || o.RetryMin <= 0 || o.RetryMax < o.RetryMin || o.MaxAttempts <= 0 || o.MaxAge <= 0 {
		return errors.New("invalid player command capacity or duration budget")
	}
	return nil
}

func validCommandNamespace(v string) bool {
	if v == "" || len(v) > 128 {
		return false
	}
	for _, r := range v {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == ':') {
			return false
		}
	}
	return true
}
