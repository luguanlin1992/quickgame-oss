// Package redis 提供基于 Redis Streams 的有界内部命令队列。
package redis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	redis "github.com/redis/go-redis/v9"
)

const (
	defaultMaxEntries       = 100000
	defaultMaxFailedEntries = 10000
	defaultMaxBodyBytes     = 16 * 1024
	defaultReadBlock        = time.Second
	defaultClaimIdle        = 30 * time.Second
	maxFailureReasonBytes   = 1024
)

// Options 配置隔离的工作队列与失败归档容量。客户端由调用方拥有，本队列不会关闭它。
type Options struct {
	Namespace        string
	Group            string
	MaxEntries       int64
	MaxFailedEntries int64
	MaxBodyBytes     int
	ReadBlock        time.Duration
	ClaimIdle        time.Duration
}

// Queue 将内部命令保存在同一 hash slot 的工作流、失败流和 Lease 元数据中。
type Queue struct {
	client        redis.UniversalClient
	options       Options
	workKey       string
	failedKey     string
	metaKey       string
	locksMu       sync.Mutex
	claimLock     map[string]*sync.Mutex // 每个稳定 Consumer 独立串行化领取与 Lease 登记窗口。
	accepted      atomic.Uint64
	resultUnknown atomic.Uint64
	busy          atomic.Uint64
}

// Stats 是 Redis 队列的只读观测快照；去重和玩家激活计数由各自组件维护。
type Stats struct {
	Queued, Failed, Pending       int64
	OldestPendingAge              time.Duration
	Accepted, ResultUnknown, Busy uint64
}

// NewQueue 创建 Redis 队列；Redis 客户端的连接与生命周期仍由调用方管理。
// 本期只接纳关闭自动重试的 standalone *redis.Client（包括 Sentinel Failover 创建的客户端）；
// ClusterClient 和其他 UniversalClient 会在 Cluster redirect 或自定义重试中重放写脚本，无法保留结果未知语义。
func NewQueue(client redis.UniversalClient, opts Options) (*Queue, error) {
	standalone, ok := client.(*redis.Client)
	if !ok || standalone == nil || standalone.Options().MaxRetries != 0 || !validComponent(opts.Namespace) || !validComponent(opts.Group) {
		return nil, playercmd.ErrInvalid
	}
	if opts.MaxEntries == 0 {
		opts.MaxEntries = defaultMaxEntries
	}
	if opts.MaxFailedEntries == 0 {
		opts.MaxFailedEntries = defaultMaxFailedEntries
	}
	if opts.MaxBodyBytes == 0 {
		opts.MaxBodyBytes = defaultMaxBodyBytes
	}
	if opts.ReadBlock == 0 {
		opts.ReadBlock = defaultReadBlock
	}
	if opts.ClaimIdle == 0 {
		opts.ClaimIdle = defaultClaimIdle
	}
	if opts.MaxEntries < 1 || opts.MaxFailedEntries < 1 || opts.MaxBodyBytes < 1 || opts.ReadBlock < 0 || opts.ClaimIdle <= 0 {
		return nil, playercmd.ErrInvalid
	}
	base := "playercmd:{" + opts.Namespace + "}:"
	return &Queue{
		client:    standalone,
		options:   opts,
		workKey:   base + "work",
		failedKey: base + "failed",
		metaKey:   base + "meta",
		claimLock: make(map[string]*sync.Mutex),
	}, nil
}

func (q *Queue) lockClaim(consumer string) func() {
	q.locksMu.Lock()
	lock := q.claimLock[consumer]
	if lock == nil {
		lock = &sync.Mutex{}
		q.claimLock[consumer] = lock
	}
	q.locksMu.Unlock()
	lock.Lock()
	return lock.Unlock
}

func validComponent(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == ':') {
			return false
		}
	}
	return true
}

// Initialize 建立唯一工作消费组，并拒绝同一 Stream 上的其他消费组。
func (q *Queue) Initialize(ctx context.Context) error {
	groups, err := q.client.XInfoGroups(ctx, q.workKey).Result()
	if err != nil && !strings.Contains(err.Error(), "no such key") && !strings.Contains(err.Error(), "NOGROUP") {
		return fmt.Errorf("inspect player command groups: %w", err)
	}
	if len(groups) == 0 {
		err = q.client.XGroupCreateMkStream(ctx, q.workKey, q.options.Group, "0").Err()
		if err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
			return fmt.Errorf("create player command group: %w", err)
		}
		groups, err = q.client.XInfoGroups(ctx, q.workKey).Result()
		if err != nil {
			return fmt.Errorf("inspect created player command group: %w", err)
		}
	}
	if len(groups) != 1 || groups[0].Name != q.options.Group {
		return fmt.Errorf("%w: queue requires exactly consumer group %q", playercmd.ErrInvalid, q.options.Group)
	}
	return nil
}

