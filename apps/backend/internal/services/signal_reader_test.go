package services

import (
	"context"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

func seedSignal(t *testing.T, ms *MessageService) time.Time {
	t.Helper()
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	var batch []*domain.Message
	for i, txt := range []string{"hallo", "pizza vanavond", "tot dan", "factuur"} {
		at := base.Add(time.Duration(i) * time.Minute)
		chat := "+31611111111"
		if i == 3 {
			chat = "group.abc"
		}
		batch = append(batch, &domain.Message{Channel: "signal", ExternalID: string(rune('a' + i)), ChatID: chat, Sender: "+31611111111", SenderActorID: "actor_tel_31611111111",
			Direction: domain.MessageIn, SentAt: at, ReceivedAt: at, Text: txt})
	}
	batch = append(batch, &domain.Message{Channel: "whatsapp", ExternalID: "w", ChatID: "c", Sender: "x", Direction: domain.MessageIn, SentAt: base, ReceivedAt: base, Text: "pizza whatsapp"})
	if _, err := ms.Ingest(context.Background(), batch); err != nil {
		t.Fatal(err)
	}
	return base
}

func TestSignalReaderNewestKeptThenPagedBySince(t *testing.T) {
	ms, _ := newMessages(100)
	base := seedSignal(t, ms)
	r := NewSignalReader(ms)
	ctx := context.Background()
	page, err := r.Read(ctx, SignalQuery{Limit: 2})
	if err != nil || len(page.Messages) != 2 || page.Messages[0].Text != "tot dan" || page.Messages[1].Text != "factuur" {
		t.Fatalf("newest kept, oldest first: %+v %v", page, err)
	}
	if page.Messages[1].Group != "group.abc" || page.Messages[0].From != "+31611111111" || page.Messages[0].Person != "actor_tel_31611111111" {
		t.Fatalf("mapped: %+v", page.Messages)
	}
	p1, _ := r.Read(ctx, SignalQuery{Since: base, Limit: 2})
	if len(p1.Messages) != 2 || p1.Messages[0].Text != "hallo" || !p1.More || p1.NextSince.IsZero() {
		t.Fatalf("p1: %+v", p1)
	}
	p2, _ := r.Read(ctx, SignalQuery{Since: p1.NextSince, Limit: 10})
	if p2.More || len(p2.Messages) < 2 {
		t.Fatalf("p2: %+v", p2)
	}
}

func TestSignalReaderFiltersAndStaysOnItsChannel(t *testing.T) {
	ms, _ := newMessages(100)
	seedSignal(t, ms)
	r := NewSignalReader(ms)
	ctx := context.Background()
	if p, _ := r.Read(ctx, SignalQuery{Query: "pizza"}); len(p.Messages) != 1 || p.Messages[0].Text != "pizza vanavond" {
		t.Fatalf("query: %+v", p)
	}
	if p, _ := r.Read(ctx, SignalQuery{Chat: "group.abc"}); len(p.Messages) != 1 {
		t.Fatalf("chat: %+v", p)
	}
}

func TestSignalReaderWaitsForNewMessages(t *testing.T) {
	ms, _ := newMessages(100)
	ms.now = time.Now // a message arriving now is newer than the moment the wait began
	r := NewSignalReader(ms)
	r.poll = 10 * time.Millisecond
	go func() {
		time.Sleep(60 * time.Millisecond)
		_, _ = ms.Ingest(context.Background(), []*domain.Message{{Channel: "signal", ExternalID: "n", ChatID: "c", Sender: "+31611111111", Direction: domain.MessageIn, Text: "laat"}})
	}()
	start := time.Now()
	p, err := r.Read(context.Background(), SignalQuery{WaitSeconds: 2})
	if err != nil || len(p.Messages) != 1 || time.Since(start) > time.Second {
		t.Fatalf("%+v %v after %v", p, err, time.Since(start))
	}
	// Nothing arrives: it returns empty after the wait, and honours a cancelled context.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	empty := NewSignalReader(func() *MessageService { m, _ := newMessages(10); return m }())
	if p, _ := empty.Read(ctx, SignalQuery{WaitSeconds: 5}); len(p.Messages) != 0 {
		t.Fatal("cancelled")
	}
}
