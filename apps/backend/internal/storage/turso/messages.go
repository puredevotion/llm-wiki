package turso

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

func (s *Store) Messages() repositories.MessageRepository { return &messageRepo{s} }

type messageRepo struct{ *Store }

const messageCols = "id, channel, external_id, chat_id, chat_name, sender, sender_actor_id, direction, sent_at, received_at, body, reply_to, has_attachment, attachment_type"

// ftsMatch turns free text into an FTS5 query: every word (letters and digits only, so no
// FTS operator or quote can get through) must occur, as a prefix. "" means no text filter.
func ftsMatch(q string) string {
	words := strings.FieldsFunc(q, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i, w := range words {
		words[i] = `"` + w + `"*`
	}
	return strings.Join(words, " ")
}

func messageWhere(f domain.MessageFilter) (string, []any) {
	var where []string
	var args []any
	add := func(cond string, a ...any) { where = append(where, cond); args = append(args, a...) }
	if f.Channel != "" {
		add("channel = ?", f.Channel)
	}
	if f.Chat != "" {
		add("chat_id = ?", f.Chat)
	}
	if f.Direction != "" {
		add("direction = ?", f.Direction)
	}
	if f.Sender != "" {
		add("(sender = ? OR sender_actor_id = ?)", f.Sender, f.Sender)
	}
	if f.From != nil {
		add("sent_at >= ?", fmtTS(*f.From))
	}
	if f.To != nil {
		add("sent_at < ?", fmtTS(*f.To))
	}
	if f.Since != nil {
		add("received_at >= ?", fmtTS(*f.Since))
	}
	if m := ftsMatch(f.Query); m != "" {
		add("id IN (SELECT rowid FROM messages_fts WHERE messages_fts MATCH ?)", m)
	}
	if len(where) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(where, " AND "), args
}

func (r *messageRepo) Save(ctx context.Context, msgs []*domain.Message, keep int) (int, error) {
	if len(msgs) == 0 {
		return 0, nil
	}
	added := 0
	err := r.WithTx(ctx, func(ctx context.Context) error {
		for _, m := range msgs {
			var n int
			if err := r.q(ctx).QueryRowContext(ctx, "SELECT COUNT(*) FROM messages WHERE channel = ? AND external_id = ?", m.Channel, m.ExternalID).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				if _, err := r.q(ctx).ExecContext(ctx, "UPDATE messages SET body = ?, reply_to = ? WHERE channel = ? AND external_id = ?", m.Text, m.ReplyTo, m.Channel, m.ExternalID); err != nil {
					return err
				}
				continue
			}
			att := 0
			if m.HasAttachment {
				att = 1
			}
			if _, err := r.q(ctx).ExecContext(ctx,
				"INSERT INTO messages (channel, external_id, chat_id, chat_name, sender, sender_actor_id, direction, sent_at, received_at, body, reply_to, has_attachment, attachment_type) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
				m.Channel, m.ExternalID, m.ChatID, m.ChatName, m.Sender, m.SenderActorID, m.Direction, fmtTS(m.SentAt), fmtTS(m.ReceivedAt), m.Text, m.ReplyTo, att, m.AttachmentType); err != nil {
				return err
			}
			added++
		}
		if keep > 0 {
			_, err := r.q(ctx).ExecContext(ctx,
				"DELETE FROM messages WHERE id IN (SELECT id FROM messages ORDER BY sent_at ASC, id ASC LIMIT MAX(0, (SELECT COUNT(*) FROM messages) - ?))", keep)
			return err
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return added, nil
}

func (r *messageRepo) Query(ctx context.Context, f domain.MessageFilter) ([]*domain.Message, error) {
	where, args := messageWhere(f)
	dir := "DESC"
	if f.Oldest {
		dir = "ASC"
	}
	q := "SELECT " + messageCols + " FROM messages" + where + " ORDER BY sent_at " + dir + ", id " + dir
	if f.Limit > 0 {
		q += " LIMIT ?"
		args = append(args, f.Limit)
	}
	rows, err := r.q(ctx).QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*domain.Message{}
	for rows.Next() {
		var m domain.Message
		var sent, recv string
		var att int
		if err := rows.Scan(&m.ID, &m.Channel, &m.ExternalID, &m.ChatID, &m.ChatName, &m.Sender, &m.SenderActorID, &m.Direction, &sent, &recv, &m.Text, &m.ReplyTo, &att, &m.AttachmentType); err != nil {
			return nil, err
		}
		m.SentAt, m.ReceivedAt, m.HasAttachment = parseTS(sent), parseTS(recv), att != 0
		out = append(out, &m)
	}
	return out, rows.Err()
}

func (r *messageRepo) Delete(ctx context.Context, f domain.MessageFilter) (int, error) {
	if !f.HasScope() {
		return 0, errors.New("delete messages: name a channel, chat or sender")
	}
	where, args := messageWhere(f)
	res, err := r.q(ctx).ExecContext(ctx, "DELETE FROM messages"+where, args...)
	if err != nil {
		return 0, fmt.Errorf("delete messages: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (r *messageRepo) Count(ctx context.Context) (int, error) {
	var n int
	err := r.q(ctx).QueryRowContext(ctx, "SELECT COUNT(*) FROM messages").Scan(&n)
	return n, err
}
