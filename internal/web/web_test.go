package web

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestServeEmbeddedFile(t *testing.T) {
	fs := fstest.MapFS{
		"index.html": {Data: []byte("hello")},
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	ServeEmbeddedWeb(w, req, fs)
	if w.Code != http.StatusOK {
		t.Errorf("Expected 200, got %d", w.Code)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Expected no-store for index.html, got %q", cc)
	}
}

func TestEmbeddedHandlerCachingAndGzip(t *testing.T) {
	jsPayload := strings.Repeat("console.log('msp-asset');\n", 64)
	fsys := fstest.MapFS{
		"index.html":            {Data: []byte("<!doctype html><title>MSP</title>")},
		"assets/index-abc12.js": {Data: []byte(jsPayload)},
		"sw.js":                 {Data: []byte("self.addEventListener('fetch', () => {});")},
	}
	h := NewEmbeddedHandler(fsys)

	// 1. Hashed asset returns immutable cache, ETag, and gzipped body.
	req := httptest.NewRequest(http.MethodGet, "/assets/index-abc12.js", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("unexpected Cache-Control: %q", got)
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected non-empty ETag")
	}
	if got := w.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("expected gzip Content-Encoding, got %q", got)
	}
	if got := w.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
		t.Fatalf("expected Vary: Accept-Encoding, got %q", got)
	}
	gr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer func() { _ = gr.Close() }()
	plain, err := io.ReadAll(gr)
	if err != nil {
		t.Fatalf("read gzip body: %v", err)
	}
	if string(plain) != jsPayload {
		t.Fatal("gunzipped payload mismatch")
	}

	// 2. If-None-Match returns 304 with empty body.
	req304 := httptest.NewRequest(http.MethodGet, "/assets/index-abc12.js", nil)
	req304.Header.Set("If-None-Match", etag)
	w304 := httptest.NewRecorder()
	h.ServeHTTP(w304, req304)
	if w304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 for matching ETag, got %d", w304.Code)
	}
	if w304.Body.Len() != 0 {
		t.Fatalf("expected empty body for 304, got %d bytes", w304.Body.Len())
	}

	// 3. /sw.js uses no-cache and supports 304 via ETag.
	reqSW := httptest.NewRequest(http.MethodGet, "/sw.js", nil)
	wSW := httptest.NewRecorder()
	h.ServeHTTP(wSW, reqSW)
	if wSW.Code != http.StatusOK || wSW.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("unexpected /sw.js response: code=%d cc=%q", wSW.Code, wSW.Header().Get("Cache-Control"))
	}
	swETag := wSW.Header().Get("ETag")
	reqSW304 := httptest.NewRequest(http.MethodGet, "/sw.js", nil)
	reqSW304.Header.Set("If-None-Match", swETag)
	wSW304 := httptest.NewRecorder()
	h.ServeHTTP(wSW304, reqSW304)
	if wSW304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 for /sw.js, got %d", wSW304.Code)
	}

	// 4. index.html stays no-store even when If-None-Match matches.
	reqIdx := httptest.NewRequest(http.MethodGet, "/", nil)
	wIdx := httptest.NewRecorder()
	h.ServeHTTP(wIdx, reqIdx)
	if wIdx.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected no-store for /, got %q", wIdx.Header().Get("Cache-Control"))
	}
	reqIdx2 := httptest.NewRequest(http.MethodGet, "/", nil)
	reqIdx2.Header.Set("If-None-Match", wIdx.Header().Get("ETag"))
	wIdx2 := httptest.NewRecorder()
	h.ServeHTTP(wIdx2, reqIdx2)
	if wIdx2.Code != http.StatusOK {
		t.Fatalf("expected 200 (not 304) for no-store index.html, got %d", wIdx2.Code)
	}

	// 5. HEAD returns headers with empty body.
	reqHead := httptest.NewRequest(http.MethodHead, "/assets/index-abc12.js", nil)
	wHead := httptest.NewRecorder()
	h.ServeHTTP(wHead, reqHead)
	if wHead.Code != http.StatusOK {
		t.Fatalf("expected 200 for HEAD, got %d", wHead.Code)
	}
	if wHead.Body.Len() != 0 {
		t.Fatalf("expected empty body for HEAD, got %d bytes", wHead.Body.Len())
	}
}
