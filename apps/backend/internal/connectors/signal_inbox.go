package connectors

import (
	"context"
	"sync"
	"time"

	"llm-wiki/apps/backend/internal/clients/signal"
)

const (
	// SignalInboxMax is how many drained messages wait for the agent; the newest are kept.
	SignalInboxMax = 500
	// SignalInboxTTL is how long a drained message waits for the agent.
	SignalInboxTTL = 72 * time.Hour
	// signalInboxMaxWait caps a reader's wait, as the bridge does.
	signalInboxMaxWait = 10
)

type inboxEntry struct {
	msg signal.Message
	at  time.Time
}

// SignalInbox holds the Signal messages the contact poller has drained from the bridge, until
// the agent reads them. Signal's receive endpoint deletes what it returns, so exactly one
// component may read the bridge: the poller. Everything it reads is pushed here, and the
// kb.signal "messages" action takes from here, which keeps its "reading consumes" behaviour.
// The buffer lives in memory only: a restart loses unread messages, like an unread bridge
// queue would have been lost to any other consumer. Messages are never written to disk here.
type SignalInbox struct {
	now func() time.Time

	mu      sync.Mutex
	entries []inboxEntry
	wake    chan struct{} // closed and replaced on every Push
}

// NewSignalInbox returns an empty inbox.
func NewSignalInbox() *SignalInbox {
	return &SignalInbox{now: time.Now, wake: make(chan struct{})}
}

func (i *SignalInbox) prune(now time.Time) {
	cut := 0
	for cut < len(i.entries) && now.Sub(i.entries[cut].at) > SignalInboxTTL {
		cut++
	}
	i.entries = i.entries[cut:]
	if over := len(i.entries) - SignalInboxMax; over > 0 {
		i.entries = i.entries[over:]
	}
}

// Push adds messages. Older ones fall off past 500 messages or 72 hours.
func (i *SignalInbox) Push(msgs []signal.Message) {
	if len(msgs) == 0 {
		return
	}
	i.mu.Lock()
	now := i.now()
	for _, m := range msgs {
		i.entries = append(i.entries, inboxEntry{m, now})
	}
	i.prune(now)
	close(i.wake)
	i.wake = make(chan struct{})
	i.mu.Unlock()
}

func (i *SignalInbox) take(limit int) []signal.Message {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.prune(i.now())
	if limit <= 0 || limit > len(i.entries) {
		limit = len(i.entries)
	}
	out := make([]signal.Message, 0, limit)
	for _, e := range i.entries[:limit] {
		out = append(out, e.msg)
	}
	i.entries = i.entries[limit:]
	return out
}

// Pop takes up to limit messages, oldest first. When none are waiting it waits up to
// waitSeconds (capped at 10) for new ones, or until ctx ends.
func (i *SignalInbox) Pop(ctx context.Context, limit, waitSeconds int) []signal.Message {
	if ctx.Err() != nil {
		return []signal.Message{}
	}
	if got := i.take(limit); len(got) > 0 || waitSeconds <= 0 {
		return got
	}
	if waitSeconds > signalInboxMaxWait {
		waitSeconds = signalInboxMaxWait
	}
	deadline := time.NewTimer(time.Duration(waitSeconds) * time.Second)
	defer deadline.Stop()
	for {
		i.mu.Lock()
		wake := i.wake
		i.mu.Unlock()
		select {
		case <-wake:
			if got := i.take(limit); len(got) > 0 {
				return got
			}
		case <-deadline.C:
			return i.take(limit)
		case <-ctx.Done():
			return []signal.Message{}
		}
	}
}
