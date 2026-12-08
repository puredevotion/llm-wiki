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

// RecordCheck writes the check result only while the settings are the ones checked.
func TestConnectorRecordCheck(t *testing.T) {
	r := setupAgentDB(t).Connectors()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	c := &domain.Connector{Kind: "signal", Config: map[string]string{"api_url": "http://a"}, SecretsSealed: []byte{1}, Status: "configured", UpdatedAt: now}
	if err := r.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	checked := now.Add(time.Minute)
	if ok, err := r.RecordCheck(ctx, c, "ok", "", checked); err != nil || !ok {
		t.Fatalf("record: %v %v", ok, err)
	}
	got, _ := r.Get(ctx, "signal")
	if got.Status != "ok" || got.LastCheckedAt == nil || !got.LastCheckedAt.Equal(checked) || got.Config["api_url"] != "http://a" {
		t.Fatalf("after record: %+v", got)
	}
	// Settings changed (same updated_at): no write.
	changed := *c
	changed.Config = map[string]string{"api_url": "http://b"}
	if err := r.Save(ctx, &changed); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.RecordCheck(ctx, c, "error", "boom", checked); err != nil || ok {
		t.Fatalf("stale record must not write: %v %v", ok, err)
	}
	if got, _ := r.Get(ctx, "signal"); got.Status != "configured" || got.Config["api_url"] != "http://b" {
		t.Fatalf("stale record wrote: %+v", got)
	}
	if ok, _ := r.RecordCheck(ctx, &domain.Connector{Kind: "nope"}, "ok", "", checked); ok {
		t.Fatal("missing row recorded")
	}
}
