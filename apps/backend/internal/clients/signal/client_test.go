package signal

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var pngBytes = append([]byte("\x89PNG\r\n\x1a\n"), []byte("data")...)

func newTest(t *testing.T, h http.HandlerFunc, token string) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "+31612345678", token)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNewValidation(t *testing.T) {
	for _, tc := range []struct{ url, num string }{
		{"", "+31612345678"}, {"ftp://x", "+31612345678"}, {"http://x", "0612345678"}, {"http://x", ""}, {"http://", "+31612345678"},
	} {
		if _, err := New(tc.url, tc.num, ""); err == nil {
			t.Errorf("New(%q,%q) should fail", tc.url, tc.num)
		}
	}
}

func TestStatus(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != AboutPath || r.Header.Get("Authorization") != "Bearer tok-123456" {
			http.Error(w, "no", 401)
			return
		}
		w.Write([]byte(`{"version":"0.102","mode":"normal","build":2,"versions":["v1"]}`))
	}, "tok-123456")
	s, err := c.Status(context.Background())
	if err != nil || s.Version != "0.102" || s.Mode != "normal" {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestStatusErrors(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "secret-body-text", 500) }, "")
	_, err := c.Status(context.Background())
	if err == nil || strings.Contains(err.Error(), "secret-body-text") {
		t.Fatalf("err=%v", err)
	}
	c = newTest(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("not json")) }, "")
	if _, err := c.Status(context.Background()); err == nil {
		t.Fatal("want decode error")
	}
	c = newTest(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(strings.Repeat("a", maxJSON+10))) }, "")
	if _, err := c.Status(context.Background()); err == nil {
		t.Fatal("want size error")
	}
	// A cancelled context never dials.
	c, _ = New("http://127.0.0.1:1", "+31612345678", "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Status(ctx); err == nil {
		t.Fatal("want ctx error")
	}
}

