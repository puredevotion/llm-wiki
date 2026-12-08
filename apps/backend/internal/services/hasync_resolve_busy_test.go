package services

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Resolve does not hang behind a running sync (which holds the lock through every Home Assistant
// call): it gives up after a short wait with ErrHASyncBusy.
func TestResolveDoesNotWaitForARunningSync(t *testing.T) {
	e := newSyncEnv(t)
	e.task(t, NewTask{Title: "Bins", HAList: list})
	e.svc.busyWait = 20 * time.Millisecond
	e.ha.entered, e.ha.gate = make(chan struct{}, 1), make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = e.svc.RunOnce(context.Background())
	}()
	<-e.ha.entered
	start := time.Now()
	err := e.svc.Resolve(context.Background(), "task", "x", ResolveRecreate)
	if !errors.Is(err, ErrHASyncBusy) {
		t.Errorf("want ErrHASyncBusy, got %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("Resolve waited %v", time.Since(start))
	}
	close(e.ha.gate)
	<-done
	e.ha.gate = nil
	// Once the run is over, Resolve works again (here: the item does not exist).
	if err := e.svc.Resolve(context.Background(), "task", "x", ResolveRecreate); errors.Is(err, ErrHASyncBusy) {
		t.Errorf("still busy: %v", err)
	}
}
