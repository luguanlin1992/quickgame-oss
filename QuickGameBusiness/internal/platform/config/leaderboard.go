package config

import (
	"errors"
	"os"
	"strings"

	"github.com/redis/go-redis/v9"
)

// LeaderboardConfig 配置胜场榜的独立 Redis 命名空间。
type LeaderboardConfig struct{ RedisURL, Namespace string }

func loadLeaderboard() (LeaderboardConfig, error) {
	c := LeaderboardConfig{Namespace: "game:dev"}
	c.RedisURL = os.Getenv("GAME_LEADERBOARD_REDIS_URL")
	if v, ok := os.LookupEnv("GAME_LEADERBOARD_NAMESPACE"); ok {
		c.Namespace = v
	}
	if err := c.Validate(true); err != nil {
		return c, err
	}
	return c, nil
}

// Validate 允许 Redis URL 留空以便排行榜完整回退 PostgreSQL。
func (c LeaderboardConfig) Validate(hasDatabase bool) error {
	if c.RedisURL == "" {
		if hasDatabase {
			return nil
		}
		return nil
	}
	if !hasDatabase {
		return errors.New("leaderboard Redis requires PostgreSQL")
	}
	parsed, err := redis.ParseURL(c.RedisURL)
	if err != nil || parsed == nil || parsed.Addr == "" {
		return errors.New("invalid leaderboard Redis URL")
	}
	ns := strings.Trim(strings.TrimSpace(c.Namespace), ":")
	if ns == "" || strings.ContainsAny(ns, "{} \t\r\n") {
		return errors.New("invalid leaderboard namespace")
	}
	return nil
}
