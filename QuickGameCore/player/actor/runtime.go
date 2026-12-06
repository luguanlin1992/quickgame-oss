// Package actor 为有界数量的 key 提供进程内单写者执行。
// 命令及结果的所有权由调用方转交，不能在提交后修改其引用的数据。
package actor

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
)

var (
	ErrNotFound      = errors.New("actor not found")
	ErrRetiring      = errors.New("actor retiring")
	ErrBusy          = errors.New("mailbox full")
	ErrCapacity      = errors.New("actor capacity reached")
	ErrDraining      = errors.New("runtime draining")
	ErrPoisoned      = errors.New("actor quarantined after panic")
	ErrInvalidSize   = errors.New("invalid command size")
	ErrResultUnknown = errors.New("command accepted; result unknown")
)

// PanicError 包装 handler panic；对应 key 会被隔离，其他 key 继续运行。
type PanicError struct {
	Value any
	Stack []byte
}

func (e *PanicError) Error() string { return ErrPoisoned.Error() }
func (e *PanicError) Unwrap() error { return ErrPoisoned }

// Options 设置每个实体的队列预算以及运行时最多保留的实体数。
type Options struct {
	MailboxSize    int // 每个 key 的等待任务条数上限。
	MailboxBytes   int // 每个 key 的等待载荷字节上限。
	MaxQueued      int // 全进程等待任务上限；零值使用 10000。
	MaxQueuedBytes int // 全进程等待载荷预算；零值使用 64 MiB。
	MaxKeys        int // 运行时常驻实体数上限。
}

// Handler 在对应 key 的单写者执行上下文中处理一条命令。
type Handler[C, R any] func(context.Context, C) (R, error)

// Factory 只做轻量内存初始化；在注册锁内运行，禁止 I/O 或再次调用 runtime。
type Factory[K comparable, C, R any] func(K) Handler[C, R]

// Result 保存一次已受理任务的结果或错误。
type Result[R any] struct {
	Value R
	Err   error
}

// Stats 是运行时实体、排队预算和隔离状态的快照。
type Stats struct {
	Keys, Queued, QueuedBytes, Poisoned                                 int
	InFlight, Retiring                                                  int
	Retired, RetireFailures                                             uint64
	RejectedMailbox, RejectedGlobal, RejectedCapacity, RejectedRetiring uint64
	Draining                                                            bool
}

type job[C, R any] struct {
	ctx    context.Context // 任务过期或调用方取消时，handler 可据此停止工作。
	cmd    C               // 调用方转交所有权的命令值。
	size   int             // 从等待队列字节预算中扣除的载荷大小。
	result chan Result[R]  // 单缓冲结果通道，保证执行线程无需等待接收方。
}
type entity[C, R any] struct {
	pending, running   int                         // mu 保护；pending 包含已取出但尚未登记为 running 的任务。
	retiring, cleaning bool                        // mu 保护；回收占位阻止同 key 重建，cleaning 排他执行清理。
	done               chan struct{}               // 单写者退出时关闭。
	cleanup            func(context.Context) error // 首次回收捕获的清理操作，失败后保留并重试。
	queue              chan job[C, R]              // 此 key 的 FIFO 单写者队列。
	handle             Handler[C, R]               // 该 key 独占的状态处理函数。
	bytes              int                         // 当前等待队列的载荷字节数，不含正在执行的任务。
	poisoned           bool                        // handler panic 后隔离该 key，直到进程重启。
}

// Runtime 提供有界单写者及显式安全回收；状态是否可丢弃由调用者决定。
type Runtime[K comparable, C, R any] struct {
	mu                            sync.Mutex // 串行化 key 创建、入队、队列预算和 draining 状态。
	queued, queuedBytes, inFlight int        // mu 保护的进程级预算。
	counters                      Stats      // mu 保护的累计回收和拒绝计数。
	opts                          Options    // 创建后不变的容量上限。
	factory                       Factory[K, C, R]
	entities                      map[K]*entity[C, R] // 所有常驻 key 的运行状态；包含正在回收的占位。
	draining                      bool                // 一旦置位，拒绝新任务并关闭现有队列。
	wg                            sync.WaitGroup      // 等待每个 key 的单写者 goroutine 退出。
	done                          chan struct{}       // 所有 worker 完成后关闭，供 Drain 等待。
}

// New 创建有界 keyed runtime；factory 必须只做轻量、无 I/O 的状态初始化。
func New[K comparable, C, R any](opts Options, factory Factory[K, C, R]) (*Runtime[K, C, R], error) {
	if opts.MaxQueued == 0 {
		opts.MaxQueued = 10000
	}
	if opts.MaxQueuedBytes == 0 {
		opts.MaxQueuedBytes = 64 << 20
	}
	if opts.MaxQueued < 0 || opts.MaxQueuedBytes < 0 || opts.MailboxSize <= 0 || opts.MailboxBytes <= 0 || opts.MaxKeys <= 0 || factory == nil {
		return nil, errors.New("actor capacities and factory are required")
	}
	return &Runtime[K, C, R]{opts: opts, factory: factory, entities: make(map[K]*entity[C, R]), done: make(chan struct{})}, nil
}

// Submit 非阻塞入队。返回错误意味着没有受理；成功后结果通道恰好写入一次。
// size 是命令占用的载荷预算，由可信适配器计算。
func (r *Runtime[K, C, R]) Submit(ctx context.Context, key K, cmd C, size int) (<-chan Result[R], error) {
	return r.submit(ctx, key, cmd, size, true)
}

