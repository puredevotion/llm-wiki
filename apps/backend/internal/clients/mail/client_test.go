package mail

import (
	"bufio"
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
)

const (
	user = "me@example.com"
	pass = "app-pass-word"
)

func startIMAP(t *testing.T) string {
	t.Helper()
	mem := imapmemserver.New()
	u := imapmemserver.NewUser(user, pass)
	if err := u.Create("[Gmail]/Drafts", nil); err != nil {
		t.Fatal(err)
	}
	mem.AddUser(u)
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		InsecureAuth: true,
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().String()
}

type smtpCapture struct {
	mu   sync.Mutex
	from string
	to   []string
	data string
	auth string
}

func startSMTP(t *testing.T) (string, *smtpCapture) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cap := &smtpCapture{}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				r := bufio.NewReader(conn)
				w := func(s string) { conn.Write([]byte(s + "\r\n")) }
				w("220 fake ESMTP")
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					l := strings.TrimSpace(line)
					switch {
					case strings.HasPrefix(l, "EHLO"):
						w("250-fake\r\n250 AUTH PLAIN")
					case strings.HasPrefix(l, "AUTH PLAIN"):
						cap.mu.Lock()
						cap.auth = l
						cap.mu.Unlock()
						w("235 ok")
					case strings.HasPrefix(l, "MAIL FROM:"):
						cap.mu.Lock()
						cap.from = l
						cap.mu.Unlock()
						w("250 ok")
					case strings.HasPrefix(l, "RCPT TO:"):
						cap.mu.Lock()
						cap.to = append(cap.to, l)
						cap.mu.Unlock()
						w("250 ok")
					case l == "DATA":
						w("354 go")
						var b strings.Builder
						for {
							d, _ := r.ReadString('\n')
							if strings.TrimSpace(d) == "." {
								break
							}
							b.WriteString(d)
						}
						cap.mu.Lock()
						cap.data = b.String()
						cap.mu.Unlock()
						w("250 queued")
					case l == "QUIT":
						w("221 bye")
						return
					default:
						w("250 ok")
					}
				}
			}()
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return ln.Addr().String(), cap
}

func newClient(t *testing.T) (*Client, *smtpCapture) {
	t.Helper()
	imapAddr := startIMAP(t)
	smtpAddr, cap := startSMTP(t)
	c, err := New(Config{IMAPAddr: imapAddr, SMTPAddr: smtpAddr, User: user, Password: pass, Insecure: true, From: user})
	if err != nil {
		t.Fatal(err)
	}
	return c, cap
}

func TestNewValidation(t *testing.T) {
	for _, cfg := range []Config{{}, {IMAPAddr: "a:1", SMTPAddr: "b:2", User: "u"}, {IMAPAddr: "a:1", SMTPAddr: "b:2", Password: "p"}} {
		if _, err := New(cfg); err == nil {
			t.Errorf("%+v: expected error", cfg)
		}
	}
	c, err := New(Config{User: "u@gmail.com", Password: "p"})
	if err != nil || c.cfg.IMAPAddr != "imap.gmail.com:993" || c.cfg.SMTPAddr != "smtp.gmail.com:587" || c.cfg.DraftsMailbox != "[Gmail]/Drafts" {
		t.Fatalf("defaults = %+v, %v", c, err)
	}
}

func TestBadPassword(t *testing.T) {
	addr := startIMAP(t)
	c, _ := New(Config{IMAPAddr: addr, SMTPAddr: "127.0.0.1:1", User: user, Password: "wrong", Insecure: true})
	_, err := c.Search(context.Background(), "INBOX", Criteria{}, 10)
	if err == nil || !strings.Contains(err.Error(), "login") || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("err = %v", err)
	}
}

