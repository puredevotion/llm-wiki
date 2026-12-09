package services

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"llm-wiki/apps/backend/internal/clients/signal"
	"llm-wiki/apps/backend/internal/domain"
)

const (
	pollerWhatsAppPages  = 5
	pollerSignalBatch    = 100
	pollerSignalEvery    = 10 * time.Second
	pollerSignalLongPoll = 5
	pollerBackoff        = 30 * time.Second
	// The bridge keeps up to three days; a restart re-reads them (storing is idempotent).
	pollerWhatsAppBackfill = 72 * time.Hour
	pollerMaxPending       = 1000
)

// WhatsAppFeed is the bridge side of WhatsAppService: non-consuming, read by cursor.
type WhatsAppFeed interface {
	BridgeMessages(ctx context.Context, since time.Time, chat string, limit int) (*WhatsAppInbox, error)
}

// SignalDrain reads new Signal messages from the bridge. This consumes them there.
type SignalDrain interface {
	Drain(ctx context.Context, limit, waitSeconds int) ([]signal.Message, error)
}

// MessageSink stores messages (MessageService).
type MessageSink interface {
	Ingest(ctx context.Context, msgs []*domain.Message) (int, error)
}

// ContactPoller watches the two channels, stores every incoming message and tells the
// ContactService who wrote. It is the only reader of the Signal bridge: Signal's receive
// endpoint deletes what it returns, so everything drained is stored (retried until it is) and
// the agent reads from the store. Only messages that arrive after start are seen: neither
// bridge offers history. The message text is stored, never logged, never acted on.
type ContactPoller struct {
	contacts *ContactService
	wa       WhatsAppFeed
	sig      SignalDrain
	sink     MessageSink
	owner    string
	log      *slog.Logger

	mu      sync.Mutex
	cursor  time.Time         // WhatsApp: only messages received at or after this
	pending []*domain.Message // Signal messages drained but not stored yet
}

// NewContactPoller returns a poller; wa or sig may be nil to leave that side off.
func NewContactPoller(c *ContactService, wa WhatsAppFeed, sig SignalDrain, sink MessageSink, ownerNumber string) *ContactPoller {
	return &ContactPoller{contacts: c, wa: wa, sig: sig, sink: sink, owner: ownerNumber, log: slog.Default(), cursor: time.Now().Add(-pollerWhatsAppBackfill)}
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
		in, err := p.wa.BridgeMessages(ctx, cursor, "", whatsappMaxLimit)
		if err != nil {
			if !errors.Is(err, ErrNotConfigured) && ctx.Err() == nil {
				p.log.Warn("contacts: whatsapp poll failed")
			}
			break
		}
		var newest time.Time
		msgs := make([]*domain.Message, 0, len(in.Messages))
		for _, m := range in.Messages {
			dm := FromWhatsApp(m.Message, p.owner)
			actorID, _ := p.contacts.ObserveActor(ctx, "whatsapp", dm.Sender, m.SenderName)
			dm.SenderActorID = actorID
			msgs = append(msgs, dm)
			if m.Received.After(newest) {
				newest = m.Received
			}
		}
		// The cursor moves only once the batch is stored; a retry is harmless, storing is idempotent.
		if _, err := p.sink.Ingest(ctx, msgs); err != nil {
			p.log.Warn("contacts: cannot store whatsapp messages", "count", len(msgs))
			break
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

// pollSignal drains one batch, stores it (and anything left over from a failed store) and
// returns how long to wait before the next one.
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
	for _, m := range msgs {
		actorID, _ := p.contacts.ObserveActor(ctx, "signal", m.From, m.Name)
		dm := FromSignal(m, p.owner)
		dm.SenderActorID = actorID
		p.pending = append(p.pending, dm)
	}
	if over := len(p.pending) - pollerMaxPending; over > 0 {
		p.log.Warn("contacts: dropping the oldest unsaved signal messages", "count", over)
		p.pending = p.pending[over:]
	}
	if len(p.pending) > 0 {
		if _, err := p.sink.Ingest(ctx, p.pending); err != nil {
			p.log.Warn("contacts: cannot store signal messages, will retry", "count", len(p.pending))
			return pollerBackoff
		}
		p.pending = nil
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
