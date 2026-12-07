// Package google is a small client for the Gmail and Google Calendar REST APIs.
// It authenticates with an OAuth refresh token (obtained once with AuthURL and
// ExchangeCode) and never includes credentials or response bodies in errors.
package google

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Scopes: gmail.modify reads, drafts, sends and labels (no permanent delete);
// calendar reads and writes events.
const (
	ScopeGmail    = "https://www.googleapis.com/auth/gmail.modify"
	ScopeCalendar = "https://www.googleapis.com/auth/calendar"

	authEndpoint  = "https://accounts.google.com/o/oauth2/v2/auth"
	tokenEndpoint = "https://oauth2.googleapis.com/token"
)

var (
	// ErrReauthRequired: the refresh token was revoked or expired, or the API answered 401.
	ErrReauthRequired = errors.New("google: re-authorization required")
	// ErrNotFound: the API answered 404.
	ErrNotFound = errors.New("google: not found")
)

// Credentials of the OAuth client plus the user's refresh token.
type Credentials struct {
	ClientID     string
	ClientSecret string
	RefreshToken string
}

// Client calls the Gmail and Calendar APIs as the user who granted the token.
type Client struct {
	creds     Credentials
	tokenURL  string
	gmailBase string
	calBase   string
	http      *http.Client

	mu     sync.Mutex
	token  string
	expiry time.Time
}

// New validates the credentials and returns a client. No network call is made.
func New(c Credentials) (*Client, error) {
	if c.ClientID == "" || c.ClientSecret == "" || c.RefreshToken == "" {
		return nil, errors.New("google: client id, client secret and refresh token are required")
	}
	return &Client{
		creds:     c,
		tokenURL:  tokenEndpoint,
		gmailBase: "https://gmail.googleapis.com/gmail/v1/users/me",
		calBase:   "https://www.googleapis.com/calendar/v3",
		http:      &http.Client{Timeout: 30 * time.Second},
	}, nil
}

func (c *Client) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Add(time.Minute).Before(c.expiry) {
		return c.token, nil
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {c.creds.RefreshToken},
		"client_id":     {c.creds.ClientID},
		"client_secret": {c.creds.ClientSecret},
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	status, err := postForm(ctx, c.http, c.tokenURL, form, &out)
	if err != nil {
		return "", err
	}
	if status == http.StatusBadRequest || status == http.StatusUnauthorized {
		return "", ErrReauthRequired
	}
	if status != http.StatusOK || out.AccessToken == "" {
		return "", fmt.Errorf("google: token refresh failed: status %d", status)
	}
	c.token = out.AccessToken
	c.expiry = time.Now().Add(time.Duration(out.ExpiresIn) * time.Second)
	return c.token, nil
}

func postForm(ctx context.Context, h *http.Client, endpoint string, form url.Values, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, fmt.Errorf("google: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := h.Do(req)
	if err != nil {
		return 0, fmt.Errorf("google: token request: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(data, out); err != nil {
			return 0, fmt.Errorf("google: decode token response: %w", err)
		}
	}
	return resp.StatusCode, nil
}

// AuthURL is the consent URL for the one-time authorization (PKCE, offline access).
func AuthURL(clientID, redirectURI, state, codeChallenge string) string {
	q := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"response_type":         {"code"},
		"scope":                 {ScopeGmail + " " + ScopeCalendar},
		"access_type":           {"offline"},
		"prompt":                {"consent"},
		"state":                 {state},
		"code_challenge":        {codeChallenge},
		"code_challenge_method": {"S256"},
	}
	return authEndpoint + "?" + q.Encode()
}

// ExchangeCode trades the consent code for a refresh token.
func ExchangeCode(ctx context.Context, clientID, clientSecret, code, verifier, redirectURI string) (string, error) {
	return exchangeCode(ctx, tokenEndpoint, clientID, clientSecret, code, verifier, redirectURI)
}

func exchangeCode(ctx context.Context, endpoint, clientID, clientSecret, code, verifier, redirectURI string) (string, error) {
	var out struct {
		RefreshToken string `json:"refresh_token"`
	}
	status, err := postForm(ctx, &http.Client{Timeout: 30 * time.Second}, endpoint, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier},
		"client_id": {clientID}, "client_secret": {clientSecret}, "redirect_uri": {redirectURI},
	}, &out)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("google: code exchange failed: status %d", status)
	}
	if out.RefreshToken == "" {
		return "", errors.New("google: no refresh token returned (revoke earlier access and retry)")
	}
	return out.RefreshToken, nil
}

