package services

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"llm-wiki/apps/backend/internal/clients/signal"
)

const (
	pollerWhatsAppPages  = 5
	pollerSignalBatch    = 100
	pollerSignalEvery    = 10 * time.Second
	pollerSignalLongPoll = 5
	pollerBackoff        = 30 * time.Second
)

// WhatsAppFeed is the inbound side of WhatsAppService (non-consuming, read by cursor).
type WhatsAppFeed interface {
	Messages(ctx context.Context, since time.Time, chat string, limit int) (*WhatsAppInbox, error)
}

// SignalDrain reads new Signal messages from the bridge. This consumes them there.
type SignalDrain interface {
	Drain(ctx context.Context, limit, waitSeconds int) ([]signal.Message, error)
}

// SignalSink receives every drained message, so the agent's kb.signal read still sees them.
type SignalSink interface {
	Push(msgs []signal.Message)
}

// ContactPoller watches the two channels and tells the ContactService who wrote. It is the only
// consumer of the Signal bridge: Signal's receive endpoint deletes what it returns, so it
// hands every message on to the SignalSink (the agent-facing inbox) after reading the author.
// Only messages that arrive after start are seen: neither bridge offers history.
type ContactPoller struct {
	contacts *ContactService
	wa       WhatsAppFeed
	sig      SignalDrain
	sink     SignalSink
	log      *slog.Logger

	mu     sync.Mutex
	cursor time.Time // WhatsApp: only messages received at or after this
}

// NewContactPoller returns a poller; any of wa, sig or sink may be nil to leave that side off.
func NewContactPoller(c *ContactService, wa WhatsAppFeed, sig SignalDrain, sink SignalSink) *ContactPoller {
	return &ContactPoller{contacts: c, wa: wa, sig: sig, sink: sink, log: slog.Default(), cursor: time.Now()}
}

// WithLogger sets the logger.
func (p *ContactPoller) WithLogger(l *slog.Logger) *ContactPoller {
	if l != nil {
		p.log = l
	}
	return p
}

// Run polls until ctx ends. interval is the WhatsApp poll interval; zero or less turns the poller off.
func (p *ContactPoller) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	var wg sync.WaitGroup
	if p.wa != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t := time.NewTicker(interval)
			defer t.Stop()
			for {
				p.pollWhatsApp(ctx)
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}
	if p.sig != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				d := p.pollSignal(ctx)
				select {
				case <-ctx.Done():
					return
				case <-time.After(d):
				}
			}
		}()
	}
	wg.Wait()
}

func (p *ContactPoller) pollWhatsApp(ctx context.Context) {
	if p.wa == nil {
		return
	}
	before := p.contacts.Stats()
	p.mu.Lock()
	cursor := p.cursor
	p.mu.Unlock()
	for page := 0; page < pollerWhatsAppPages; page++ {
		in, err := p.wa.Messages(ctx, cursor, "", whatsappMaxLimit)
		if err != nil {
			if !errors.Is(err, ErrNotConfigured) && ctx.Err() == nil {
				p.log.Warn("contacts: whatsapp poll failed")
			}
			break
		}
		var newest time.Time
		for _, m := range in.Messages {
			p.contacts.Observe(ctx, "whatsapp", m.Sender, "")
			if m.Received.After(newest) {
				newest = m.Received
			}
		}
		switch {
		case !in.NextSince.IsZero():
			cursor = in.NextSince
		case !newest.IsZero():
			cursor = newest.Add(time.Nanosecond)
		}
		p.mu.Lock()
		p.cursor = cursor
		p.mu.Unlock()
		if !in.More {
			break
		}
	}
	p.logDelta("whatsapp", before)
}

// pollSignal drains one batch and returns how long to wait before the next one.
func (p *ContactPoller) pollSignal(ctx context.Context) time.Duration {
	if p.sig == nil {
		return pollerSignalEvery
	}
	before := p.contacts.Stats()
	msgs, err := p.sig.Drain(ctx, pollerSignalBatch, pollerSignalLongPoll)
	if err != nil {
		if !errors.Is(err, ErrNotConfigured) && ctx.Err() == nil {
			p.log.Warn("contacts: signal poll failed")
		}
		return pollerBackoff
	}
	// The agent inbox first: a message must not be lost because an author lookup failed.
	if p.sink != nil && len(msgs) > 0 {
		p.sink.Push(msgs)
	}
	for _, m := range msgs {
		p.contacts.Observe(ctx, "signal", m.From, m.Name)
	}
	p.logDelta("signal", before)
	if len(msgs) >= pollerSignalBatch {
		return 0
	}
	return pollerSignalEvery
}

func (p *ContactPoller) logDelta(channel string, before ContactStats) {
	after := p.contacts.Stats()
	if c, u := after.Created-before.Created, after.Updated-before.Updated; c > 0 || u > 0 {
		p.log.Info("contacts discovered", "channel", channel, "created", c, "updated", u)
	}
}
