package clock

import (
	"context"
	"runtime"
	"testing"
	"time"
)

func TestFakeFiresTimersInOrderAtDueTime(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := NewFake(start)
	var got []time.Duration
	rec := func() { got = append(got, c.Now().Sub(start)) }
	c.AfterFunc(3*time.Second, rec)
	c.AfterFunc(1*time.Second, rec)
	stopped := c.AfterFunc(2*time.Second, rec)
	if !stopped.Stop() {
		t.Fatal("Stop before firing should report true")
	}
	c.Advance(5 * time.Second)
	if len(got) != 2 || got[0] != time.Second || got[1] != 3*time.Second {
		t.Fatalf("fired at %v, want [1s 3s]", got)
	}
	if c.Now().Sub(start) != 5*time.Second {
		t.Fatalf("now = %v", c.Now().Sub(start))
	}
}

func TestSleepWaitsOnTheClockAndStopsOnCancel(t *testing.T) {
	f := NewFake(time.Unix(0, 0))
	done := make(chan error, 1)
	go func() { done <- Sleep(context.Background(), f, time.Second) }()
	for f.Pending() == 0 {
		runtime.Gosched()
	}
	select {
	case <-done:
		t.Fatal("returned before the clock moved")
	default:
	}
	f.Advance(time.Second)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() { done <- Sleep(ctx, f, time.Hour) }()
	for f.Pending() == 0 {
		runtime.Gosched()
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancel must end the sleep")
	}
}

func TestHasTimerAtSeesOnlyPendingTimersDueThen(t *testing.T) {
	f := NewFake(time.Unix(0, 0))
	at := f.Now().Add(time.Second)
	if f.HasTimerAt(at) {
		t.Fatal("a timer before one was set")
	}
	tm := f.AfterFunc(time.Second, func() {})
	if !f.HasTimerAt(at) || f.HasTimerAt(at.Add(time.Nanosecond)) {
		t.Fatal("the timer is not found at exactly its time")
	}
	tm.Stop()
	if f.HasTimerAt(at) {
		t.Fatal("a stopped timer is still found")
	}
}
