// Package mail reads and writes a Gmail mailbox over IMAP and sends over SMTP,
// authenticating with an app password (no OAuth). The password never appears in
// errors. Gmail defaults: imap.gmail.com:993 (TLS), smtp.gmail.com:587 (STARTTLS).
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	netmail "net/mail"
	"net/smtp"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// Config of one mailbox.
type Config struct {
	IMAPAddr      string // default imap.gmail.com:993
	SMTPAddr      string // default smtp.gmail.com:587
	User          string
	Password      string // app password
	From          string // sender address, default User
	DraftsMailbox string // default [Gmail]/Drafts
	// Insecure disables TLS. Tests only; never set it for a real account.
	Insecure bool
}

// Client is stateless: every call opens its own short-lived connection.
type Client struct{ cfg Config }

// New applies Gmail defaults and validates the config. No network call is made.
func New(cfg Config) (*Client, error) {
	if cfg.User == "" || cfg.Password == "" {
		return nil, errors.New("mail: user and app password are required")
	}
	if cfg.IMAPAddr == "" {
		cfg.IMAPAddr = "imap.gmail.com:993"
	}
	if cfg.SMTPAddr == "" {
		cfg.SMTPAddr = "smtp.gmail.com:587"
	}
	if cfg.From == "" {
		cfg.From = cfg.User
	}
	if cfg.DraftsMailbox == "" {
		cfg.DraftsMailbox = "[Gmail]/Drafts"
	}
	return &Client{cfg: cfg}, nil
}

// Criteria filters a search. Empty fields are ignored.
type Criteria struct {
	From, Subject, Text string
	Since               time.Time
	UnseenOnly          bool
}

// Summary is one search hit.
type Summary struct {
	UID     uint32
	From    string
	Subject string
	Date    time.Time
}

// Message is one fetched mail (plain-text body, capped).
type Message struct {
	UID                uint32
	From, To, Cc       string
	Subject, MessageID string
	Date               time.Time
	Body               string
}

// Outgoing is a plain-text mail.
type Outgoing struct {
	To, Cc  []string
	Subject string
	Body    string
}

const maxBody = 64 << 10

func (c *Client) dial(ctx context.Context) (*imapclient.Client, error) {
	var (
		ic  *imapclient.Client
		err error
	)
	if c.cfg.Insecure {
		ic, err = imapclient.DialInsecure(c.cfg.IMAPAddr, nil)
	} else {
		ic, err = imapclient.DialTLS(c.cfg.IMAPAddr, nil)
	}
	if err != nil {
		return nil, fmt.Errorf("mail: imap connect: %w", err)
	}
	if err := ic.Login(c.cfg.User, c.cfg.Password).Wait(); err != nil {
		ic.Close()
		return nil, errors.New("mail: imap login failed (check user and app password)")
	}
	return ic, nil
}

func decodeHeader(s string) string {
	d := new(mime.WordDecoder)
	if out, err := d.DecodeHeader(s); err == nil {
		return out
	}
	return s
}

func addr(a imap.Address) string {
	e := a.Addr()
	if a.Name != "" {
		return fmt.Sprintf("%s <%s>", decodeHeader(a.Name), e)
	}
	return e
}

