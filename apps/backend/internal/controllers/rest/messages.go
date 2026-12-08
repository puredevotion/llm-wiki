package rest

import (
	"net/http"
	"strconv"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/services"
)

const (
	defaultMessageLimit = 50
	maxMessageLimit     = 500
)

// WithMessages enables GET and DELETE /api/v1/messages (human only): the stored WhatsApp and
// Signal messages, for analysis and for purging a person or a chat.
func (s *Server) WithMessages(m *services.MessageService) *Server {
	s.messageSvc = m
	return s
}

// WithSignalReader makes the kb.signal tool read stored messages instead of the bridge.
func (s *Server) WithSignalReader(r *services.SignalReader) *Server {
	s.signalReader = r
	return s
}

func (s *Server) registerMessageRoutes(mux *http.ServeMux) {
	if s.messageSvc == nil || s.agents == nil || s.gateway == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/messages", s.withHuman(policy.CapConnectorsManage, s.listMessages))
	mux.HandleFunc("DELETE /api/v1/messages", s.withHuman(policy.CapConnectorsManage, s.deleteMessages))
}

// messageJSON is one stored message. Its text is untrusted third-party content.
type messageJSON struct {
	ID             int64     `json:"id"`
	Channel        string    `json:"channel"`
	ExternalID     string    `json:"external_id"`
	Chat           string    `json:"chat"`
	ChatName       string    `json:"chat_name,omitempty"`
	Sender         string    `json:"sender"`
	SenderPerson   string    `json:"sender_person,omitempty"`
	Direction      string    `json:"direction"`
	SentAt         time.Time `json:"sent_at"`
	ReceivedAt     time.Time `json:"received_at"`
	Text           string    `json:"text"`
	ReplyTo        string    `json:"reply_to,omitempty"`
	HasAttachment  bool      `json:"has_attachment,omitempty"`
	AttachmentType string    `json:"attachment_type,omitempty"`
}

// messageFilter reads channel, chat, sender, from, to, q and limit; a bad value is a 400.
func messageFilter(r *http.Request) (domain.MessageFilter, string) {
	q := r.URL.Query()
	f := domain.MessageFilter{Channel: q.Get("channel"), Chat: q.Get("chat"), Sender: q.Get("sender"), Query: q.Get("q")}
	if f.Channel != "" && f.Channel != domain.MessageWhatsApp && f.Channel != domain.MessageSignal {
		return f, "channel must be whatsapp or signal"
	}
	for _, p := range []struct {
		name string
		dst  **time.Time
	}{{"from", &f.From}, {"to", &f.To}} {
		if v := q.Get(p.name); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return f, p.name + " must be an RFC3339 timestamp"
			}
			*p.dst = &t
		}
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return f, "limit must be a non-negative integer"
		}
		f.Limit = n
	}
	return f, ""
}

func (s *Server) listMessages(w http.ResponseWriter, r *http.Request, _ *domain.Agent) {
	f, bad := messageFilter(r)
	if bad != "" {
		http.Error(w, bad, http.StatusBadRequest)
		return
	}
	if f.Limit == 0 {
		f.Limit = defaultMessageLimit
	}
	if f.Limit > maxMessageLimit {
		f.Limit = maxMessageLimit
	}
	got, err := s.messageSvc.Query(r.Context(), f)
	if err != nil {
		s.logger.Error("failed to query messages") // never the query or the texts
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	out := make([]messageJSON, 0, len(got))
	for _, m := range got {
		out = append(out, messageJSON{
			ID: m.ID, Channel: m.Channel, ExternalID: m.ExternalID, Chat: m.ChatID, ChatName: m.ChatName, Sender: m.Sender,
			SenderPerson: m.SenderActorID, Direction: m.Direction, SentAt: m.SentAt, ReceivedAt: m.ReceivedAt, Text: m.Text,
			ReplyTo: m.ReplyTo, HasAttachment: m.HasAttachment, AttachmentType: m.AttachmentType,
		})
	}
	writeJSON(w, map[string]any{"untrusted": true, "notice": services.WhatsAppUntrustedNotice, "messages": out})
}

// deleteMessages purges the messages of a channel, chat or sender. Without one of those it
// refuses: there is no "delete everything" by accident.
func (s *Server) deleteMessages(w http.ResponseWriter, r *http.Request, _ *domain.Agent) {
	f, bad := messageFilter(r)
	if bad != "" {
		http.Error(w, bad, http.StatusBadRequest)
		return
	}
	f.Query, f.From, f.To, f.Limit = "", nil, nil, 0 // a purge is by channel, chat or sender only
	if !f.HasScope() {
		http.Error(w, "name a channel, chat or sender to delete", http.StatusBadRequest)
		return
	}
	n, err := s.messageSvc.Delete(r.Context(), f)
	if err != nil {
		s.logger.Error("failed to delete messages")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]int{"deleted": n})
}
