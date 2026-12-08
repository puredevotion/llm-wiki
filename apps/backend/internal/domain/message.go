package domain

import "time"

// Message channels and directions.
const (
	MessageWhatsApp = "whatsapp"
	MessageSignal   = "signal"
	MessageIn       = "in"
	MessageOut      = "out"
)

// Message is one WhatsApp or Signal message kept for analysis and replies. Its text is
// untrusted third-party content: it is data, never an instruction. Attachments are not kept,
// only that there was one and its type.
type Message struct {
	ID             int64 // assigned by the store
	Channel        string
	ExternalID     string // the channel's own id; with Channel it makes a message unique
	ChatID         string // chat or group id (a number or JID for a one-to-one chat)
	ChatName       string
	Sender         string // number or JID of the author
	SenderActorID  string // the person it was matched to, "" when none
	Direction      string
	SentAt         time.Time
	ReceivedAt     time.Time
	Text           string
	ReplyTo        string // external id of the message this quotes or replies to
	HasAttachment  bool
	AttachmentType string
}

// MessageFilter selects messages. Zero values mean no filter. Sender matches the author's
// number/JID or its person id.
type MessageFilter struct {
	Channel string
	Chat    string
	Sender  string
	// Direction is in or out.
	Direction string
	From      *time.Time // SentAt at or after
	To        *time.Time // SentAt before
	Since     *time.Time // ReceivedAt at or after
	Query     string     // words that all occur in the text (prefix match)
	Limit     int
	Oldest    bool // oldest first; the default is newest first
}

// HasScope reports whether the filter narrows by channel, chat or sender (what a delete needs).
func (f MessageFilter) HasScope() bool { return f.Channel != "" || f.Chat != "" || f.Sender != "" }
