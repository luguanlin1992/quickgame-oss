// Package sceneregistry 负责将动态场景实例以 etcd 租约登记并在租约失效时通知服务退出。
package sceneregistry

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"example.local/demo/internal/platform/config"
	clientv3 "go.etcd.io/etcd/client/v3"
)

// Room 是可信发现目录中的实例信息；客户端地址只供服务端内部路由使用。
type Room struct {
	RoomID      string `json:"room_id"`
	Name        string `json:"name"`
	RealmID     uint32 `json:"realm_id"`
	Address     string `json:"address"`
	Incarnation string `json:"incarnation"`
}

const (
	maxRegistryOperationTimeout = 5 * time.Second
	// maxLegacyRegistryScan 为仍使用全局 roomKey 的旧进程提供有界迁移读取窗口。
	maxLegacyRegistryScan = 4096
)

// MaxRooms 限制单个区服的房间数，避免目录异常放大内存和健康检查工作量。
const MaxRooms = 64

// Reader 是 etcd Get 的最小接口，便于在不连接外部 etcd 的情况下验证目录解析逻辑。
type Reader interface {
	Get(context.Context, string, ...clientv3.OpOption) (*clientv3.GetResponse, error)
}

// List 读取并验证目录中的房间；realmID 为 0 时读取全部区服，否则只返回指定区服。
func List(ctx context.Context, reader Reader, namespace string, realmID uint32) ([]Room, error) {
	if reader == nil || !validNamespace(namespace) {
		return nil, errors.New("invalid scene registry query")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	queryCtx, cancel := context.WithTimeout(ctx, maxRegistryOperationTimeout)
	defer cancel()
	indexPrefix := roomRealmPrefix(namespace, realmID)
	indexed, err := reader.Get(queryCtx, indexPrefix, clientv3.WithPrefix(), clientv3.WithLimit(MaxRooms+1), clientv3.WithSort(clientv3.SortByKey, clientv3.SortAscend))
	if err != nil {
		return nil, fmt.Errorf("list scene room realm index: %w", err)
	}
	if err := queryCtx.Err(); err != nil {
		return nil, fmt.Errorf("list scene room realm index: %w", err)
	}
	if indexed == nil {
		return nil, errors.New("empty scene room realm index response")
	}
	if len(indexed.Kvs) > MaxRooms || indexed.More {
		return nil, errors.New("scene room realm exceeds limit")
	}
	roomsByID := make(map[string]Room, len(indexed.Kvs))
	for _, kv := range indexed.Kvs {
		id, indexedRealm, err := parseRoomRealmKey(namespace, string(kv.Key))
		if err != nil || realmID != 0 && indexedRealm != realmID {
			return nil, errors.New("invalid scene room realm index key")
		}
		room, err := validateRoomValue(id, kv.Value)
		if err != nil {
			return nil, err
		}
		if room.RealmID != indexedRealm {
			return nil, errors.New("scene room realm index does not match registration")
		}
		if _, exists := roomsByID[id]; exists {
			return nil, errors.New("duplicate global scene room ID")
		}
		roomsByID[id] = room
	}
	// 有界读取旧版全局键，兼容尚未重启升级的登记；新登记也会镜像全局键，因此去重后再按 realm 计数。
	legacy, err := reader.Get(queryCtx, roomPrefix(namespace), clientv3.WithPrefix(), clientv3.WithLimit(maxLegacyRegistryScan+1), clientv3.WithSort(clientv3.SortByKey, clientv3.SortAscend))
	if err != nil {
		return nil, fmt.Errorf("list legacy scene rooms: %w", err)
	}
	if err := queryCtx.Err(); err != nil {
		return nil, fmt.Errorf("list legacy scene rooms: %w", err)
	}
	if legacy == nil {
		return nil, errors.New("empty legacy scene room response")
	}
	if len(legacy.Kvs) > maxLegacyRegistryScan || legacy.More {
		return nil, errors.New("legacy scene room scan exceeds limit")
	}
	for _, kv := range legacy.Kvs {
		id := strings.TrimPrefix(string(kv.Key), roomPrefix(namespace))
		if id == string(kv.Key) || strings.Contains(id, "/") {
			return nil, errors.New("invalid legacy scene room key")
		}
		room, err := validateRoomValue(id, kv.Value)
		if err != nil {
			return nil, err
		}
		if indexedRoom, ok := roomsByID[id]; ok {
			if indexedRoom != room {
				return nil, errors.New("scene room realm index does not match registration")
			}
		} else if realmID == 0 || room.RealmID == realmID {
			roomsByID[id] = room
		}
	}
	if len(roomsByID) > MaxRooms {
		return nil, errors.New("scene room realm exceeds limit")
	}
	rooms := make([]Room, 0, len(roomsByID))
	for _, room := range roomsByID {
		rooms = append(rooms, room)
	}
	sort.Slice(rooms, func(i, j int) bool { return rooms[i].RoomID < rooms[j].RoomID })
	return rooms, nil
}

// Resolve 按房间 ID 与认证区服精确查询并验证登记；客户端提供的 ID 不会被当作地址使用。
func Resolve(ctx context.Context, reader Reader, namespace, roomID string, realmID uint32) (Room, error) {
	if reader == nil || !validNamespace(namespace) || !config.ValidSceneRoomID(roomID) || realmID == 0 {
		return Room{}, errors.New("invalid scene room lookup")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	queryCtx, cancel := context.WithTimeout(ctx, maxRegistryOperationTimeout)
	defer cancel()
	key := roomRealmKey(namespace, realmID, roomID)
	resp, err := reader.Get(queryCtx, key, clientv3.WithLimit(2))
	if err != nil {
		return Room{}, fmt.Errorf("resolve scene room: %w", err)
	}
	if err := queryCtx.Err(); err != nil {
		return Room{}, fmt.Errorf("resolve scene room: %w", err)
	}
	if resp == nil {
		return Room{}, errors.New("empty scene room lookup response")
	}
	if len(resp.Kvs) != 1 || string(resp.Kvs[0].Key) != key {
		// 尚未升级的场景进程仍使用全局 roomKey；继续支持其租约登记。
		key = roomKey(namespace, roomID)
		resp, err = reader.Get(queryCtx, key, clientv3.WithLimit(2))
		if err != nil {
			return Room{}, fmt.Errorf("resolve legacy scene room: %w", err)
		}
		if err := queryCtx.Err(); err != nil {
			return Room{}, fmt.Errorf("resolve legacy scene room: %w", err)
		}
		if resp == nil || len(resp.Kvs) != 1 || string(resp.Kvs[0].Key) != key {
			return Room{}, errors.New("scene room is not registered")
		}
	}
	room, err := validateRoomValue(roomID, resp.Kvs[0].Value)
	if err != nil {
		return Room{}, err
	}
	if room.RealmID != realmID {
		return Room{}, errors.New("scene room belongs to a different realm")
	}
	return room, nil
}

func roomPrefix(namespace string) string {
	return path.Join("/", strings.Trim(namespace, "/"), "scene-rooms") + "/"
}

func roomRealmPrefix(namespace string, realmID uint32) string {
	prefix := path.Join("/", strings.Trim(namespace, "/"), "scene-room-realms") + "/"
	if realmID != 0 {
		return prefix + strconv.FormatUint(uint64(realmID), 10) + "/"
	}
	return prefix
}

func roomRealmKey(namespace string, realmID uint32, roomID string) string {
	return roomRealmPrefix(namespace, realmID) + roomID
}

func roomIDKey(namespace, roomID string) string {
	return path.Join("/", strings.Trim(namespace, "/"), "scene-room-ids", roomID)
}

func parseRoomRealmKey(namespace, key string) (string, uint32, error) {
	suffix := strings.TrimPrefix(key, roomRealmPrefix(namespace, 0))
	parts := strings.Split(suffix, "/")
	if suffix == key || len(parts) != 2 || !config.ValidSceneRoomID(parts[1]) {
		return "", 0, errors.New("invalid scene realm key")
	}
	realm, err := strconv.ParseUint(parts[0], 10, 32)
	if err != nil || realm == 0 {
		return "", 0, errors.New("invalid scene realm key")
	}
	return parts[1], uint32(realm), nil
}

func validateRoomValue(expectedID string, value []byte) (Room, error) {
	var room Room
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.DisallowUnknownFields()
	decodeErr := decoder.Decode(&room)
	if len(value) == 0 || len(value) > 4096 || decodeErr != nil || !config.ValidSceneRoomID(room.RoomID) || room.RoomID != expectedID || strings.TrimSpace(room.Name) == "" || len(room.Name) > 128 || room.RealmID == 0 || room.Incarnation == "" || len(room.Incarnation) > 128 {
		return Room{}, errors.New("invalid scene room registration")
	}
	if decoder.Decode(new(any)) != io.EOF {
		return Room{}, errors.New("invalid scene room registration")
	}
	host, port, err := net.SplitHostPort(room.Address)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return Room{}, errors.New("scene room address must be a loopback IP")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return Room{}, errors.New("scene room address has invalid port")
	}
	return room, nil
}

func validNamespace(namespace string) bool {
	namespace = strings.Trim(namespace, "/")
	if namespace == "" {
		return false
	}
	for _, part := range strings.Split(namespace, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
				return false
			}
		}
	}
	return true
}

