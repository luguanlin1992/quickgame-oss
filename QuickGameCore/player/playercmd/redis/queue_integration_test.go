package redis

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	redis "github.com/redis/go-redis/v9"
)

func testQueue(t *testing.T, configure func(*Options)) (*Queue, *redis.Client) {
	return testQueueWithHook(t, configure, nil)
}

func testQueueWithHook(t *testing.T, configure func(*Options), addHook func(*redis.Client)) (*Queue, *redis.Client) {
	t.Helper()
	raw := os.Getenv("GAME_TEST_REDIS_URL")
	if raw == "" {
		t.Skip("GAME_TEST_REDIS_URL must point to the isolated Redis test instance")
	}
	options, err := redis.ParseURL(raw)
	if err != nil || options == nil {
		t.Fatalf("invalid GAME_TEST_REDIS_URL")
	}
	options.MaxRetries = -1
	client := redis.NewClient(options)
	if addHook != nil {
		addHook(client)
	}
	return initTestQueue(t, client, configure)
}

func initTestQueue(t *testing.T, client *redis.Client, configure func(*Options)) (*Queue, *redis.Client) {
	t.Helper()
	t.Cleanup(func() { _ = client.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatalf("configured isolated test Redis is unavailable: %v", err)
	}
	var suffix uint64
	suffix = uint64(time.Now().UnixNano())
	var opts Options
	opts.Namespace = fmt.Sprintf("playercmd-test-%x", suffix)
	opts.Group = "workers"
	opts.MaxEntries = 4
	opts.MaxFailedEntries = 4
	opts.MaxBodyBytes = 1024
	opts.ReadBlock = 20 * time.Millisecond
	opts.ClaimIdle = time.Second
	if configure != nil {
		configure(&opts)
	}
	q, err := NewQueue(client, opts)
	if err != nil {
		t.Fatalf("NewQueue: %v", err)
	}
	if err := q.Initialize(ctx); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), time.Second)
		defer cleanCancel()
		_ = client.Del(cleanCtx, q.workKey, q.failedKey, q.metaKey).Err()
	})
	return q, client
}

func testMessage(n int) playercmd.Message {
	return playercmd.Message{
		Version:     playercmd.Version,
		Source:      ownership.Key{RealmID: 1, PlayerID: 10},
		Target:      ownership.Key{RealmID: 1, PlayerID: int64(20 + n)},
		Command:     playercmd.InternalCommandMin,
		OperationID: fmt.Sprintf("operation-%d", n),
		CreatedAt:   time.Now().UTC(),
		Body:        []byte{0xff, byte(n)},
	}
}

func TestNewQueueRequiresRetriesDisabledStandaloneClient(t *testing.T) {
	options := &redis.Options{Addr: "127.0.0.1:1"}
	defaults := redis.NewClient(options)
	defer defaults.Close()
	if _, err := NewQueue(defaults, Options{Namespace: "default-retries", Group: "workers"}); !errors.Is(err, playercmd.ErrInvalid) {
		t.Fatalf("client with automatic retries should be rejected, got %v", err)
	}

	options.MaxRetries = -1
	noRetry := redis.NewClient(options)
	defer noRetry.Close()
	if _, err := NewQueue(noRetry, Options{Namespace: "no-retries", Group: "workers"}); err != nil {
		t.Fatalf("client with automatic retries disabled should be accepted: %v", err)
	}

	cluster := redis.NewClusterClient(&redis.ClusterOptions{Addrs: []string{"127.0.0.1:1"}, MaxRedirects: -1})
	defer cluster.Close()
	if _, err := NewQueue(cluster, Options{Namespace: "cluster", Group: "workers"}); !errors.Is(err, playercmd.ErrInvalid) {
		t.Fatalf("ClusterClient should be rejected, got %v", err)
	}
}

