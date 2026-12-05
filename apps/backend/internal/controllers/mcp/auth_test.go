package mcp

import (
	"context"
	"io"
	"log/slog"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/config"
)

func TestServerDoesNotExposeToken(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := mcpServerFactory(config.Config{AgentToken: "s3cret"}, logger, nil, nil, nil, nil)(nil)

	ct, st := mcpsdk.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "t", Version: "1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer cs.Close()

	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	for _, tool := range res.Tools {
		if tool.Name == "kb.get_token" {
			t.Fatal("kb.get_token must not be exposed: it leaks the agent token to any caller")
		}
	}
}

func TestTokenValid(t *testing.T) {
	cases := []struct {
		name, provided, expected string
		want                     bool
	}{
		{"match", "abc", "abc", true},
		{"mismatch", "abd", "abc", false},
		{"empty provided", "", "abc", false},
		{"empty expected never valid", "", "", false},
		{"length differs", "abcd", "abc", false},
	}
	for _, c := range cases {
		if got := tokenValid(c.provided, c.expected); got != c.want {
			t.Errorf("%s: tokenValid(%q,%q)=%v want %v", c.name, c.provided, c.expected, got, c.want)
		}
	}
}
