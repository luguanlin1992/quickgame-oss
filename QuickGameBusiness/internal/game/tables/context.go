// Package tables 在单条命令的 context 中固定策划快照，不提供全局查询入口。
package tables

import (
	"context"
	generated "example.local/demo/gen/tables"
)

type snapshotKey struct{}

// WithSnapshot 将不可变策划配置快照绑定到单条命令的 context。
func WithSnapshot(ctx context.Context, s generated.Snapshot) context.Context {
	return context.WithValue(ctx, snapshotKey{}, s)
}

// FromContext 返回值副本；玩家 handler 内始终绑定有效版本，测试可用 WithSnapshot 注入。
func FromContext(ctx context.Context) generated.Snapshot {
	s, _ := ctx.Value(snapshotKey{}).(generated.Snapshot)
	return s
}
