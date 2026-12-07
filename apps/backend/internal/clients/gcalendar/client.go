// Package gcalendar is a Google Calendar REST client that authenticates as a
// service account (no OAuth consent screen, no refresh token). The calendar
// must be shared with the service account's email with "Make changes to events".
// Credentials and response bodies never appear in errors.
package gcalendar

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Scope is the only scope requested.
const Scope = "https://www.googleapis.com/auth/calendar"

var (
	// ErrUnauthorized: Google rejected the key, or the calendar is not shared with the service account.
	ErrUnauthorized = errors.New("google calendar: unauthorized")
	// ErrNotFound: the calendar or event does not exist (or is not shared).
	ErrNotFound = errors.New("google calendar: not found")
)

// Client talks to the Calendar API as a service account.
type Client struct {
	email    string
	key      *rsa.PrivateKey
	tokenURL string
	base     string
	http     *http.Client

	mu     sync.Mutex
	token  string
	expiry time.Time
}

// New parses a service-account key file (JSON, as downloaded from Google Cloud).
func New(keyJSON []byte) (*Client, error) {
	var f struct {
		Type        string `json:"type"`
		ClientEmail string `json:"client_email"`
		PrivateKey  string `json:"private_key"`
		TokenURI    string `json:"token_uri"`
	}
	if err := json.Unmarshal(keyJSON, &f); err != nil {
		return nil, errors.New("google calendar: key file is not valid JSON")
	}
	if f.Type != "" && f.Type != "service_account" {
		return nil, errors.New("google calendar: key file is not a service account key")
	}
	if f.ClientEmail == "" || f.PrivateKey == "" {
		return nil, errors.New("google calendar: key file needs client_email and private_key")
	}
	block, _ := pem.Decode([]byte(f.PrivateKey))
	if block == nil {
		return nil, errors.New("google calendar: private_key is not PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("google calendar: private_key is not a PKCS#8 key")
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("google calendar: private_key is not RSA")
	}
	tokenURL := "https://oauth2.googleapis.com/token"
	return &Client{
		email: f.ClientEmail, key: key, tokenURL: tokenURL,
		base: "https://www.googleapis.com/calendar/v3",
		http: &http.Client{Timeout: 30 * time.Second},
	}, nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func verify(pub *rsa.PublicKey, signed string, sig []byte) error {
	h := sha256.Sum256([]byte(signed))
	return rsa.VerifyPKCS1v15(pub, crypto.SHA256, h[:], sig)
}

func (c *Client) assertion(now time.Time) (string, error) {
	hdr, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss": c.email, "scope": Scope, "aud": c.tokenURL,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	})
	signed := b64(hdr) + "." + b64(claims)
	h := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, c.key, crypto.SHA256, h[:])
	if err != nil {
		return "", fmt.Errorf("google calendar: sign assertion: %w", err)
	}
	return signed + "." + b64(sig), nil
}

func (c *Client) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Add(time.Minute).Before(c.expiry) {
		return c.token, nil
	}
	as, err := c.assertion(time.Now())
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {as}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("google calendar: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("google calendar: token request: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized {
		return "", ErrUnauthorized
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(data, &out) != nil || out.AccessToken == "" {
		return "", fmt.Errorf("google calendar: token request failed: status %d", resp.StatusCode)
	}
	c.token = out.AccessToken
	c.expiry = time.Now().Add(time.Duration(out.ExpiresIn) * time.Second)
	return c.token, nil
}

// EventTime is a date (all-day) or a dateTime (RFC3339).
type EventTime struct {
	Date     string `json:"date,omitempty"`
	DateTime string `json:"dateTime,omitempty"`
	TimeZone string `json:"timeZone,omitempty"`
}

// Event is a calendar event.
type Event struct {
	ID          string    `json:"id,omitempty"`
	Summary     string    `json:"summary,omitempty"`
	Description string    `json:"description,omitempty"`
	Location    string    `json:"location,omitempty"`
	Start       EventTime `json:"start"`
	End         EventTime `json:"end"`
	Updated     string    `json:"updated,omitempty"`
	HTMLLink    string    `json:"htmlLink,omitempty"`
}

// CalendarInfo is a calendar the service account can see.
type CalendarInfo struct {
	ID         string `json:"id"`
	Summary    string `json:"summary"`
	AccessRole string `json:"accessRole"`
}

func (c *Client) do(ctx context.Context, method, endpoint string, query url.Values, body, out any) error {
	tok, err := c.accessToken(ctx)
	if err != nil {
		return err
	}
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("google calendar: encode body: %w", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, rd)
	if err != nil {
		return fmt.Errorf("google calendar: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("google calendar: %s request failed: %w", method, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("google calendar: read response: %w", err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		c.mu.Lock()
		c.token = ""
		c.mu.Unlock()
		return ErrUnauthorized
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return fmt.Errorf("google calendar: %s: status %d", method, resp.StatusCode)
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("google calendar: decode response: %w", err)
	}
	return nil
}

func (c *Client) eventsURL(calendarID string, eventID ...string) string {
	u := c.base + "/calendars/" + url.PathEscape(calendarID) + "/events"
	if len(eventID) > 0 {
		u += "/" + url.PathEscape(eventID[0])
	}
	return u
}

// ListCalendars returns the calendars shared with the service account.
func (c *Client) ListCalendars(ctx context.Context) ([]CalendarInfo, error) {
	var out struct {
		Items []CalendarInfo `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, c.base+"/users/me/calendarList", nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// ListEvents returns events between from and to (recurring events expanded), optionally filtered by text.
func (c *Client) ListEvents(ctx context.Context, calendarID string, from, to time.Time, text string) ([]Event, error) {
	q := url.Values{
		"singleEvents": {"true"}, "orderBy": {"startTime"},
		"timeMin": {from.UTC().Format(time.RFC3339)}, "timeMax": {to.UTC().Format(time.RFC3339)},
	}
	if text != "" {
		q.Set("q", text)
	}
	var out struct {
		Items []Event `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, c.eventsURL(calendarID), q, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// CreateEvent creates an event and returns it with its id.
func (c *Client) CreateEvent(ctx context.Context, calendarID string, e Event) (*Event, error) {
	var out Event
	if err := c.do(ctx, http.MethodPost, c.eventsURL(calendarID), nil, e, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateEvent patches the given fields of an event.
func (c *Client) UpdateEvent(ctx context.Context, calendarID, eventID string, patch map[string]any) (*Event, error) {
	var out Event
	if err := c.do(ctx, http.MethodPatch, c.eventsURL(calendarID, eventID), nil, patch, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteEvent removes an event.
func (c *Client) DeleteEvent(ctx context.Context, calendarID, eventID string) error {
	return c.do(ctx, http.MethodDelete, c.eventsURL(calendarID, eventID), nil, nil, nil)
}
