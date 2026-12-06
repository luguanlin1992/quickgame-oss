// Package config 显式加载并校验运行参数，无全局可变配置。
package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"time"
)

// Config 是单次启动使用的运行参数值。
type Config struct {
	Writeback                              WritebackConfig   // 普通业务状态定时保存参数。
	Push                                   PushConfig        // 可选跨节点推送配置。
	Scene                                  SceneConfig       // 可选的共享场景 RPC 客户端配置。
	Commands                               CommandOptions    // 可选 Redis 玩家内部命令队列。
	Leaderboard                            LeaderboardConfig // 可选胜场榜 Redis 缓存；留空时只用 PostgreSQL。
	PlayerIdleTimeout, PlayerSweepInterval time.Duration     // 离线宽限期和单维护循环间隔。
	DiscardTransientOnIdle                 bool              // 显式允许回收丢弃临时内存状态，默认 false。
	MaxQueued, MaxQueuedBytes              int               // 进程级等待任务条数和载荷预算，不含在途与对象开销。
	DBMaxConns, DBMaxInFlight              int               // 连接池总上限与玩家数据库请求准入上限，后者必须更小。

	DatabaseURL  string // 留空时禁用持久化功能。
	GameDataFile string // 留空时从二进制内嵌的默认配置启动。
	Debug        bool   // 仅开发调试开关；开启后允许当前玩家执行 GM 协议。
	PProf        bool   // 显式开启管理 HTTP 的性能剖析端点，默认关闭。

	TCPAddr, HTTPAddr      string // TCP 可在 TLS 下绑定非回环地址；管理 HTTP 仅限回环。
	WebSocketAddr, KCPAddr string // 可选独立游戏监听；留空时关闭。
	RealmID                uint32
	AuthKey                string // HMAC 票据密钥，不应记录到日志。
	TLSCert, TLSKey        string // 必须同时配置；用于保护非回环游戏传输。

	MaxFrameBytes                                                                uint32        // 单个 Envelope 的最大编码字节数，不含帧头。
	MaxConnections, MaxPlayers                                                   int           // 连接数上限与进程内玩家状态上限。
	MailboxSize, MailboxBytes                                                    int           // 每个玩家等待队列的条数和载荷字节预算。
	OutboundMessages, OutboundBytes                                              int           // 每个连接出站队列的消息数和总字节预算。
	RequestsPerSecond, RequestBurst                                              int           // 每连接令牌桶的持续速率与突发额度。
	HandshakeTimeout, IdleTimeout, WriteTimeout, RequestTimeout, ShutdownTimeout time.Duration // 握手、空闲、写入、请求和整体停机时限。
}

