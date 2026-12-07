package homeassistant

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeWS is a minimal Home Assistant websocket server for the calendar commands.
type fakeWS struct {
	mu       sync.Mutex
	commands []map[string]any
	token    string
	// behaviour switches
	rejectResult bool   // answer success=false
	fragment     bool   // split the result across two frames
	pingFirst    bool   // send a ping before the result
	badAuth      bool   // answer auth_invalid
	closeAfter   string // "auth" or "command": close the socket instead of answering
	noUpgrade    bool
	badAccept    bool
	maskGreeting bool // send the greeting as a masked frame (servers must not mask)
}

func (f *fakeWS) Commands() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.commands...)
}

func serverWrite(w io.Writer, opcode byte, fin bool, payload []byte) {
	b0 := opcode
	if fin {
		b0 |= 0x80
	}
	hdr := []byte{b0}
	switch n := len(payload); {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n < 65536:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	_, _ = w.Write(append(hdr, payload...))
}

func serverRead(r *bufio.Reader) (byte, []byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	n := int(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, nil, err
		}
		n = int(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, nil, err
		}
		n = int(binary.BigEndian.Uint64(b[:]))
	}
	var mask [4]byte
	if h[1]&0x80 != 0 {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(r, p); err != nil {
		return 0, nil, err
	}
	for i := range p {
		p[i] ^= mask[i%4]
	}
	return h[0] & 0x0f, p, nil
}

func (f *fakeWS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/config" {
		_, _ = w.Write([]byte(`{"time_zone":"Europe/Amsterdam"}`))
		return
	}
	if r.URL.Path != "/api/websocket" {
		http.NotFound(w, r)
		return
	}
	if f.noUpgrade {
		w.WriteHeader(http.StatusOK)
		return
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	if f.badAccept {
		accept = "nope"
	}
	conn, rw, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
	_ = rw.Flush()
	if f.maskGreeting {
		p := []byte(`{"type":"auth_required"}`)
		_, _ = conn.Write(append([]byte{0x81, 0x80 | byte(len(p)), 0, 0, 0, 0}, p...)) // zero mask
	} else {
		serverWrite(conn, 1, true, []byte(`{"type":"auth_required","ha_version":"2026.11"}`))
	}
	op, p, err := serverRead(rw.Reader)
	if err != nil || op != 1 {
		return
	}
	var auth map[string]any
	_ = json.Unmarshal(p, &auth)
	if f.closeAfter == "auth" {
		return
	}
	if f.badAuth || auth["access_token"] != f.token {
		serverWrite(conn, 1, true, []byte(`{"type":"auth_invalid","message":"Invalid access token"}`))
		return
	}
	serverWrite(conn, 1, true, []byte(`{"type":"auth_ok"}`))
	op, p, err = serverRead(rw.Reader)
	if err != nil || op != 1 {
		return
	}
	var cmd map[string]any
	_ = json.Unmarshal(p, &cmd)
	f.mu.Lock()
	f.commands = append(f.commands, cmd)
	f.mu.Unlock()
	if f.closeAfter == "command" {
		return
	}
	id := cmd["id"]
	// An event for another id must be ignored.
	other, _ := json.Marshal(map[string]any{"id": 999, "type": "result", "success": true})
	serverWrite(conn, 1, true, other)
	if f.pingFirst {
		serverWrite(conn, 9, true, []byte("hi"))
		if op, _, _ := serverRead(rw.Reader); op != 10 {
			return // client must pong
		}
	}
	res := map[string]any{"id": id, "type": "result", "success": !f.rejectResult, "result": nil}
	if f.rejectResult {
		res["error"] = map[string]any{"code": "invalid_format", "message": "bad event"}
	}
	b, _ := json.Marshal(res)
	if f.fragment {
		half := len(b) / 2
		serverWrite(conn, 1, false, b[:half])
		serverWrite(conn, 0, true, b[half:])
	} else {
		serverWrite(conn, 1, true, b)
	}
	// Close politely and wait a moment so the client reads the answer first.
	_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	_, _, _ = serverRead(rw.Reader)
}

func wsClient(t *testing.T, f *fakeWS) *Client {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "s3cr3t")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestWSCommandOK(t *testing.T) {
	for name, f := range map[string]*fakeWS{
		"plain":     {token: "s3cr3t"},
		"fragment":  {token: "s3cr3t", fragment: true},
		"ping":      {token: "s3cr3t", pingFirst: true},
		"big-frame": {token: "s3cr3t"},
	} {
		t.Run(name, func(t *testing.T) {
			c := wsClient(t, f)
			cmd := map[string]any{"type": "calendar/event/delete", "entity_id": "calendar.house_duties", "uid": "u1"}
			if name == "big-frame" {
				cmd["pad"] = strings.Repeat("x", 70000) // forces the 8-byte length form
			}
			if err := c.wsCommand(context.Background(), cmd); err != nil {
				t.Fatal(err)
			}
			got := f.Commands()
			if len(got) != 1 || got[0]["type"] != "calendar/event/delete" || got[0]["id"] == nil {
				t.Errorf("server saw %+v", got)
			}
		})
	}
}

func TestWSCommandErrors(t *testing.T) {
	cases := map[string]struct {
		f    *fakeWS
		want error
		text string
	}{
		"bad token":    {&fakeWS{token: "other"}, ErrUnauthorized, ""},
		"auth_invalid": {&fakeWS{token: "s3cr3t", badAuth: true}, ErrUnauthorized, ""},
		"rejected":     {&fakeWS{token: "s3cr3t", rejectResult: true}, nil, "invalid_format"},
		"no upgrade":   {&fakeWS{token: "s3cr3t", noUpgrade: true}, nil, "websocket"},
		"bad accept":   {&fakeWS{token: "s3cr3t", badAccept: true}, nil, "websocket"},
		"close auth":   {&fakeWS{token: "s3cr3t", closeAfter: "auth"}, nil, "websocket"},
		"close cmd":    {&fakeWS{token: "s3cr3t", closeAfter: "command"}, nil, "websocket"},
		"masked frame": {&fakeWS{token: "s3cr3t", maskGreeting: true}, nil, "masked"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := wsClient(t, tc.f)
			err := c.wsCommand(context.Background(), map[string]any{"type": "calendar/event/delete"})
			if err == nil {
				t.Fatal("expected an error")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("got %v want %v", err, tc.want)
			}
			if tc.text != "" && !strings.Contains(err.Error(), tc.text) {
				t.Errorf("got %v want text %q", err, tc.text)
			}
			if strings.Contains(err.Error(), "s3cr3t") {
				t.Errorf("error leaks the token: %v", err)
			}
		})
	}
}