func (r *Runtime[K, C, R]) submit(ctx context.Context, key K, cmd C, size int, create bool) (<-chan Result[R], error) {
	if ctx == nil {
		return nil, errors.New("nil context")
	}
	if size < 0 || size > r.opts.MailboxBytes {
		return nil, ErrInvalidSize
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.draining {
		return nil, ErrDraining
	}
	e, ok := r.entities[key]
	if !ok {
		if !create {
			return nil, ErrNotFound
		}
		if len(r.entities) >= r.opts.MaxKeys {
			r.counters.RejectedCapacity++
			return nil, ErrCapacity
		}
		if r.queued >= r.opts.MaxQueued || size > r.opts.MaxQueuedBytes-r.queuedBytes {
			r.counters.RejectedGlobal++
			return nil, ErrBusy
		}
		handler, err := makeHandler(r.factory, key)
		if err != nil {
			return nil, err
		}
		e = &entity[C, R]{done: make(chan struct{}), queue: make(chan job[C, R], r.opts.MailboxSize), handle: handler}
		r.entities[key] = e
		r.wg.Add(1)
		go r.run(e)
	}
	if e.retiring {
		r.counters.RejectedRetiring++
		return nil, ErrRetiring
	}
	if e.poisoned {
		return nil, ErrPoisoned
	}
	if r.queued >= r.opts.MaxQueued || size > r.opts.MaxQueuedBytes-r.queuedBytes {
		r.counters.RejectedGlobal++
		return nil, ErrBusy
	}
	if size > r.opts.MailboxBytes-e.bytes {
		r.counters.RejectedMailbox++
		return nil, ErrBusy
	}
	result := make(chan Result[R], 1)
	select {
	case e.queue <- job[C, R]{ctx: ctx, cmd: cmd, size: size, result: result}:
		e.bytes += size
		e.pending++
		r.queued++
		r.queuedBytes += size
		return result, nil
	default:
		r.counters.RejectedMailbox++
		return nil, ErrBusy
	}
}

// Call 提交命令并等待结果；入队后 context 取消时可能无法判断 handler 是否已执行。
func (r *Runtime[K, C, R]) Call(ctx context.Context, key K, cmd C, size int) (R, error) {
	return r.call(ctx, key, cmd, size, true)
}

// CallExisting 只调用现有实体；旧会话不能借业务请求重建已回收实体。
func (r *Runtime[K, C, R]) CallExisting(ctx context.Context, key K, cmd C, size int) (R, error) {
	return r.call(ctx, key, cmd, size, false)
}

func (r *Runtime[K, C, R]) call(ctx context.Context, key K, cmd C, size int, create bool) (R, error) {
	var zero R
	result, err := r.submit(ctx, key, cmd, size, create)
	if err != nil {
		return zero, err
	}
	select {
	case v := <-result:
		return v.Value, v.Err
	case <-ctx.Done():
		select {
		case v := <-result:
			return v.Value, v.Err
		default:
		}
		return zero, fmt.Errorf("%w: %w", ErrResultUnknown, ctx.Err())
	}
}

func (r *Runtime[K, C, R]) run(e *entity[C, R]) {
	defer r.wg.Done()
	defer close(e.done)
	for j := range e.queue {
		r.mu.Lock()
		e.bytes -= j.size
		e.pending--
		e.running++
		r.queued--
		r.queuedBytes -= j.size
		r.inFlight++
		poisoned := e.poisoned
		r.mu.Unlock()
		var result Result[R]
		if poisoned {
			result.Err = ErrPoisoned
		} else if err := j.ctx.Err(); err != nil {
			result.Err = err
		} else {
			result = invoke(e.handle, j.ctx, j.cmd)
			var p *PanicError
			if errors.As(result.Err, &p) {
				r.mu.Lock()
				e.poisoned = true
				r.mu.Unlock()
			}
		}
		r.mu.Lock()
		e.running--
		r.inFlight--
		r.mu.Unlock()
		j.result <- result
		close(j.result)
	}
}

func invoke[C, R any](h Handler[C, R], ctx context.Context, cmd C) (result Result[R]) {
	defer func() {
		if p := recover(); p != nil {
			result.Err = &PanicError{Value: p, Stack: debug.Stack()}
		}
	}()
	result.Value, result.Err = h(ctx, cmd)
	return
}

func makeHandler[K comparable, C, R any](factory Factory[K, C, R], key K) (handler Handler[C, R], err error) {
	defer func() {
		if p := recover(); p != nil {
			err = &PanicError{Value: p, Stack: debug.Stack()}
		}
	}()
	handler = factory(key)
	if handler == nil {
		err = errors.New("nil actor handler")
	}
	return
}

// Drain 摘除新工作，等待已经受理的任务。超时不会强杀 Go goroutine；
// handler 必须遵守 context。后续可再次调用 Drain 等待完成。
func (r *Runtime[K, C, R]) Drain(ctx context.Context) error {
	r.mu.Lock()
	if !r.draining {
		r.draining = true
		for _, e := range r.entities {
			if !e.retiring {
				close(e.queue)
			}
		}
		go func() { r.wg.Wait(); close(r.done) }()
	}
	r.mu.Unlock()
	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runtime[K, C, R]) Stats() Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.counters
	s.Keys = len(r.entities)
	s.Draining = r.draining
	s.Queued = r.queued
	s.QueuedBytes = r.queuedBytes
	s.InFlight = r.inFlight
	for _, e := range r.entities {
		if e.poisoned {
			s.Poisoned++
		}
		if e.retiring {
			s.Retiring++
		}
	}
	return s
}
