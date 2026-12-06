package playercmd

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type workerQueue struct {
	mu           sync.Mutex
	entries      []Entry
	readCalls    int
	recoverCalls int
	completed    []Entry
	retried      []retryRecord
	failed       []Entry
	completeErr  error
	failErr      error
	readErr      error
	readEntered  chan struct{}
}

type retryRecord struct {
	entry  Entry
	due    time.Time
	reason string
}

func (q *workerQueue) Submit(context.Context, Message) (Receipt, error) { return Receipt{}, nil }
func (q *workerQueue) Read(ctx context.Context, _ string, count int) ([]Entry, error) {
	q.mu.Lock()
	q.readCalls++
	if q.readEntered != nil {
		select {
		case q.readEntered <- struct{}{}:
		default:
		}
	}
	if q.readErr != nil {
		err := q.readErr
		q.mu.Unlock()
		return nil, err
	}
	if len(q.entries) > 0 {
		n := count
		if n > len(q.entries) {
			n = len(q.entries)
		}
		out := append([]Entry(nil), q.entries[:n]...)
		q.entries = q.entries[n:]
		q.mu.Unlock()
		return out, nil
	}
	q.mu.Unlock()
	<-ctx.Done()
	return nil, ctx.Err()
}
func (q *workerQueue) Recover(ctx context.Context, _ string, count int) ([]Entry, error) {
	q.mu.Lock()
	q.recoverCalls++
	q.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
		return nil, nil
	}
}
func (q *workerQueue) Retry(_ context.Context, entry Entry, due time.Time, reason string) error {
	q.mu.Lock()
	q.retried = append(q.retried, retryRecord{entry, due, reason})
	q.mu.Unlock()
	return nil
}
func (q *workerQueue) Complete(_ context.Context, entry Entry) error {
	q.mu.Lock()
	q.completed = append(q.completed, entry)
	err := q.completeErr
	q.mu.Unlock()
	return err
}
func (q *workerQueue) Fail(_ context.Context, entry Entry, _ string) error {
	q.mu.Lock()
	q.failed = append(q.failed, entry)
	err := q.failErr
	q.mu.Unlock()
	return err
}

type workerExecutor struct {
	run func(context.Context, Message) error
}

func (e workerExecutor) Execute(ctx context.Context, m Message) error { return e.run(ctx, m) }

func testWorkerOptions() WorkerOptions {
	return WorkerOptions{ConsumerPrefix: "node-start", Concurrency: 1, BatchSize: 16, AttemptTimeout: time.Second, RetryMin: 10 * time.Millisecond, RetryMax: time.Second, MaxAttempts: 5, MaxAge: time.Hour}
}

func waitFor(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for event")
	}
}