func TestWSCommandTimeoutAndDialFailure(t *testing.T) {
	// A server that accepts but never speaks: the call must time out, not hang.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	c, _ := New("http://"+ln.Addr().String(), "s3cr3t")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := c.wsCommand(ctx, map[string]any{"type": "x"}); err == nil {
		t.Error("expected a timeout error")
	}
	if time.Since(start) > 3*time.Second {
		t.Error("did not honour the context deadline")
	}
	// Nothing listens here (the port was just released).
	ln2, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln2.Addr().String()
	ln2.Close()
	c2, _ := New("http://"+addr, "s3cr3t")
	if err := c2.wsCommand(context.Background(), map[string]any{"type": "x"}); err == nil {
		t.Error("expected a dial error")
	}
}

// Behind a reverse proxy with a path prefix the websocket lives under the same prefix as REST.
func TestWSCommandKeepsThePathPrefix(t *testing.T) {
	f := &fakeWS{token: "s3cr3t"}
	srv := httptest.NewServer(http.StripPrefix("/ha", f))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL+"/ha/", "s3cr3t")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.wsCommand(context.Background(), map[string]any{"type": "calendar/event/delete"}); err != nil {
		t.Fatal(err)
	}
	if len(f.Commands()) != 1 {
		t.Fatal("command not received")
	}
}
