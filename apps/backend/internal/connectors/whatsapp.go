package connectors

import (
	"context"
	"fmt"

	"llm-wiki/apps/backend/internal/clients/whatsapp"
)

// WhatsApp asks the bridge for its status. A reachable bridge that is not paired yet is
// reported as a failure with a hint, because messages cannot flow until the QR is scanned.
func WhatsApp(ctx context.Context, cfg, secrets map[string]string) error {
	c, err := whatsapp.New(cfg["bridge_url"], secrets["bridge_token"])
	if err != nil {
		return err
	}
	st, err := c.Status(ctx)
	if err != nil {
		return err
	}
	if st.State != "connected" {
		return fmt.Errorf("bridge reachable but whatsapp is not paired (state: %s); scan the QR code", st.State)
	}
	return nil
}
