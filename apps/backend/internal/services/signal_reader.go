package services

import (
	"context"
	"strings"
	"time"

	"llm-wiki/apps/backend/internal/clients/signal"
	"llm-wiki/apps/backend/internal/domain"
)

const (
	signalDefaultLimit = 20
	signalMaxLimit     = 100
	signalMaxWait      = 10
	signalReaderPoll   = 500 * time.Millisecond
)

// SignalQuery selects stored Signal messages. Since is a received-time cursor.
type SignalQuery struct {
	Since       time.Time
	Chat, Query string
	Limit       int
	WaitSeconds int
}

// SignalMessage is a stored Signal message as the agent sees it. Its Text is untrusted.
type SignalMessage struct {
	signal.Message
	Direction string    `json:"direction,omitempty"`
	Person    string    `json:"person,omitempty"`
	Received  time.Time `json:"received,omitzero"`
}

// SignalPage is a batch of stored messages, oldest first.
type SignalPage struct {
	Messages []SignalMessage
	// More is true when the limit cut the batch: call again with Since = NextSince (messages at
	// that instant come again, so a repeat is possible).
	More      bool
	NextSince time.Time
}

// SignalReader reads Signal messages from the message store. The contact poller is the only
// reader of the Signal bridge and fills the store, so reading here does not consume anything.
type SignalReader struct {
	store MessageStore
	poll  time.Duration
}

// NewSignalReader returns a reader over the store.
func NewSignalReader(store MessageStore) *SignalReader {
	return &SignalReader{store: store, poll: signalReaderPoll}
}

// Read returns messages. Without Since the newest Limit messages come back (oldest first among
// them); with Since the oldest at or after it come first and More/NextSince page on. When
// nothing matches it waits up to WaitSeconds (at most 10) for a message to arrive.
func (r *SignalReader) Read(ctx context.Context, q SignalQuery) (*SignalPage, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = signalDefaultLimit
	}
	if limit > signalMaxLimit {
		limit = signalMaxLimit
	}
	wait := q.WaitSeconds
	if wait > signalMaxWait {
		wait = signalMaxWait
	}
	// A wait only makes sense for new messages: without since, "new" is anything stored from now on.
	since := q.Since
	if since.IsZero() && wait > 0 {
		since = time.Now()
	}
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	for {
		page, err := r.once(ctx, q, since, limit)
		if err != nil || len(page.Messages) > 0 || wait <= 0 || !time.Now().Before(deadline) {
			return page, err
		}
		select {
		case <-ctx.Done():
			return &SignalPage{Messages: []SignalMessage{}}, nil
		case <-time.After(r.poll):
		}
	}
}

func (r *SignalReader) once(ctx context.Context, q SignalQuery, since time.Time, limit int) (*SignalPage, error) {
	f := domain.MessageFilter{Channel: domain.MessageSignal, Chat: q.Chat, Query: q.Query, Limit: limit + 1}
	if !since.IsZero() {
		f.Since, f.Oldest = &since, true
	}
	got, err := r.store.Query(ctx, f)
	if err != nil {
		return nil, err
	}
	page := &SignalPage{Messages: make([]SignalMessage, 0, limit)}
	if f.Oldest {
		if len(got) > limit {
			got, page.More = got[:limit], true
		}
	} else {
		if len(got) > limit {
			got = got[:limit]
		}
		for i, j := 0, len(got)-1; i < j; i, j = i+1, j-1 {
			got[i], got[j] = got[j], got[i]
		}
	}
	for _, m := range got {
		sm := SignalMessage{
			Message:   signal.Message{From: m.Sender, Timestamp: m.SentAt.UnixMilli(), Text: m.Text},
			Direction: m.Direction, Person: m.SenderActorID, Received: m.ReceivedAt,
		}
		if strings.HasPrefix(m.ChatID, "group.") {
			sm.Group = m.ChatID
		}
		page.Messages = append(page.Messages, sm)
	}
	if page.More && len(got) > 0 {
		page.NextSince = got[len(got)-1].ReceivedAt
	}
	return page, nil
}
