package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"msp/internal/media"
	"msp/internal/server"
)

// newTestHandlerWithProcessor returns a Handler with a real (ffmpeg-less)
// MediaProcessor injected, so session-lookup paths can be exercised.
func newTestHandlerWithProcessor(t *testing.T) *Handler {
	t.Helper()
	s := server.New(filepath.Join(t.TempDir(), "config.json"), nil)
	mp := media.NewMediaProcessor(nil, nil)
	h := New(Deps{Config: s, Media: s, Session: s, Logger: s, Progress: nil, Prefs: nil, Favorites: nil, Processor: mp})
	t.Cleanup(func() { s.WaitForBackgroundMediaOps() })
	return h
}

func TestHandleHLSMethodNotAllowed(t *testing.T) {
	h, _ := setupTestHandler(t)

	req := httptest.NewRequest(http.MethodPost, "/api/hls/abc/index.m3u8", nil)
	w := httptest.NewRecorder()

	h.HandleHLS(w, req)

	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", w.Code)
	}
}

func TestHandleHLSBadPath(t *testing.T) {
	h, _ := setupTestHandler(t)

	for _, path := range []string{
		"/api/hls/",
		"/api/hls/onlysid",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		h.HandleHLS(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("path %q: expected 400, got %d", path, w.Code)
		}
	}
}

func TestHandleHLSProcessorUnavailable(t *testing.T) {
	h, _ := setupTestHandler(t)

	// processor 为 nil → 503（生产环境始终注入，测试覆盖降级分支）
	req := httptest.NewRequest(http.MethodGet, "/api/hls/someid/seg_00000.ts", nil)
	w := httptest.NewRecorder()

	h.HandleHLS(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", w.Code)
	}
}

func TestHandleHLSUnknownSession(t *testing.T) {
	h := newTestHandlerWithProcessor(t)

	req := httptest.NewRequest(http.MethodGet, "/api/hls/doesnotexist/index.m3u8", nil)
	w := httptest.NewRecorder()

	h.HandleHLS(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404 for unknown session, got %d", w.Code)
	}
}

func TestHandleHLSStopEndpoints(t *testing.T) {
	h := newTestHandlerWithProcessor(t)

	for _, tc := range []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodDelete, "/api/hls/doesnotexist", http.StatusNoContent},
		{http.MethodPost, "/api/hls/doesnotexist/stop", http.StatusNoContent},
		{http.MethodDelete, "/api/hls/doesnotexist/index.m3u8", http.StatusBadRequest},
		{http.MethodDelete, "/api/hls/", http.StatusBadRequest},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		h.HandleHLS(w, req)
		if w.Code != tc.want {
			t.Errorf("%s %s: expected %d, got %d", tc.method, tc.path, tc.want, w.Code)
		}
	}
}

func TestWaitForFile(t *testing.T) {
	dir := t.TempDir()

	// Existing file returns immediately.
	existing := filepath.Join(dir, "index.m3u8")
	if err := os.WriteFile(existing, []byte("#EXTM3U"), 0600); err != nil {
		t.Fatal(err)
	}
	if !waitForFile(context.Background(), existing, time.Second) {
		t.Fatal("expected existing file to return true")
	}

	// File appearing shortly after polling starts returns true promptly.
	delayed := filepath.Join(dir, "delayed.m3u8")
	go func() {
		time.Sleep(60 * time.Millisecond)
		_ = os.WriteFile(delayed, []byte("#EXTM3U"), 0600)
	}()
	start := time.Now()
	if !waitForFile(context.Background(), delayed, 2*time.Second) {
		t.Fatal("expected delayed file to return true")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("expected fast detection, took %v", elapsed)
	}

	// Canceled context returns false promptly.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	start = time.Now()
	if waitForFile(ctx, filepath.Join(dir, "missing.m3u8"), 5*time.Second) {
		t.Fatal("expected canceled waitForFile to return false")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("expected prompt cancel, took %v", elapsed)
	}
}
