package connectors

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/clients/signal"
	"llm-wiki/apps/backend/internal/services"
)

var (
	_ services.SignalSink  = (*SignalInbox)(nil)
	_ services.SignalDrain = (*SignalBridge)(nil)
)

func msgs(n int, text string) []signal.Message {
	out := make([]signal.Message, n)
	for i := range out {
		out[i] = signal.Message{From: "+31600000001", Text: text, Timestamp: int64(i)}
	}
	return out
}

func TestInboxPopConsumesOldestFirst(t *testing.T) {
	in := NewSignalInbox()
	in.Push([]signal.Message{{Text: "a"}, {Text: "b"}, {Text: "c"}})
	got := in.Pop(context.Background(), 2, 0)
	if len(got) != 2 || got[0].Text != "a" || got[1].Text != "b" {
		t.Fatalf("%+v", got)
	}
	got = in.Pop(context.Background(), 10, 0)
	if len(got) != 1 || got[0].Text != "c" {
		t.Fatalf("%+v", got)
	}
	if got = in.Pop(context.Background(), 10, 0); len(got) != 0 {
		t.Fatalf("consumed messages must not come back: %+v", got)
	}
}

func TestInboxKeepsTheNewest500(t *testing.T) {
	in := NewSignalInbox()
	in.Push(msgs(400, "old"))
	in.Push(msgs(300, "new"))
	got := in.Pop(context.Background(), 1000, 0)
	if len(got) != SignalInboxMax {
		t.Fatalf("%d", len(got))
	}
	if got[0].Text != "old" || got[len(got)-1].Text != "new" || got[SignalInboxMax-300].Text != "new" {
		t.Fatalf("the oldest must be dropped, order kept")
	}
}

func TestInboxDropsMessagesOlderThan72Hours(t *testing.T) {
	in := NewSignalInbox()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	in.now = func() time.Time { return now }
	in.Push([]signal.Message{{Text: "stale"}})
	now = now.Add(SignalInboxTTL + time.Minute)
	in.Push([]signal.Message{{Text: "fresh"}})
	got := in.Pop(context.Background(), 10, 0)
	if len(got) != 1 || got[0].Text != "fresh" {
		t.Fatalf("%+v", got)
	}
}

func TestInboxPopWaitsForNewMessages(t *testing.T) {
	in := NewSignalInbox()
	go func() {
		time.Sleep(50 * time.Millisecond)
		in.Push([]signal.Message{{Text: "late"}})
	}()
	start := time.Now()
	got := in.Pop(context.Background(), 5, 2)
	if len(got) != 1 || got[0].Text != "late" || time.Since(start) > time.Second {
		t.Fatalf("%+v after %v", got, time.Since(start))
	}
}

func TestInboxPopHonoursContextAndWait(t *testing.T) {
	in := NewSignalInbox()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := in.Pop(ctx, 5, 10); len(got) != 0 {
		t.Fatal("cancelled")
	}
	start := time.Now()
	if got := in.Pop(context.Background(), 5, 1); len(got) != 0 || time.Since(start) > 2*time.Second {
		t.Fatal("must return empty after the wait")
	}
}

func TestBridgeReceiveReadsTheInboxNotTheBridge(t *testing.T) {
	var receives int32
	srv := signalServer(t, new(int32))
	b := NewSignalBridge(creds(srv.URL))
	in := NewSignalInbox()
	b.WithInbox(in)
	in.Push([]signal.Message{{From: "+31600000009", Text: "buffered"}})
	got, err := b.Receive(context.Background(), 10, 0)
	if err != nil || len(got) != 1 || got[0].Text != "buffered" {
		t.Fatalf("%+v %v", got, err)
	}
	_ = receives
	// Drain still goes to the bridge, and is the poller's only door to it.
	d, err := b.Drain(context.Background(), 10, 0)
	if err != nil || len(d) != 1 || d[0].From != "+31600000001" {
		t.Fatalf("drain: %+v %v", d, err)
	}
	atomic.AddInt32(&receives, 1)
}

func TestBridgeReceiveWithInboxStillReportsNotConfigured(t *testing.T) {
	b := NewSignalBridge(func(context.Context, string) (map[string]string, map[string]string, error) {
		return nil, nil, services.ErrNotConfigured
	})
	b.WithInbox(NewSignalInbox())
	if _, err := b.Receive(context.Background(), 5, 0); err == nil {
		t.Fatal("an unconfigured bridge must say so")
	}
}

func TestBridgeReceiveWithInboxCapsTheBatch(t *testing.T) {
	srv := signalServer(t, new(int32))
	b := NewSignalBridge(creds(srv.URL))
	in := NewSignalInbox()
	b.WithInbox(in)
	in.Push(msgs(250, "x"))
	got, _ := b.Receive(context.Background(), 0, 0)
	if len(got) != 20 {
		t.Fatalf("default limit: %d", len(got))
	}
	got, _ = b.Receive(context.Background(), 1000, 0)
	if len(got) != 100 {
		t.Fatalf("max limit: %d", len(got))
	}
}
