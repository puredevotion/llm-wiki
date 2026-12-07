package secretbox

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

func key32() string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)) }

func TestFromBase64Validation(t *testing.T) {
	for name, in := range map[string]string{"empty": "", "not base64": "%%%", "short": base64.StdEncoding.EncodeToString([]byte("short"))} {
		if _, err := FromBase64(in); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	if _, err := FromBase64(key32()); err != nil {
		t.Fatal(err)
	}
}

func TestRoundTripAndRandomNonce(t *testing.T) {
	b, _ := FromBase64(key32())
	a1, err := b.Seal([]byte("app-password"))
	if err != nil {
		t.Fatal(err)
	}
	a2, _ := b.Seal([]byte("app-password"))
	if bytes.Equal(a1, a2) {
		t.Error("nonce must be random")
	}
	if bytes.Contains(a1, []byte("app-password")) {
		t.Error("ciphertext leaks plaintext")
	}
	got, err := b.Open(a1)
	if err != nil || string(got) != "app-password" {
		t.Fatalf("open = %q, %v", got, err)
	}
}

func TestOpenRejectsTamperingWrongKeyAndShortInput(t *testing.T) {
	b, _ := FromBase64(key32())
	ct, _ := b.Seal([]byte("x"))
	ct[len(ct)-1] ^= 1
	if _, err := b.Open(ct); err == nil {
		t.Error("tampered ciphertext accepted")
	}
	other, _ := FromBase64(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32)))
	good, _ := b.Seal([]byte("x"))
	if _, err := other.Open(good); err == nil || strings.Contains(err.Error(), "x") && false {
		t.Error("wrong key accepted")
	}
	if _, err := b.Open([]byte{1, 2}); err == nil {
		t.Error("short input accepted")
	}
}