// Search returns the newest matches first, at most limit (default 20, max 200).
func (c *Client) Search(ctx context.Context, mailbox string, cr Criteria, limit int) ([]Summary, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	ic, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer ic.Close()
	if _, err := ic.Select(mailbox, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		return nil, fmt.Errorf("mail: select %q: %w", mailbox, err)
	}
	crit := &imap.SearchCriteria{Since: cr.Since}
	if cr.From != "" {
		crit.Header = append(crit.Header, imap.SearchCriteriaHeaderField{Key: "From", Value: cr.From})
	}
	if cr.Subject != "" {
		crit.Header = append(crit.Header, imap.SearchCriteriaHeaderField{Key: "Subject", Value: cr.Subject})
	}
	if cr.Text != "" {
		crit.Text = []string{cr.Text}
	}
	if cr.UnseenOnly {
		crit.NotFlag = []imap.Flag{imap.FlagSeen}
	}
	sd, err := ic.UIDSearch(crit, nil).Wait()
	if err != nil {
		return nil, fmt.Errorf("mail: search: %w", err)
	}
	uids := sd.AllUIDs()
	if len(uids) == 0 {
		return nil, nil
	}
	if len(uids) > limit {
		uids = uids[len(uids)-limit:]
	}
	bufs, err := ic.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{UID: true, Envelope: true}).Collect()
	if err != nil {
		return nil, fmt.Errorf("mail: fetch: %w", err)
	}
	out := make([]Summary, 0, len(bufs))
	for _, b := range bufs {
		s := Summary{UID: uint32(b.UID)}
		if b.Envelope != nil {
			s.Subject, s.Date = decodeHeader(b.Envelope.Subject), b.Envelope.Date
			if len(b.Envelope.From) > 0 {
				s.From = addr(b.Envelope.From[0])
			}
		}
		out = append(out, s)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 { // newest first
		out[i], out[j] = out[j], out[i]
	}
	if len(out) > 1 && out[0].UID < out[1].UID {
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	}
	return out, nil
}

// Get fetches one message without marking it as read.
func (c *Client) Get(ctx context.Context, mailbox string, uid uint32) (*Message, error) {
	ic, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer ic.Close()
	if _, err := ic.Select(mailbox, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		return nil, fmt.Errorf("mail: select %q: %w", mailbox, err)
	}
	sec := &imap.FetchItemBodySection{Peek: true}
	bufs, err := ic.Fetch(imap.UIDSetNum(imap.UID(uid)), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{sec}}).Collect()
	if err != nil {
		return nil, fmt.Errorf("mail: fetch: %w", err)
	}
	if len(bufs) == 0 {
		return nil, errors.New("mail: message not found")
	}
	raw := bufs[0].FindBodySection(sec)
	if raw == nil {
		return nil, errors.New("mail: message not found")
	}
	m, err := parseMessage(raw)
	if err != nil {
		return nil, err
	}
	m.UID = uid
	return m, nil
}

func parseMessage(raw []byte) (*Message, error) {
	msg, err := netmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("mail: parse message: %w", err)
	}
	h := msg.Header
	m := &Message{
		From: decodeHeader(h.Get("From")), To: decodeHeader(h.Get("To")), Cc: decodeHeader(h.Get("Cc")),
		Subject: decodeHeader(h.Get("Subject")), MessageID: h.Get("Message-Id"),
	}
	if d, err := h.Date(); err == nil {
		m.Date = d
	}
	m.Body = textBody(h.Get("Content-Type"), h.Get("Content-Transfer-Encoding"), msg.Body)
	return m, nil
}

func decodeBody(cte string, r io.Reader) []byte {
	switch strings.ToLower(strings.TrimSpace(cte)) {
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	case "base64":
		r = base64Reader(r)
	}
	b, _ := io.ReadAll(io.LimitReader(r, maxBody))
	return b
}

func textBody(ctype, cte string, body io.Reader) string {
	mt, params, err := mime.ParseMediaType(ctype)
	if err != nil || mt == "" {
		mt = "text/plain"
	}
	if strings.HasPrefix(mt, "multipart/") {
		mr := multipart.NewReader(body, params["boundary"])
		for {
			p, err := mr.NextPart()
			if err != nil {
				return ""
			}
			if s := textBody(p.Header.Get("Content-Type"), p.Header.Get("Content-Transfer-Encoding"), p); s != "" {
				return s
			}
		}
	}
	if mt != "text/plain" {
		return ""
	}
	return strings.ReplaceAll(string(decodeBody(cte, body)), "\r\n", "\n")
}

// SaveDraft stores a draft in the drafts mailbox and returns its UID there (0 when the server
// does not report it). Nothing is sent.
func (c *Client) SaveDraft(ctx context.Context, o Outgoing) (int, error) {
	raw, _, err := buildRaw(c.cfg.From, o, time.Now())
	if err != nil {
		return 0, err
	}
	ic, err := c.dial(ctx)
	if err != nil {
		return 0, err
	}
	defer ic.Close()
	cmd := ic.Append(c.cfg.DraftsMailbox, int64(len(raw)), &imap.AppendOptions{Flags: []imap.Flag{imap.FlagDraft}})
	if _, err := cmd.Write(raw); err != nil {
		return 0, fmt.Errorf("mail: save draft: %w", err)
	}
	if err := cmd.Close(); err != nil {
		return 0, fmt.Errorf("mail: save draft: %w", err)
	}
	data, err := cmd.Wait()
	if err != nil {
		return 0, fmt.Errorf("mail: save draft: %w", err)
	}
	// The UID comes from APPENDUID (UIDPLUS, which Gmail supports); 0 means unknown.
	if data == nil {
		return 0, nil
	}
	return int(data.UID), nil
}

