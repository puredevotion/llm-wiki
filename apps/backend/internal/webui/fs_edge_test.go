package webui

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io/fs"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

// noSeekFS hides io.Seeker from opened files and can fail reads, like a minimal fs.FS would.
type noSeekFS struct {
	fstest.MapFS
	failRead string
}

type noSeekFile struct {
	f    fs.File
	fail bool
}

func (n noSeekFile) Stat() (fs.FileInfo, error) { return n.f.Stat() }
func (n noSeekFile) Close() error               { return n.f.Close() }
func (n noSeekFile) Read(p []byte) (int, error) {
	if n.fail {
		return 0, errors.New("boom")
	}
	return n.f.Read(p)
}

func (n noSeekFS) Open(name string) (fs.File, error) {
	f, err := n.MapFS.Open(name)
	if err != nil {
		return nil, err
	}
	return noSeekFile{f: f, fail: name == n.failRead}, nil
}

func TestInlineScriptsAreAllowedByHash(t *testing.T) {
	inline := "\n      try { document.documentElement.dataset.theme = 'dark' } catch (e) {}\n    "
	fsys := bundle()
	fsys["index.html"] = &fstest.MapFile{Data: []byte(`<!doctype html><html><head><SCRIPT>` + inline + `</SCRIPT>` +
		`<script type="module" crossorigin src="/assets/index-abc123.js"></script></head><body></body></html>`)}
	sum := sha256.Sum256([]byte(inline))
	want := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"

	h := New(fsys, fallback)
	csp := do(h, http.MethodGet, "/").Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self' "+want+";") {
		t.Fatalf("csp %q does not allow the inline script by hash %s", csp, want)
	}
	if strings.Count(csp, "'sha256-") != 1 {
		t.Fatalf("external scripts must not be hashed: %q", csp)
	}
	if strings.Contains(csp, "'unsafe-inline'; img") == false || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("unexpected csp %q", csp)
	}
	// Every response of the handler carries the same policy.
	if got := do(h, http.MethodGet, "/assets/index-abc123.js").Header().Get("Content-Security-Policy"); got != csp {
		t.Fatalf("asset csp %q", got)
	}
}

func TestNonSeekableFilesAreServed(t *testing.T) {
	h := New(noSeekFS{MapFS: bundle()}, fallback)
	rec := do(h, http.MethodGet, "/sw.js")
	if rec.Code != http.StatusOK || rec.Body.String() != "self.addEventListener('install',()=>{})" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
}

func TestUnreadableFileIsNotServed(t *testing.T) {
	h := New(noSeekFS{MapFS: bundle(), failRead: "favicon.svg"}, fallback)
	rec := do(h, http.MethodGet, "/favicon.svg")
	// Unreadable: falls through to the shell, never a partial or broken file.
	if rec.Code != http.StatusOK || rec.Body.String() != indexBody {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("ETag") == "" {
		t.Fatal("index should carry its ETag")
	}
}

func TestUnknownExtensionContentType(t *testing.T) {
	fsys := bundle()
	fsys["robots.txt"] = &fstest.MapFile{Data: []byte("User-agent: *")}
	fsys["blob.unknownext"] = &fstest.MapFile{Data: []byte{0, 1, 2}}
	fsys["doc.pdf"] = &fstest.MapFile{Data: []byte("%PDF")}
	fsys["dir/inner.txt"] = &fstest.MapFile{Data: []byte("x")}
	h := New(fsys, fallback)
	if got := do(h, http.MethodGet, "/robots.txt").Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("txt: %q", got)
	}
	if got := do(h, http.MethodGet, "/blob.unknownext").Header().Get("Content-Type"); got != "application/octet-stream" {
		t.Errorf("unknown: %q", got)
	}
	if got := do(h, http.MethodGet, "/doc.pdf").Header().Get("Content-Type"); got != "application/pdf" {
		t.Errorf("pdf (mime table): %q", got)
	}
	// A directory is never listed; it loads the shell.
	if rec := do(h, http.MethodGet, "/dir"); rec.Body.String() != indexBody {
		t.Errorf("dir: %q", rec.Body.String())
	}
}