func TestWorkerAckOnlyAfterApplied(t *testing.T) {
	entry := Entry{ID: "1-0", Message: routeMessage(), Attempt: 1, Lease: "lease-1"}
	q := &workerQueue{entries: []Entry{entry}}
	started, release := make(chan struct{}), make(chan struct{})
	w, err := NewWorker(q, workerExecutor{run: func(context.Context, Message) error { close(started); <-release; return nil }}, testWorkerOptions())
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, started)
	q.mu.Lock()
	completed := len(q.completed)
	q.mu.Unlock()
	if completed != 0 {
		t.Fatalf("completed before Executor returned Applied: %d", completed)
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		q.mu.Lock()
		completed = len(q.completed)
		q.mu.Unlock()
		if completed == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if completed != 1 {
		t.Fatalf("Complete calls = %d, want 1", completed)
	}
	if err := w.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerStaleAttempt(t *testing.T) {
	entry := Entry{ID: "2-0", Message: routeMessage(), Attempt: 1, Lease: "old-lease"}
	q := &workerQueue{entries: []Entry{entry}}
	started, release := make(chan struct{}), make(chan struct{})
	w, err := NewWorker(q, workerExecutor{run: func(context.Context, Message) error { close(started); <-release; return ErrUnavailable }}, testWorkerOptions())
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, started)
	// Queue 端 lease fencing 保证即使旧执行结束，也只能 Retry 原尝试，不能成功 Complete。
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		q.mu.Lock()
		n := len(q.retried)
		q.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	q.mu.Lock()
	done, retried := len(q.completed), len(q.retried)
	q.mu.Unlock()
	if done != 0 || retried != 1 {
		t.Fatalf("completed/retried = %d/%d", done, retried)
	}
	if err := w.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerPermanentFailure(t *testing.T) {
	entry := Entry{ID: "3-0", Message: routeMessage(), Attempt: 1, Lease: "lease"}
	q := &workerQueue{entries: []Entry{entry}}
	started := make(chan struct{})
	w, err := NewWorker(q, workerExecutor{run: func(context.Context, Message) error { close(started); return ErrBusinessRejected }}, testWorkerOptions())
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, started)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		q.mu.Lock()
		n := len(q.failed)
		q.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	q.mu.Lock()
	failed, completed, retried := len(q.failed), len(q.completed), len(q.retried)
	q.mu.Unlock()
	if failed != 1 || completed != 0 || retried != 0 {
		t.Fatalf("failed/completed/retried = %d/%d/%d", failed, completed, retried)
	}
	if err := w.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerBackoff(t *testing.T) {
	fixedNow := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	message := routeMessage()
	message.CreatedAt = fixedNow
	entry := Entry{ID: "4-0", Message: message, Attempt: 3, Lease: "lease"}
	q := &workerQueue{entries: []Entry{entry}}
	started := make(chan struct{})
	opts := testWorkerOptions()
	var nowCalls int
	opts.Now = func() time.Time {
		nowCalls++ // 本用例单 worker，分别模拟领取前和执行结束后的时刻。
		if nowCalls > 1 {
			return fixedNow.Add(100 * time.Millisecond)
		}
		return fixedNow
	}
	w, err := NewWorker(q, workerExecutor{run: func(context.Context, Message) error { close(started); return ErrUnavailable }}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, started)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		q.mu.Lock()
		n := len(q.retried)
		q.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	q.mu.Lock()
	got := q.retried[0].due
	q.mu.Unlock()
	if want := fixedNow.Add(140 * time.Millisecond); !got.Equal(want) {
		t.Fatalf("attempt 3 retry due = %v, want %v", got, want)
	}
	if err := w.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerDrainTimeout(t *testing.T) {
	entry := Entry{ID: "5-0", Message: routeMessage(), Attempt: 1, Lease: "lease"}
	q := &workerQueue{entries: []Entry{entry}}
	started, release := make(chan struct{}), make(chan struct{})
	w, err := NewWorker(q, workerExecutor{run: func(context.Context, Message) error { close(started); <-release; return nil }}, testWorkerOptions())
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, started)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := w.Drain(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Drain() error = %v, want deadline", err)
	}
	q.mu.Lock()
	completed := len(q.completed)
	q.mu.Unlock()
	if completed != 0 {
		t.Fatalf("completed during blocked execution = %d", completed)
	}
	close(release)
	if err := w.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	q.mu.Lock()
	completed = len(q.completed)
	q.mu.Unlock()
	if completed != 1 {
		t.Fatalf("Complete calls after actual exit = %d, want 1", completed)
	}
}

func TestWorkerFailureArchiveErrorDoesNotAck(t *testing.T) {
	entry := Entry{ID: "6-0", Message: routeMessage(), Attempt: 1, Lease: "lease"}
	q := &workerQueue{entries: []Entry{entry}, failErr: errors.New("DLQ full")}
	started := make(chan struct{})
	w, err := NewWorker(q, workerExecutor{run: func(context.Context, Message) error { close(started); return ErrInvalid }}, testWorkerOptions())
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, started)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		q.mu.Lock()
		n := len(q.failed)
		q.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	q.mu.Lock()
	done := len(q.completed)
	q.mu.Unlock()
	if done != 0 {
		t.Fatalf("Complete calls after Fail error = %d", done)
	}
	if err := w.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerEmptyRecoveryDoesNotThrottleNewMessages(t *testing.T) {
	entries := []Entry{
		{ID: "7-0", Message: routeMessage(), Attempt: 1, Lease: "l1"},
		{ID: "8-0", Message: routeMessage(), Attempt: 1, Lease: "l2"},
		{ID: "9-0", Message: routeMessage(), Attempt: 1, Lease: "l3"},
	}
	q := &workerQueue{entries: entries}
	opts := testWorkerOptions()
	opts.RetryMin = time.Second // 仅连续空轮询才退避；有新消息时空 Recover 不应限速。
	opts.RetryMax = 2 * time.Second
	applied := make(chan struct{}, len(entries))
	w, err := NewWorker(q, workerExecutor{run: func(context.Context, Message) error { applied <- struct{}{}; return nil }}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	for range entries {
		select {
		case <-applied:
		case <-time.After(250 * time.Millisecond):
			t.Fatal("empty Recover throttled a continuously available new-message stream")
		}
	}
	if err := w.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerOverLimitAttemptFailsBeforeExecution(t *testing.T) {
	entry := Entry{ID: "10-0", Message: routeMessage(), Attempt: 101, Lease: "lease"}
	q := &workerQueue{entries: []Entry{entry}}
	executed := make(chan struct{}, 1)
	w, err := NewWorker(q, workerExecutor{run: func(context.Context, Message) error { executed <- struct{}{}; return nil }}, testWorkerOptions())
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		q.mu.Lock()
		failed := len(q.failed)
		q.mu.Unlock()
		if failed == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	q.mu.Lock()
	failed := len(q.failed)
	q.mu.Unlock()
	if failed != 1 {
		t.Fatal("over-limit attempt was not archived")
	}
	select {
	case <-executed:
		t.Fatal("over-limit attempt reached the executor")
	default:
	}
	if err := w.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerBackoffCapsWithoutOverflow(t *testing.T) {
	opts := testWorkerOptions()
	opts.RetryMin = time.Duration(1 << 62)
	opts.RetryMax = time.Duration(1<<63 - 1)
	w, err := NewWorker(&workerQueue{}, workerExecutor{run: func(context.Context, Message) error { return nil }}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := w.backoff(100); got != opts.RetryMax {
		t.Fatalf("large-attempt backoff = %v, want capped %v", got, opts.RetryMax)
	}
}

func TestWorkerStopAdmissionBeforeStartRejectsStart(t *testing.T) {
	w, err := NewWorker(&workerQueue{}, workerExecutor{run: func(context.Context, Message) error { return nil }}, testWorkerOptions())
	if err != nil {
		t.Fatal(err)
	}
	w.StopAdmission()
	if err := w.Start(context.Background()); !errors.Is(err, ErrDraining) {
		if err == nil {
			w.StopAdmission()
			_ = w.Drain(context.Background())
		}
		t.Fatalf("Start after StopAdmission = %v, want ErrDraining", err)
	}
}

func TestWorkerDrainBeforeStartRejectsStart(t *testing.T) {
	w, err := NewWorker(&workerQueue{}, workerExecutor{run: func(context.Context, Message) error { return nil }}, testWorkerOptions())
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); !errors.Is(err, ErrDraining) {
		if err == nil {
			w.StopAdmission()
			_ = w.Drain(context.Background())
		}
		t.Fatalf("Start after pre-start Drain = %v, want ErrDraining", err)
	}
}

func TestWorkerConcurrentStartStopDrainClosesLifecycle(t *testing.T) {
	entry := Entry{ID: "11-0", Message: routeMessage(), Attempt: 1, Lease: "lease"}
	q := &workerQueue{entries: []Entry{entry}}
	started, release := make(chan struct{}), make(chan struct{})
	var active atomic.Int32
	w, err := NewWorker(q, workerExecutor{run: func(context.Context, Message) error {
		active.Add(1)
		close(started)
		<-release
		active.Add(-1)
		return nil
	}}, testWorkerOptions())
	if err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	startResult := make(chan error, 1)
	drainResult := make(chan error, 1)
	drainFinished := make(chan struct{})
	go func() { <-gate; startResult <- w.Start(context.Background()) }()
	go func() { <-gate; w.StopAdmission() }()
	go func() {
		<-gate
		drainResult <- w.Drain(context.Background())
		close(drainFinished)
	}()
	close(gate)
	if err := <-startResult; err != nil && !errors.Is(err, ErrDraining) {
		t.Fatalf("concurrent Start() error = %v", err)
	}
	// 若 executor 已开始，释放后 Drain 必须等待它退出；若停止先赢，则 Drain 会先完成且无 executor。
	go func() {
		select {
		case <-started:
			close(release)
		case <-drainFinished:
			close(release)
		}
	}()
	if err := <-drainResult; err != nil {
		t.Fatalf("Drain() error = %v", err)
	}
	if active.Load() != 0 {
		t.Fatalf("Drain returned with active executor count %d", active.Load())
	}
	q.mu.Lock()
	readsAfterDrain := q.readCalls
	q.mu.Unlock()
	if err := w.Start(context.Background()); !errors.Is(err, ErrDraining) {
		t.Fatalf("Start after concurrent Drain = %v, want ErrDraining", err)
	}
	q.mu.Lock()
	readsAfterRejectedStart := q.readCalls
	q.mu.Unlock()
	if readsAfterRejectedStart != readsAfterDrain {
		t.Fatalf("queue reads changed after Drain: %d -> %d", readsAfterDrain, readsAfterRejectedStart)
	}
}
