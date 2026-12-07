package homeassistant

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Home Assistant only updates and deletes calendar events through its websocket API, so this file
// holds a minimal RFC 6455 client: one connection per command, text frames only, no extensions.

const (
	wsGUID       = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	wsMaxPayload = 8 << 20
	wsTimeout    = 15 * time.Second

	opCont, opText, opClose, opPing, opPong = 0x0, 0x1, 0x8, 0x9, 0xA
)

var errWS = errors.New("home assistant: websocket")

type wsConn struct {
	conn net.Conn
	r    *bufio.Reader
}

// wsCommand authenticates, sends one command (the "id" is set here) and waits for its result.
// A rejected command returns an error carrying Home Assistant's error code. The token never
// appears in an error.
func (c *Client) wsCommand(ctx context.Context, cmd map[string]any) error {
	ctx, cancel := context.WithTimeout(ctx, wsTimeout)
	defer cancel()
	ws, err := c.wsDial(ctx)
	if err != nil {
		return err
	}
	defer ws.conn.Close()
	// Closing the socket on cancellation unblocks any pending read or write.
	stop := context.AfterFunc(ctx, func() { _ = ws.conn.Close() })
	defer stop()
	if dl, ok := ctx.Deadline(); ok {
		_ = ws.conn.SetDeadline(dl)
	}

	var hello struct {
		Type string `json:"type"`
	}
	if err := ws.readJSON(&hello); err != nil {
		return err
	}
	if hello.Type != "auth_required" {
		return fmt.Errorf("%w: unexpected greeting %q", errWS, hello.Type)
	}
	if err := ws.writeJSON(map[string]any{"type": "auth", "access_token": c.token}); err != nil {
		return err
	}
	if err := ws.readJSON(&hello); err != nil {
		return err
	}
	switch hello.Type {
	case "auth_ok":
	case "auth_invalid":
		return ErrUnauthorized
	default:
		return fmt.Errorf("%w: unexpected auth answer %q", errWS, hello.Type)
	}

	const id = 1
	out := make(map[string]any, len(cmd)+1)
	for k, v := range cmd {
		out[k] = v
	}
	out["id"] = id
	if err := ws.writeJSON(out); err != nil {
		return err
	}
	for {
		var res struct {
			ID      int    `json:"id"`
			Type    string `json:"type"`
			Success bool   `json:"success"`
			Error   struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := ws.readJSON(&res); err != nil {
			return err
		}
		if res.Type != "result" || res.ID != id {
			continue // events and answers for other ids
		}
		if !res.Success {
			return fmt.Errorf("home assistant: command %v rejected: %s %s", cmd["type"], res.Error.Code, res.Error.Message)
		}
		_ = ws.writeFrame(opClose, []byte{0x03, 0xE8})
		return nil
	}
}

func (c *Client) wsDial(ctx context.Context) (*wsConn, error) {
	u, err := url.Parse(c.base)
	if err != nil {
		return nil, fmt.Errorf("%w: bad url", errWS)
	}
	host := u.Host
	if u.Port() == "" {
		if u.Scheme == "https" {
			host += ":443"
		} else {
			host += ":80"
		}
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	raw, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, fmt.Errorf("%w: connect: %v", errWS, err)
	}
	conn := raw
	if u.Scheme == "https" {
		tc := tls.Client(raw, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
		if err := tc.HandshakeContext(ctx); err != nil {
			raw.Close()
			return nil, fmt.Errorf("%w: tls: %v", errWS, err)
		}
		conn = tc
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	key := base64.StdEncoding.EncodeToString(nonce[:])
	// Keep any path prefix of the base URL (Home Assistant behind a reverse proxy), as REST does.
	path := strings.TrimRight(u.EscapedPath(), "/") + "/api/websocket"
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", path, u.Host, key)
	if _, err := io.WriteString(conn, req); err != nil {
		conn.Close()
		return nil, fmt.Errorf("%w: handshake: %v", errWS, err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("%w: handshake: %v", errWS, err)
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	if resp.StatusCode != http.StatusSwitchingProtocols || resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		conn.Close()
		return nil, fmt.Errorf("%w: upgrade refused (status %d)", errWS, resp.StatusCode)
	}
	return &wsConn{conn: conn, r: br}, nil
}

func (w *wsConn) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("%w: encode: %v", errWS, err)
	}
	return w.writeFrame(opText, b)
}

// writeFrame sends one final, masked frame (clients must mask).
func (w *wsConn) writeFrame(opcode byte, payload []byte) error {
	hdr := []byte{0x80 | opcode}
	switch n := len(payload); {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n < 65536:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	hdr = append(hdr, mask[:]...)
	masked := make([]byte, len(payload))
	for i, b := range payload {
		masked[i] = b ^ mask[i%4]
	}
	if _, err := w.conn.Write(append(hdr, masked...)); err != nil {
		return fmt.Errorf("%w: write: %v", errWS, err)
	}
	return nil
}

func (w *wsConn) readJSON(v any) error {
	msg, err := w.readMessage()
	if err != nil {
		return err
	}
	if err := json.Unmarshal(msg, v); err != nil {
		return fmt.Errorf("%w: decode: %v", errWS, err)
	}
	return nil
}

// readMessage returns the next complete text message, answering pings and joining fragments.
func (w *wsConn) readMessage() ([]byte, error) {
	var msg []byte
	for {
		fin, op, payload, err := w.readFrame()
		if err != nil {
			return nil, err
		}
		switch op {
		case opPing:
			if err := w.writeFrame(opPong, payload); err != nil {
				return nil, err
			}
		case opPong:
		case opClose:
			return nil, fmt.Errorf("%w: closed by server", errWS)
		case opText, opCont:
			msg = append(msg, payload...)
			if len(msg) > wsMaxPayload {
				return nil, fmt.Errorf("%w: message too large", errWS)
			}
			if fin {
				return msg, nil
			}
		default:
			return nil, fmt.Errorf("%w: unsupported frame type %d", errWS, op)
		}
	}
}

func (w *wsConn) readFrame() (fin bool, op byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(w.r, h[:]); err != nil {
		return false, 0, nil, fmt.Errorf("%w: read: %v", errWS, err)
	}
	fin, op = h[0]&0x80 != 0, h[0]&0x0f
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err = io.ReadFull(w.r, b[:]); err != nil {
			return false, 0, nil, fmt.Errorf("%w: read: %v", errWS, err)
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err = io.ReadFull(w.r, b[:]); err != nil {
			return false, 0, nil, fmt.Errorf("%w: read: %v", errWS, err)
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if n > wsMaxPayload {
		return false, 0, nil, fmt.Errorf("%w: frame too large", errWS)
	}
	// RFC 6455 section 5.1: a client must close the connection on a masked frame from the server.
	if h[1]&0x80 != 0 {
		return false, 0, nil, fmt.Errorf("%w: masked frame from server", errWS)
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(w.r, payload); err != nil {
		return false, 0, nil, fmt.Errorf("%w: read: %v", errWS, err)
	}
	return fin, op, payload, nil
}