func TestDraftSearchGet(t *testing.T) {
	c, _ := newClient(t)
	ctx := context.Background()
	uid1, err := c.SaveDraft(ctx, Outgoing{To: []string{"anca@yonder.example"}, Subject: "Vervolgvraag project based", Body: "Hoi Anca,\nhoe zit het met overhead?"})
	if err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	uid2, err := c.SaveDraft(ctx, Outgoing{To: []string{"x@y.nl"}, Subject: "Café ☕", Body: "ander onderwerp"})
	if err != nil {
		t.Fatal(err)
	}
	box := c.cfg.DraftsMailbox
	all, err := c.Search(ctx, box, Criteria{}, 10)
	if err != nil || len(all) != 2 {
		t.Fatalf("all = %v, %v", all, err)
	}
	// SaveDraft returns the draft's UID in the drafts mailbox (APPENDUID), not its size.
	if int(all[1].UID) != uid1 || int(all[0].UID) != uid2 {
		t.Errorf("draft uids %d %d, mailbox has %d %d", uid1, uid2, all[1].UID, all[0].UID)
	}
	if all[0].UID < all[1].UID {
		t.Error("newest first expected")
	}
	hits, err := c.Search(ctx, box, Criteria{Subject: "overhead"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	// subject does not contain overhead; text search does
	if len(hits) != 0 {
		t.Fatalf("subject hits = %v", hits)
	}
	hits, err = c.Search(ctx, box, Criteria{Text: "overhead"}, 10)
	if err != nil || len(hits) != 1 || hits[0].Subject != "Vervolgvraag project based" {
		t.Fatalf("text hits = %v, %v", hits, err)
	}
	if limited, _ := c.Search(ctx, box, Criteria{}, 1); len(limited) != 1 {
		t.Errorf("limit ignored: %v", limited)
	}
	m, err := c.Get(ctx, box, hits[0].UID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "Vervolgvraag project based" || !strings.Contains(m.Body, "hoe zit het met overhead?") || !strings.Contains(m.To, "anca@yonder.example") {
		t.Fatalf("msg = %+v", m)
	}
	enc, _ := c.Search(ctx, box, Criteria{Text: "ander"}, 5)
	if len(enc) != 1 || enc[0].Subject != "Café ☕" {
		t.Fatalf("rfc2047 subject = %v", enc)
	}
	if _, err := c.Get(ctx, box, 9999); err == nil {
		t.Error("missing uid must error")
	}
	if _, err := c.Search(ctx, "Nope", Criteria{}, 5); err == nil {
		t.Error("missing mailbox must error")
	}
}

func TestSend(t *testing.T) {
	c, cap := newClient(t)
	err := c.Send(context.Background(), Outgoing{To: []string{"a@b.nl"}, Cc: []string{"c@d.nl"}, Subject: "Pannen", Body: "Hoi\nGroet"})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	if !strings.Contains(cap.from, user) || len(cap.to) != 2 {
		t.Errorf("envelope from=%q to=%v", cap.from, cap.to)
	}
	for _, want := range []string{"From: " + user, "To: a@b.nl", "Cc: c@d.nl", "Subject: Pannen", "Message-Id:", "Date:", "Hoi\r\nGroet"} {
		if !strings.Contains(strings.ToLower(cap.data), strings.ToLower(want)) {
			t.Errorf("data missing %q:\n%s", want, cap.data)
		}
	}
}

func TestBuildRawValidation(t *testing.T) {
	now := time.Now()
	if _, _, err := buildRaw("me@x.nl", Outgoing{Subject: "s"}, now); err == nil {
		t.Error("no recipient accepted")
	}
	if _, _, err := buildRaw("me@x.nl", Outgoing{To: []string{"a@b.nl\r\nBcc: x@y.nl"}}, now); err == nil {
		t.Error("CRLF in recipient accepted")
	}
	if _, _, err := buildRaw("me@x.nl", Outgoing{To: []string{"a@b.nl"}, Subject: "s\nBcc: x"}, now); err == nil {
		t.Error("newline in subject accepted")
	}
	if _, _, err := buildRaw("me@x.nl", Outgoing{To: []string{"not an address"}}, now); err == nil {
		t.Error("invalid address accepted")
	}
	raw, rcpt, err := buildRaw("me@x.nl", Outgoing{To: []string{"A <a@b.nl>"}, Subject: "Café ☕", Body: "x"}, now)
	if err != nil || len(rcpt) != 1 || rcpt[0] != "a@b.nl" || !strings.Contains(string(raw), "Subject: =?utf-8?") {
		t.Fatalf("raw=%q rcpt=%v err=%v", raw, rcpt, err)
	}
}

func TestSendFailureHasNoPassword(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := ln.Addr().String()
	ln.Close() // nothing listens: connection refused
	c, _ := New(Config{IMAPAddr: dead, SMTPAddr: dead, User: user, Password: pass, Insecure: true})
	err := c.Send(context.Background(), Outgoing{To: []string{"a@b.nl"}, Subject: "s"})
	if err == nil || strings.Contains(err.Error(), pass) {
		t.Fatalf("err = %v", err)
	}
}

func TestSendRequiresSTARTTLS(t *testing.T) {
	addr, _ := startSMTP(t) // fake server does not offer STARTTLS
	c, _ := New(Config{IMAPAddr: addr, SMTPAddr: addr, User: user, Password: pass})
	err := c.Send(context.Background(), Outgoing{To: []string{"a@b.nl"}, Subject: "s"})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("err = %v", err)
	}
}

func TestParseMultipartAndEncodings(t *testing.T) {
	raw := "From: A <a@b.nl>\r\nSubject: =?utf-8?q?Caf=C3=A9?=\r\nContent-Type: multipart/alternative; boundary=XX\r\n\r\n" +
		"--XX\r\nContent-Type: text/html\r\n\r\n<b>html</b>\r\n" +
		"--XX\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\ncaf=C3=A9 tekst\r\n--XX--\r\n"
	m, err := parseMessage([]byte(raw))
	if err != nil || m.Subject != "Café" || !strings.Contains(m.Body, "café tekst") {
		t.Fatalf("m = %+v, %v", m, err)
	}
	b64 := "Subject: x\r\nContent-Type: text/plain\r\nContent-Transfer-Encoding: base64\r\n\r\naGVsbG8g\r\nd2VyZWxk\r\n"
	m, err = parseMessage([]byte(b64))
	if err != nil || strings.TrimSpace(m.Body) != "hello wereld" {
		t.Fatalf("b64 = %+v, %v", m, err)
	}
	html := "Subject: x\r\nContent-Type: text/html\r\n\r\n<b>only html</b>\r\n"
	if m, _ := parseMessage([]byte(html)); m.Body != "" {
		t.Errorf("html body must not be returned as text: %q", m.Body)
	}
	if _, err := parseMessage([]byte("")); err == nil {
		t.Error("empty message must error")
	}
}

func TestSearchCriteriaVariants(t *testing.T) {
	c, _ := newClient(t)
	ctx := context.Background()
	if _, err := c.SaveDraft(ctx, Outgoing{To: []string{"a@b.nl"}, Subject: "Een", Body: "x"}); err != nil {
		t.Fatal(err)
	}
	box := c.cfg.DraftsMailbox
	if got, err := c.Search(ctx, box, Criteria{From: user, Since: time.Now().Add(-24 * time.Hour)}, 5); err != nil || len(got) != 1 {
		t.Fatalf("from+since = %v, %v", got, err)
	}
	if got, err := c.Search(ctx, box, Criteria{UnseenOnly: true}, 5); err != nil || len(got) != 1 {
		t.Fatalf("unseen = %v, %v", got, err)
	}
	if got, err := c.Search(ctx, box, Criteria{From: "nobody@example.org"}, 5); err != nil || len(got) != 0 {
		t.Fatalf("no match = %v, %v", got, err)
	}
	if _, err := c.SaveDraft(ctx, Outgoing{Subject: "x"}); err == nil {
		t.Error("draft without recipient accepted")
	}
	if err := c.Send(ctx, Outgoing{Subject: "x"}); err == nil {
		t.Error("send without recipient accepted")
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := ln.Addr().String()
	ln.Close()
	bad, _ := New(Config{IMAPAddr: dead, SMTPAddr: "nohostport", User: user, Password: pass, Insecure: true})
	if err := bad.Send(ctx, Outgoing{To: []string{"a@b.nl"}}); err == nil {
		t.Error("bad smtp address accepted")
	}
	if _, err := c.Get(ctx, "Nope", 1); err == nil {
		t.Error("missing mailbox accepted")
	}
	if _, err := bad.Get(ctx, "INBOX", 1); err == nil {
		t.Error("unreachable imap accepted")
	}
	if _, err := bad.SaveDraft(ctx, Outgoing{To: []string{"a@b.nl"}}); err == nil {
		t.Error("unreachable imap accepted")
	}
}
