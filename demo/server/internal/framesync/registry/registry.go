// Package registry 在 etcd 注册并查询可供客户端连接的帧同步实例。
package registry

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"pj0.local/server/internal/platform/config"
)

const (
	leaseTTL         = 15
	operationTimeout = 2 * time.Second
	renewInterval    = 5 * time.Second
	retryInterval    = 2 * time.Second
)

var validNamespace = regexp.MustCompile(`^[a-zA-Z0-9_-]+(/[a-zA-Z0-9_-]+)*$`)

type Directory struct {
	client   *clientv3.Client
	prefix   string
	close    sync.Once
	closeErr error
}

func New(endpoints []string, namespace string) (*Directory, error) {
	if namespace == "" {
		namespace = config.DefaultEtcdNamespace
	}
	namespace = strings.Trim(namespace, "/")
	if !validNamespace.MatchString(namespace) {
		return nil, errors.New("GAME_ETCD_NAMESPACE 必须为有效的 etcd 命名空间")
	}
	client, err := clientv3.New(clientv3.Config{Endpoints: endpoints, DialTimeout: operationTimeout})
	if err != nil {
		return nil, fmt.Errorf("创建帧同步 etcd 客户端: %w", err)
	}
	return &Directory{client: client, prefix: "/" + namespace + "/framesync/"}, nil
}

func (d *Directory) Close() error {
	if d == nil {
		return nil
	}
	d.close.Do(func() { d.closeErr = d.client.Close() })
	return d.closeErr
}

// List 使用线性一致读取，只返回有效租约下的可连接地址。
func (d *Directory) List(ctx context.Context) ([]config.FrameSyncEndpoints, error) {
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	result, err := d.client.Get(ctx, d.prefix, clientv3.WithPrefix(), clientv3.WithSort(clientv3.SortByKey, clientv3.SortAscend))
	if err != nil {
		return nil, fmt.Errorf("查询帧同步实例: %w", err)
	}
	var nodes []config.FrameSyncEndpoints
	seen := make(map[config.FrameSyncEndpoints]bool)
	for _, entry := range result.Kvs {
		var address config.FrameSyncEndpoints
		if entry.Lease == 0 || json.Unmarshal(entry.Value, &address) != nil {
			continue
		}
		address, err := config.ParseFrameSyncEndpoints(address.WebSocketURL, address.KCPURL)
		if err == nil && !seen[address] {
			seen[address] = true
			nodes = append(nodes, address)
		}
	}
	return nodes, nil
}

// Run 为当前进程发布一个实例。etcd 恢复后重新注册，进程退出时撤销租约。
func (d *Directory) Run(ctx context.Context, address config.FrameSyncEndpoints) {
	key := d.prefix + rand.Text()
	value, _ := json.Marshal(address)
	for ctx.Err() == nil {
		if err := d.publish(ctx, key, string(value)); err != nil && ctx.Err() == nil {
			slog.Warn("帧同步服务注册中断，将重试", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retryInterval):
		}
	}
}

func (d *Directory) publish(ctx context.Context, key, value string) error {
	lease, err := d.register(ctx, key, value)
	if lease != 0 {
		defer func() {
			cleanup, cancel := context.WithTimeout(context.Background(), operationTimeout)
			defer cancel()
			_, _ = d.client.Revoke(cleanup, lease)
		}()
	}
	if err != nil {
		return err
	}
	slog.Info("帧同步服务已注册", "key", key)
	ticker := time.NewTicker(renewInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			operation, cancel := context.WithTimeout(ctx, operationTimeout)
			_, err := d.client.KeepAliveOnce(operation, lease)
			cancel()
			if err != nil {
				return err
			}
		}
	}
}

func (d *Directory) register(ctx context.Context, key, value string) (clientv3.LeaseID, error) {
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	lease, err := d.client.Grant(ctx, leaseTTL)
	if err != nil {
		return 0, err
	}
	_, err = d.client.Put(ctx, key, value, clientv3.WithLease(lease.ID))
	return lease.ID, err
}
