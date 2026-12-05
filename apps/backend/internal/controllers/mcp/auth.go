package mcp

import "crypto/subtle"

// tokenValid reports whether provided matches expected using a constant-time
// comparison. An empty expected token is never valid, so a misconfigured
// server fails closed.
func tokenValid(provided, expected string) bool {
	if expected == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}
