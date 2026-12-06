package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

const indexBody = `<!doctype html><html><head><title>kb</title></head><body><div id="root"></div></body></html>`

func bundle() fstest.MapFS {
	return fstest.MapFS{
		"index.html":              {Data: []byte(indexBody)},
		"sw.js":                   {Data: []byte("self.addEventListener('install',()=>{})")},
		"manifest.webmanifest":    {Data: []byte(`{"name":"kb"}`)},
		"assets/index-abc123.js":  {Data: []byte("console.log(1)")},
		"assets/index-abc123.css": {Data: []byte("body{}")},
		"icons/icon-192.png":      {Data: []byte("\x89PNG\r\n\x1a\n")},
		"favicon.svg":             {Data: []byte("<svg/>")},
		".gitkeep":                {Data: []byte("")},
	}
}

var fallback = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte("LANDING"))
})

func do(h http.Handler, method, target string, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestReservedPathsAreNeverServed(t *testing.T) {
	h := New(bundle(), fallback)
	for _, p := range []string{
		"/api", "/api/", "/api/v1/nope", "/api/v1/tasks/x/y", "/mcp", "/mcp/x",
		"/oauth", "/oauth/authorize", "/.well-known", "/.well-known/oauth-protected-resource",
		"/healthz", "/healthz/x",
	} {
		rec := do(h, http.MethodGet, p)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", p, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "<html") || strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			t.Errorf("%s: reserved path returned html (%q)", p, rec.Header().Get("Content-Type"))
		}
	}
}

func TestReservedPrefixMatchIsSegmentAware(t *testing.T) {
	h := New(bundle(), fallback)
	// "/apix" and "/mcpanel" are ordinary SPA paths, not API paths.
	for _, p := range []string{"/apix", "/mcpanel", "/healthzone"} {
		rec := do(h, http.MethodGet, p)
		if rec.Code != http.StatusOK || rec.Body.String() != indexBody {
			t.Errorf("%s: got %d %q, want index fallback", p, rec.Code, rec.Body.String())
		}
	}
}

func TestServesFilesWithContentTypeAndCache(t *testing.T) {
	h := New(bundle(), fallback)
	cases := []struct {
		path, ctype, cache, body string
	}{
		{"/", "text/html; charset=utf-8", "no-cache", indexBody},
		{"/index.html", "text/html; charset=utf-8", "no-cache", indexBody},
		{"/sw.js", "text/javascript; charset=utf-8", "no-cache", "self.addEventListener('install',()=>{})"},
		{"/manifest.webmanifest", "application/manifest+json", "no-cache", `{"name":"kb"}`},
		{"/assets/index-abc123.js", "text/javascript; charset=utf-8", "public, max-age=31536000, immutable", "console.log(1)"},
		{"/assets/index-abc123.css", "text/css; charset=utf-8", "public, max-age=31536000, immutable", "body{}"},
		{"/icons/icon-192.png", "image/png", "no-cache", "\x89PNG\r\n\x1a\n"},
		{"/favicon.svg", "image/svg+xml", "no-cache", "<svg/>"},
	}
	for _, c := range cases {
		rec := do(h, http.MethodGet, c.path)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status %d", c.path, rec.Code)
			continue
		}
		if got := rec.Header().Get("Content-Type"); got != c.ctype {
			t.Errorf("%s: content-type %q, want %q", c.path, got, c.ctype)
		}
		if got := rec.Header().Get("Cache-Control"); got != c.cache {
			t.Errorf("%s: cache-control %q, want %q", c.path, got, c.cache)
		}
		if rec.Body.String() != c.body {
			t.Errorf("%s: body %q", c.path, rec.Body.String())
		}
		if rec.Header().Get("ETag") == "" {
			t.Errorf("%s: missing ETag", c.path)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := New(bundle(), fallback)
	for _, p := range []string{"/", "/assets/index-abc123.js", "/deep/link"} {
		rec := do(h, http.MethodGet, p)
		if got := rec.Header().Get("Content-Security-Policy"); got != ContentSecurityPolicy {
			t.Errorf("%s: CSP %q", p, got)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: nosniff %q", p, got)
		}
		if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s: referrer %q", p, got)
		}
	}
	for _, want := range []string{"default-src 'self'", "style-src 'self' 'unsafe-inline'", "img-src 'self' data:", "connect-src 'self'", "worker-src 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(ContentSecurityPolicy, want) {
			t.Errorf("CSP missing %q", want)
		}
	}
	if strings.Contains(ContentSecurityPolicy, "script-src 'unsafe") {
		t.Error("CSP must not relax script-src")
	}
}

