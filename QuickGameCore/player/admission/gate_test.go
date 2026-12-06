package admission

import (
	"sync"
	"testing"
)

func TestGateBoundedAndIdempotentRelease(t *testing.T) {
	g, err := New(2)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := g.TryAcquire()
	if !ok {
		t.Fatal("first")
	}
	b, ok := g.TryAcquire()
	if !ok {
		t.Fatal("second")
	}
	if _, ok = g.TryAcquire(); ok {
		t.Fatal("over limit")
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(a)
	}
	wg.Wait()
	c, ok := g.TryAcquire()
	if !ok {
		t.Fatal("capacity not returned")
	}
	if _, ok = g.TryAcquire(); ok {
		t.Fatal("double release increased capacity")
	}
	b()
	c()
	if s := g.Stats(); s.InFlight != 0 || s.Rejected != 2 || s.Limit != 2 {
		t.Fatal(s)
	}
	if _, err = New(0); err == nil {
		t.Fatal("zero limit")
	}
}
