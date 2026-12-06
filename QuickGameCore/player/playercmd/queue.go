package playercmd

import (
	"context"
	"time"
)

// Entry 是队列中一次已领取的投递尝试。Lease 与 Attempt 一同构成 fencing token；
// 旧尝试只能成为空操作，不能 ACK、归档或改写新尝试的退避状态。
type Entry struct {
	ID      string
	Message Message
	Attempt int64
	Lease   string
	// Consumer 是领取此 Lease 的消费名，用于终结脚本校验 PEL 所有者。
	Consumer string
	// RawPayload 保留 Stream 中原始序列化信封，坏消息归档时不能丢弃正文。
	RawPayload    []byte
	InvalidReason string
}

// Queue 定义内部命令的有界接纳、消费、恢复与终结行为。
type Queue interface {
	Sender
	Read(context.Context, string, int) ([]Entry, error)
	Recover(context.Context, string, int) ([]Entry, error)
	Retry(context.Context, Entry, time.Time, string) error
	Complete(context.Context, Entry) error
	Fail(context.Context, Entry, string) error
}