func TestUnknownPathsFallBackToIndex(t *testing.T) {
	h := New(bundle(), fallback)
	for _, p := range []string{"/tasks", "/some/deep/link", "/nope.txt"} {
		rec := do(h, http.MethodGet, p)
		if rec.Code != http.StatusOK || rec.Body.String() != indexBody {
			t.Errorf("%s: got %d %q", p, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Errorf("%s: cache %q", p, got)
		}
	}
}

func TestMissingAssetIs404NotIndex(t *testing.T) {
	h := New(bundle(), fallback)
	rec := do(h, http.MethodGet, "/assets/gone-123.js")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", rec.Code)
	}
	if rec.Header().Get("Cache-Control") == "public, max-age=31536000, immutable" {
		t.Fatal("a 404 must not be cached as immutable")
	}
}

func TestDotfilesAreHidden(t *testing.T) {
	h := New(bundle(), fallback)
	rec := do(h, http.MethodGet, "/.gitkeep")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", rec.Code)
	}
}

func TestHeadIsSupported(t *testing.T) {
	h := New(bundle(), fallback)
	rec := do(h, http.MethodHead, "/assets/index-abc123.js")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("HEAD returned a body %q", rec.Body.String())
	}
	if rec.Header().Get("Content-Length") != "14" {
		t.Fatalf("content-length %q", rec.Header().Get("Content-Length"))
	}
}

func TestOtherMethodsRejected(t *testing.T) {
	h := New(bundle(), fallback)
	rec := do(h, http.MethodPost, "/")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d", rec.Code)
	}
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("allow %q", got)
	}
	// Reserved paths stay 404 regardless of method.
	if rec := do(h, http.MethodPost, "/api/v1/nope"); rec.Code != http.StatusNotFound {
		t.Fatalf("POST reserved: status %d", rec.Code)
	}
}

func TestConditionalGetUsesETag(t *testing.T) {
	h := New(bundle(), fallback)
	first := do(h, http.MethodGet, "/sw.js")
	etag := first.Header().Get("ETag")
	rec := do(h, http.MethodGet, "/sw.js", "If-None-Match", etag)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("status %d, want 304", rec.Code)
	}
}

func TestPathTraversalIsImpossible(t *testing.T) {
	h := New(bundle(), fallback)
	for _, p := range []string{
		"/../../etc/passwd", "/assets/../../../etc/passwd", "/%2e%2e/%2e%2e/etc/passwd",
		"/assets/..%2f..%2fetc%2fpasswd", "/..\\..\\etc\\passwd",
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.Path = p
		req.URL.RawPath = ""
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), "root:") {
			t.Fatalf("%s leaked a host file", p)
		}
		if rec.Code == http.StatusOK && rec.Body.String() != indexBody {
			t.Fatalf("%s: served unexpected content %q", p, rec.Body.String())
		}
	}
	// Traversal that cleans into a reserved prefix is still reserved.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.URL.Path = "/x/../api/v1/nope"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cleaned reserved path: status %d", rec.Code)
	}
}

func TestPlaceholderBuildUsesFallbackForRoot(t *testing.T) {
	h := New(fstest.MapFS{".gitkeep": {Data: nil}}, fallback)
	rec := do(h, http.MethodGet, "/")
	if rec.Code != http.StatusOK || rec.Body.String() != "LANDING" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("fallback misses security headers: %q", got)
	}
	if rec := do(h, http.MethodGet, "/nope"); rec.Code != http.StatusNotFound {
		t.Fatalf("placeholder unknown path: status %d, want 404", rec.Code)
	}
	if rec := do(h, http.MethodGet, "/api/v1/nope"); rec.Code != http.StatusNotFound {
		t.Fatalf("placeholder reserved: status %d", rec.Code)
	}
}

func TestHasIndex(t *testing.T) {
	if HasIndex(fstest.MapFS{}) {
		t.Fatal("empty fs reported an index")
	}
	if !HasIndex(bundle()) {
		t.Fatal("bundle reported no index")
	}
}

func TestEmbeddedBundleIsUsable(t *testing.T) {
	fsys := Embedded()
	h := New(fsys, fallback)
	if rec := do(h, http.MethodGet, "/"); rec.Code != http.StatusOK {
		t.Fatalf("embedded root: status %d", rec.Code)
	}
	if rec := do(h, http.MethodGet, "/api/v1/nope"); rec.Code != http.StatusNotFound {
		t.Fatalf("embedded reserved: status %d", rec.Code)
	}
}
