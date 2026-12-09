package services

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/clients/signal"
	"llm-wiki/apps/backend/internal/clients/whatsapp"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/storage/memory"
)

func newMessages(keep int) (*MessageService, *memory.Store) {
	st := memory.NewStore()
	s := NewMessageService(st.Messages(), keep, "+31638325884")
	s.now = func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) }
	return s, st
}

func TestFromWhatsAppMapsFieldsAndDirection(t *testing.T) {
	sent := time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)
	m := FromWhatsApp(whatsapp.Message{ID: "ABC", Chat: "120363@g.us", Sender: "31612345678@s.whatsapp.net", Time: sent, Received: sent.Add(time.Second), Text: "hoi"}, "+31638325884")
	if m.Channel != "whatsapp" || m.ExternalID != "ABC" || m.ChatID != "120363@g.us" || m.Sender != "31612345678@s.whatsapp.net" ||
		m.Direction != domain.MessageIn || !m.SentAt.Equal(sent) || m.Text != "hoi" {
		t.Fatalf("%+v", m)
	}
	own := FromWhatsApp(whatsapp.Message{ID: "D", Chat: "31612345678@s.whatsapp.net", Sender: "31638325884:3@s.whatsapp.net", Time: sent}, "+31638325884")
	if own.Direction != domain.MessageOut {
		t.Fatalf("a message from the owner's own number is outgoing: %+v", own)
	}
}

func TestFromWhatsAppEmptySenderInDirectChatIsThePartner(t *testing.T) {
	m := FromWhatsApp(whatsapp.Message{ID: "A", Chat: "31611307901@s.whatsapp.net", Text: "hoi"}, "+31638325884")
	if m.Sender != "31611307901@s.whatsapp.net" || m.Direction != domain.MessageIn {
		t.Fatalf("%+v", m)
	}
	g := FromWhatsApp(whatsapp.Message{ID: "B", Chat: "120363@g.us", Text: "hoi"}, "+31638325884")
	if g.Sender != "" {
		t.Fatalf("a group message without sender stays unknown: %+v", g)
	}
}

func TestFromSignalMapsFieldsAndDirection(t *testing.T) {
	ts := time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC).UnixMilli()
	m := FromSignal(signal.Message{From: "+31611111111", Name: "Jaap", Timestamp: ts, Text: "hi"}, "+31638325884")
	if m.Channel != "signal" || m.ExternalID != "+31611111111:"+strconv.FormatInt(ts, 10) || m.ChatID != "+31611111111" || m.Sender != "+31611111111" ||
		m.Direction != domain.MessageIn || m.SentAt.UnixMilli() != ts {
		t.Fatalf("%+v", m)
	}
	g := FromSignal(signal.Message{From: "+31611111111", Group: "group.abc", Timestamp: ts}, "+31638325884")
	if g.ChatID != "group.abc" {
		t.Fatalf("a group message belongs to the group chat: %+v", g)
	}
}

func TestIngestTruncatesTextAndKeepsTheNewest(t *testing.T) {
	s, st := newMessages(3)
	ctx := context.Background()
	long := strings.Repeat("é", MessageTextMax+50)
	var batch []*domain.Message
	for i := 0; i < 5; i++ {
		batch = append(batch, &domain.Message{Channel: "whatsapp", ExternalID: string(rune('a' + i)), ChatID: "c", Sender: "31611111111",
			Direction: domain.MessageIn, SentAt: time.Date(2026, 12, 8, 10, i, 0, 0, time.UTC), Text: long})
	}
	if n, err := s.Ingest(ctx, batch); err != nil || n != 5 {
		t.Fatalf("%d %v", n, err)
	}
	if c, _ := st.Messages().Count(ctx); c != 3 {
		t.Fatalf("cap: %d", c)
	}
	got, _ := s.Query(ctx, domain.MessageFilter{Limit: 1})
	if r := []rune(got[0].Text); len(r) > MessageTextMax+len(" [truncated]") || !strings.HasSuffix(got[0].Text, " [truncated]") {
		t.Fatalf("text not capped: %d runes", len(r))
	}
	if got[0].ReceivedAt.IsZero() {
		t.Fatal("received_at must be filled")
	}
}

func TestRecordSentStoresAnOutgoingMessage(t *testing.T) {
	s, _ := newMessages(100)
	ctx := context.Background()
	s.RecordSent(ctx, "whatsapp", "+31612345678", "Tot zo")
	got, _ := s.Query(ctx, domain.MessageFilter{Direction: domain.MessageOut})
	if len(got) != 1 || got[0].Channel != "whatsapp" || got[0].ChatID != "+31612345678" || got[0].Text != "Tot zo" || got[0].Sender != "+31638325884" {
		t.Fatalf("%+v", got)
	}
	s.RecordSent(ctx, "signal", "group.abc", "x")
	s.RecordSent(ctx, "signal", "group.abc", "x") // a second identical send is a second message
	if c, _ := s.Query(ctx, domain.MessageFilter{Chat: "group.abc"}); len(c) != 2 {
		t.Fatalf("%d", len(c))
	}
}

func TestMessageServiceDeleteNeedsAScope(t *testing.T) {
	s, _ := newMessages(100)
	if _, err := s.Delete(context.Background(), domain.MessageFilter{}); err == nil {
		t.Fatal("deleting everything by accident must fail")
	}
}
