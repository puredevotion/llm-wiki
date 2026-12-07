// kbase-google-auth runs the one-time Google consent for Gmail and Calendar.
//
//	kbase-google-auth -client ~/.google-oauth-client.json -out ~/.google-refresh-token
//
// It opens a loopback listener, prints the consent URL, and writes the refresh
// token to a 0600 file. The token is never printed.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"llm-wiki/apps/backend/internal/clients/google"
)

type clientFile struct {
	Installed struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	} `json:"installed"`
}

func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func challenge(verifier string) string {
	h := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

func main() {
	clientPath := flag.String("client", "", "OAuth client JSON downloaded from Google Cloud Console (Desktop app)")
	out := flag.String("out", "", "file that receives the refresh token (mode 0600)")
	flag.Parse()
	if *clientPath == "" || *out == "" {
		flag.Usage()
		os.Exit(2)
	}
	raw, err := os.ReadFile(*clientPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "read client file:", err)
		os.Exit(1)
	}
	var cf clientFile
	if err := json.Unmarshal(raw, &cf); err != nil || cf.Installed.ClientID == "" || cf.Installed.ClientSecret == "" {
		fmt.Fprintln(os.Stderr, "client file must be a Desktop app JSON with client_id and client_secret")
		os.Exit(1)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, "listen:", err)
		os.Exit(1)
	}
	redirect := fmt.Sprintf("http://%s/callback", ln.Addr())
	state, verifier := randomString(16), randomString(48)
	codeCh := make(chan string, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" || r.URL.Query().Get("state") != state || r.URL.Query().Get("code") == "" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		fmt.Fprintln(w, "Done. You can close this tab.")
		select {
		case codeCh <- r.URL.Query().Get("code"):
		default:
		}
	})}
	go srv.Serve(ln)
	defer srv.Close()

	fmt.Println("Open this URL in your browser and approve access:")
	fmt.Println(google.AuthURL(cf.Installed.ClientID, redirect, state, challenge(verifier)))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	select {
	case code := <-codeCh:
		rt, err := google.ExchangeCode(ctx, cf.Installed.ClientID, cf.Installed.ClientSecret, code, verifier, redirect)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := os.WriteFile(*out, []byte(rt), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "write token:", err)
			os.Exit(1)
		}
		fmt.Println("Refresh token written to", *out)
	case <-ctx.Done():
		fmt.Fprintln(os.Stderr, "timed out waiting for consent")
		os.Exit(1)
	}
}
