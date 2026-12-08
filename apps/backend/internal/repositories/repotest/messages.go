package repotest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// MessageContract is the behaviour every MessageRepository adapter must have.
func MessageContract(t *testing.T, repo repositories.MessageRepository) {
	ctx := context.Background()
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	msg := func(ch, id, chat, sender string, min int, text string) *domain.Message {
		at := base.Add(time.Duration(min) * time.Minute)
		return &domain.Message{Channel: ch, ExternalID: id, ChatID: chat, ChatName: chat + " name", Sender: sender,
			SenderActorID: "actor_tel_" + sender, Direction: domain.MessageIn, SentAt: at, ReceivedAt: at.Add(time.Second), Text: text}
	}

	t.Run("save is idempotent and counts only new messages", func(t *testing.T) {
		n, err := repo.Save(ctx, []*domain.Message{
			msg("whatsapp", "w1", "chatA", "31611111111", 0, "Pizza tonight at eight"),
			msg("whatsapp", "w2", "chatA", "31622222222", 1, "Sounds good, pasta for me"),
			msg("signal", "s1", "chatB", "31611111111", 2, "Factuur is verstuurd"),
		}, 0)
		if err != nil || n != 3 {
			t.Fatalf("first save: %d %v", n, err)
		}
		again := msg("whatsapp", "w1", "chatA", "31611111111", 0, "Pizza tonight at nine (edited)")
		again.ReplyTo = "w0"
		if n, err = repo.Save(ctx, []*domain.Message{again}, 0); err != nil || n != 0 {
			t.Fatalf("re-save: %d %v", n, err)
		}
		if c, _ := repo.Count(ctx); c != 3 {
			t.Fatalf("count: %d", c)
		}
		got, _ := repo.Query(ctx, domain.MessageFilter{Query: "nine"})
		if len(got) != 1 || got[0].ExternalID != "w1" || got[0].ReplyTo != "w0" || got[0].ID == 0 {
			t.Fatalf("an edit replaces the text: %+v", got)
		}
		// The same external id on another channel is another message.
		if n, _ = repo.Save(ctx, []*domain.Message{msg("signal", "w1", "chatB", "31633333333", 3, "other")}, 0); n != 1 {
			t.Fatalf("channels are separate: %d", n)
		}
	})

	t.Run("fields survive a round trip", func(t *testing.T) {
		m := msg("signal", "att1", "chatC", "31644444444", 4, "see photo")
		m.Direction, m.HasAttachment, m.AttachmentType = domain.MessageOut, true, "image/jpeg"
		if _, err := repo.Save(ctx, []*domain.Message{m}, 0); err != nil {
			t.Fatal(err)
		}
		got, err := repo.Query(ctx, domain.MessageFilter{Chat: "chatC"})
		if err != nil || len(got) != 1 {
			t.Fatalf("%v %v", got, err)
		}
		g := got[0]
		if g.Direction != domain.MessageOut || !g.HasAttachment || g.AttachmentType != "image/jpeg" || g.ChatName != "chatC name" ||
			g.SenderActorID != "actor_tel_31644444444" || !g.SentAt.Equal(m.SentAt) || !g.ReceivedAt.Equal(m.ReceivedAt) || g.Text != "see photo" {
			t.Fatalf("round trip: %+v", g)
		}
	})

	t.Run("filters and order", func(t *testing.T) {
		all, _ := repo.Query(ctx, domain.MessageFilter{})
		if len(all) != 5 || !all[0].SentAt.After(all[len(all)-1].SentAt) {
			t.Fatalf("newest first: %d", len(all))
		}
		old, _ := repo.Query(ctx, domain.MessageFilter{Oldest: true, Limit: 2})
		if len(old) != 2 || old[0].ExternalID != "w1" || old[1].ExternalID != "w2" {
			t.Fatalf("oldest first with limit: %+v", old)
		}
		check := func(name string, f domain.MessageFilter, want int) {
			t.Helper()
			got, err := repo.Query(ctx, f)
			if err != nil || len(got) != want {
				t.Errorf("%s: got %d want %d (%v)", name, len(got), want, err)
			}
		}
		from, to, since := base.Add(time.Minute), base.Add(3*time.Minute), base.Add(2*time.Minute)
		check("channel", domain.MessageFilter{Channel: "signal"}, 3)
		check("direction", domain.MessageFilter{Direction: domain.MessageOut}, 1)
		check("chat", domain.MessageFilter{Chat: "chatA"}, 2)
		check("sender number", domain.MessageFilter{Sender: "31611111111"}, 2)
		check("sender actor id", domain.MessageFilter{Sender: "actor_tel_31622222222"}, 1)
		check("from/to", domain.MessageFilter{From: &from, To: &to}, 2)
		check("since uses received time", domain.MessageFilter{Since: &since}, 3)
		check("query all words", domain.MessageFilter{Query: "pasta good"}, 1)
		check("query prefix, case-insensitive", domain.MessageFilter{Query: "FACT"}, 1)
		check("query miss", domain.MessageFilter{Query: "sushi"}, 0)
		check("query with quotes and operators is safe", domain.MessageFilter{Query: `"pizza" OR NOT (x*`}, 0)
		check("combined", domain.MessageFilter{Channel: "whatsapp", Query: "pizza"}, 1)
	})

	t.Run("save prunes the oldest beyond the cap in the same call", func(t *testing.T) {
		var batch []*domain.Message
		for i := 0; i < 4; i++ {
			batch = append(batch, msg("whatsapp", fmt.Sprintf("p%d", i), "chatP", "31655555555", 100+i, "bulk"))
		}
		if _, err := repo.Save(ctx, batch, 6); err != nil {
			t.Fatal(err)
		}
		if c, _ := repo.Count(ctx); c != 6 {
			t.Fatalf("cap: %d", c)
		}
		got, _ := repo.Query(ctx, domain.MessageFilter{Chat: "chatP"})
		if len(got) != 4 {
			t.Fatalf("the newest are kept: %d", len(got))
		}
		if gone, _ := repo.Query(ctx, domain.MessageFilter{Query: "nine"}); len(gone) != 0 {
			t.Fatal("pruned messages must leave the text index too")
		}
	})

	t.Run("delete needs a scope and removes only what matches", func(t *testing.T) {
		if n, err := repo.Delete(ctx, domain.MessageFilter{Query: "bulk"}); err == nil || n != 0 {
			t.Fatalf("no scope must fail: %d %v", n, err)
		}
		n, err := repo.Delete(ctx, domain.MessageFilter{Chat: "chatP"})
		if err != nil || n != 4 {
			t.Fatalf("delete chat: %d %v", n, err)
		}
		if got, _ := repo.Query(ctx, domain.MessageFilter{Query: "bulk"}); len(got) != 0 {
			t.Fatal("deleted text must not be searchable")
		}
		if n, err = repo.Delete(ctx, domain.MessageFilter{Sender: "actor_tel_31644444444"}); err != nil || n != 1 {
			t.Fatalf("delete sender: %d %v", n, err)
		}
	})

	t.Run("an empty save is a no-op", func(t *testing.T) {
		before, _ := repo.Count(ctx)
		if n, err := repo.Save(ctx, nil, 10); err != nil || n != 0 {
			t.Fatalf("%d %v", n, err)
		}
		if after, _ := repo.Count(ctx); after != before {
			t.Fatal("count changed")
		}
	})
}
