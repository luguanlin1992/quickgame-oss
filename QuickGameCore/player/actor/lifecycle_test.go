package actor

import (
	"context"
	"errors"
	"testing"
)

func TestGlobalQueueBudget(t *testing.T) {
	for _, bytes := range []bool{false, true} {
		opts := options()
		opts.MaxQueued = 1
		opts.MaxQueuedBytes = 100
		if bytes {
			opts.MaxQueued = 10
			opts.MaxQueuedBytes = 2
		}
		entered := make(chan struct{}, 2)
		release := make(chan struct{})
		r, _ := New(opts, func(string) Handler[int, int] {
			return func(_ context.Context, n int) (int, error) {
				if n == 0 {
					entered <- struct{}{}
					<-release
				}
				return n, nil
			}
		})
		defer r.Drain(context.Background())
		a, _ := r.Submit(context.Background(), "a", 0, 1)
		await(t, entered)
		b, _ := r.Submit(context.Background(), "b", 0, 1)
		await(t, entered)
		ctx, cancel := context.WithCancel(context.Background())
		q, err := r.Submit(ctx, "a", 1, 2)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = r.Submit(context.Background(), "b", 1, 1); !errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
		cancel()
		close(release)
		await(t, a)
		await(t, b)
		await(t, q)
		if s := r.Stats(); s.Queued != 0 || s.QueuedBytes != 0 || s.InFlight != 0 {
			t.Fatal(s)
		}
	}
}

func TestRetirePreservesSingleWriter(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	r, _ := New(options(), func(string) Handler[int, int] {
		return func(_ context.Context, n int) (int, error) {
			if n == 0 {
				close(entered)
				<-release
			}
			return n, nil
		}
	})
	defer r.Drain(context.Background())
	first, _ := r.Submit(context.Background(), "a", 0, 1)
	await(t, entered)
	if ok, err := r.Retire(context.Background(), "a", func() bool { return true }, nil); ok || err != nil {
		t.Fatal(ok, err)
	}
	close(release)
	await(t, first)
	cleaning, finish := make(chan struct{}), make(chan struct{})
	done := make(chan bool, 1)
	go func() {
		ok, err := r.Retire(context.Background(), "a", func() bool { return true }, func(context.Context) error { close(cleaning); <-finish; return nil })
		if err != nil {
			t.Error(err)
		}
		done <- ok
	}()
	await(t, cleaning)
	if _, err := r.Call(context.Background(), "a", 1, 1); !errors.Is(err, ErrRetiring) {
		t.Fatal(err)
	}
	close(finish)
	if !await(t, done) {
		t.Fatal("not retired")
	}
	if _, err := r.CallExisting(context.Background(), "a", 1, 1); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := r.Call(context.Background(), "a", 1, 1); err != nil {
		t.Fatal(err)
	}
}

func TestRetireCleanupRetry(t *testing.T) {
	r, _ := New(options(), func(string) Handler[int, int] { return func(_ context.Context, n int) (int, error) { return n, nil } })
	defer r.Drain(context.Background())
	r.Call(context.Background(), "a", 1, 1)
	attempts := 0
	cleanup := func(context.Context) error {
		attempts++
		if attempts == 1 {
			return errors.New("retry")
		}
		return nil
	}
	if ok, err := r.Retire(context.Background(), "a", func() bool { return true }, cleanup); ok || err == nil {
		t.Fatal(ok, err)
	}
	if s := r.Stats(); s.Keys != 1 || s.Retiring != 1 {
		t.Fatal(s)
	}
	if ok, err := r.Retire(context.Background(), "a", func() bool { return false }, nil); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if s := r.Stats(); s.Keys != 0 || s.Retired != 1 || s.RetireFailures != 1 {
		t.Fatal(s)
	}
}

func TestRetireDrainRace(t *testing.T) {
	r, _ := New(options(), func(string) Handler[int, int] { return func(_ context.Context, n int) (int, error) { return n, nil } })
	r.Call(context.Background(), "a", 1, 1)
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan bool, 1)
	go func() {
		ok, _ := r.Retire(context.Background(), "a", func() bool { return true }, func(context.Context) error { close(entered); <-release; return nil })
		done <- ok
	}()
	await(t, entered)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.Drain(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	close(release)
	await(t, done)
	if err := r.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
}
