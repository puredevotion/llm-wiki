// Package whatsapp is the HTTP client for the wa-bridge sidecar (apps/wa-bridge). It
// authenticates with a shared bearer token and never includes that token, or message
// bodies, in an error.
package whatsapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	ErrUnauthorized = errors.New("whatsapp bridge: unauthorized")
	ErrNotPairing   = errors.New("whatsapp bridge: not pairing")
	ErrNotConnected = errors.New("whatsapp bridge: whatsapp is not connected")
	ErrRateLimited  = errors.New("whatsapp bridge: send rate limit reached")
	ErrBadRequest   = errors.New("whatsapp bridge: request rejected")
	ErrBridge       = errors.New("whatsapp bridge: unexpected response")
	// ErrResponseTooLarge: the response is over the read limit (too many long messages at once).
	ErrResponseTooLarge = errors.New("whatsapp bridge: response too large")
)

// RateLimitError carries the bridge's Retry-After. It matches ErrRateLimited.
type RateLimitError struct{ RetryAfter time.Duration }

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("%v (retry in %s)", ErrRateLimited, e.RetryAfter)
}
func (e *RateLimitError) Is(target error) bool { return target == ErrRateLimited }

const maxBody = 4 << 20

// Client talks to one bridge.
type Client struct {
	base  string
	token string
	http  *http.Client
}

// New returns a client for baseURL (for example http://wa-bridge:8787).
func New(baseURL, token string) (*Client, error) {
	if token == "" {
		return nil, errors.New("whatsapp bridge: token is required")
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("whatsapp bridge: url must be an http(s) URL with a host")
	}
	return &Client{base: strings.TrimRight(u.String(), "/"), token: token, http: &http.Client{Timeout: 15 * time.Second, CheckRedirect: noRedirects}}, nil
}

// Status is the bridge connection state: disconnected, qr or connected.
type Status struct {
	State  string `json:"state"`
	Number string `json:"number"`
}

// QR is the pairing code, available only while the bridge is pairing.
type QR struct {
	QR  string `json:"qr"`
	PNG string `json:"png"` // data URL, empty when the bridge could not render one
}

// Message is one inbound message. Its content is untrusted.
type Message struct {
	ID     string `json:"id"`
	Chat   string `json:"chat"`
	Sender string `json:"sender"`
	// SenderName is the name the sender chose in WhatsApp (untrusted, may be empty).
	SenderName string    `json:"sender_name,omitempty"`
	Time       time.Time `json:"time"`
	// Received is when the bridge got the message; since filters on it.
	Received time.Time `json:"received,omitzero"`
	Text     string    `json:"text"`
	// EditOf is set when this message edits an earlier one: the id of that message.
	EditOf string `json:"edit_of,omitempty"`
}

// noRedirects keeps every request on the configured bridge: a 3xx is returned as is and treated as
// a bridge error, so the message body and the bearer token are never re-sent to another location.
func noRedirects(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// url.Error carries the URL, which holds no secret; the token is in a header only.
		return fmt.Errorf("whatsapp bridge: request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBridge, err)
	}
	if len(raw) > maxBody {
		return ErrResponseTooLarge
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ErrUnauthorized
	case resp.StatusCode == http.StatusNotFound && path == "/qr":
		return ErrNotPairing
	case resp.StatusCode == http.StatusConflict:
		return ErrNotConnected
	case resp.StatusCode == http.StatusTooManyRequests:
		secs, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return &RateLimitError{RetryAfter: time.Duration(secs) * time.Second}
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusRequestEntityTooLarge:
		return ErrBadRequest
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return fmt.Errorf("%w: http %d", ErrBridge, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: invalid JSON", ErrBridge)
	}
	return nil
}

// Status returns the connection state.
func (c *Client) Status(ctx context.Context) (*Status, error) {
	var s Status
	if err := c.do(ctx, http.MethodGet, "/status", nil, nil, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// QR returns the current pairing code, or ErrNotPairing.
func (c *Client) QR(ctx context.Context) (*QR, error) {
	var q QR
	if err := c.do(ctx, http.MethodGet, "/qr", nil, nil, &q); err != nil {
		return nil, err
	}
	return &q, nil
}

// MessagePage is one batch of inbound messages. With since, the oldest matching messages come
// first; More is true when the limit cut the batch, and NextSince is the since for the next page.
// Without since the newest are kept and More says older ones were left out.
type MessagePage struct {
	Messages  []Message `json:"messages"`
	More      bool      `json:"more"`
	NextSince time.Time `json:"next_since,omitzero"`
}

// Messages returns buffered inbound messages, oldest first. Zero values mean no filter.
func (c *Client) Messages(ctx context.Context, since time.Time, chat string, limit int) (*MessagePage, error) {
	q := url.Values{}
	if !since.IsZero() {
		// Sub-second precision: a NextSince passed back must not fall back to the whole second.
		q.Set("since", since.UTC().Format(time.RFC3339Nano))
	}
	if chat != "" {
		q.Set("chat", chat)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out MessagePage
	if err := c.do(ctx, http.MethodGet, "/messages", q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Send sends a text message to a phone number or WhatsApp JID.
func (c *Client) Send(ctx context.Context, to, text string) error {
	return c.do(ctx, http.MethodPost, "/send", nil, map[string]string{"to": to, "text": text}, nil)
}
