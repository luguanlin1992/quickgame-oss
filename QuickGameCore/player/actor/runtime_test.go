package actor

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func options() Options { return Options{MailboxSize: 64, MailboxBytes: 1024, MaxKeys: 10} }

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("timeout")
		var zero T
		return zero
	}
}

func TestSameKeySerialAndDifferentKeysIndependent(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var factories atomic.Int32
	r, err := New(options(), func(key string) Handler[int, int] {
		factories.Add(1)
		value := 0
		return func(ctx context.Context, delta int) (int, error) {
			if delta == -1 {
				close(started)
				<-release
				return value, nil
			}
			value += delta
			return value, nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Drain(context.Background())
	first, _ := r.Submit(context.Background(), "a", -1, 1)
	await(t, started)
	second, _ := r.Submit(context.Background(), "a", 2, 1)
	other, _ := r.Submit(context.Background(), "b", 5, 1)
	if got := await(t, other); got.Value != 5 || got.Err != nil {
		t.Fatalf("%+v", got)
	}
	select {
	case <-second:
		t.Fatal("same key ran concurrently")
	default:
	}
	close(release)
	await(t, first)
	if got := await(t, second); got.Value != 2 || got.Err != nil {
		t.Fatalf("%+v", got)
	}
	if factories.Load() != 2 {
		t.Fatalf("created %d actors", factories.Load())
	}
}

func TestConcurrentFirstUseHasOneState(t *testing.T) {
	opts := options()
	opts.MailboxSize = 128
	r, _ := New(opts, func(string) Handler[int, int] {
		value := 0
		return func(_ context.Context, n int) (int, error) { value += n; return value, nil }
	})
	defer r.Drain(context.Background())
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			if _, err := r.Call(context.Background(), "same", 1, 1); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n, err := r.Call(context.Background(), "same", 0, 1); err != nil || n != 100 {
		t.Fatalf("%d %v", n, err)
	}
}

func TestQueueByteAndKeyLimits(t *testing.T) {
	for _, tt := range []struct {
		name         string
		slots, bytes int
	}{{"slots", 1, 100}, {"bytes", 10, 2}} {
		t.Run(tt.name, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			r, _ := New(Options{MailboxSize: tt.slots, MailboxBytes: tt.bytes, MaxKeys: 1}, func(string) Handler[int, int] {
				return func(_ context.Context, n int) (int, error) {
					if n == 0 {
						close(started)
						<-release
					}
					return n, nil
				}
			})
			first, _ := r.Submit(context.Background(), "a", 0, 1)
			await(t, started)
			queued, err := r.Submit(context.Background(), "a", 1, 2)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.Submit(context.Background(), "a", 2, 1); !errors.Is(err, ErrBusy) {
				t.Fatalf("got %v", err)
			}
			if _, err := r.Submit(context.Background(), "b", 2, 1); !errors.Is(err, ErrCapacity) {
				t.Fatalf("got %v", err)
			}
			if _, err := r.Submit(context.Background(), "a", 2, -1); !errors.Is(err, ErrInvalidSize) {
				t.Fatalf("got %v", err)
			}
			close(release)
			await(t, first)
			await(t, queued)
			if err := r.Drain(context.Background()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCancellationDoesNotBlockCompletion(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	r, _ := New(options(), func(string) Handler[int, int] {
		return func(_ context.Context, n int) (int, error) {
			if n == 1 {
				close(started)
				<-release
			}
			return n, nil
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, err := r.Call(ctx, "a", 1, 1); result <- err }()
	await(t, started)
	cancel()
	if err := await(t, result); !errors.Is(err, ErrResultUnknown) || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	close(release)
	if n, err := r.Call(context.Background(), "a", 2, 1); n != 2 || err != nil {
		t.Fatalf("%d %v", n, err)
	}
	if _, err := r.Submit(ctx, "a", 3, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if err := r.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestDrainRejectsNewWorkAndFinishesAcceptedWork(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	r, _ := New(options(), func(string) Handler[int, int] {
		return func(_ context.Context, n int) (int, error) {
			if n == 1 {
				close(started)
				<-release
			}
			return n, nil
		}
	})
	first, _ := r.Submit(context.Background(), "a", 1, 1)
	await(t, started)
	second, _ := r.Submit(context.Background(), "a", 2, 1)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.Drain(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if _, err := r.Submit(context.Background(), "a", 3, 1); !errors.Is(err, ErrDraining) {
		t.Fatalf("got %v", err)
	}
	close(release)
	await(t, first)
	if got := await(t, second); got.Value != 2 || got.Err != nil {
		t.Fatalf("%+v", got)
	}
	if err := r.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestPanicQuarantinesKey(t *testing.T) {
	r, _ := New(options(), func(string) Handler[int, int] {
		return func(_ context.Context, n int) (int, error) {
			if n == 1 {
				panic("corrupt state")
			}
			return n, nil
		}
	})
	defer r.Drain(context.Background())
	if _, err := r.Call(context.Background(), "a", 1, 1); !errors.Is(err, ErrPoisoned) {
		t.Fatalf("got %v", err)
	}
	if _, err := r.Call(context.Background(), "a", 2, 1); !errors.Is(err, ErrPoisoned) {
		t.Fatalf("got %v", err)
	}
	if n, err := r.Call(context.Background(), "b", 2, 1); err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
}

func TestConcurrentDrainAndSubmit(t *testing.T) {
	r, _ := New(options(), func(string) Handler[int, int] { return func(_ context.Context, n int) (int, error) { return n, nil } })
	var wg sync.WaitGroup
	for range 30 {
		wg.Go(func() {
			for range 50 {
				_, err := r.Call(context.Background(), "a", 1, 1)
				if err != nil && !errors.Is(err, ErrDraining) && !errors.Is(err, ErrBusy) {
					t.Error(err)
				}
			}
		})
	}
	wg.Go(func() { _ = r.Drain(context.Background()) })
	wg.Wait()
	if stats := r.Stats(); stats.Queued != 0 || stats.QueuedBytes != 0 {
		t.Fatalf("%+v", stats)
	}
}