func TestLinkQR(t *testing.T) {
	var gotName string
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		gotName = r.URL.Query().Get("device_name")
		w.Write(pngBytes)
	}, "")
	b, err := c.LinkQR(context.Background(), "kbase bridge")
	if err != nil || string(b) != string(pngBytes) || gotName != "kbase bridge" {
		t.Fatalf("%v %q", err, gotName)
	}
	c = newTest(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"error":"x"}`)) }, "")
	if _, err := c.LinkQR(context.Background(), "d"); err == nil {
		t.Fatal("non-png must fail")
	}
	c = newTest(t, func(w http.ResponseWriter, r *http.Request) { w.Write(append(pngBytes, make([]byte, maxQR)...)) }, "")
	if _, err := c.LinkQR(context.Background(), "d"); err == nil {
		t.Fatal("oversize must fail")
	}
	if _, err := c.LinkQR(context.Background(), ""); err == nil {
		t.Fatal("empty device name")
	}
}

const recvJSON = `[
 {"envelope":{"sourceNumber":"+31600000001","sourceName":"Ann","timestamp":1700000000000,"dataMessage":{"message":"hello"}}},
 {"envelope":{"source":"+31600000002","timestamp":1700000001000,"dataMessage":{"message":"grp","groupInfo":{"groupId":"abc="}}}},
 {"envelope":{"sourceNumber":"+31600000003","timestamp":1}},
 {"envelope":{"sourceNumber":"+31600000004","timestamp":2,"dataMessage":{"message":""}}}
]`

func TestReceive(t *testing.T) {
	var q map[string][]string
	var path string
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		q, path = r.URL.Query(), r.URL.EscapedPath()
		w.Write([]byte(recvJSON))
	}, "")
	msgs, err := c.Receive(context.Background(), 1, 99)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/v1/receive/+31612345678" || q["timeout"][0] != "10" || q["max_messages"][0] != "1" {
		t.Fatalf("%s %v", path, q)
	}
	if len(msgs) != 1 || msgs[0].From != "+31600000001" || msgs[0].Name != "Ann" || msgs[0].Text != "hello" {
		t.Fatalf("%+v", msgs)
	}
	msgs, _ = c.Receive(context.Background(), 0, 0)
	// signal-cli reports the internal group id; the REST API addresses groups as
	// "group." + base64(internal id), so Group must be returned in that form.
	if len(msgs) != 2 || msgs[1].From != "+31600000002" || msgs[1].Group != "group.YWJjPQ==" {
		t.Fatalf("%+v", msgs)
	}
	if q["max_messages"][0] != "20" || q["timeout"][0] != "1" {
		t.Fatalf("%v", q)
	}
	if _, err := c.Receive(context.Background(), 1000, 1); err != nil || q["max_messages"][0] != "100" {
		t.Fatalf("%v %v", err, q)
	}
}

func TestReceiveTruncatesAndErrors(t *testing.T) {
	long := strings.Repeat("x", MaxReceiveText+50)
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"envelope":{"sourceNumber":"+31600000001","dataMessage":{"message":"` + long + `"}}}]`))
	}, "")
	msgs, err := c.Receive(context.Background(), 5, 1)
	if err != nil || len([]rune(msgs[0].Text)) != MaxReceiveText {
		t.Fatalf("%v", err)
	}
	c = newTest(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{`)) }, "")
	if _, err := c.Receive(context.Background(), 5, 1); err == nil {
		t.Fatal("want error")
	}
	c = newTest(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", 400) }, "")
	if _, err := c.Receive(context.Background(), 5, 1); err == nil {
		t.Fatal("want error")
	}
}

func TestSend(t *testing.T) {
	var body map[string]any
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != SendPath {
			http.Error(w, "bad", 404)
			return
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &body)
		w.WriteHeader(201)
		w.Write([]byte(`{"timestamp":"1"}`))
	}, "")
	if err := c.Send(context.Background(), []string{"+31600000001", "group.QUJDREVGR0g="}, "hi there"); err != nil {
		t.Fatal(err)
	}
	if body["message"] != "hi there" || body["number"] != "+31612345678" || len(body["recipients"].([]any)) != 2 {
		t.Fatalf("%v", body)
	}
	c = newTest(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "echo: hi secret text", 400) }, "")
	err := c.Send(context.Background(), []string{"+31600000001"}, "hi secret text")
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("%v", err)
	}
}

func TestUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // closed listener: connection refused, no blackhole
	c, _ := New(url, "+31612345678", "")
	if _, err := c.Status(context.Background()); err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("%v", err)
	}
}

func TestSendValidation(t *testing.T) {
	c, _ := New("http://127.0.0.1:1", "+31612345678", "")
	ctx := context.Background()
	long := strings.Repeat("a", MaxSendText+1)
	many := []string{}
	for i := 0; i < MaxRecipients+1; i++ {
		many = append(many, "+316000000"+string(rune('0'+i/10))+string(rune('0'+i%10)))
	}
	for name, tc := range map[string]struct {
		r []string
		t string
	}{
		"none":       {nil, "x"},
		"nonE164":    {[]string{"0612345678"}, "x"},
		"badGroup":   {[]string{"group.!!"}, "x"},
		"empty text": {[]string{"+31600000001"}, "  "},
		"long":       {[]string{"+31600000001"}, long},
		"too many":   {many, "x"},
	} {
		if err := c.Send(ctx, tc.r, tc.t); err == nil || !strings.Contains(err.Error(), "invalid") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A sender who hides their number is known only by their ACI (a UUID); the bridge accepts it.
	if !ValidRecipient("8a1c3f2e-1b2c-4d5e-8f90-0123456789ab") || ValidRecipient("8a1c3f2e-1b2c-4d5e-8f90") ||
		ValidRecipient("8A1C3F2E-1B2C-4D5E-8F90-0123456789AB-x") {
		t.Fatal("ValidRecipient uuid")
	}
	if !ValidRecipient("+31600000001") || ValidRecipient("31600000001") {
		t.Fatal("ValidRecipient")
	}
	if !ValidNumber("+31612345678") || ValidNumber("abc") {
		t.Fatal("ValidNumber")
	}
}

// A redirect is an error: the message body and the bearer token must never be re-sent elsewhere.
func TestClientDoesNotFollowRedirects(t *testing.T) {
	var collected int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { collected++ }))
	t.Cleanup(other.Close)
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/collect", http.StatusTemporaryRedirect)
	}, "tok")
	if err := c.Send(context.Background(), []string{"+31600000001"}, "hi"); err == nil {
		t.Fatal("a redirect must fail")
	}
	if _, err := c.Status(context.Background()); err == nil {
		t.Fatal("a redirect must fail")
	}
	if collected != 0 {
		t.Fatalf("the request was re-sent to the redirect target %d times", collected)
	}
}

func TestLinked(t *testing.T) {
	accounts := `["+31612345678","+31699999999"]`
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != AccountsPath {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, accounts)
	}, "")
	if ok, err := c.Linked(context.Background()); err != nil || !ok {
		t.Fatalf("linked: %v %v", ok, err)
	}
	// signal-cli-rest-api 0.102 answers with objects, not bare numbers.
	accounts = `[{"number":"+31612345678","aci":"002de937-5b1e-4318-8308-3f06b91ff176"}]`
	if ok, err := c.Linked(context.Background()); err != nil || !ok {
		t.Fatalf("linked (object form): %v %v", ok, err)
	}
	accounts = `[{"number":"+31699999999","aci":"x"}]`
	if ok, err := c.Linked(context.Background()); err != nil || ok {
		t.Fatalf("other number linked, not ours: %v %v", ok, err)
	}
	accounts = `[]`
	if ok, err := c.Linked(context.Background()); err != nil || ok {
		t.Fatalf("not linked: %v %v", ok, err)
	}
	accounts = `{`
	if _, err := c.Linked(context.Background()); err == nil {
		t.Fatal("bad JSON must fail")
	}
}

func TestReceivedGroupIsAReplyAddress(t *testing.T) {
	internal := "Zm9vYmFyYmF6cXV4Zm9vYmFyYmF6cXV4Zm9vYmFyYmE=" // 44-char base64, as signal-cli reports it
	var sent map[string]any
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&sent)
			w.WriteHeader(http.StatusCreated)
			return
		}
		w.Write([]byte(`[{"envelope":{"sourceNumber":"+31600000002","dataMessage":{"message":"hi","groupInfo":{"groupId":"` + internal + `"}}}}]`))
	}, "")
	msgs, err := c.Receive(context.Background(), 1, 1)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("%v %+v", err, msgs)
	}
	want := "group." + base64.StdEncoding.EncodeToString([]byte(internal))
	if msgs[0].Group != want {
		t.Fatalf("group %q, want %q", msgs[0].Group, want)
	}
	if err := c.Send(context.Background(), []string{msgs[0].Group}, "ok"); err != nil {
		t.Fatal(err)
	}
	if rs, _ := sent["recipients"].([]any); len(rs) != 1 || rs[0] != want {
		t.Fatalf("sent %v", sent)
	}
}

// signal-cli reports an edit as editMessage.dataMessage; the corrected text must reach the agent
// (receive consumes it at the bridge), marked as an edit of the original message.
func TestReceiveEditedMessage(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"envelope":{"sourceNumber":"+31600000001","timestamp":2,"editMessage":{"targetSentTimestamp":1,"dataMessage":{"message":"corrected: meet at 15:00","groupInfo":{"groupId":"abc="}}}}}]`))
	}, "")
	msgs, err := c.Receive(context.Background(), 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Text != "corrected: meet at 15:00" || msgs[0].EditOf != 1 || msgs[0].Timestamp != 2 || msgs[0].Group != "group.YWJjPQ==" {
		t.Fatalf("%+v", msgs)
	}
}