// Send delivers a mail over SMTP as the user. Callers must confirm with the user first.
func (c *Client) Send(ctx context.Context, o Outgoing) error {
	raw, rcpt, err := buildRaw(c.cfg.From, o, time.Now())
	if err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(c.cfg.SMTPAddr)
	if err != nil {
		return errors.New("mail: invalid smtp address")
	}
	if err := c.smtpSend(ctx, host, raw, rcpt); err != nil {
		return errors.New("mail: smtp send failed: " + sanitize(err.Error(), c.cfg.Password))
	}
	return nil
}

// smtpSend dials with a timeout, requires STARTTLS (unless Insecure) and then authenticates.
func (c *Client) smtpSend(ctx context.Context, host string, raw []byte, rcpt []string) error {
	d := net.Dialer{Timeout: 15 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", c.cfg.SMTPAddr)
	if err != nil {
		return err
	}
	conn.SetDeadline(time.Now().Add(60 * time.Second))
	sc, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return err
	}
	defer sc.Close()
	if !c.cfg.Insecure {
		if ok, _ := sc.Extension("STARTTLS"); !ok {
			return errors.New("server does not offer STARTTLS")
		}
		if err := sc.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
	}
	if err := sc.Auth(smtp.PlainAuth("", c.cfg.User, c.cfg.Password, host)); err != nil {
		return err
	}
	if err := sc.Mail(mustAddr(c.cfg.From)); err != nil {
		return err
	}
	for _, r := range rcpt {
		if err := sc.Rcpt(r); err != nil {
			return err
		}
	}
	w, err := sc.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(raw); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return sc.Quit()
}

func sanitize(s, secret string) string { return strings.ReplaceAll(s, secret, "***") }

func mustAddr(s string) string {
	if a, err := netmail.ParseAddress(s); err == nil {
		return a.Address
	}
	return s
}

func noCRLF(label, v string) error {
	if strings.ContainsAny(v, "\r\n") {
		return fmt.Errorf("mail: line break in %s", label)
	}
	return nil
}

func buildRaw(from string, o Outgoing, now time.Time) ([]byte, []string, error) {
	if len(o.To) == 0 {
		return nil, nil, errors.New("mail: at least one recipient is required")
	}
	if err := noCRLF("subject", o.Subject); err != nil {
		return nil, nil, err
	}
	var rcpt []string
	for _, a := range append(append([]string{}, o.To...), o.Cc...) {
		if err := noCRLF("recipient", a); err != nil {
			return nil, nil, err
		}
		p, err := netmail.ParseAddress(a)
		if err != nil {
			return nil, nil, fmt.Errorf("mail: invalid address %q", a)
		}
		rcpt = append(rcpt, p.Address)
	}
	if err := noCRLF("sender", from); err != nil {
		return nil, nil, err
	}
	id := make([]byte, 12)
	rand.Read(id)
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + strings.Join(o.To, ", ") + "\r\n")
	if len(o.Cc) > 0 {
		b.WriteString("Cc: " + strings.Join(o.Cc, ", ") + "\r\n")
	}
	b.WriteString("Subject: " + mime.QEncoding.Encode("utf-8", o.Subject) + "\r\n")
	b.WriteString("Date: " + now.Format(time.RFC1123Z) + "\r\n")
	b.WriteString("Message-Id: <" + hex.EncodeToString(id) + "@kbase>\r\n")
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
	b.WriteString(strings.ReplaceAll(strings.ReplaceAll(o.Body, "\r\n", "\n"), "\n", "\r\n"))
	return []byte(b.String()), rcpt, nil
}
