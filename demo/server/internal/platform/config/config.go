// Package config 读取游戏服务的运行参数。
package config

import (
	"bufio"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const DefaultEtcdNamespace = "pj0/dev"

type Config struct {
	WebSocketAddr string
	DatabaseURL   string
	ConfigDir     string
	FrameSync     FrameSyncEndpoints
	EtcdEndpoints []string
	EtcdNamespace string
	GMEnabled     bool // 仅由启动参数显式启用本地调试 GM。
}

// FrameSyncEndpoints 是客户端使用的地址，可以和帧同步进程的监听地址不同。
type FrameSyncEndpoints struct {
	WebSocketURL string `json:"websocket_url"`
	KCPURL       string `json:"kcp_url"`
}

// Load 按命令行、进程环境、实例文件、公共 .env、默认值的优先级读取配置。
func Load(addrOverride, envFile string) (Config, error) {
	const defaultFile = ".env"
	var instance map[string]string
	if envFile != "" {
		var err error
		instance, err = readEnvFile(envFile)
		if err != nil {
			return Config{}, err
		}
	}
	var common map[string]string
	if filepath.Clean(envFile) != defaultFile {
		var err error
		common, err = readEnvFile(defaultFile)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Config{}, err
		}
	}
	value := func(key, fallback string) string {
		if v, ok := os.LookupEnv(key); ok {
			return v
		}
		if v, ok := instance[key]; ok {
			return v
		}
		if v, ok := common[key]; ok {
			return v
		}
		return fallback
	}
	if addrOverride == "" {
		addrOverride = value("GAME_WEBSOCKET_ADDR", "127.0.0.1:8080")
	}
	if addrOverride == "" {
		return Config{}, errors.New("GAME_WEBSOCKET_ADDR 不能为空")
	}
	cfg := Config{
		WebSocketAddr: addrOverride,
		DatabaseURL:   value("GAME_DATABASE_URL", ""),
		ConfigDir:     value("GAME_CONFIG_DIR", "../config/json"),
		EtcdNamespace: value("GAME_ETCD_NAMESPACE", DefaultEtcdNamespace),
	}
	var err error
	cfg.EtcdEndpoints, err = ParseEtcdEndpoints(value("GAME_ETCD_ENDPOINTS", ""))
	if err != nil {
		return Config{}, err
	}
	if len(cfg.EtcdEndpoints) == 0 {
		cfg.FrameSync, err = ParseFrameSyncEndpoints(value("GAME_FRAME_SYNC_WEBSOCKET_URL", "ws://127.0.0.1:9697/ws"),
			value("GAME_FRAME_SYNC_KCP_URL", "kcp://127.0.0.1:9697"))
		if err != nil {
			return Config{}, err
		}
	}
	return cfg, nil
}

func ParseFrameSyncEndpoints(websocketURL, kcpURL string) (FrameSyncEndpoints, error) {
	web := frameSyncURL(websocketURL)
	if web == nil || (web.Scheme != "ws" && web.Scheme != "wss") {
		return FrameSyncEndpoints{}, errors.New("GAME_FRAME_SYNC_WEBSOCKET_URL 必须是客户端可连接的 ws:// 或 wss:// 地址")
	}
	kcp := frameSyncURL(kcpURL)
	if kcp == nil || kcp.Scheme != "kcp" || kcp.Port() == "" || kcp.Path != "" || kcp.ForceQuery || kcp.RawQuery != "" {
		return FrameSyncEndpoints{}, errors.New("GAME_FRAME_SYNC_KCP_URL 必须采用 kcp://主机:端口 格式")
	}
	return FrameSyncEndpoints{WebSocketURL: web.String(), KCPURL: kcp.String()}, nil
}

func ParseEtcdEndpoints(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var endpoints []string
	for endpoint := range strings.SplitSeq(raw, ",") {
		endpoint = strings.TrimSpace(endpoint)
		u, err := url.Parse(endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
			return nil, errors.New("GAME_ETCD_ENDPOINTS 必须为逗号分隔的 HTTP 或 HTTPS 地址")
		}
		endpoints = append(endpoints, endpoint)
	}
	return endpoints, nil
}

func frameSyncURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.Contains(raw, "#") || strings.HasSuffix(u.Host, ":") {
		return nil
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && ip.Unmap().IsUnspecified() {
		return nil
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return nil
		}
	}
	return u
}

func readEnvFile(path string) (map[string]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	values := make(map[string]string)
	scanner := bufio.NewScanner(file)
	for line := 1; scanner.Scan(); line++ {
		entry := strings.TrimSpace(scanner.Text())
		if entry == "" || strings.HasPrefix(entry, "#") {
			continue
		}
		key, raw, ok := strings.Cut(entry, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.ContainsAny(key, " \t\x00") {
			return nil, fmt.Errorf("%s 第 %d 行需要使用 KEY=VALUE 格式", path, line)
		}
		raw = strings.TrimSpace(raw)
		if len(raw) > 0 && (raw[0] == '"' || raw[0] == '\'') {
			if len(raw) < 2 || raw[0] != raw[len(raw)-1] {
				return nil, fmt.Errorf("%s 第 %d 行的引号未闭合", path, line)
			}
			raw = raw[1 : len(raw)-1]
		}
		values[key] = raw
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("读取 %s: %w", path, err)
	}
	return values, nil
}