// Registration 持有租约 keepalive 生命周期；Close 会先停续租再撤销目录键。
type Registration struct {
	client        *clientv3.Client
	lease         clientv3.LeaseID
	cancel        context.CancelFunc
	done          chan struct{}
	lost          atomic.Bool // 租约已失效时跳过重复撤销，保证停机可重复调用。
	revokeTimeout time.Duration
}

// NewClient 使用场景进程专用的 etcd/TLS 配置；不创建数据库连接。
func NewClient(c config.SceneEtcdConfig) (*clientv3.Client, error) {
	tlsConfig, err := etcdTLS(c)
	if err != nil {
		return nil, err
	}
	return clientv3.New(clientv3.Config{Endpoints: c.Endpoints, TLS: tlsConfig, Username: c.User, Password: c.Password, DialTimeout: c.Timeout})
}

// Start 在监听 socket 已成功绑定后登记房间。相同 room_id 已存在时事务失败且不覆盖旧实例。
func Start(ctx context.Context, client *clientv3.Client, cfg config.SceneConfig, address string, onLeaseLost func()) (*Registration, error) {
	if client == nil || !config.ValidSceneRoomID(cfg.RoomID) || strings.TrimSpace(cfg.RoomName) == "" || cfg.RealmID == 0 || address == "" || cfg.Etcd.LeaseTTL < 2 {
		return nil, errors.New("invalid dynamic scene registration")
	}
	operationTimeout := boundedTimeout(cfg.Etcd.Timeout)
	startCtx, cancelStart := context.WithTimeout(ctx, operationTimeout)
	defer cancelStart()
	incarnation, err := newIncarnation()
	if err != nil {
		return nil, err
	}
	room := Room{RoomID: cfg.RoomID, Name: cfg.RoomName, RealmID: cfg.RealmID, Address: address, Incarnation: incarnation}
	value, err := json.Marshal(room)
	if err != nil {
		return nil, err
	}
	legacyKey := roomKey(cfg.Etcd.Namespace, room.RoomID)
	idKey := roomIDKey(cfg.Etcd.Namespace, room.RoomID)
	realmKey := roomRealmKey(cfg.Etcd.Namespace, room.RealmID, room.RoomID)
	grantStarted := time.Now()
	grant, err := client.Grant(startCtx, cfg.Etcd.LeaseTTL)
	if err != nil {
		return nil, fmt.Errorf("grant scene room lease: %w", err)
	}
	// 三种键共享同一事务与租约：旧版进程仍能发现新房间，而旧版已占用的全局 ID 也会阻止新进程启动。
	resp, err := client.Txn(startCtx).If(clientv3.Compare(clientv3.Version(idKey), "=", 0), clientv3.Compare(clientv3.Version(legacyKey), "=", 0), clientv3.Compare(clientv3.Version(realmKey), "=", 0)).Then(clientv3.OpPut(idKey, room.RoomID, clientv3.WithLease(grant.ID)), clientv3.OpPut(legacyKey, string(value), clientv3.WithLease(grant.ID)), clientv3.OpPut(realmKey, string(value), clientv3.WithLease(grant.ID))).Commit()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("register scene room: %w", err), revokeLease(client, grant.ID, cfg.Etcd.Timeout))
	}
	if !resp.Succeeded {
		return nil, errors.Join(fmt.Errorf("scene room ID %q is already registered", cfg.RoomID), revokeLease(client, grant.ID, cfg.Etcd.Timeout))
	}
	keepCtx, cancel := context.WithCancel(context.Background())
	r := &Registration{client: client, lease: grant.ID, cancel: cancel, done: make(chan struct{}), revokeTimeout: cfg.Etcd.Timeout}
	ready := make(chan error, 1)
	pulse := func(pulseCtx context.Context) (time.Duration, error) {
		resp, err := client.KeepAliveOnce(pulseCtx, grant.ID)
		if err != nil {
			return 0, err
		}
		if resp == nil || resp.TTL <= 0 {
			return 0, errors.New("scene room lease is no longer active")
		}
		return time.Duration(resp.TTL) * time.Second, nil
	}
	go func() {
		defer close(r.done)
		monitorLease(keepCtx, grantStarted, time.Duration(cfg.Etcd.LeaseTTL)*time.Second, pulse, ready, func() {
			r.lost.Store(true)
			if onLeaseLost != nil {
				onLeaseLost()
			}
		})
	}()
	select {
	case err := <-ready:
		if err != nil {
			cancel()
			waitErr := waitMonitor(r.done, operationTimeout)
			return nil, errors.Join(fmt.Errorf("keep scene room lease alive: %w", err), waitErr, revokeLease(client, grant.ID, operationTimeout))
		}
	case <-startCtx.Done():
		cancel()
		waitErr := waitMonitor(r.done, operationTimeout)
		return nil, errors.Join(startCtx.Err(), waitErr, revokeLease(client, grant.ID, operationTimeout))
	}
	if err := startCtx.Err(); err != nil {
		cancel()
		waitErr := waitMonitor(r.done, operationTimeout)
		return nil, errors.Join(err, waitErr, revokeLease(client, grant.ID, operationTimeout))
	}
	return r, nil
}