// Submit 先检查信封与字节上限，再由 Lua 原子完成容量检查和 XADD。
func (q *Queue) Submit(ctx context.Context, message playercmd.Message) (playercmd.Receipt, error) {
	if err := validateMessage(message, q.options.MaxBodyBytes); err != nil {
		return playercmd.Receipt{}, err
	}
	payload, err := json.Marshal(message)
	if err != nil {
		return playercmd.Receipt{}, playercmd.ErrInvalid
	}
	result, err := admitScript.Run(ctx, q.client, []string{q.workKey}, q.options.MaxEntries, string(payload)).Result()
	if err != nil {
		q.resultUnknown.Add(1)
		return playercmd.Receipt{}, playercmd.ErrResultUnknown
	}
	parts, err := scriptParts(result)
	if err != nil {
		q.resultUnknown.Add(1)
		return playercmd.Receipt{}, playercmd.ErrResultUnknown
	}
	if parts[0] == "BUSY" {
		q.busy.Add(1)
		return playercmd.Receipt{}, playercmd.ErrBusy
	}
	if parts[0] != "OK" || len(parts) < 2 {
		q.resultUnknown.Add(1)
		return playercmd.Receipt{}, playercmd.ErrResultUnknown
	}
	q.accepted.Add(1)
	return playercmd.Receipt{EntryID: parts[1]}, nil
}

// Stats 返回队列长度、pending 年龄和本进程真实观察到的入队结果计数。
func (q *Queue) Stats(ctx context.Context) (Stats, error) {
	if q == nil || ctx == nil {
		return Stats{}, playercmd.ErrInvalid
	}
	queued, err := q.client.XLen(ctx, q.workKey).Result()
	if err != nil {
		return Stats{}, err
	}
	failed, err := q.client.XLen(ctx, q.failedKey).Result()
	if err != nil {
		return Stats{}, err
	}
	pending, err := q.client.XPending(ctx, q.workKey, q.options.Group).Result()
	if err != nil && !strings.Contains(err.Error(), "NOGROUP") {
		return Stats{}, err
	}
	stats := Stats{Queued: queued, Failed: failed, Accepted: q.accepted.Load(), ResultUnknown: q.resultUnknown.Load(), Busy: q.busy.Load()}
	if pending != nil {
		stats.Pending = pending.Count
	}
	if stats.Pending > 0 {
		oldest, err := q.client.XPendingExt(ctx, &redis.XPendingExtArgs{Stream: q.workKey, Group: q.options.Group, Start: "-", End: "+", Count: 1}).Result()
		if err != nil {
			return Stats{}, err
		}
		if len(oldest) != 0 {
			parts := strings.SplitN(oldest[0].ID, "-", 2)
			if len(parts) == 2 {
				if created, parseErr := strconv.ParseInt(parts[0], 10, 64); parseErr == nil {
					stats.OldestPendingAge = time.Since(time.UnixMilli(created))
					if stats.OldestPendingAge < 0 {
						stats.OldestPendingAge = 0
					}
				}
			}
		}
	}
	return stats, nil
}

func validateMessage(message playercmd.Message, maxBody int) error {
	return playercmd.ValidateMessage(message, maxBody)
}

// Read 阻塞至新任务到达或达到读取批量限制，pending 元消息只在确认当前消费者仍持有时签发。
func (q *Queue) Read(ctx context.Context, consumer string, count int) ([]playercmd.Entry, error) {
	if !validComponent(consumer) || count < 1 {
		return nil, playercmd.ErrInvalid
	}
	unlock := q.lockClaim(consumer)
	defer unlock()
	streams, err := q.client.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group: q.options.Group, Consumer: consumer, Streams: []string{q.workKey, ">"}, Count: int64(count), Block: q.options.ReadBlock,
	}).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return q.leaseMessages(ctx, consumer, flatten(streams), true)
}

// Recover 使用 Redis 保存的 XAUTOCLAIM 游标公平扫描超时 pending，并避开尚未到期的退避项。
func (q *Queue) Recover(ctx context.Context, consumer string, count int) ([]playercmd.Entry, error) {
	if !validComponent(consumer) || count < 1 {
		return nil, playercmd.ErrInvalid
	}
	unlock := q.lockClaim(consumer)
	defer unlock()
	cursor, err := q.client.HGet(ctx, q.metaKey, "recover-cursor").Result()
	if errors.Is(err, redis.Nil) {
		cursor = "0-0"
	} else if err != nil {
		return nil, err
	}
	messages, next, err := q.client.XAutoClaim(ctx, &redis.XAutoClaimArgs{
		Stream: q.workKey, Group: q.options.Group, Consumer: consumer,
		MinIdle: q.options.ClaimIdle, Start: cursor, Count: int64(count),
	}).Result()
	if err != nil {
		return nil, err
	}
	if next == "" {
		next = "0-0"
	}
	if err := setCursorScript.Run(ctx, q.client, []string{q.metaKey}, next).Err(); err != nil {
		return nil, playercmd.ErrResultUnknown
	}
	return q.leaseMessages(ctx, consumer, messages, false)
}

