package memory

import (
	"context"
	"errors"
	"sort"
	"strings"
	"unicode"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// Messages is the in-memory MessageRepository.
type Messages struct{ *Store }

var _ repositories.MessageRepository = Messages{}

func (s *Store) Messages() Messages { return Messages{s} }

type msgKey struct{ channel, ext string }

// queryWords splits a text query into lowercase words (letters and digits), the same way the
// SQL adapter builds its prefix match.
func queryWords(q string) []string {
	return strings.FieldsFunc(strings.ToLower(q), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func matchesMessage(m *domain.Message, f domain.MessageFilter, words []string) bool {
	switch {
	case f.Channel != "" && m.Channel != f.Channel:
		return false
	case f.Chat != "" && m.ChatID != f.Chat:
		return false
	case f.Direction != "" && m.Direction != f.Direction:
		return false
	case f.Sender != "" && m.Sender != f.Sender && m.SenderActorID != f.Sender:
		return false
	case f.From != nil && m.SentAt.Before(*f.From):
		return false
	case f.To != nil && !m.SentAt.Before(*f.To):
		return false
	case f.Since != nil && m.ReceivedAt.Before(*f.Since):
		return false
	}
	if len(words) > 0 {
		tokens := queryWords(m.Text)
		for _, w := range words {
			found := false
			for _, t := range tokens {
				if strings.HasPrefix(t, w) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
	}
	return true
}

func (r Messages) Save(_ context.Context, msgs []*domain.Message, keep int) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.messages == nil {
		r.messages = map[msgKey]*domain.Message{}
	}
	added := 0
	for _, in := range msgs {
		k := msgKey{in.Channel, in.ExternalID}
		if cur, ok := r.messages[k]; ok {
			cur.Text, cur.ReplyTo = in.Text, in.ReplyTo
			continue
		}
		cp := *in
		r.msgSeq++
		cp.ID = r.msgSeq
		r.messages[k] = &cp
		added++
	}
	if keep > 0 && len(r.messages) > keep {
		all := make([]*domain.Message, 0, len(r.messages))
		for _, m := range r.messages {
			all = append(all, m)
		}
		sort.Slice(all, func(i, j int) bool {
			if !all[i].SentAt.Equal(all[j].SentAt) {
				return all[i].SentAt.Before(all[j].SentAt)
			}
			return all[i].ID < all[j].ID
		})
		for _, m := range all[:len(all)-keep] {
			delete(r.messages, msgKey{m.Channel, m.ExternalID})
		}
	}
	return added, nil
}

func (r Messages) Query(_ context.Context, f domain.MessageFilter) ([]*domain.Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	words := queryWords(f.Query)
	var out []*domain.Message
	for _, m := range r.messages {
		if matchesMessage(m, f, words) {
			cp := *m
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.SentAt.Equal(b.SentAt) {
			return a.SentAt.Before(b.SentAt) == f.Oldest
		}
		return (a.ID < b.ID) == f.Oldest
	})
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func (r Messages) Delete(_ context.Context, f domain.MessageFilter) (int, error) {
	if !f.HasScope() {
		return 0, errors.New("delete messages: name a channel, chat or sender")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	words := queryWords(f.Query)
	n := 0
	for k, m := range r.messages {
		if matchesMessage(m, f, words) {
			delete(r.messages, k)
			n++
		}
	}
	return n, nil
}

func (r Messages) Count(_ context.Context) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.messages), nil
}
