package services

import (
	"context"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

func seedStored(t *testing.T, ms *MessageService) {
	t.Helper()
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	var batch []*domain.Message
	for i, txt := range []string{"eerste bericht", "tweede pizza", "derde bericht", "vierde pizza"} {
		at := base.Add(time.Duration(i) * time.Minute)
		batch = append(batch, &domain.Message{Channel: "whatsapp", ExternalID: string(rune('a' + i)), ChatID: "chat" + string(rune('1'+i%2)), Sender: "31611111111@s.whatsapp.net",
			SenderActorID: "actor_tel_31611111111", Direction: domain.MessageIn, SentAt: at, ReceivedAt: at, Text: txt})
	}
	batch = append(batch, &domain.Message{Channel: "signal", ExternalID: "x", ChatID: "chat1", Sender: "+31699999999", Direction: domain.MessageIn, SentAt: base, ReceivedAt: base, Text: "signal pizza"})
	if _, err := ms.Ingest(context.Background(), batch); err != nil {
		t.Fatal(err)
	}
}

func TestWhatsAppMessagesReadFromTheStore(t *testing.T) {
	s, bridge, _, _ := newWA(t)
	ms, _ := newMessages(100)
	seedStored(t, ms)
	s.WithMessages(ms)
	ctx := context.Background()

	// Without since: the newest `limit` messages, oldest first among them.
	in, err := s.Messages(ctx, time.Time{}, "", 2)
	if err != nil || len(in.Messages) != 2 || in.Messages[0].ID != "c" || in.Messages[1].ID != "d" {
		t.Fatalf("newest kept: %+v %v", in, err)
	}
	if !in.Untrusted || in.Notice != WhatsAppUntrustedNotice || !in.Messages[0].Untrusted {
		t.Fatalf("the untrusted notice must stay: %+v", in)
	}
	if in.Messages[0].Direction != domain.MessageIn || in.Messages[0].Person != "actor_tel_31611111111" || in.Messages[0].Chat != "chat1" {
		t.Fatalf("mapped fields: %+v", in.Messages[0])
	}
	// With since: oldest first, paged by more / next_since; only this channel.
	since := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	p1, _ := s.Messages(ctx, since, "", 2)
	if len(p1.Messages) != 2 || p1.Messages[0].ID != "a" || !p1.More || p1.NextSince.IsZero() {
		t.Fatalf("page 1: %+v", p1)
	}
	p2, _ := s.Messages(ctx, p1.NextSince, "", 10)
	seen := map[string]bool{}
	for _, m := range append(p1.Messages, p2.Messages...) {
		seen[m.ID] = true
	}
	if len(seen) != 4 || p2.More {
		t.Fatalf("paging must reach every message: %v more=%v", seen, p2.More)
	}
	if in, _ = s.Messages(ctx, since, "chat2", 10); len(in.Messages) != 2 {
		t.Fatalf("chat filter: %+v", in)
	}
	if bridge.gotLimit != 0 {
		t.Fatal("with a store the bridge is not asked")
	}
}

func TestWhatsAppMessagesMatchingSearchesText(t *testing.T) {
	s, _, _, _ := newWA(t)
	ms, _ := newMessages(100)
	seedStored(t, ms)
	s.WithMessages(ms)
	in, err := s.MessagesMatching(context.Background(), time.Time{}, "", "pizza", 10)
	if err != nil || len(in.Messages) != 2 {
		t.Fatalf("only whatsapp messages with the word: %+v %v", in, err)
	}
}

func TestWhatsAppMessagesWithoutAStoreAskTheBridge(t *testing.T) {
	s, bridge, _, _ := newWA(t)
	bridge.msgs = nil
	if _, err := s.Messages(context.Background(), time.Time{}, "c", 7); err != nil || bridge.gotLimit != 7 {
		t.Fatalf("%v %d", err, bridge.gotLimit)
	}
}

func TestWhatsAppSendIsRecorded(t *testing.T) {
	s, bridge, _, _ := newWA(t)
	ms, _ := newMessages(100)
	s.WithMessages(ms)
	if err := s.Send(context.Background(), "+31612345678", "Tot zo"); err != nil || len(bridge.sent) != 1 {
		t.Fatalf("%v %v", err, bridge.sent)
	}
	got, _ := ms.Query(context.Background(), domain.MessageFilter{Direction: domain.MessageOut})
	if len(got) != 1 || got[0].Channel != "whatsapp" || got[0].ChatID != "+31612345678" || got[0].Text != "Tot zo" {
		t.Fatalf("%+v", got)
	}
	bridge.sendErr = context.DeadlineExceeded
	_ = s.Send(context.Background(), "+31612345678", "mislukt")
	if got, _ = ms.Query(context.Background(), domain.MessageFilter{Direction: domain.MessageOut}); len(got) != 1 {
		t.Fatal("a failed send is not recorded")
	}
}