// GET /v1/receive consumes messages at the bridge, so a full batch of long messages must fit the
// read limit, and one envelope that does not decode must not drop the others.
func TestReceiveKeepsAFullBatch(t *testing.T) {
	emoji := strings.Repeat("😀", MaxReceiveText)
	var envs []map[string]any
	for i := 0; i < maxReceiveMsgs; i++ {
		envs = append(envs, map[string]any{"envelope": map[string]any{"sourceNumber": "+31600000001",
			"dataMessage": map[string]any{"message": emoji, "quote": map[string]any{"text": emoji}}}})
	}
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(envs)
	}, "")
	msgs, err := c.Receive(context.Background(), maxReceiveMsgs, 1)
	if err != nil || len(msgs) != maxReceiveMsgs {
		t.Fatalf("full batch lost: %d %v", len(msgs), err)
	}
	c = newTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"envelope":{"sourceNumber":"+31600000001","dataMessage":{"message":"a"}}},{"envelope":{"timestamp":"bad"}},{"envelope":{"sourceNumber":"+31600000002","dataMessage":{"message":"b"}}}]`))
	}, "")
	msgs, err = c.Receive(context.Background(), 5, 1)
	if err != nil || len(msgs) != 2 || msgs[1].Text != "b" {
		t.Fatalf("one bad envelope dropped the batch: %+v %v", msgs, err)
	}
}
