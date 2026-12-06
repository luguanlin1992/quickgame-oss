// Package bootstrap 将常用游戏服务依赖装配为可启动应用。
package bootstrap

import (
	"context"
	"errors"
	"io/fs"
	"reflect"
	"sync"
	"sync/atomic"
)

type snapshotBox[T any] struct{ value T }
type snapshotKey struct{}

// SnapshotFromContext 返回当前请求固定的配置快照。
func SnapshotFromContext[T any](ctx context.Context) (T, bool) {
	var zero T
	if ctx == nil {
		return zero, false
	}
	box, ok := ctx.Value(snapshotKey{}).(snapshotBox[T])
	if !ok {
		return zero, false
	}
	return box.value, true
}

type configStore[T any] struct {
	current  atomic.Pointer[snapshotBox[T]]
	reloadMu sync.Mutex
	version  func(T) string
}

func (c *configStore[T]) load() T { return c.current.Load().value }
func (c *configStore[T]) pin(ctx context.Context) context.Context {
	if _, ok := ctx.Value(snapshotKey{}).(snapshotBox[T]); ok {
		return ctx
	}
	return context.WithValue(ctx, snapshotKey{}, *c.current.Load())
}

// repin 合并自定义 context 的取消链和值与请求已固定的配置版本。
func (c *configStore[T]) repin(pinned, derived context.Context) context.Context {
	box, ok := pinned.Value(snapshotKey{}).(snapshotBox[T])
	if !ok {
		return derived
	}
	return context.WithValue(derived, snapshotKey{}, box)
}
func (c *configStore[T]) reload(fsys fs.FS, loader func(fs.FS) (T, error)) error {
	c.reloadMu.Lock()
	defer c.reloadMu.Unlock()
	next, err := loader(fsys)
	if err != nil {
		return err
	}
	v := reflect.ValueOf(next)
	if !v.IsValid() {
		return errors.New("snapshot loader returned nil")
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		if v.IsNil() {
			return errors.New("snapshot loader returned nil")
		}
	}
	if c.version == nil || c.version(next) == "" {
		return errors.New("snapshot version is required")
	}
	c.current.Store(&snapshotBox[T]{next})
	return nil
}
