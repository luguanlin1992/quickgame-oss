package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// SceneSubscriptionLimit 限制 demo 进程可缓存的场景成员订阅总量。
const SceneSubscriptionLimit = 65536

const (
	maxScenePlayersPerRealm = 1024
	maxSceneCount           = 256
	maxBattleSpawnSlots     = 192 // 16×12 出生网格要求每位可加入成员都有唯一格点。
)

// SceneConfig 描述可选 demo 场景连接及独立内存服务的运行参数。
type SceneConfig struct {
	Addr               string          // 独立服务监听地址或 demo 客户端目标，只允许 loopback IP。
	MapFile            string          // 可选房间地图文件路径，相对 QuickGameBusiness 工作目录解析。
	PProfAddr          string          // 独立 scene-server 的 pprof loopback 地址；仅独立服务读取。
	Discovery          bool            // demo 启用房间目录查询；动态模式不依赖单个固定 Addr。
	RoomID             string          // 动态发现模式下的稳定房间 ID；空值表示兼容旧单实例模式。
	RoomName           string          // 动态房间展示名。
	RealmID            uint32          // 动态房间唯一服务的区服。
	Etcd               SceneEtcdConfig // 动态登记使用的 etcd 连接参数，不含数据库配置。
	Key                string          // 与 GAME_AUTH_KEY 不同的内部 Bearer 密钥，不应写入日志。
	Timeout            time.Duration   // RPC 单次调用和 GracefulStop 上限。
	MaxInFlight        int             // 场景 RPC 同时执行的 unary 请求数上限。
	MaxBytes           int             // 单条 protobuf 请求与响应的字节上限。
	MaxPlayersPerRealm int             // 每区服场景成员容量。
	MaxScenes          int             // 进程内已创建区服场景容量。
	MaxReplayRecords   int             // 防重放身份记录容量。
}

// SceneEtcdConfig 复用 GAME_ETCD_* 连接、TLS 与认证配置，供纯场景进程登记房间。
type SceneEtcdConfig struct {
	Endpoints                                []string
	Namespace, CA, Cert, Key, User, Password string
	LeaseTTL                                 int64
	Timeout                                  time.Duration
}

func loadSceneConfig() (SceneConfig, error) {
	c := SceneConfig{Addr: os.Getenv("GAME_SCENE_ADDR"), MapFile: strings.TrimSpace(os.Getenv("GAME_SCENE_MAP_FILE")), Key: os.Getenv("GAME_SCENE_RPC_KEY"), Timeout: time.Second, MaxInFlight: 64, MaxBytes: 256 << 10, MaxPlayersPerRealm: 32, MaxScenes: 16, MaxReplayRecords: 10000}
	if raw := strings.TrimSpace(os.Getenv("GAME_SCENE_DISCOVERY")); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return c, errors.New("GAME_SCENE_DISCOVERY must be boolean")
		}
		c.Discovery = value
		if value {
			p, err := loadPush()
			if err != nil {
				return c, err
			}
			c.Etcd = SceneEtcdConfig{Endpoints: p.Endpoints, Namespace: p.Namespace, CA: p.EtcdCA, Cert: p.EtcdCert, Key: p.EtcdKey, User: p.EtcdUser, Password: p.EtcdPassword, LeaseTTL: p.LeaseTTL, Timeout: p.Timeout}
		}
	}
	c.RoomID, c.RoomName = os.Getenv("GAME_SCENE_ROOM_ID"), os.Getenv("GAME_SCENE_ROOM_NAME")
	if raw := strings.TrimSpace(os.Getenv("GAME_SCENE_REALM_ID")); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			return c, errors.New("GAME_SCENE_REALM_ID must be a positive uint32")
		}
		c.RealmID = uint32(n)
	}
	if c.RoomID != "" || c.RoomName != "" || c.RealmID != 0 {
		p, err := loadPush()
		if err != nil {
			return c, err
		}
		c.Etcd = SceneEtcdConfig{Endpoints: p.Endpoints, Namespace: p.Namespace, CA: p.EtcdCA, Cert: p.EtcdCert, Key: p.EtcdKey, User: p.EtcdUser, Password: p.EtcdPassword, LeaseTTL: p.LeaseTTL, Timeout: p.Timeout}
	}
	for name, dst := range map[string]*int{
		"GAME_SCENE_MAX_IN_FLIGHT": &c.MaxInFlight, "GAME_SCENE_MAX_BYTES": &c.MaxBytes,
		"GAME_SCENE_MAX_PLAYERS": &c.MaxPlayersPerRealm, "GAME_SCENE_MAX_SCENES": &c.MaxScenes,
		"GAME_SCENE_MAX_REPLAY_RECORDS": &c.MaxReplayRecords,
	} {
		if v, ok := os.LookupEnv(name); ok {
			n, err := strconv.Atoi(v)
			if err != nil {
				return c, fmt.Errorf("%s must be an integer", name)
			}
			*dst = n
		}
	}
	if v, ok := os.LookupEnv("GAME_SCENE_TIMEOUT"); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, errors.New("GAME_SCENE_TIMEOUT must be a duration")
		}
		c.Timeout = d
	}
	return c, nil
}