func waitMonitor(done <-chan struct{}, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		return errors.New("timed out waiting for scene lease monitor to stop")
	}
}

// monitorLease 每次续租都受上次本地保守截止时间约束，心跳阻塞时会在租约可能过期前触发停服。
func monitorLease(ctx context.Context, grantStarted time.Time, ttl time.Duration, pulse func(context.Context) (time.Duration, error), ready chan<- error, onLost func()) {
	started := false
	deadline := grantStarted.Add(ttl - leaseSafetyMargin(ttl))
	lose := func(err error) {
		if !started {
			ready <- err
			return
		}
		if onLost != nil {
			onLost()
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return
		}
		if !time.Now().Before(deadline) {
			lose(errors.New("scene room lease safety deadline reached"))
			return
		}
		requestStarted := time.Now()
		pulseCtx, cancel := context.WithDeadline(ctx, deadline)
		responseTTL, err := pulse(pulseCtx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil || responseTTL <= 0 {
			if err == nil {
				err = errors.New("scene room keepalive returned an invalid TTL")
			}
			lose(err)
			return
		}
		deadline = requestStarted.Add(responseTTL - leaseSafetyMargin(responseTTL))
		if !time.Now().Before(deadline) {
			lose(errors.New("scene room lease response arrived too late"))
			return
		}
		if !started {
			ready <- nil
			started = true
		}
		interval := (responseTTL - leaseSafetyMargin(responseTTL)) / 2
		renewAt := requestStarted.Add(interval)
		wait := time.Until(renewAt)
		if wait <= 0 {
			continue
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return
		}
	}
}

func leaseSafetyMargin(ttl time.Duration) time.Duration {
	margin := ttl / 4
	if margin > time.Second {
		return time.Second
	}
	if margin < 25*time.Millisecond {
		return 25 * time.Millisecond
	}
	return margin
}

func revokeLease(client *clientv3.Client, lease clientv3.LeaseID, timeout time.Duration) error {
	timeout = boundedTimeout(timeout)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, err := client.Revoke(ctx, lease)
	if err != nil {
		return fmt.Errorf("revoke scene room lease: %w", err)
	}
	return nil
}

func boundedTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return 2 * time.Second
	}
	if timeout > maxRegistryOperationTimeout {
		return maxRegistryOperationTimeout
	}
	return timeout
}

