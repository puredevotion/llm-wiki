package turso

import (
	"context"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

func TestConnectorRepo(t *testing.T) {
	r := setupAgentDB(t).Connectors()
	ctx := context.Background()

	if got, err := r.Get(ctx, "gmail"); err != nil || got != nil {
		t.Fatalf("missing kind = %v, %v", got, err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	c := &domain.Connector{Kind: "gmail", Config: map[string]string{"user": "me@example.com"}, SecretsSealed: []byte{1, 2, 3}, Status: "configured", UpdatedAt: now}
	if err := r.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(ctx, "gmail")
	if err != nil || got == nil || got.Config["user"] != "me@example.com" || string(got.SecretsSealed) != "\x01\x02\x03" || got.Status != "configured" || got.LastCheckedAt != nil {
		t.Fatalf("got = %+v, %v", got, err)
	}

	checked := now.Add(time.Minute)
	c.Status, c.LastCheckedAt, c.LastError, c.Config = "error", &checked, "login failed", map[string]string{"user": "x@y.nl"}
	if err := r.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	got, _ = r.Get(ctx, "gmail")
	if got.Status != "error" || got.LastError != "login failed" || got.LastCheckedAt == nil || !got.LastCheckedAt.Equal(checked) || got.Config["user"] != "x@y.nl" {
		t.Fatalf("after update = %+v", got)
	}

	if err := r.Save(ctx, &domain.Connector{Kind: "homeassistant", Status: "ok", UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	list, err := r.List(ctx)
	if err != nil || len(list) != 2 || list[0].Kind != "gmail" || list[1].Kind != "homeassistant" {
		t.Fatalf("list = %v, %v", list, err)
	}
	if list[1].Config == nil {
		t.Error("config must be non-nil")
	}

	if err := r.Delete(ctx, "gmail"); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, "gmail"); err != nil {
		t.Fatalf("second delete: %v", err)
	}
	if got, _ := r.Get(ctx, "gmail"); got != nil {
		t.Error("still there after delete")
	}
}
