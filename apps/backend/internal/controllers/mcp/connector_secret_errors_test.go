package mcp

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"llm-wiki/apps/backend/internal/services"
)

// Unreadable or missing secrets are the owner's to fix and their messages hold no secret: the
// agent is told so instead of "bridge unavailable" / "request failed".
func TestConnectorToolsPassSecretErrorsThrough(t *testing.T) {
	for _, err := range []error{services.ErrSecretsUnreadable, services.ErrSecretKeyMissing} {
		wrapped := fmt.Errorf("load: %w", err)
		if got := signalErr(wrapped); !strings.Contains(got.Error(), "KBASE_SECRET_KEY") {
			t.Errorf("signal: %v", got)
		}
		if got := whatsappError(wrapped); !strings.Contains(got.Error(), "KBASE_SECRET_KEY") {
			t.Errorf("whatsapp: %v", got)
		}
	}
	if got := whatsappError(errors.New("dial tcp http://wa-bridge")); strings.Contains(got.Error(), "wa-bridge") {
		t.Errorf("internal detail leaked: %v", got)
	}
}
