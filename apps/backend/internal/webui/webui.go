// Package webui serves the built web UI (apps/kb-web) from the backend binary.
//
// The bundle is embedded from ./dist, which is filled by scripts/build-web-embed.sh (or the
// Docker web stage) before `go build`. Only a placeholder (.gitkeep) is committed, so the
// package builds and tests without Node; in that case the root path falls back to the
// caller's landing page. See docs/architecture/web-static-serving.md (Option A).
package webui

import (
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

//go:embed all:dist
var embedded embed.FS

// ContentSecurityPolicy is the policy for a bundle without inline scripts. Tamagui injects
// style tags at runtime, hence 'unsafe-inline' for styles only; scripts stay 'self', and
// inline scripts in index.html are allowed by their sha256 hash (see cspFor).
const ContentSecurityPolicy = cspScripts + cspRest

const (
	cspScripts = "default-src 'self'; script-src 'self'"
	cspRest    = "; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; worker-src 'self'; manifest-src 'self'; base-uri 'self'; form-action 'self'; object-src 'none'; frame-ancestors 'none'"
)

var (
	inlineScript = regexp.MustCompile(`(?is)<script(\s[^>]*)?>(.*?)</script\s*>`)
	srcAttr      = regexp.MustCompile(`(?i)\ssrc\s*=`)
)

// cspFor allows exactly the inline scripts of index (the theme pre-paint snippet) by hash,
// so the policy never needs 'unsafe-inline' for scripts.
func cspFor(index []byte) string {
	var b strings.Builder
	b.WriteString(cspScripts)
	for _, m := range inlineScript.FindAllSubmatch(index, -1) {
		if srcAttr.Match(m[1]) {
			continue
		}
		sum := sha256.Sum256(m[2])
		b.WriteString(" 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'")
	}
	b.WriteString(cspRest)
	return b.String()
}

const (
	indexName      = "index.html"
	cacheNoCache   = "no-cache"
	cacheImmutable = "public, max-age=31536000, immutable"
)

// reservedPrefixes belong to the backend mux and its guards; the web UI never answers them,
// so an unknown API path stays a plain 404 instead of becoming index.html.
var reservedPrefixes = []string{"/api", "/mcp", "/oauth", "/.well-known", "/healthz"}

// contentTypes pins the types that matter for the bundle so they do not depend on the
// host's mime tables (distroless has none).
var contentTypes = map[string]string{
	".html":        "text/html; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".mjs":         "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".json":        "application/json",
	".map":         "application/json",
	".webmanifest": "application/manifest+json",
	".svg":         "image/svg+xml",
	".png":         "image/png",
	".ico":         "image/x-icon",
	".webp":        "image/webp",
	".woff2":       "font/woff2",
	".txt":         "text/plain; charset=utf-8",
}

// Embedded returns the bundle compiled into the binary (possibly only the placeholder).
func Embedded() fs.FS {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil { // unreachable: "dist" is a valid, embedded directory
		panic(err)
	}
	return sub
}

// HasIndex reports whether fsys contains a built bundle (an index.html at its root).
func HasIndex(fsys fs.FS) bool {
	info, err := fs.Stat(fsys, indexName)
	return err == nil && !info.IsDir()
}

type handler struct {
	fsys     fs.FS
	fallback http.Handler
	hasIndex bool
	etags    map[string]string
	csp      string
}

// New serves fsys as the web UI. fallback answers "/" when fsys holds no index.html.
func New(fsys fs.FS, fallback http.Handler) http.Handler {
	h := &handler{fsys: fsys, fallback: fallback, hasIndex: HasIndex(fsys), etags: computeETags(fsys), csp: ContentSecurityPolicy}
	if index, err := fs.ReadFile(fsys, indexName); err == nil {
		h.csp = cspFor(index)
	}
	return h
}

// computeETags hashes every file once at startup: embedded files carry no modification time,
// so a strong ETag is the only validator that makes "no-cache" revalidation cheap.
func computeETags(fsys fs.FS) map[string]string {
	etags := map[string]string{}
	_ = fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		f, err := fsys.Open(name)
		if err != nil {
			return nil
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return nil
		}
		etags[name] = `"` + hex.EncodeToString(h.Sum(nil)[:16]) + `"`
		return nil
	})
	return etags
}

// IsReserved reports whether p belongs to the backend (API, MCP, OAuth, well-known,
// health) rather than the web UI. The match is per path segment: /apix is not reserved.
func IsReserved(p string) bool {
	for _, prefix := range reservedPrefixes {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}

func hasDotSegment(name string) bool {
	for _, seg := range strings.Split(name, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	cleaned := path.Clean("/" + r.URL.Path)
	if IsReserved(r.URL.Path) || IsReserved(cleaned) {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	hdr := w.Header()
	hdr.Set("Content-Security-Policy", h.csp)
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("Referrer-Policy", "no-referrer")
	hdr.Set("X-Frame-Options", "DENY")

	name := strings.TrimPrefix(cleaned, "/")
	if name == "" {
		name = indexName
	}

	if !h.hasIndex {
		if name == indexName {
			h.fallback.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
		return
	}

	if hasDotSegment(name) || !fs.ValidPath(name) {
		http.NotFound(w, r)
		return
	}
	if h.serveFile(w, r, name) {
		return
	}
	// Hashed assets never fall back: index.html under an immutable JS URL would poison caches.
	if strings.HasPrefix(name, "assets/") {
		http.NotFound(w, r)
		return
	}
	// The UI uses a hash router, so any other path just loads the shell.
	if !h.serveFile(w, r, indexName) {
		http.NotFound(w, r)
	}
}

// serveFile writes name from the bundle and reports whether it existed as a regular file.
func (h *handler) serveFile(w http.ResponseWriter, r *http.Request, name string) bool {
	f, err := h.fsys.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return false
	}
	content, ok := f.(io.ReadSeeker)
	if !ok {
		data, err := io.ReadAll(f)
		if err != nil {
			return false
		}
		content = strings.NewReader(string(data))
	}

	hdr := w.Header()
	ext := path.Ext(name)
	ctype, known := contentTypes[ext]
	if !known {
		ctype = mime.TypeByExtension(ext)
	}
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	hdr.Set("Content-Type", ctype)
	if strings.HasPrefix(name, "assets/") {
		hdr.Set("Cache-Control", cacheImmutable)
	} else {
		hdr.Set("Cache-Control", cacheNoCache)
	}
	if etag, ok := h.etags[name]; ok {
		hdr.Set("ETag", etag)
	}
	http.ServeContent(w, r, name, time.Time{}, content)
	return true
}
