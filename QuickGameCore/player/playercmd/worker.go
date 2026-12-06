package playercmd

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Executor 在每次队列尝试中重新解析目标 owner，并返回 Applied 或可分类错误。
type Executor interface {
	Execute(context.Context, Message) error
}

// WorkerOptions 限制 worker 并发、单次读取和每条命令的执行/重试预算。
type WorkerOptions struct {
	ConsumerPrefix string
	Concurrency    int
	BatchSize      int
	AttemptTimeout time.Duration
	RetryMin       time.Duration
	RetryMax       time.Duration
	MaxAttempts    int64
	MaxAge         time.Duration
	// Now 允许测试注入可控时间；生产环境留空时使用 time.Now。
	Now func() time.Time
}

// Worker 使用固定数量 goroutine 读取并执行命令；每个 goroutine 同时最多持有一条队列尝试。
type Worker struct {
	queue    Queue
	executor Executor
	opts     WorkerOptions
	now      func() time.Time

	mu       sync.Mutex
	started  bool
	stopped  bool // 单向生命周期屏障；停止先于 Start 时也禁止之后启动。
	stopRead context.CancelFunc
	done     chan struct{}
}

// NewWorker 校验有界消费配置。每个 worker 只领取一条可立即执行的消息，避免批量领取后本地等待使 PEL lease 先过期。
func NewWorker(queue Queue, executor Executor, opts WorkerOptions) (*Worker, error) {
	if queue == nil || executor == nil || strings.TrimSpace(opts.ConsumerPrefix) == "" || opts.Concurrency <= 0 || opts.BatchSize <= 0 || opts.AttemptTimeout <= 0 || opts.RetryMin <= 0 || opts.RetryMax < opts.RetryMin || opts.MaxAttempts <= 0 || opts.MaxAge <= 0 {
		return nil, ErrInvalid
	}
	if opts.Concurrency > 1024 || opts.BatchSize > 1024 {
		return nil, ErrInvalid
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Worker{queue: queue, executor: executor, opts: opts, now: now}, nil
}

// Start 启动固定 worker。ctx 是完整服务生命周期，必须覆盖调用 Drain 及已领取任务的确认。
func (w *Worker) Start(ctx context.Context) error {
	if w == nil || ctx == nil {
		return ErrInvalid
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.started || w.stopped {
		return ErrDraining
	}
	w.started = true
	readCtx, stopRead := context.WithCancel(ctx)
	w.stopRead = stopRead
	w.done = make(chan struct{})
	var workers sync.WaitGroup
	workers.Add(w.opts.Concurrency)
	for i := 0; i < w.opts.Concurrency; i++ {
		consumer := w.opts.ConsumerPrefix + "-" + strconv.Itoa(i)
		go func() {
			defer workers.Done()
			w.run(readCtx, ctx, consumer, i%2 == 1)
		}()
	}
	go func() {
		workers.Wait()
		close(w.done)
	}()
	return nil
}

// StopAdmission 取消新消息读取；已领取任务仍由 Start 的生命周期 context 驱动执行与确认。
func (w *Worker) StopAdmission() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.stopped = true
	stop := w.stopRead
	w.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// Drain 停止领取后等待所有 worker 及真实任务 goroutine 退出；超时只停止等待，不伪造退出。
func (w *Worker) Drain(ctx context.Context) error {
	if w == nil || ctx == nil {
		return ErrInvalid
	}
	w.mu.Lock()
	w.stopped = true
	started, done, stop := w.started, w.done, w.stopRead
	w.mu.Unlock()
	if stop != nil {
		stop()
	}
	if !started {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *Worker) run(readCtx, lifecycleCtx context.Context, consumer string, recoverFirst bool) {
	useRecover := recoverFirst
	emptyReads := 0
	for {
		if readCtx.Err() != nil || lifecycleCtx.Err() != nil {
			return
		}
		var entries []Entry
		var err error
		if useRecover {
			entries, err = w.queue.Recover(readCtx, consumer, 1)
		} else {
			entries, err = w.queue.Read(readCtx, consumer, 1)
		}
		useRecover = !useRecover
		if err != nil {
			emptyReads = 0
			if readCtx.Err() != nil || lifecycleCtx.Err() != nil {
				return
			}
			if !w.pause(readCtx, w.opts.RetryMin) {
				return
			}
			continue
		}
		if len(entries) == 0 {
			emptyReads++
			// Recover 为空后立即回到 Read；只有 Read 与 Recover 都空时才退避，避免正常流量被限速。
			if emptyReads >= 2 {
				emptyReads = 0
				if !w.pause(readCtx, w.opts.RetryMin) {
					return
				}
			}
			continue
		}
		emptyReads = 0
		// 每次只请求一条以限制本地缓冲；Queue 若违反 count 契约，仍须处理已经领取的条目。
		for _, entry := range entries {
			if lifecycleCtx.Err() != nil {
				return
			}
			w.handle(lifecycleCtx, entry)
		}
	}
}

func (w *Worker) handle(lifecycleCtx context.Context, entry Entry) {
	now := w.now()
	if entry.InvalidReason != "" {
		_ = w.queue.Fail(lifecycleCtx, entry, entry.InvalidReason)
		return
	}
	if !entry.Message.CreatedAt.IsZero() && now.Sub(entry.Message.CreatedAt) > w.opts.MaxAge {
		_ = w.queue.Fail(lifecycleCtx, entry, "player command exceeded maximum age")
		return
	}
	attempt := entry.Attempt
	if attempt < 1 {
		attempt = 1
	}
	if attempt > w.opts.MaxAttempts {
		_ = w.queue.Fail(lifecycleCtx, entry, "player command exceeded maximum attempts")
		return
	}
	attemptCtx, cancel := context.WithTimeout(lifecycleCtx, w.opts.AttemptTimeout)
	err := w.executor.Execute(attemptCtx, cloneMessage(entry.Message))
	if attemptCtx.Err() != nil {
		err = ErrResultUnknown
	}
	cancel()
	if err == nil {
		// Complete 成功才代表消息已确认；响应丢失时保留 pending 供新 lease 重试。
		_ = w.queue.Complete(lifecycleCtx, entry)
		return
	}
	finishedAt := w.now()
	if permanentError(err) || attempt >= w.opts.MaxAttempts || (!entry.Message.CreatedAt.IsZero() && finishedAt.Sub(entry.Message.CreatedAt) >= w.opts.MaxAge) {
		_ = w.queue.Fail(lifecycleCtx, entry, err.Error())
		return
	}
	due := finishedAt.Add(w.backoff(attempt))
	_ = w.queue.Retry(lifecycleCtx, entry, due, err.Error())
}

func permanentError(err error) bool {
	return errors.Is(err, ErrInvalid) || errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrBusinessRejected)
}

func (w *Worker) backoff(attempt int64) time.Duration {
	delay := w.opts.RetryMin
	if delay >= w.opts.RetryMax || attempt <= 1 {
		if delay > w.opts.RetryMax {
			return w.opts.RetryMax
		}
		return delay
	}
	for i := int64(1); i < attempt && delay < w.opts.RetryMax; i++ {
		if delay > time.Duration(math.MaxInt64/2) || delay > w.opts.RetryMax/2 {
			return w.opts.RetryMax
		}
		delay *= 2
	}
	if delay > w.opts.RetryMax {
		return w.opts.RetryMax
	}
	return delay
}

func (w *Worker) pause(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
