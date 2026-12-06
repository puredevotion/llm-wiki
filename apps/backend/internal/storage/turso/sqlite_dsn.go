package turso

import "strings"

// sqliteDSN adds production defaults to a local SQLite path (mattn/go-sqlite3
// parameters): WAL journaling, so readers do not block the writer, and a busy
// timeout, so concurrent writers wait instead of failing with "database is
// locked". Parameters already present in the DSN are kept.
func sqliteDSN(path string) string {
	params := []string{"_busy_timeout=5000", "_journal_mode=WAL"}
	out := path
	for _, p := range params {
		key, _, _ := strings.Cut(p, "=")
		if strings.Contains(path, key+"=") {
			continue
		}
		if strings.Contains(out, "?") {
			out += "&" + p
		} else {
			out += "?" + p
		}
	}
	return out
}