func TestQueueAdmissionBounded(t *testing.T) {
	q, client := testQueue(t, func(o *Options) { o.MaxEntries = 3 })
	const writers = 32
	var accepted atomic.Int32
	var busy atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_, err := q.Submit(context.Background(), testMessage(n))
			switch {
			case err == nil:
				accepted.Add(1)
			case errors.Is(err, playercmd.ErrBusy):
				busy.Add(1)
			default:
				t.Errorf("Submit unexpected error: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if got := accepted.Load(); got != 3 || busy.Load() != writers-3 {
		t.Fatalf("accepted=%d busy=%d, want 3 and %d", got, busy.Load(), writers-3)
	}
	if got, err := client.XLen(context.Background(), q.workKey).Result(); err != nil || got != 3 {
		t.Fatalf("XLEN=%d err=%v, want exactly 3", got, err)
	}
}

func TestQueueStatsReportsPendingAgeAndLocalSubmitResults(t *testing.T) {
	q, _ := testQueue(t, nil)
	if _, err := q.Submit(context.Background(), testMessage(1)); err != nil {
		t.Fatal(err)
	}
	entries, err := q.Read(context.Background(), "stats-consumer", 1)
	if err != nil || len(entries) != 1 {
		t.Fatalf("Read entries=%d err=%v", len(entries), err)
	}
	stats, err := q.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Queued != 1 || stats.Pending != 1 || stats.Accepted != 1 || stats.OldestPendingAge < 0 {
		t.Fatalf("unexpected queue stats: %+v", stats)
	}
	if err := q.Complete(context.Background(), entries[0]); err != nil {
		t.Fatal(err)
	}
	stats, err = q.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Queued != 0 || stats.Pending != 0 {
		t.Fatalf("completed entry remains in stats: %+v", stats)
	}
}

func TestQueueCompleteIdempotent(t *testing.T) {
	q, client := testQueue(t, nil)
	if _, err := q.Submit(context.Background(), testMessage(1)); err != nil {
		t.Fatal(err)
	}
	entries, err := q.Read(context.Background(), "consumer-a", 1)
	if err != nil || len(entries) != 1 {
		t.Fatalf("Read: entries=%d err=%v", len(entries), err)
	}
	if err := q.Complete(context.Background(), entries[0]); err != nil {
		t.Fatal(err)
	}
	if err := q.Complete(context.Background(), entries[0]); err != nil {
		t.Fatalf("duplicate Complete: %v", err)
	}
	if got, _ := client.XLen(context.Background(), q.workKey).Result(); got != 0 {
		t.Fatalf("work stream retains %d entries", got)
	}
}

func TestQueueStaleLease(t *testing.T) {
	q, client := testQueue(t, func(o *Options) { o.ClaimIdle = 10 * time.Millisecond })
	if _, err := q.Submit(context.Background(), testMessage(1)); err != nil {
		t.Fatal(err)
	}
	old, err := q.Read(context.Background(), "consumer-a", 1)
	if err != nil || len(old) != 1 {
		t.Fatalf("first Read: %v %d", err, len(old))
	}
	time.Sleep(20 * time.Millisecond)
	newLease, err := q.Recover(context.Background(), "consumer-b", 1)
	if err != nil || len(newLease) != 1 {
		t.Fatalf("Recover: %v %d", err, len(newLease))
	}
	before, err := client.HGet(context.Background(), q.metaKey, "l:"+old[0].ID).Result()
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Complete(context.Background(), old[0]); err != nil {
		t.Fatal(err)
	}
	if err := q.Fail(context.Background(), old[0], "stale"); err != nil {
		t.Fatal(err)
	}
	if err := q.Retry(context.Background(), old[0], time.Now().Add(time.Hour), "stale"); err != nil {
		t.Fatal(err)
	}
	after, err := client.HGet(context.Background(), q.metaKey, "l:"+old[0].ID).Result()
	if err != nil || after != before {
		t.Fatalf("stale lease mutated metadata: before=%q after=%q err=%v", before, after, err)
	}
	if got, _ := client.XLen(context.Background(), q.workKey).Result(); got != 1 {
		t.Fatalf("stale lease deleted source entry")
	}
}

func TestQueueFailureCapacity(t *testing.T) {
	q, client := testQueue(t, func(o *Options) { o.MaxFailedEntries = 1 })
	for i := 0; i < 2; i++ {
		if _, err := q.Submit(context.Background(), testMessage(i)); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := q.Read(context.Background(), "consumer", 2)
	if err != nil || len(entries) != 2 {
		t.Fatalf("Read: %v %d", err, len(entries))
	}
	if err := q.Fail(context.Background(), entries[0], "bad"); err != nil {
		t.Fatal(err)
	}
	if err := q.Fail(context.Background(), entries[0], "duplicate"); err != nil {
		t.Fatalf("duplicate failure archive: %v", err)
	}
	if err := q.Fail(context.Background(), entries[1], "bad"); !errors.Is(err, playercmd.ErrBusy) {
		t.Fatalf("Fail with full DLQ: %v, want ErrBusy", err)
	}
	if got, _ := client.XLen(context.Background(), q.workKey).Result(); got != 1 {
		t.Fatalf("source must remain when DLQ is full, XLEN=%d", got)
	}
	if got, _ := client.XLen(context.Background(), q.failedKey).Result(); got != 1 {
		t.Fatalf("DLQ XLEN=%d", got)
	}
}

func TestQueueUnackedRetention(t *testing.T) {
	q, client := testQueue(t, func(o *Options) { o.MaxEntries = 1 })
	if _, err := q.Submit(context.Background(), testMessage(1)); err != nil {
		t.Fatal(err)
	}
	entry, err := q.Read(context.Background(), "consumer", 1)
	if err != nil || len(entry) != 1 {
		t.Fatalf("Read: %v %d", err, len(entry))
	}
	if _, err := q.Submit(context.Background(), testMessage(2)); !errors.Is(err, playercmd.ErrBusy) {
		t.Fatalf("Submit while pending: %v", err)
	}
	if got, _ := client.XLen(context.Background(), q.workKey).Result(); got != 1 {
		t.Fatalf("unacked entry was trimmed: %d", got)
	}
}

func TestQueueConsumerExitBeforeExecutionCanBeReclaimed(t *testing.T) {
	q, _ := testQueue(t, func(o *Options) { o.ClaimIdle = 10 * time.Millisecond })
	want := testMessage(1)
	if _, err := q.Submit(context.Background(), want); err != nil {
		t.Fatal(err)
	}
	first, err := q.Read(context.Background(), "process-before-crash", 1)
	if err != nil || len(first) != 1 {
		t.Fatalf("first process Read entries=%d err=%v", len(first), err)
	}
	// 模拟消费者领取后、调用目标 handler 前进程退出：不执行 Complete/Retry/Fail。
	time.Sleep(20 * time.Millisecond)
	recovered, err := q.Recover(context.Background(), "replacement-process", 1)
	if err != nil || len(recovered) != 1 {
		t.Fatalf("replacement Recover entries=%d err=%v", len(recovered), err)
	}
	if recovered[0].ID != first[0].ID || recovered[0].Message.OperationID != want.OperationID || recovered[0].Attempt < 2 {
		t.Fatalf("reclaimed command changed identity or attempt: first=%+v recovered=%+v", first[0], recovered[0])
	}
}

type commandFaultExecutor struct {
	storageUnavailable atomic.Bool
	loseAppliedReply   atomic.Bool
	attempts           atomic.Int32
	effects            atomic.Int32
}

func (e *commandFaultExecutor) Execute(_ context.Context, _ playercmd.Message) error {
	e.attempts.Add(1)
	if e.storageUnavailable.Load() {
		return playercmd.ErrUnavailable
	}
	if e.effects.CompareAndSwap(0, 1) && e.loseAppliedReply.Swap(false) {
		return playercmd.ErrResultUnknown
	}
	return nil
}

func TestWorkerStorageOutageRetainsBacklogUntilRecovery(t *testing.T) {
	q, _ := testQueue(t, func(o *Options) { o.ClaimIdle = 200 * time.Millisecond })
	executor := &commandFaultExecutor{}
	executor.storageUnavailable.Store(true)
	if _, err := q.Submit(context.Background(), testMessage(1)); err != nil {
		t.Fatal(err)
	}
	w, err := playercmd.NewWorker(q, executor, playercmd.WorkerOptions{ConsumerPrefix: "db-outage", Concurrency: 1, BatchSize: 1, AttemptTimeout: 100 * time.Millisecond, RetryMin: 10 * time.Millisecond, RetryMax: 20 * time.Millisecond, MaxAttempts: 5, MaxAge: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { w.StopAdmission(); _ = w.Drain(context.Background()) }()
	deadline := time.Now().Add(time.Second)
	for executor.attempts.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if executor.attempts.Load() == 0 {
		t.Fatal("worker 没有观察到注入的数据库故障")
	}
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		stats, err := q.Stats(context.Background())
		if err == nil && stats.Queued == 1 && stats.Pending == 1 && stats.Failed == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	stats, err := q.Stats(context.Background())
	if err != nil || stats.Queued != 1 || stats.Pending != 1 || stats.Failed != 0 {
		t.Fatalf("暂时数据库错误必须保留 pending 而不是 ACK/DLQ：stats=%+v err=%v", stats, err)
	}
	executor.storageUnavailable.Store(false)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		stats, err = q.Stats(context.Background())
		if err == nil && stats.Queued == 0 && stats.Pending == 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("依赖恢复后积压未排空：stats=%+v err=%v", stats, err)
}

func TestWorkerAppliedReplyLostRetriesSameOperationWithoutDuplicateEffect(t *testing.T) {
	q, _ := testQueue(t, func(o *Options) { o.ClaimIdle = 200 * time.Millisecond })
	executor := &commandFaultExecutor{}
	executor.loseAppliedReply.Store(true)
	if _, err := q.Submit(context.Background(), testMessage(1)); err != nil {
		t.Fatal(err)
	}
	w, err := playercmd.NewWorker(q, executor, playercmd.WorkerOptions{ConsumerPrefix: "applied-reply-lost", Concurrency: 1, BatchSize: 1, AttemptTimeout: 100 * time.Millisecond, RetryMin: 10 * time.Millisecond, RetryMax: 20 * time.Millisecond, MaxAttempts: 5, MaxAge: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { w.StopAdmission(); _ = w.Drain(context.Background()) }()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		stats, err := q.Stats(context.Background())
		if err == nil && stats.Queued == 0 && stats.Pending == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	stats, err := q.Stats(context.Background())
	if err != nil || stats.Queued != 0 || stats.Pending != 0 {
		t.Fatalf("应用结果回包丢失后重试未完成：stats=%+v err=%v", stats, err)
	}
	if executor.effects.Load() != 1 || executor.attempts.Load() < 2 {
		t.Fatalf("效果/尝试数=%d/%d，期望一次效果且至少两次尝试", executor.effects.Load(), executor.attempts.Load())
	}
}

func TestQueueMalformedEntryCanBeArchived(t *testing.T) {
	q, client := testQueue(t, nil)
	if err := client.XAdd(context.Background(), &redis.XAddArgs{Stream: q.workKey, Values: map[string]interface{}{"payload": "{broken"}}).Err(); err != nil {
		t.Fatal(err)
	}
	entries, err := q.Read(context.Background(), "consumer", 1)
	if err != nil || len(entries) != 1 {
		t.Fatalf("Read: entries=%d err=%v", len(entries), err)
	}
	if entries[0].InvalidReason == "" {
		t.Fatal("malformed envelope should be returned as an archivable entry")
	}
	if err := q.Fail(context.Background(), entries[0], entries[0].InvalidReason); err != nil {
		t.Fatalf("Fail malformed entry: %v", err)
	}
	archived, err := client.XRange(context.Background(), q.failedKey, "-", "+").Result()
	if err != nil || len(archived) != 1 || archived[0].Values["payload"] != "{broken" {
		t.Fatalf("failed archive did not preserve raw payload: %#v err=%v", archived, err)
	}
}

func TestQueueRetryDue(t *testing.T) {
	q, _ := testQueue(t, nil)
	if _, err := q.Submit(context.Background(), testMessage(1)); err != nil {
		t.Fatal(err)
	}
	entry, err := q.Read(context.Background(), "consumer-a", 1)
	if err != nil || len(entry) != 1 {
		t.Fatalf("Read: %v %d", err, len(entry))
	}
	due := time.Now().Add(120 * time.Millisecond)
	if err := q.Retry(context.Background(), entry[0], due, "temporary"); err != nil {
		t.Fatal(err)
	}
	if got, err := q.Read(context.Background(), "consumer-b", 1); err != nil || len(got) != 0 {
		t.Fatalf("Read before retry-at: entries=%d err=%v", len(got), err)
	}
	if got, err := q.Recover(context.Background(), "consumer-b", 1); err != nil || len(got) != 0 {
		t.Fatalf("Recover before retry-at: entries=%d err=%v", len(got), err)
	}
	time.Sleep(time.Until(due) + 10*time.Millisecond)
	got, err := q.Recover(context.Background(), "consumer-b", 1)
	if err != nil || len(got) != 1 {
		t.Fatalf("Recover after retry-at: entries=%d err=%v", len(got), err)
	}
}

func TestQueueAckReplyLost(t *testing.T) {
	// 在 Redis 脚本执行成功后模拟客户端看不到回复，验证完成结果按 Unknown 处理。
	var lost atomic.Bool
	var armed atomic.Bool
	q, client := testQueueWithHook(t, nil, func(client *redis.Client) {
		client.AddHook(postScriptErrorHook{lost: &lost, armed: &armed})
	})
	if _, err := q.Submit(context.Background(), testMessage(1)); err != nil {
		t.Fatal(err)
	}
	entry, err := q.Read(context.Background(), "consumer-a", 1)
	if err != nil || len(entry) != 1 {
		t.Fatalf("Read: %v %d", err, len(entry))
	}
	armed.Store(true)
	if err := q.Complete(context.Background(), entry[0]); !errors.Is(err, playercmd.ErrResultUnknown) {
		t.Fatalf("lost reply error=%v, want ErrResultUnknown", err)
	}
	if err := q.Complete(context.Background(), entry[0]); err != nil {
		t.Fatalf("retrying idempotent completion after lost reply: %v", err)
	}
	if got, _ := client.XLen(context.Background(), q.workKey).Result(); got != 0 {
		t.Fatalf("script ran before the synthetic lost reply, XLEN=%d", got)
	}
}

func TestQueueSubmitReplyLostReturnsUnknown(t *testing.T) {
	q, client, proxy := testQueueWithScriptReplyDrop(t, func(o *Options) { o.MaxEntries = 1 })
	err := func() error {
		_, err := q.Submit(context.Background(), testMessage(1))
		return err
	}()
	if !proxy.dropped.Load() {
		t.Fatal("TCP proxy did not observe and drop a successful script response")
	}
	if calls := proxy.scriptCalls.Load(); calls != 1 {
		t.Fatalf("Redis submission script executed %d times after reply loss; want exactly one invocation", calls)
	}
	if !errors.Is(err, playercmd.ErrResultUnknown) {
		t.Fatalf("Submit after executed XADD reply loss returned %v, want ErrResultUnknown", err)
	}
	if got, err := client.XLen(context.Background(), q.workKey).Result(); err != nil || got != 1 {
		t.Fatalf("XADD should have executed exactly once: XLEN=%d err=%v", got, err)
	}
}

func testQueueWithScriptReplyDrop(t *testing.T, configure func(*Options)) (*Queue, *redis.Client, *scriptReplyDropProxy) {
	t.Helper()
	raw := os.Getenv("GAME_TEST_REDIS_URL")
	if raw == "" {
		t.Skip("GAME_TEST_REDIS_URL must point to the isolated Redis test instance")
	}
	upstream, err := redis.ParseURL(raw)
	if err != nil || upstream == nil {
		t.Fatal("invalid GAME_TEST_REDIS_URL")
	}
	proxy := newScriptReplyDropProxy(t, upstream.Addr)
	clientOptions := *upstream
	clientOptions.Addr = proxy.Addr()
	clientOptions.MaxRetries = -1
	client := redis.NewClient(&clientOptions)
	q, client := initTestQueue(t, client, configure)
	return q, client, proxy
}

type scriptReplyDropProxy struct {
	listener    net.Listener
	backend     string
	dropped     atomic.Bool
	scriptCalls atomic.Int32
}

func newScriptReplyDropProxy(t *testing.T, backend string) *scriptReplyDropProxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for Redis test proxy: %v", err)
	}
	proxy := &scriptReplyDropProxy{listener: listener, backend: backend}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go proxy.handle(client)
		}
	}()
	return proxy
}

func (p *scriptReplyDropProxy) Addr() string { return p.listener.Addr().String() }

func (p *scriptReplyDropProxy) handle(client net.Conn) {
	defer client.Close()
	backend, err := net.Dial("tcp", p.backend)
	if err != nil {
		return
	}
	defer backend.Close()
	clientReader := bufio.NewReader(client)
	backendReader := bufio.NewReader(backend)
	for {
		request, command, err := readTestRedisCommand(clientReader)
		if err != nil {
			return
		}
		if _, err := backend.Write(request); err != nil {
			return
		}
		response, err := readTestRedisFrame(backendReader)
		if err != nil {
			return
		}
		if (command == "EVAL" || command == "EVALSHA") && !strings.HasPrefix(string(response), "-NOSCRIPT") {
			p.scriptCalls.Add(1)
			p.dropped.Store(true)
			return
		}
		if _, err := client.Write(response); err != nil {
			return
		}
	}
}

func readTestRedisCommand(r *bufio.Reader) ([]byte, string, error) {
	marker, err := r.ReadByte()
	if err != nil {
		return nil, "", err
	}
	if marker != '*' {
		return nil, "", fmt.Errorf("expected RESP array command")
	}
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, "", err
	}
	count, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || count < 1 {
		return nil, "", fmt.Errorf("invalid RESP command array")
	}
	frame := append([]byte{'*'}, []byte(line)...)
	var command string
	for i := 0; i < count; i++ {
		prefix, err := r.ReadByte()
		if err != nil {
			return nil, "", err
		}
		if prefix != '$' {
			return nil, "", fmt.Errorf("expected RESP bulk string")
		}
		lengthLine, err := r.ReadString('\n')
		if err != nil {
			return nil, "", err
		}
		length, err := strconv.Atoi(strings.TrimSpace(lengthLine))
		if err != nil || length < 0 {
			return nil, "", fmt.Errorf("invalid RESP bulk string")
		}
		data := make([]byte, length+2)
		if _, err := io.ReadFull(r, data); err != nil {
			return nil, "", err
		}
		frame = append(frame, '$')
		frame = append(frame, lengthLine...)
		frame = append(frame, data...)
		if i == 0 {
			command = strings.ToUpper(string(data[:length]))
		}
	}
	return frame, command, nil
}

func readTestRedisFrame(r *bufio.Reader) ([]byte, error) {
	marker, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	frame := []byte{marker}
	switch marker {
	case '+', '-', ':', ',', '(', '#', '_':
		line, err := r.ReadString('\n')
		return append(frame, []byte(line)...), err
	case '$', '!', '=':
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		frame = append(frame, []byte(line)...)
		length, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil || length < 0 {
			return frame, nil
		}
		data := make([]byte, length+2)
		if _, err := io.ReadFull(r, data); err != nil {
			return nil, err
		}
		return append(frame, data...), nil
	case '*', '~', '>', '%', '|':
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		frame = append(frame, []byte(line)...)
		count, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil || count < 0 {
			return frame, nil
		}
		if marker == '%' || marker == '|' {
			count *= 2
		}
		for i := 0; i < count; i++ {
			part, err := readTestRedisFrame(r)
			if err != nil {
				return nil, err
			}
			frame = append(frame, part...)
		}
		return frame, nil
	default:
		return nil, fmt.Errorf("unsupported RESP marker %q", marker)
	}
}

type postScriptErrorHook struct {
	lost  *atomic.Bool
	armed *atomic.Bool
}

func (h postScriptErrorHook) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h postScriptErrorHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (h postScriptErrorHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		err := next(ctx, cmd)
		if err == nil && h.armed.Load() && (cmd.Name() == "eval" || cmd.Name() == "evalsha") && h.lost.CompareAndSwap(false, true) {
			err = errors.New("synthetic response loss after Redis executed the script")
			cmd.SetErr(err)
		}
		return err
	}
}