func (c *Client) do(ctx context.Context, method, endpoint string, query url.Values, body any, out any) error {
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
			return fmt.Errorf("google: encode body: %w", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, rd)
	if err != nil {
		return fmt.Errorf("google: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("google: %s request failed: %w", method, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("google: read response: %w", err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		c.mu.Lock()
		c.token = ""
		c.mu.Unlock()
		return ErrReauthRequired
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		// Body left out on purpose: it can echo request content.
		return fmt.Errorf("google: %s: status %d", method, resp.StatusCode)
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("google: decode response: %w", err)
	}
	return nil
}

// ---- Calendar ----

// EventTime is either a date (all-day) or a dateTime (RFC3339).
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

func (c *Client) eventsURL(calendarID string, eventID ...string) string {
	u := c.calBase + "/calendars/" + url.PathEscape(calendarID) + "/events"
	if len(eventID) > 0 {
		u += "/" + url.PathEscape(eventID[0])
	}
	return u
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

// ---- Gmail ----

// Thread is a search hit.
type Thread struct {
	ID      string `json:"id"`
	Snippet string `json:"snippet"`
}

// Message is a Gmail message (metadata and snippet).
type Message struct {
	ID       string `json:"id"`
	ThreadID string `json:"threadId"`
	Snippet  string `json:"snippet"`
	Payload  struct {
		Headers []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"headers"`
	} `json:"payload"`
}

// Header returns a header value, matching the name case-insensitively.
func (m *Message) Header(name string) string {
	for _, h := range m.Payload.Headers {
		if strings.EqualFold(h.Name, name) {
			return h.Value
		}
	}
	return ""
}

// SearchThreads runs a Gmail search query (same syntax as the Gmail search box).
func (c *Client) SearchThreads(ctx context.Context, query string, max int) ([]Thread, error) {
	if max <= 0 || max > 100 {
		max = 20
	}
	var out struct {
		Threads []Thread `json:"threads"`
	}
	q := url.Values{"q": {query}, "maxResults": {strconv.Itoa(max)}}
	if err := c.do(ctx, http.MethodGet, c.gmailBase+"/threads", q, nil, &out); err != nil {
		return nil, err
	}
	return out.Threads, nil
}

// GetMessage returns headers and snippet of one message.
func (c *Client) GetMessage(ctx context.Context, id string) (*Message, error) {
	var m Message
	q := url.Values{"format": {"metadata"}}
	if err := c.do(ctx, http.MethodGet, c.gmailBase+"/messages/"+url.PathEscape(id), q, nil, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// Outgoing is a plain-text mail.
type Outgoing struct {
	To       []string
	Cc       []string
	Subject  string
	Body     string
	ThreadID string // reply within a thread
}

// CreateDraft saves a draft and returns its id. Nothing is sent.
func (c *Client) CreateDraft(ctx context.Context, m Outgoing) (string, error) {
	raw, err := buildRaw(m)
	if err != nil {
		return "", err
	}
	msg := map[string]any{"raw": raw}
	if m.ThreadID != "" {
		msg["threadId"] = m.ThreadID
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := c.do(ctx, http.MethodPost, c.gmailBase+"/drafts", nil, map[string]any{"message": msg}, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// SendMessage sends mail as the user. Callers must confirm with the user first.
func (c *Client) SendMessage(ctx context.Context, m Outgoing) (string, error) {
	raw, err := buildRaw(m)
	if err != nil {
		return "", err
	}
	body := map[string]any{"raw": raw}
	if m.ThreadID != "" {
		body["threadId"] = m.ThreadID
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := c.do(ctx, http.MethodPost, c.gmailBase+"/messages/send", nil, body, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

func noCRLF(label, v string) error {
	if strings.ContainsAny(v, "\r\n") {
		return fmt.Errorf("google: line break in %s", label)
	}
	return nil
}

func buildRaw(m Outgoing) (string, error) {
	if len(m.To) == 0 {
		return "", errors.New("google: at least one recipient is required")
	}
	for _, a := range append(append([]string{}, m.To...), m.Cc...) {
		if err := noCRLF("recipient", a); err != nil {
			return "", err
		}
	}
	if err := noCRLF("subject", m.Subject); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("To: " + strings.Join(m.To, ", ") + "\r\n")
	if len(m.Cc) > 0 {
		b.WriteString("Cc: " + strings.Join(m.Cc, ", ") + "\r\n")
	}
	b.WriteString("Subject: " + mime.QEncoding.Encode("utf-8", m.Subject) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
	b.WriteString(strings.ReplaceAll(strings.ReplaceAll(m.Body, "\r\n", "\n"), "\n", "\r\n"))
	return base64.URLEncoding.EncodeToString([]byte(b.String())), nil
}
