// Package signal is a small REST client for bbernhard/signal-cli-rest-api running as a
// sidecar (https://github.com/bbernhard/signal-cli-rest-api). It does not speak the Signal
// protocol. Errors never contain tokens, response bodies or message text.
//
// The bridge must run in MODE=normal: in json-rpc mode GET /v1/receive/{number} is a
// WebSocket, which this client does not use.
package signal

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Endpoint paths of signal-cli-rest-api (checked against its README and swagger).
const (
	AboutPath = "/v1/about"
	// AccountsPath lists the numbers registered or linked on the bridge.
	AccountsPath = "/v1/accounts"
	QRLinkPath   = "/v1/qrcodelink"
	SendPath     = "/v2/send"
	// ReceivePathFmt takes the url-escaped account number.
	ReceivePathFmt = "/v1/receive/%s"
)

// Limits.
const (
	maxJSON = 1 << 20
	// maxReceiveJSON fits a full receive batch: the bridge has already dequeued what it returns,
	// so a batch over the limit would be lost (100 envelopes of 2000 emoji plus quotes and
	// previews come to several MiB).
	maxReceiveJSON = 32 << 20
	maxQR          = 256 << 10
	MaxSendText    = 2000
	MaxReceiveText = 2000
	MaxRecipients  = 10
	maxReceiveMsgs = 100
	defaultMsgs    = 20
	maxReceiveWait = 10
)

var (
	numberRe = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)
	groupRe  = regexp.MustCompile(`^group\.[A-Za-z0-9+/=_-]{8,200}$`)
	uuidRe   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	pngMagic = []byte("\x89PNG\r\n\x1a\n")
)

// ValidNumber reports whether s is an E.164 number.
func ValidNumber(s string) bool { return numberRe.MatchString(s) }

// ValidRecipient reports whether s is an E.164 number, a Signal group id ("group.<base64>") or the
// UUID of a sender who hides their number.
func ValidRecipient(s string) bool {
	return numberRe.MatchString(s) || groupRe.MatchString(s) || uuidRe.MatchString(s)
}

// Client talks to one bridge for one Signal account.
type Client struct {
	base, number, token string
	http                *http.Client
}

// New returns a client. token is optional (sent as a Bearer header for an auth proxy).
func New(baseURL, number, token string) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("signal: api_url must be an http(s) URL with a host")
	}
	if !ValidNumber(number) {
		return nil, errors.New("signal: number must be in E.164 format, for example +31612345678")
	}
	return &Client{base: strings.TrimRight(u.String(), "/"), number: number, token: token,
		http: &http.Client{Timeout: 30 * time.Second, CheckRedirect: noRedirects}}, nil
}

// noRedirects keeps every request on the configured bridge: a 3xx is returned as is and treated as
// an error, so the message body and the bearer token are never re-sent to another location.
func noRedirects(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// ErrBridgeUnreachable means the connection to the bridge could not be made, so the request never
// reached it.
var ErrBridgeUnreachable = errors.New("signal: bridge unreachable")

// StatusError is a non-2xx answer from the bridge.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("signal: bridge returned status %d", e.Code) }

func (c *Client) do(ctx context.Context, method, path string, body []byte, limit int64) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return nil, errors.New("signal: bad request")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("signal: request cancelled: %w", ctx.Err())
		}
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return nil, ErrBridgeUnreachable
		}
		// Connected, but no answer (timeout, dropped connection): the bridge may have acted on it.
		return nil, errors.New("signal: bridge did not answer")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &StatusError{Code: resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, errors.New("signal: reading response failed")
	}
	if int64(len(data)) > limit {
		return nil, errors.New("signal: response too large")
	}
	return data, nil
}

// Status is the bridge's /v1/about answer.
type Status struct {
	Version string `json:"version"`
	Mode    string `json:"mode"`
	Build   int    `json:"build"`
}

// Linked reports whether the client's number is registered or linked on the bridge.
func (c *Client) Linked(ctx context.Context) (bool, error) {
	data, err := c.do(ctx, http.MethodGet, AccountsPath, nil, maxJSON)
	if err != nil {
		return false, err
	}
	numbers, err := accountNumbers(data)
	if err != nil {
		return false, err
	}
	for _, n := range numbers {
		if n == c.number {
			return true, nil
		}
	}
	return false, nil
}

// accountNumbers reads the /v1/accounts answer: older bridges list bare numbers, newer ones
// (0.102) list objects with a "number" and an "aci".
func accountNumbers(data []byte) ([]string, error) {
	var raws []json.RawMessage
	if err := json.Unmarshal(data, &raws); err != nil {
		return nil, errors.New("signal: unexpected response from bridge")
	}
	out := make([]string, 0, len(raws))
	for _, raw := range raws {
		var n string
		if json.Unmarshal(raw, &n) == nil {
			out = append(out, n)
			continue
		}
		var obj struct {
			Number string `json:"number"`
		}
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, errors.New("signal: unexpected response from bridge")
		}
		out = append(out, obj.Number)
	}
	return out, nil
}

// Status asks the bridge about itself, which proves it is reachable.
func (c *Client) Status(ctx context.Context) (*Status, error) {
	data, err := c.do(ctx, http.MethodGet, AboutPath, nil, maxJSON)
	if err != nil {
		return nil, err
	}
	var s Status
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, errors.New("signal: unexpected response from bridge")
	}
	return &s, nil
}