// Load 从进程环境读取并校验服务端配置，缺项使用默认值。入口可先用 dotenv.Load 加载配置文件。
func Load() (Config, error) {
	databaseURL, err := LoadDatabaseURL()
	if err != nil {
		return Config{}, err
	}
	c := Config{
		PlayerIdleTimeout: 5 * time.Minute, PlayerSweepInterval: 10 * time.Second, MaxQueued: 10000, MaxQueuedBytes: 64 << 20, DBMaxConns: 32, DBMaxInFlight: 24,
		DatabaseURL: databaseURL,
		TCPAddr:     "127.0.0.1:9000", HTTPAddr: "127.0.0.1:9001", RealmID: 1,
		WebSocketAddr: os.Getenv("GAME_WEBSOCKET_ADDR"), KCPAddr: os.Getenv("GAME_KCP_ADDR"),
		AuthKey: os.Getenv("GAME_AUTH_KEY"), TLSCert: os.Getenv("GAME_TLS_CERT"), TLSKey: os.Getenv("GAME_TLS_KEY"),
		MaxFrameBytes: 256 * 1024, MaxConnections: 5000, MaxPlayers: 10000,
		MailboxSize: 64, MailboxBytes: 1024 * 1024, OutboundMessages: 64, OutboundBytes: 1024 * 1024,
		RequestsPerSecond: 50, RequestBurst: 100,
		HandshakeTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, WriteTimeout: 5 * time.Second, RequestTimeout: 3 * time.Second, ShutdownTimeout: 30 * time.Second,
	}
	for name, dst := range map[string]*string{"GAME_TCP_ADDR": &c.TCPAddr, "GAME_HTTP_ADDR": &c.HTTPAddr, "GAME_DATA_FILE": &c.GameDataFile, "GAME_WEBSOCKET_ADDR": &c.WebSocketAddr, "GAME_KCP_ADDR": &c.KCPAddr} {
		if v, ok := os.LookupEnv(name); ok {
			*dst = v
		}
	}
	for name, dst := range map[string]*int{
		"GAME_MAX_QUEUED": &c.MaxQueued, "GAME_MAX_QUEUED_BYTES": &c.MaxQueuedBytes,
		"GAME_DB_MAX_CONNS": &c.DBMaxConns, "GAME_DB_MAX_INFLIGHT": &c.DBMaxInFlight,
		"GAME_MAX_CONNECTIONS": &c.MaxConnections, "GAME_MAX_PLAYERS": &c.MaxPlayers,
		"GAME_MAILBOX_SIZE": &c.MailboxSize, "GAME_MAILBOX_BYTES": &c.MailboxBytes,
		"GAME_OUTBOUND_MESSAGES": &c.OutboundMessages, "GAME_OUTBOUND_BYTES": &c.OutboundBytes,
		"GAME_REQUESTS_PER_SECOND": &c.RequestsPerSecond, "GAME_REQUEST_BURST": &c.RequestBurst,
	} {
		if v, ok := os.LookupEnv(name); ok {
			n, err := strconv.Atoi(v)
			if err != nil {
				return Config{}, fmt.Errorf("%s must be an integer", name)
			}
			*dst = n
		}
	}
	for name, dst := range map[string]*uint32{"GAME_REALM_ID": &c.RealmID, "GAME_MAX_FRAME_BYTES": &c.MaxFrameBytes} {
		if v, ok := os.LookupEnv(name); ok {
			n, err := strconv.ParseUint(v, 10, 32)
			if err != nil {
				return Config{}, fmt.Errorf("%s must be uint32", name)
			}
			*dst = uint32(n)
		}
	}
	for name, dst := range map[string]*time.Duration{
		"GAME_PLAYER_IDLE_TIMEOUT": &c.PlayerIdleTimeout, "GAME_PLAYER_SWEEP_INTERVAL": &c.PlayerSweepInterval,
		"GAME_HANDSHAKE_TIMEOUT": &c.HandshakeTimeout, "GAME_IDLE_TIMEOUT": &c.IdleTimeout, "GAME_WRITE_TIMEOUT": &c.WriteTimeout, "GAME_REQUEST_TIMEOUT": &c.RequestTimeout, "GAME_SHUTDOWN_TIMEOUT": &c.ShutdownTimeout,
	} {
		if v, ok := os.LookupEnv(name); ok {
			d, err := time.ParseDuration(v)
			if err != nil {
				return Config{}, fmt.Errorf("%s must be a duration", name)
			}
			*dst = d
		}
	}
	if v, ok := os.LookupEnv("GAME_DISCARD_TRANSIENT_ON_IDLE"); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, errors.New("GAME_DISCARD_TRANSIENT_ON_IDLE must be boolean")
		}
		c.DiscardTransientOnIdle = b
	}
	if v, ok := os.LookupEnv("GAME_PPROF"); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, errors.New("GAME_PPROF must be boolean")
		}
		c.PProf = b
	}
	push, err := loadPush()
	if err != nil {
		return Config{}, err
	}
	c.Push = push
	scene, err := loadSceneConfig()
	if err != nil {
		return Config{}, err
	}
	c.Scene = scene
	commands, err := loadCommands()
	if err != nil {
		return Config{}, err
	}
	c.Commands = commands
	leaderboard, err := loadLeaderboard()
	if err != nil {
		return Config{}, err
	}
	c.Leaderboard = leaderboard
	c.Writeback, err = loadWriteback()
	if err != nil {
		return Config{}, err
	}
	return c, c.Validate()
}

