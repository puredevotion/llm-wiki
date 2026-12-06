package rest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"llm-wiki/apps/backend/internal/webui"
)

const spaIndex = `<!doctype html><html><head><title>kb web</title></head><body><div id="root"></div></body></html>`

func spaBundle() fstest.MapFS {
	return fstest.MapFS{
		"index.html":          {Data: []byte(spaIndex)},
		"sw.js":               {Data: []byte("// sw")},
		"assets/app-1a2b3.js": {Data: []byte("console.log(1)")},
	}
}

func serveReq(h http.Handler, method, target, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestWebUIServedFromCatchAll(t *testing.T) {
	server, _, _, _ := setupServer()
	h := server.WithWebUI(spaBundle()).Handler()

	t.Run("root serves the SPA shell with security headers", func(t *testing.T) {
		rec := serveReq(h, http.MethodGet, "/", "")
		assertStatus(t, rec, http.StatusOK)
		if rec.Body.String() != spaIndex {
			t.Fatalf("body %q", rec.Body.String())
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != webui.ContentSecurityPolicy {
			t.Fatalf("csp %q", got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("cache %q", got)
		}
	})

	t.Run("head on root", func(t *testing.T) {
		rec := serveReq(h, http.MethodHead, "/", "")
		assertStatus(t, rec, http.StatusOK)
		if rec.Body.Len() != 0 {
			t.Fatal("HEAD returned a body")
		}
	})

	t.Run("hashed asset is immutable", func(t *testing.T) {
		rec := serveReq(h, http.MethodGet, "/assets/app-1a2b3.js", "")
		assertStatus(t, rec, http.StatusOK)
		if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Fatalf("cache %q", got)
		}
	})

	t.Run("unknown non-API path loads the shell", func(t *testing.T) {
		rec := serveReq(h, http.MethodGet, "/tasks/board", "")
		assertStatus(t, rec, http.StatusOK)
		if rec.Body.String() != spaIndex {
			t.Fatalf("body %q", rec.Body.String())
		}
	})

	t.Run("unknown API path is a 404, not html", func(t *testing.T) {
		for _, p := range []string{"/api/v1/nope", "/api/v2/x", "/api", "/mcp/x", "/oauth/token", "/.well-known/x"} {
			rec := serveReq(h, http.MethodGet, p, testToken)
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s: status %d", p, rec.Code)
			}
			if strings.Contains(rec.Body.String(), "<html") {
				t.Errorf("%s: returned html", p)
			}
		}
	})

	t.Run("guarded API routes keep their guard", func(t *testing.T) {
		assertStatus(t, serveReq(h, http.MethodGet, "/api/v1/graph", ""), http.StatusUnauthorized)
		assertStatus(t, serveReq(h, http.MethodGet, "/api/v1/search?q=x", "wrong"), http.StatusUnauthorized)
	})

	t.Run("healthz unchanged", func(t *testing.T) {
		rec := serveReq(h, http.MethodGet, "/healthz", "")
		assertStatus(t, rec, http.StatusOK)
		assertJSONContentType(t, rec)
	})

	t.Run("non-GET on UI paths is 405", func(t *testing.T) {
		assertStatus(t, serveReq(h, http.MethodPost, "/", ""), http.StatusMethodNotAllowed)
		assertStatus(t, serveReq(h, http.MethodDelete, "/tasks", ""), http.StatusMethodNotAllowed)
	})
}

func TestWebUIKeepsAPIMethodSemantics(t *testing.T) {
	env := newTaskEnv(t)
	// The API keeps exactly the answers it gave before the web UI catch-all existed: the
	// "/api//" route turns unmatched API requests (including a wrong method on a
	// method-patterned route) into a plain-text 404, never index.html.
	for _, c := range [][2]string{
		{http.MethodDelete, "/api/v1/tasks"},
		{http.MethodPut, "/api/v1/projects/p1"},
		{http.MethodGet, "/api/v1/tasks/x/y/z"},
	} {
		rec := env.do(t, c[0], c[1], "", http.StatusNotFound)
		if strings.Contains(rec.Body.String(), "<html") {
			t.Fatalf("%s %s returned html", c[0], c[1])
		}
	}
	env.do(t, http.MethodGet, "/api/v1/tasks", "", http.StatusOK)
}

func TestWebUIDefaultsToEmbeddedBundle(t *testing.T) {
	server, _, _, _ := setupServer()
	h := server.Handler()
	// Whatever is embedded (placeholder or real build), / answers and the API stays separate.
	assertStatus(t, serveReq(h, http.MethodGet, "/", ""), http.StatusOK)
	assertStatus(t, serveReq(h, http.MethodGet, "/api/v1/nope", testToken), http.StatusNotFound)
}