func (q *Queue) leaseMessages(ctx context.Context, consumer string, messages []redis.XMessage, freshRead bool) ([]playercmd.Entry, error) {
	entries := make([]playercmd.Entry, 0, len(messages))
	for _, message := range messages {
		payload, ok := message.Values["payload"].(string)
		if !ok {
			payload = ""
		}
		lease, err := registerLeaseScript.Run(ctx, q.client, []string{q.workKey, q.metaKey},
			q.options.Group, message.ID, consumer, time.Now().UnixMilli(), q.options.ClaimIdle.Milliseconds(), boolString(freshRead)).Result()
		if err != nil {
			return nil, playercmd.ErrResultUnknown
		}
		parts, err := scriptParts(lease)
		if err != nil {
			return nil, playercmd.ErrResultUnknown
		}
		if parts[0] == "STALE" || parts[0] == "NOT_DUE" {
			continue
		}
		if len(parts) < 3 || parts[0] != "OK" {
			return nil, playercmd.ErrResultUnknown
		}
		attempt, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return nil, playercmd.ErrResultUnknown
		}
		entry := playercmd.Entry{ID: message.ID, Attempt: attempt, Lease: parts[2], Consumer: consumer, RawPayload: []byte(payload)}
		var decoded playercmd.Message
		if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
			entry.InvalidReason = "malformed command envelope"
		} else if err := validateMessage(decoded, q.options.MaxBodyBytes); err != nil {
			entry.InvalidReason = "invalid command envelope"
		} else {
			entry.Message = decoded
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func boolString(value bool) string {
	if value {
		return "1"
	}
	return "0"
}

func flatten(streams []redis.XStream) []redis.XMessage {
	var messages []redis.XMessage
	for _, stream := range streams {
		messages = append(messages, stream.Messages...)
	}
	return messages
}

// Retry 为当前 Lease 写入退避时间，并移交给内部等待消费者以便到期后公平重领。
func (q *Queue) Retry(ctx context.Context, entry playercmd.Entry, due time.Time, reason string) error {
	if err := q.validateEntry(entry); err != nil {
		return err
	}
	result, err := retryScript.Run(ctx, q.client, []string{q.workKey, q.metaKey},
		q.options.Group, entry.ID, entry.Attempt, entry.Consumer, entry.Lease,
		due.UnixMilli(), clipReason(reason), q.options.ClaimIdle.Milliseconds()).Result()
	return q.finishResult(result, err)
}

// Complete 原子确认并删除已明确完成的命令；旧 Lease 会被忽略。
func (q *Queue) Complete(ctx context.Context, entry playercmd.Entry) error {
	if err := q.validateEntry(entry); err != nil {
		return err
	}
	result, err := completeScript.Run(ctx, q.client, []string{q.workKey, q.metaKey},
		q.options.Group, entry.ID, entry.Attempt, entry.Consumer, entry.Lease).Result()
	return q.finishResult(result, err)
}

// Fail 在失败流有容量后原子归档原始 payload、ACK 并删除源消息。
func (q *Queue) Fail(ctx context.Context, entry playercmd.Entry, reason string) error {
	if err := q.validateEntry(entry); err != nil {
		return err
	}
	result, err := failScript.Run(ctx, q.client, []string{q.workKey, q.metaKey, q.failedKey},
		q.options.Group, entry.ID, entry.Attempt, entry.Consumer, entry.Lease,
		q.options.MaxFailedEntries, string(entry.RawPayload), clipReason(reason)).Result()
	return q.finishResult(result, err)
}

func (q *Queue) validateEntry(entry playercmd.Entry) error {
	if entry.ID == "" || entry.Attempt <= 0 || entry.Lease == "" || entry.Consumer == "" {
		return playercmd.ErrInvalid
	}
	return nil
}

func (q *Queue) finishResult(result interface{}, err error) error {
	if err != nil {
		return playercmd.ErrResultUnknown
	}
	parts, err := scriptParts(result)
	if err != nil {
		return playercmd.ErrResultUnknown
	}
	switch parts[0] {
	case "OK", "STALE":
		return nil
	case "BUSY":
		return playercmd.ErrBusy
	default:
		return playercmd.ErrResultUnknown
	}
}

func scriptParts(result interface{}) ([]string, error) {
	values, ok := result.([]interface{})
	if !ok || len(values) == 0 {
		return nil, fmt.Errorf("invalid Redis script result %T", result)
	}
	parts := make([]string, len(values))
	for i, value := range values {
		switch v := value.(type) {
		case string:
			parts[i] = v
		case []byte:
			parts[i] = string(v)
		default:
			parts[i] = fmt.Sprint(v)
		}
	}
	return parts, nil
}

func clipReason(reason string) string {
	if len(reason) > maxFailureReasonBytes {
		return reason[:maxFailureReasonBytes]
	}
	return reason
}