// LinkQR returns the PNG of a fresh device-link QR code. Signal changes the code on every request.
func (c *Client) LinkQR(ctx context.Context, deviceName string) ([]byte, error) {
	deviceName = strings.TrimSpace(deviceName)
	if deviceName == "" || len(deviceName) > 64 {
		return nil, errors.New("signal: invalid device name")
	}
	data, err := c.do(ctx, http.MethodGet, QRLinkPath+"?device_name="+url.QueryEscape(deviceName), nil, maxQR)
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(data, pngMagic) {
		return nil, errors.New("signal: bridge did not return a QR image (already linked?)")
	}
	return data, nil
}

// Message is one inbound text message. All fields are untrusted data.
type Message struct {
	From      string `json:"from"`
	Name      string `json:"name,omitempty"`
	Timestamp int64  `json:"timestamp"`
	Group     string `json:"group,omitempty"` // reply address of the group ("group.<base64>"), usable as a Send recipient
	Text      string `json:"text"`
	// EditOf is set when this message corrects an earlier one: the timestamp of the original.
	EditOf int64 `json:"edit_of,omitempty" jsonschema:"set when this corrects an earlier message: the timestamp of that message"`
}

type dataMessage struct {
	Message   string `json:"message"`
	GroupInfo *struct {
		GroupID string `json:"groupId"`
	} `json:"groupInfo"`
}

type envelope struct {
	Envelope struct {
		Source       string       `json:"source"`
		SourceNumber string       `json:"sourceNumber"`
		SourceName   string       `json:"sourceName"`
		Timestamp    int64        `json:"timestamp"`
		DataMessage  *dataMessage `json:"dataMessage"`
		EditMessage  *struct {
			TargetSentTimestamp int64        `json:"targetSentTimestamp"`
			DataMessage         *dataMessage `json:"dataMessage"`
		} `json:"editMessage"`
	} `json:"envelope"`
}

// Receive fetches (and thereby consumes) new text messages from the bridge. limit is clamped
// to 1..100 (0 means 20); waitSeconds to 1..10. Non-text envelopes are dropped.
func (c *Client) Receive(ctx context.Context, limit, waitSeconds int) ([]Message, error) {
	if limit <= 0 {
		limit = defaultMsgs
	}
	if limit > maxReceiveMsgs {
		limit = maxReceiveMsgs
	}
	if waitSeconds < 1 {
		waitSeconds = 1
	}
	if waitSeconds > maxReceiveWait {
		waitSeconds = maxReceiveWait
	}
	q := url.Values{"timeout": {strconv.Itoa(waitSeconds)}, "max_messages": {strconv.Itoa(limit)},
		"ignore_attachments": {"true"}, "ignore_stories": {"true"}, "ignore_avatars": {"true"}, "ignore_stickers": {"true"}}
	path := fmt.Sprintf(ReceivePathFmt, url.PathEscape(c.number)) + "?" + q.Encode()
	data, err := c.do(ctx, http.MethodGet, path, nil, maxReceiveJSON)
	if err != nil {
		return nil, err
	}
	var raws []json.RawMessage
	if err := json.Unmarshal(data, &raws); err != nil {
		return nil, errors.New("signal: unexpected response from bridge")
	}
	out := []Message{}
	for _, raw := range raws {
		// One by one: an envelope that does not decode must not drop the rest of the batch.
		var e envelope
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		dm, editOf := e.Envelope.DataMessage, int64(0)
		if dm == nil && e.Envelope.EditMessage != nil {
			// An edit carries the corrected text; the original is named by its timestamp.
			dm, editOf = e.Envelope.EditMessage.DataMessage, e.Envelope.EditMessage.TargetSentTimestamp
		}
		if dm == nil || strings.TrimSpace(dm.Message) == "" {
			continue
		}
		m := Message{From: e.Envelope.SourceNumber, Name: e.Envelope.SourceName, Timestamp: e.Envelope.Timestamp, Text: dm.Message, EditOf: editOf}
		if m.From == "" {
			m.From = e.Envelope.Source
		}
		if dm.GroupInfo != nil && dm.GroupInfo.GroupID != "" {
			m.Group = groupRecipient(dm.GroupInfo.GroupID)
		}
		if r := []rune(m.Text); len(r) > MaxReceiveText {
			m.Text = string(r[:MaxReceiveText])
		}
		out = append(out, m)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// groupRecipient turns signal-cli's internal group id (what receive reports in MODE=normal) into
// the id the REST API addresses groups by: "group." + base64(internal id), as upstream
// convertInternalGroupIdToGroupId does. The result can be passed to Send as is.
func groupRecipient(internalID string) string {
	return "group." + base64.StdEncoding.EncodeToString([]byte(internalID))
}

// Send posts a text message to up to 10 recipients (E.164 numbers, group ids or sender UUIDs).
func (c *Client) Send(ctx context.Context, recipients []string, text string) error {
	if err := c.Validate(recipients, text); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"message": text, "number": c.number, "recipients": recipients})
	_, err := c.do(ctx, http.MethodPost, SendPath, body, maxJSON)
	return err
}

// Validate checks recipients and text without sending.
func (c *Client) Validate(recipients []string, text string) error {
	if len(recipients) == 0 || len(recipients) > MaxRecipients {
		return fmt.Errorf("signal: invalid recipients: need 1 to %d", MaxRecipients)
	}
	for _, r := range recipients {
		if !ValidRecipient(r) {
			return errors.New("signal: invalid recipient: use an E.164 number (+31612345678), a group id (group.<base64>) or a sender UUID")
		}
	}
	if strings.TrimSpace(text) == "" || len([]rune(text)) > MaxSendText {
		return fmt.Errorf("signal: invalid text: 1 to %d characters", MaxSendText)
	}
	return nil
}
