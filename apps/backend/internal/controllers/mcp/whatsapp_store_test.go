package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/secretbox"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/storage/memory"
)

func TestWhatsAppMessagesActionSearchesTheStore(t *testing.T) {
	st := memory.NewStore()
	box, err := secretbox.FromBase64(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{4}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	conn := services.NewConnectorService(st.Connectors(), box)
	ms := services.NewMessageService(st.Messages(), 100, "+31638325884")
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	if _, err := ms.Ingest(context.Background(), []*domain.Message{
		{Channel: "whatsapp", ExternalID: "1", ChatID: "c", Sender: "31611111111@s.whatsapp.net", Direction: "in", SentAt: at, ReceivedAt: at, Text: "pizza?"},
		{Channel: "whatsapp", ExternalID: "2", ChatID: "c", Sender: "31611111111@s.whatsapp.net", Direction: "in", SentAt: at.Add(time.Minute), ReceivedAt: at.Add(time.Minute), Text: "factuur"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Set(context.Background(), "whatsapp", map[string]string{"bridge_url": "http://wa.invalid:8787", "bridge_token": waBridgeToken}); err != nil {
		t.Fatal(err)
	}
	svc := services.NewWhatsAppService(conn).WithMessages(ms)
	h := whatsappHandler(svc)
	_, out, err := h(context.Background(), nil, WhatsAppInput{Action: "messages", Query: "pizza"})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Messages) != 1 || out.Messages[0].ID != "1" || !out.Untrusted || out.Notice == "" {
		t.Fatalf("%+v", out)
	}
}