// Close 有界撤销登记；撤销失败时租约仍会在 TTL 后自然过期。
func (r *Registration) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.cancel()
	var waitErr error
	select {
	case <-r.done:
	case <-ctx.Done():
		waitErr = ctx.Err()
	}
	if r.lost.Load() {
		return waitErr
	}
	return errors.Join(waitErr, revokeLease(r.client, r.lease, r.revokeTimeout))
}

func roomKey(namespace, roomID string) string {
	return path.Join("/", strings.Trim(namespace, "/"), "scene-rooms", roomID)
}

func newIncarnation() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func etcdTLS(c config.SceneEtcdConfig) (*tls.Config, error) {
	if c.CA == "" && c.Cert == "" && c.Key == "" {
		return nil, nil
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.CA != "" {
		pem, err := os.ReadFile(c.CA)
		if err != nil {
			return nil, fmt.Errorf("read etcd CA: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("invalid etcd CA certificate")
		}
		cfg.RootCAs = pool
	}
	if (c.Cert == "") != (c.Key == "") {
		return nil, errors.New("etcd client certificate and key must be paired")
	}
	if c.Cert != "" {
		cert, err := tls.LoadX509KeyPair(c.Cert, c.Key)
		if err != nil {
			return nil, fmt.Errorf("load etcd client certificate: %w", err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	return cfg, nil
}
