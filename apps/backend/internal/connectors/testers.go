// Package connectors wires the connector kinds to their live checks. It is the only place
// that imports the external clients on behalf of the connector service.
package connectors

import (
	"context"
	"time"

	"llm-wiki/apps/backend/internal/clients/gcalendar"
	"llm-wiki/apps/backend/internal/clients/homeassistant"
	"llm-wiki/apps/backend/internal/clients/mail"
	"llm-wiki/apps/backend/internal/services"
)

// Register installs the live checks on the service.
func Register(svc *services.ConnectorService) {
	svc.SetTester("gmail", Gmail)
	svc.SetTester("gcalendar", Calendar)
	svc.SetTester("homeassistant", HomeAssistant)
	svc.SetTester("whatsapp", WhatsApp)
	svc.SetTester("signal", Signal)
}

// Gmail logs in over IMAP and lists one message of the inbox.
func Gmail(ctx context.Context, cfg, secrets map[string]string) error {
	c, err := mail.New(mail.Config{User: cfg["user"], Password: secrets["app_password"]})
	if err != nil {
		return err
	}
	_, err = c.Search(ctx, "INBOX", mail.Criteria{}, 1)
	return err
}

// Calendar lists the next hour of the configured calendar, which proves the key works
// and the calendar is shared with the service account.
func Calendar(ctx context.Context, cfg, secrets map[string]string) error {
	c, err := gcalendar.New([]byte(secrets["service_account_json"]))
	if err != nil {
		return err
	}
	now := time.Now()
	_, err = c.ListEvents(ctx, cfg["calendar_id"], now, now.Add(time.Hour), "")
	return err
}

// HomeAssistant reads the instance configuration.
func HomeAssistant(ctx context.Context, cfg, secrets map[string]string) error {
	c, err := homeassistant.New(cfg["url"], secrets["token"])
	if err != nil {
		return err
	}
	_, err = c.Config(ctx)
	return err
}
