package config

import (
	"errors"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// PushConfig 显式启用跨节点在线通知；Endpoints 为空时不连接 etcd。
type PushConfig struct {
	Endpoints                                         []string
	Namespace                                         string // etcd 项目/环境隔离前缀。
	RPCAddr, RPCAdvertise, RPCKey                     string // gRPC 监听地址、可达 URL（http/https 表示是否 TLS）和独立内部认证密钥。
	RPCCert, RPCPrivateKey, RPCCA                     string // 内部服务端证书/私钥与客户端信任根。
	EtcdCA, EtcdCert, EtcdKey, EtcdUser, EtcdPassword string // etcd TLS/认证，不得记录密码。
	LeaseTTL                                          int64
	MaxInFlight, MaxMessages, MaxBytes                int // 有界投递并发及每业务命令的通知预算。
	Timeout                                           time.Duration
}

// Enabled 只由 endpoints 决定是否装配跨节点能力。
func (c PushConfig) Enabled() bool { return len(c.Endpoints) > 0 }

// Validate 拒绝不完整部署；非回环内部通信必须使用 TLS。
func (c PushConfig) Validate(hasDatabase bool) error {
	if !c.Enabled() {
		return nil
	}
	if !hasDatabase || c.Namespace == "" || len(c.RPCKey) < 32 || c.LeaseTTL < 2 || c.MaxInFlight <= 0 || c.MaxMessages <= 0 || c.MaxBytes <= 0 || c.Timeout <= 0 {
		return errors.New("incomplete or invalid push configuration")
	}
	for _, part := range strings.Split(strings.Trim(c.Namespace, "/"), "/") {
		if part == "" || part == "." || part == ".." {
			return errors.New("invalid push namespace")
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
				return errors.New("invalid push namespace")
			}
		}
	}
	if (c.RPCCert == "") != (c.RPCPrivateKey == "") || (c.EtcdCert == "") != (c.EtcdKey == "") {
		return errors.New("TLS certificate and key must be paired")
	}
	if err := validateAddress(c.RPCAddr, c.RPCCert != ""); err != nil {
		return err
	}
	u, err := url.Parse(c.RPCAdvertise)
	if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("invalid RPC advertise URL")
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		return errors.New("RPC advertise requires IP and port")
	}
	ip := net.ParseIP(host)
	p, e := strconv.Atoi(port)
	if ip == nil || ip.IsUnspecified() || e != nil || p <= 0 || p > 65535 {
		return errors.New("invalid RPC advertise address")
	}
	if c.RPCCert != "" {
		if u.Scheme != "https" {
			return errors.New("RPC TLS requires https advertise")
		}
	} else if u.Scheme != "http" || !ip.IsLoopback() {
		return errors.New("non-loopback RPC requires TLS")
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
func loadPush() (PushConfig, error) {
	c := PushConfig{Namespace: "game/dev", LeaseTTL: 30, MaxInFlight: 64, MaxMessages: 16, MaxBytes: 256 << 10, Timeout: 2 * time.Second}
	if raw := strings.TrimSpace(os.Getenv("GAME_ETCD_ENDPOINTS")); raw != "" {
		for _, v := range strings.Split(raw, ",") {
			c.Endpoints = append(c.Endpoints, strings.TrimSpace(v))
		}
	}
	for name, dst := range map[string]*string{"GAME_ETCD_NAMESPACE": &c.Namespace, "GAME_PUSH_RPC_ADDR": &c.RPCAddr, "GAME_PUSH_RPC_ADVERTISE": &c.RPCAdvertise, "GAME_PUSH_RPC_KEY": &c.RPCKey, "GAME_PUSH_RPC_CERT": &c.RPCCert, "GAME_PUSH_RPC_TLS_KEY": &c.RPCPrivateKey, "GAME_PUSH_RPC_CA": &c.RPCCA, "GAME_ETCD_CA": &c.EtcdCA, "GAME_ETCD_CERT": &c.EtcdCert, "GAME_ETCD_KEY": &c.EtcdKey, "GAME_ETCD_USER": &c.EtcdUser, "GAME_ETCD_PASSWORD": &c.EtcdPassword} {
		if v, ok := os.LookupEnv(name); ok {
			*dst = v
		}
	}
	for name, dst := range map[string]*int{"GAME_PUSH_MAX_IN_FLIGHT": &c.MaxInFlight, "GAME_PUSH_MAX_MESSAGES": &c.MaxMessages, "GAME_PUSH_MAX_BYTES": &c.MaxBytes} {
		if v, ok := os.LookupEnv(name); ok {
			n, err := strconv.Atoi(v)
			if err != nil {
				return c, errors.New("invalid push integer option")
			}
			*dst = n
		}
	}
	if v, ok := os.LookupEnv("GAME_ETCD_LEASE_TTL"); ok {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return c, err
		}
		c.LeaseTTL = n
	}
	if v, ok := os.LookupEnv("GAME_PUSH_TIMEOUT"); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, err
		}
		c.Timeout = d
	}
	return c, nil
}
