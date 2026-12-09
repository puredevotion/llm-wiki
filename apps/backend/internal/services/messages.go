package services

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"llm-wiki/apps/backend/internal/clients/signal"
	"llm-wiki/apps/backend/internal/clients/whatsapp"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// MessageTextMax is how many runes of a message are stored; the rest is cut off. Message
// texts are untrusted data and are never logged.
const MessageTextMax = 4000

// DefaultMessagesMax is how many messages are kept (KBASE_MESSAGES_MAX), both channels combined.
const DefaultMessagesMax = 25000

// MessageService stores incoming and outgoing WhatsApp and Signal messages and answers queries
// over them. The cap is global across both channels: the oldest message by send time goes
// first, whichever channel it is on.
type MessageService struct {
	repo  repositories.MessageRepository
	keep  int
	owner string // digits of the owner's own number
	now   func() time.Time
	seq   atomic.Int64
}

// NewMessageService returns a service keeping the newest keep messages (zero or less: all).
func NewMessageService(repo repositories.MessageRepository, keep int, ownerNumber string) *MessageService {
	return &MessageService{repo: repo, keep: keep, owner: digitsOf(ownerNumber), now: time.Now}
}

func truncateMessage(text string) string {
	if r := []rune(text); len(r) > MessageTextMax {
		return string(r[:MessageTextMax]) + " [truncated]"
	}
	return text
}

// Ingest stores messages (idempotent per channel and external id) and prunes to the cap in the
// same transaction. It returns how many were new.
func (s *MessageService) Ingest(ctx context.Context, msgs []*domain.Message) (int, error) {
	now := s.now()
	for _, m := range msgs {
		m.Text = truncateMessage(m.Text)
		if m.ReceivedAt.IsZero() {
			m.ReceivedAt = now
		}
		if m.SentAt.IsZero() {
			m.SentAt = m.ReceivedAt
		}
	}
	return s.repo.Save(ctx, msgs, s.keep)
}

// RecordSent stores a message the owner's agent sent. It is best effort: a failure to record
// must never turn a delivered message into an error, so the error is returned for logging only.
func (s *MessageService) RecordSent(ctx context.Context, channel, chat, text string) error {
	now := s.now()
	_, err := s.Ingest(ctx, []*domain.Message{{
		Channel: channel, ExternalID: fmt.Sprintf("out-%d-%d", now.UnixNano(), s.seq.Add(1)), ChatID: chat, Sender: "+" + s.owner,
		Direction: domain.MessageOut, SentAt: now, ReceivedAt: now, Text: text,
	}})
	return err
}

// Query returns stored messages. Their text is untrusted.
func (s *MessageService) Query(ctx context.Context, f domain.MessageFilter) ([]*domain.Message, error) {
	return s.repo.Query(ctx, f)
}

// Delete removes the messages of a channel, chat or sender (the filter must name one).
func (s *MessageService) Delete(ctx context.Context, f domain.MessageFilter) (int, error) {
	return s.repo.Delete(ctx, f)
}

// Count returns how many messages are stored.
func (s *MessageService) Count(ctx context.Context) (int, error) { return s.repo.Count(ctx) }

func direction(sender, owner string) string {
	if d, ok, _ := phoneDigits(sender); ok && d == digitsOf(owner) {
		return domain.MessageOut
	}
	return domain.MessageIn
}

// FromWhatsApp maps a bridge message. The bridge reports no chat name, quoted message or
// attachment, so those stay empty.
func FromWhatsApp(m whatsapp.Message, ownerNumber string) *domain.Message {
	// A bridge that leaves the sender empty in a one-to-one chat means the chat partner wrote it.
	if m.Sender == "" && !strings.HasSuffix(m.Chat, "@g.us") {
		m.Sender = m.Chat
	}
	return &domain.Message{
		Channel: domain.MessageWhatsApp, ExternalID: m.ID, ChatID: m.Chat, Sender: m.Sender,
		Direction: direction(m.Sender, ownerNumber), SentAt: m.Time, ReceivedAt: m.Received, Text: m.Text,
	}
}

// FromSignal maps a bridge message. Signal gives no message id, so the sender and the send
// time in milliseconds stand in for it.
func FromSignal(m signal.Message, ownerNumber string) *domain.Message {
	chat := m.Group
	if chat == "" {
		chat = m.From
	}
	return &domain.Message{
		Channel: domain.MessageSignal, ExternalID: m.From + ":" + strconv.FormatInt(m.Timestamp, 10), ChatID: chat, Sender: m.From,
		Direction: direction(m.From, ownerNumber), SentAt: time.UnixMilli(m.Timestamp).UTC(), Text: m.Text,
	}
}
