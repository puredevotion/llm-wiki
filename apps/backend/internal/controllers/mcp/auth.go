package mcp

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"
)

// tokenValid reports whether provided matches expected using a constant-time
// comparison. An empty expected token is never valid, so a misconfigured
// server fails closed.
func tokenValid(provided, expected string) bool {
	if expected == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

type authCtxKey struct{}

func withAuthenticated(ctx context.Context) context.Context {
	return context.WithValue(ctx, authCtxKey{}, true)
}

func authenticated(ctx context.Context) bool {
	v, _ := ctx.Value(authCtxKey{}).(bool)
	return v
}

// authorized accepts a bearer-authenticated request context or, for direct
// callers, a matching token argument.
func authorized(ctx context.Context, provided, expected string) bool {
	return authenticated(ctx) || tokenValid(provided, expected)
}

// requireBearer rejects requests without a valid "Authorization: Bearer"
// header, so MCP clients configure one header instead of passing a token
// argument to every tool call.
func requireBearer(expected string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || !tokenValid(token, expected) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="kbase"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(withAuthenticated(r.Context())))
	})
}