// Validate 检查地址、超时、容量及 TLS 等运行约束。
func (c Config) Validate() error {
	if _, err := c.Writeback.Resolve(); err != nil {
		return err
	}
	if err := c.Push.Validate(c.DatabaseURL != ""); err != nil {
		return err
	}
	if err := c.Commands.Validate(c.DatabaseURL != "", c.Push.Enabled()); err != nil {
		return err
	}
	if err := c.Leaderboard.Validate(c.DatabaseURL != ""); err != nil {
		return err
	}
	if c.Push.Enabled() && c.Push.RPCKey == c.AuthKey {
		return errors.New("push RPC key must differ from player auth key")
	}
	if c.Scene.Addr != "" && (c.DatabaseURL == "" || !c.Push.Enabled()) {
		return errors.New("demo scene RPC requires PostgreSQL and etcd push configuration")
	}
	if err := c.Scene.Validate(false, c.AuthKey); err != nil {
		return err
	}
	if c.PlayerIdleTimeout <= 0 || c.PlayerSweepInterval <= 0 || c.MaxQueued <= 0 || c.MaxQueuedBytes <= 0 || c.DBMaxConns <= 1 || c.DBMaxConns > 2147483647 || c.DBMaxInFlight <= 0 || c.DBMaxInFlight >= c.DBMaxConns {
		return errors.New("lifecycle and capacity limits must be positive; database admission must leave connection headroom")
	}
	if len(c.AuthKey) < 32 || c.RealmID == 0 {
		return errors.New("GAME_AUTH_KEY requires at least 32 bytes; realm must be positive")
	}
	if (c.TLSCert == "") != (c.TLSKey == "") {
		return errors.New("both TLS certificate and key are required")
	}
	if c.TCPAddr == "" && c.WebSocketAddr == "" && c.KCPAddr == "" {
		return errors.New("at least one game listener is required")
	}
	for label, addr := range map[string]string{"TCP": c.TCPAddr, "WebSocket": c.WebSocketAddr, "KCP": c.KCPAddr} {
		if addr == "" {
			continue
		}
		if err := validateAddress(addr, c.TLSCert != ""); err != nil {
			return fmt.Errorf("%s address: %w", label, err)
		}
	}
	if err := validateAddress(c.HTTPAddr, false); err != nil {
		return fmt.Errorf("admin address: %w", err)
	}
	if c.MaxFrameBytes == 0 || c.MaxFrameBytes > 16*1024*1024 {
		return errors.New("frame limit must be between 1 and 16777216 bytes")
	}
	if c.MaxConnections <= 0 || c.MaxPlayers <= 0 || c.MailboxSize <= 0 || c.MailboxBytes < int(c.MaxFrameBytes) || c.OutboundMessages <= 0 || c.OutboundBytes < int(c.MaxFrameBytes)+4 || c.RequestsPerSecond <= 0 || c.RequestBurst <= 0 {
		return errors.New("capacities must be positive and byte budgets must fit one maximum frame")
	}
	if c.HandshakeTimeout <= 0 || c.IdleTimeout <= 0 || c.WriteTimeout <= 0 || c.RequestTimeout <= 0 || c.ShutdownTimeout <= 0 {
		return errors.New("timeouts must be positive")
	}
	return nil
}

func validateAddress(addr string, allowPublic bool) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return errors.New("invalid port")
	}
	ip := net.ParseIP(host)
	// 要求字面 IP，避免 localhost/DNS 解析到意外的公开地址。
	if ip == nil {
		return errors.New("use an explicit IP address")
	}
	if !allowPublic && !ip.IsLoopback() {
		return errors.New("plaintext listeners must use loopback; configure TLS for public TCP")
	}
	return nil
}