// LoadSceneConfig 为独立场景进程加载配置，不连接数据库或推送服务；动态模式仅读取共享 etcd 参数。
func LoadSceneConfig() (SceneConfig, error) {
	c, err := loadSceneConfig()
	if err != nil {
		return c, err
	}
	if c.Addr == "" {
		c.Addr = "127.0.0.1:9020"
	}
	if raw, ok := os.LookupEnv("GAME_PPROF"); ok {
		enabled, parseErr := strconv.ParseBool(raw)
		if parseErr != nil {
			return c, errors.New("GAME_PPROF must be boolean")
		}
		if enabled {
			c.PProfAddr = strings.TrimSpace(os.Getenv("GAME_SCENE_PPROF_ADDR"))
			host, port, splitErr := net.SplitHostPort(c.PProfAddr)
			ip := net.ParseIP(host)
			portNum, portErr := strconv.Atoi(port)
			if splitErr != nil || ip == nil || !ip.IsLoopback() || portErr != nil || portNum < 1 || portNum > 65535 {
				return c, errors.New("GAME_SCENE_PPROF_ADDR must be a loopback IP and valid TCP port when GAME_PPROF is true")
			}
		}
	}
	if err := c.Validate(true, os.Getenv("GAME_AUTH_KEY")); err != nil {
		return c, err
	}
	return c, nil
}

// Validate 根据 required 区分独立服务和未启用场景的 demo；启用时必须具备 loopback 地址和独立密钥。
func (c SceneConfig) Validate(required bool, authKey string) error {
	dynamic := c.RoomID != "" || c.RoomName != "" || c.RealmID != 0
	if dynamic {
		if !ValidSceneRoomID(c.RoomID) || strings.TrimSpace(c.RoomName) == "" || c.RealmID == 0 || len(c.Etcd.Endpoints) == 0 {
			return errors.New("dynamic scene requires valid room ID, name, realm, and etcd endpoints")
		}
		if len(c.RoomName) > 128 {
			return errors.New("scene room name exceeds 128 bytes")
		}
		if err := validateSceneEtcd(c.Etcd); err != nil {
			return err
		}
	}
	if c.Discovery && (required || c.Addr != "" || len(c.Etcd.Endpoints) == 0 || len(c.Key) < 32 || c.Key == authKey) {
		return errors.New("invalid scene discovery configuration")
	}
	if !required && c.Discovery && c.Addr == "" {
		if err := validateSceneEtcd(c.Etcd); err != nil {
			return err
		}
		if c.Timeout <= 0 || c.MaxInFlight <= 0 || c.MaxBytes <= 0 || c.MaxPlayersPerRealm <= 0 || c.MaxScenes <= 0 || c.MaxReplayRecords <= 0 || c.MaxPlayersPerRealm > maxScenePlayersPerRealm || c.MaxPlayersPerRealm > maxBattleSpawnSlots || c.MaxScenes > maxSceneCount || c.MaxPlayersPerRealm > int(^uint(0)>>1)/c.MaxScenes || c.MaxPlayersPerRealm*c.MaxScenes > SceneSubscriptionLimit {
			return errors.New("invalid scene discovery limits")
		}
		return nil
	}
	if !required && c.Addr == "" && !c.Discovery {
		if c.Key != "" {
			return errors.New("GAME_SCENE_RPC_KEY requires GAME_SCENE_ADDR")
		}
		return nil
	}
	if c.Addr == "" || len(c.Key) < 32 || c.Key == authKey || c.Timeout <= 0 || c.MaxInFlight <= 0 || c.MaxBytes <= 0 || c.MaxPlayersPerRealm <= 0 || c.MaxScenes <= 0 || c.MaxReplayRecords <= 0 {
		return errors.New("incomplete or invalid scene RPC configuration")
	}
	if c.MaxPlayersPerRealm > maxScenePlayersPerRealm || c.MaxPlayersPerRealm > maxBattleSpawnSlots || c.MaxScenes > maxSceneCount || c.MaxPlayersPerRealm > int(^uint(0)>>1)/c.MaxScenes || c.MaxPlayersPerRealm*c.MaxScenes > SceneSubscriptionLimit {
		return errors.New("scene subscription capacity exceeds configured bounds")
	}
	host, port, err := net.SplitHostPort(c.Addr)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	p, err := strconv.Atoi(port)
	if err != nil || p <= 0 || p > 65535 || ip == nil || !ip.IsLoopback() {
		return errors.New("scene RPC must use a loopback IP and valid port")
	}
	return nil
}

func validateSceneEtcd(c SceneEtcdConfig) error {
	if len(c.Endpoints) == 0 || c.Namespace == "" || c.LeaseTTL < 2 || c.Timeout <= 0 {
		return errors.New("incomplete scene etcd configuration")
	}
	if (c.Cert == "") != (c.Key == "") {
		return errors.New("etcd client certificate and key must be paired")
	}
	for _, part := range strings.Split(strings.Trim(c.Namespace, "/"), "/") {
		if part == "" || part == "." || part == ".." {
			return errors.New("invalid etcd namespace")
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
				return errors.New("invalid etcd namespace")
			}
		}
	}
	for _, endpoint := range c.Endpoints {
		u, err := url.Parse(endpoint)
		if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("invalid etcd endpoint")
		}
		if u.Scheme == "http" {
			ip := net.ParseIP(u.Hostname())
			if ip == nil || !ip.IsLoopback() {
				return errors.New("non-loopback etcd requires TLS")
			}
		}
	}
	return nil
}

// ValidSceneRoomID 检查登记键采用的短 ASCII 标识，避免路径分隔符和 etcd 前缀逃逸。
func ValidSceneRoomID(id string) bool {
	if id == "" || len(id) > 96 || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}
