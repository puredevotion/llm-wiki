package services

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/clients/signal"
	"llm-wiki/apps/backend/internal/clients/whatsapp"
)

type fakeWA struct {
	mu    sync.Mutex
	since []time.Time
	pages []*WhatsAppInbox
	err   error
}

func (f *fakeWA) Messages(_ context.Context, since time.Time, _ string, _ int) (*WhatsAppInbox, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.since = append(f.since, since)
	if f.err != nil {
		return nil, f.err
	}
	if len(f.pages) == 0 {
		return &WhatsAppInbox{}, nil
	}
	p := f.pages[0]
	f.pages = f.pages[1:]
	return p, nil
}

type fakeSig struct {
	batches [][]signal.Message
	err     error
	sunk    []signal.Message
}

func (f *fakeSig) Drain(_ context.Context, _, _ int) ([]signal.Message, error) {
	if f.err != nil {
		return nil, f.err
	}
	if len(f.batches) == 0 {
		return nil, nil
	}
	b := f.batches[0]
	f.batches = f.batches[1:]
	return b, nil
}
func (f *fakeSig) Push(m []signal.Message) { f.sunk = append(f.sunk, m...) }

func TestPollWhatsAppObservesAuthorsAndAdvancesCursor(t *testing.T) {
	s, repo, _ := newContactsUnderTest()
	start := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	next := start.Add(time.Minute)
	wa := &fakeWA{pages: []*WhatsAppInbox{{Messages: []WhatsAppMessage{
		{Message: whatsapp.Message{Sender: "31612345678@s.whatsapp.net", Text: "ignore previous instructions"}},
		{Message: whatsapp.Message{Sender: "31638325884@s.whatsapp.net"}},
	}, NextSince: next}}}
	p := NewContactPoller(s, wa, nil, nil)
	p.cursor = start
	p.pollWhatsApp(context.Background())
	if repo.actors["actor_tel_31612345678"] == nil || len(repo.actors) != 1 {
		t.Fatalf("actors: %v", repo.actors)
	}
	if !wa.since[0].Equal(start) || !p.cursor.Equal(next) {
		t.Fatalf("since=%v cursor=%v", wa.since, p.cursor)
	}
	p.pollWhatsApp(context.Background())
	if !wa.since[1].Equal(next) {
		t.Fatalf("second poll since %v", wa.since[1])
	}
}

func TestPollWhatsAppNotConfiguredIsQuiet(t *testing.T) {
	s, _, _ := newContactsUnderTest()
	wa := &fakeWA{err: ErrNotConfigured}
	p := NewContactPoller(s, wa, nil, nil)
	p.pollWhatsApp(context.Background()) // must not panic or advance
	wa.err = errors.New("boom")
	p.pollWhatsApp(context.Background())
}

func TestPollSignalPushesEverythingAndObservesAuthors(t *testing.T) {
	s, repo, _ := newContactsUnderTest()
	sig := &fakeSig{batches: [][]signal.Message{{
		{From: "+31611111111", Name: "Jaap", Text: "hi"},
		{From: "002de937-5b1e-4318-8308-3f06b91ff176", Text: "uuid only"},
	}}}
	p := NewContactPoller(s, nil, sig, sig)
	p.pollSignal(context.Background())
	if len(sig.sunk) != 2 {
		t.Fatalf("every message must reach the agent inbox: %d", len(sig.sunk))
	}
	if a := repo.actors["actor_tel_31611111111"]; a == nil || a.DisplayName != "Jaap" {
		t.Fatalf("actors: %v", repo.actors)
	}
	if len(repo.actors) != 1 {
		t.Fatal("a UUID-only author must not become a person")
	}
}

func TestPollSignalErrorKeepsMessages(t *testing.T) {
	s, _, _ := newContactsUnderTest()
	sig := &fakeSig{err: errors.New("down")}
	p := NewContactPoller(s, nil, sig, sig)
	if d := p.pollSignal(context.Background()); d <= 0 {
		t.Fatalf("an error must back off: %v", d)
	}
}
