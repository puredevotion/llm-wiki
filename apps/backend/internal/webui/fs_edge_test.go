package webui

import (
	"errors"
	"io/fs"
	"net/http"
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
