package connectors

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"llm-wiki/apps/backend/internal/clients/signal"
	"llm-wiki/apps/backend/internal/services"
)

// SignalSendsPerHour caps outbound Signal messages (the bridge is an unofficial client; bursts
// get accounts rate-limited or blocked).
const SignalSendsPerHour = 10

// SignalDeviceName is the name the bridge shows in Signal's linked devices.
const SignalDeviceName = "kbase-bridge"

// ErrSignalRateLimited means the hourly send budget is used up.
var ErrSignalRateLimited = errors.New("signal: send rate limit reached, try again later")

// CredentialsFunc returns the stored settings of a connector kind (ConnectorService.Credentials).
type CredentialsFunc func(ctx context.Context, kind string) (config, secrets map[string]string, err error)

// Signal is the live check for the signal connector: the bridge answers /v1/about and the
// configured number is linked on it (a reachable bridge alone cannot receive or send).
func Signal(ctx context.Context, cfg, secrets map[string]string) error {
	c, err := signal.New(cfg["api_url"], cfg["number"], secrets["api_token"])
	if err != nil {
		return err
	}
	if _, err := c.Status(ctx); err != nil {
		return err
	}
	linked, err := c.Linked(ctx)
	if err != nil {
		return err
	}
	if !linked {
		return errors.New("signal: the bridge is up but the number is not linked yet; link it with the QR")
	}
	return nil
}

// SignalBridge builds a client from the stored settings on every call (so a changed config
// applies at once) and rate-limits sends.
type SignalBridge struct {
	creds CredentialsFunc
	now   func() time.Time
	rec   SentRecorder

	mu    sync.Mutex
	sends []time.Time
}

// NewSignalBridge returns a bridge reading its settings through creds.
func NewSignalBridge(creds CredentialsFunc) *SignalBridge {
	return &SignalBridge{creds: creds, now: time.Now}
}

func (b *SignalBridge) client(ctx context.Context) (*signal.Client, error) {
	cfg, sec, err := b.creds(ctx, "signal")
	if err != nil {
		return nil, err
	}
	c, err := signal.New(cfg["api_url"], cfg["number"], sec["api_token"])
	if err != nil {
		// A stored config the client rejects is a configuration problem, not a bridge outage.
		return nil, fmt.Errorf("%w: %v", services.ErrInvalidConnectorConfig, err)
	}
	return c, nil
}

// Status checks the bridge.
func (b *SignalBridge) Status(ctx context.Context) (*signal.Status, error) {
	c, err := b.client(ctx)
	if err != nil {
		return nil, err
	}
	return c.Status(ctx)
}

// SentRecorder stores what the agent sent (MessageService).
type SentRecorder interface {
	RecordSent(ctx context.Context, channel, chat, text string) error
}

// WithRecorder makes the bridge record every message it delivers.
func (b *SignalBridge) WithRecorder(r SentRecorder) *SignalBridge {
	b.rec = r
	return b
}

// Receive fetches new messages straight from the bridge, consuming them there. With the
// contact poller running, kbase reads stored messages instead (services.SignalReader) and
// only the poller drains the bridge.
func (b *SignalBridge) Receive(ctx context.Context, limit, waitSeconds int) ([]signal.Message, error) {
	c, err := b.client(ctx)
	if err != nil {
		return nil, err
	}
	return c.Receive(ctx, limit, waitSeconds)
}

// Drain reads the bridge (consuming at the bridge). Only the contact poller calls it.
func (b *SignalBridge) Drain(ctx context.Context, limit, waitSeconds int) ([]signal.Message, error) {
	c, err := b.client(ctx)
	if err != nil {
		return nil, err
	}
	return c.Receive(ctx, limit, waitSeconds)
}

// LinkQR returns the device-link QR PNG.
func (b *SignalBridge) LinkQR(ctx context.Context) ([]byte, error) {
	c, err := b.client(ctx)
	if err != nil {
		return nil, err
	}
	return c.LinkQR(ctx, SignalDeviceName)
}

// Send sends a message within the hourly budget. Invalid input is rejected before the budget is spent.
func (b *SignalBridge) Send(ctx context.Context, recipients []string, text string) error {
	c, err := b.client(ctx)
	if err != nil {
		return err
	}
	if err := c.Validate(recipients, text); err != nil {
		return err
	}
	b.mu.Lock()
	now := b.now()
	kept := b.sends[:0]
	for _, t := range b.sends {
		if now.Sub(t) < time.Hour {
			kept = append(kept, t)
		}
	}
	b.sends = kept
	if len(b.sends) >= SignalSendsPerHour {
		b.mu.Unlock()
		return ErrSignalRateLimited
	}
	b.sends = append(b.sends, now)
	b.mu.Unlock()
	if err := c.Send(ctx, recipients, text); err != nil {
		if !signalNotSent(err, len(recipients)) {
			return err // it may have gone out: the slot stays spent (the cap guards against a ban)
		}
		// Definitely not delivered: give the slot back, so failed approved sends cannot use up
		// the budget for the ones that follow.
		b.mu.Lock()
		for i, t := range b.sends {
			if t.Equal(now) {
				b.sends = append(b.sends[:i:i], b.sends[i+1:]...)
				break
			}
		}
		b.mu.Unlock()
		return err
	}
	if b.rec != nil {
		for _, r := range recipients {
			_ = b.rec.RecordSent(ctx, "signal", r, text) // best effort: the message is out
		}
	}
	return nil
}

// signalNotSent reports whether a send error means the bridge certainly sent nothing: the
// connection could not be made, or the bridge refused the request (auth, unknown route, too
// large). A 400 means not sent only for a single recipient; with several, some may have received
// it. Timeouts, cancellations, dropped connections and 5xx may follow a delivery.
func signalNotSent(err error, recipients int) bool {
	if errors.Is(err, signal.ErrBridgeUnreachable) {
		return true
	}
	var se *signal.StatusError
	if !errors.As(err, &se) {
		return false
	}
	switch se.Code {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed,
		http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType:
		return true
	case http.StatusBadRequest:
		return recipients == 1
	}
	return false
}
