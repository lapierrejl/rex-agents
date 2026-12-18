package lock

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOneHolderAtATime(t *testing.T) {
	f := Files{Dir: t.TempDir(), Poll: time.Millisecond}
	var inside, worst atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock, err := f.Lock(context.Background(), "tab-session-agents")
			if err != nil {
				t.Error(err)
				return
			}
			n := inside.Add(1)
			for {
				w := worst.Load()
				if n <= w || worst.CompareAndSwap(w, n) {
					break
				}
			}
			time.Sleep(2 * time.Millisecond)
			inside.Add(-1)
			unlock()
		}()
	}
	wg.Wait()
	if worst.Load() != 1 {
		t.Fatalf("%d holders at once", worst.Load())
	}
}

func TestDifferentNamesDoNotBlockEachOther(t *testing.T) {
	f := Files{Dir: t.TempDir(), Poll: time.Millisecond}
	a, err := f.Lock(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	defer a()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	b, err := f.Lock(ctx, "b/with spaces and /slashes")
	if err != nil {
		t.Fatal(err)
	}
	b()
}

func TestWaitingEndsWithTheContext(t *testing.T) {
	f := Files{Dir: t.TempDir(), Poll: time.Millisecond}
	held, _ := f.Lock(context.Background(), "x")
	defer held()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := f.Lock(ctx, "x"); err == nil {
		t.Fatal("must not acquire a held lock")
	}
}

func TestReleaseLetsTheNextIn(t *testing.T) {
	f := Files{Dir: t.TempDir(), Poll: time.Millisecond}
	unlock, _ := f.Lock(context.Background(), "x")
	unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	again, err := f.Lock(ctx, "x")
	if err != nil {
		t.Fatal(err)
	}
	again()
}

func TestTryLockNeverWaitsAndFreesOnRelease(t *testing.T) {
	f := Files{Dir: t.TempDir(), Poll: time.Millisecond}
	release, err := f.TryLock("watcher")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.TryLock("watcher"); !errors.Is(err, ErrHeld) {
		t.Fatalf("a held lock: %v", err)
	}
	if other, err := f.TryLock("other"); err != nil {
		t.Fatalf("another name is free: %v", err)
	} else {
		other()
	}
	release()
	again, err := f.TryLock("watcher")
	if err != nil {
		t.Fatalf("released: %v", err)
	}
	again()
}
