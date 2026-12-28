package handler

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"msp/internal/config"
	"msp/internal/server"
	"msp/internal/storage"
)

func TestIPFiltering(t *testing.T) {
	tests := []struct {
		name        string
		clientIP    string
		whitelist   []string
		blacklist   []string
		shouldAllow bool
	}{
		{
			name:        "Empty lists - allow all",
			clientIP:    "192.168.1.100",
			whitelist:   []string{},
			blacklist:   []string{},
			shouldAllow: true,
		},
		{
			name:        "Whitelist exact match",
			clientIP:    "192.168.1.100",
			whitelist:   []string{"192.168.1.100"},
			blacklist:   []string{},
			shouldAllow: true,
		},
		{
			name:        "Whitelist no match",
			clientIP:    "192.168.1.100",
			whitelist:   []string{"192.168.1.101"},
			blacklist:   []string{},
			shouldAllow: false,
		},
		{
			name:        "Whitelist CIDR /24 match",
			clientIP:    "192.168.1.100",
			whitelist:   []string{"192.168.1.0/24"},
			blacklist:   []string{},
			shouldAllow: true,
		},
		{
			name:        "Whitelist CIDR /24 no match",
			clientIP:    "192.168.2.100",
			whitelist:   []string{"192.168.1.0/24"},
			blacklist:   []string{},
			shouldAllow: false,
		},
		{
			name:        "Blacklist exact match",
			clientIP:    "192.168.1.100",
			whitelist:   []string{},
			blacklist:   []string{"192.168.1.100"},
			shouldAllow: false,
		},
		{
			name:        "Blacklist CIDR match",
			clientIP:    "192.168.1.100",
			whitelist:   []string{},
			blacklist:   []string{"192.168.1.0/24"},
			shouldAllow: false,
		},
		{
			name:        "Whitelist and blacklist - blacklist wins",
			clientIP:    "192.168.1.100",
			whitelist:   []string{"192.168.1.0/24"},
			blacklist:   []string{"192.168.1.100"},
			shouldAllow: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isIPAllowed(tt.clientIP, tt.whitelist, tt.blacklist)
			if result != tt.shouldAllow {
				t.Errorf("isIPAllowed() = %v, want %v", result, tt.shouldAllow)
			}
		})
	}
}

func TestMatchesCIDR(t *testing.T) {
	tests := []struct {
		name     string
		clientIP string
		cidr     string
		want     bool
	}{
		{
			name:     "/24 match",
			clientIP: "192.168.1.100",
			cidr:     "192.168.1.0/24",
			want:     true,
		},
		{
			name:     "/24 no match",
			clientIP: "192.168.2.100",
			cidr:     "192.168.1.0/24",
			want:     false,
		},
		{
			name:     "/16 match",
			clientIP: "192.168.100.50",
			cidr:     "192.168.0.0/16",
			want:     true,
		},
		{
			name:     "/16 no match",
			clientIP: "192.169.1.1",
			cidr:     "192.168.0.0/16",
			want:     false,
		},
		{
			name:     "/8 match",
			clientIP: "10.20.30.40",
			cidr:     "10.0.0.0/8",
			want:     true,
		},
		{
			name:     "/8 no match",
			clientIP: "11.0.0.1",
			cidr:     "10.0.0.0/8",
			want:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := matchesCIDR(tt.clientIP, tt.cidr)
			if result != tt.want {
				t.Errorf("matchesCIDR(%s, %s) = %v, want %v", tt.clientIP, tt.cidr, result, tt.want)
			}
		})
	}
}

func TestGetClientIP(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		headers    map[string]string
		trustProxy bool
		want       string
	}{
		{
			name:       "X-Forwarded-For ignored in home mode",
			remoteAddr: "10.0.0.1:1234",
			headers:    map[string]string{"X-Forwarded-For": "192.168.1.100"},
			trustProxy: true,
			want:       "10.0.0.1",
		},
		{
			name:       "X-Forwarded-For multiple IPs still ignored",
			remoteAddr: "10.0.0.1:1234",
			headers:    map[string]string{"X-Forwarded-For": "192.168.1.100, 10.0.0.1"},
			trustProxy: true,
			want:       "10.0.0.1",
		},
		{
			name:       "X-Real-IP ignored in home mode",
			remoteAddr: "10.0.0.1:1234",
			headers:    map[string]string{"X-Real-IP": "192.168.1.100"},
			trustProxy: true,
			want:       "10.0.0.1",
		},
		{
			name:       "X-Forwarded-For ignored without trustProxy",
			remoteAddr: "192.168.1.100:5678",
			headers:    map[string]string{"X-Forwarded-For": "10.0.0.1"},
			trustProxy: false,
			want:       "192.168.1.100",
		},
		{
			name:       "RemoteAddr only",
			remoteAddr: "192.168.1.100:5678",
			headers:    map[string]string{},
			trustProxy: false,
			want:       "192.168.1.100",
		},
		{
			name:       "IPv6 RemoteAddr",
			remoteAddr: "[::1]:5678",
			headers:    map[string]string{},
			trustProxy: false,
			want:       "::1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tt.remoteAddr
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}

			result := getClientIP(req, tt.trustProxy)
			if result != tt.want {
				t.Errorf("getClientIP() = %v, want %v", result, tt.want)
			}
		})
	}
}

func TestRequiresPIN(t *testing.T) {
	tests := []struct {
		name string
		path string
		want bool
	}{
		{
			name: "/api/pin exempt",
			path: "/api/pin",
			want: false,
		},
		{
			name: "root path does not require PIN",
			path: "/",
			want: false,
		},
		{
			name: "static resource does not require PIN",
			path: "/assets/index.js",
			want: false,
		},
		{
			name: "favicon does not require PIN",
			path: "/favicon.ico",
			want: false,
		},
		{
			name: "API config does not require PIN (needed for PIN check)",
			path: "/api/config",
			want: false,
		},
		{
			name: "API media requires PIN",
			path: "/api/media",
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := requiresPIN(tt.path)
			if result != tt.want {
				t.Errorf("requiresPIN(%s) = %v, want %v", tt.path, result, tt.want)
			}
		})
	}
}

func TestWithSecurityMiddleware(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "test_config.json")

	s := server.New(configPath, nil)

	_ = s.UpdateConfig(func(cfg *config.Config) {
		cfg.Security.IPWhitelist = []string{"192.168.1.0/24"}
		cfg.Security.PINEnabled = false
	})

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
	})

	secureHandler := WithSecurity(s, s, s, handler)

	tests := []struct {
		name           string
		remoteAddr     string
		expectedStatus int
	}{
		{
			name:           "Allowed IP",
			remoteAddr:     "192.168.1.100:1234",
			expectedStatus: http.StatusOK,
		},
		{
			name:           "Blocked IP",
			remoteAddr:     "10.0.0.1:1234",
			expectedStatus: http.StatusForbidden,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tt.remoteAddr
			w := httptest.NewRecorder()

			secureHandler.ServeHTTP(w, req)

			if w.Code != tt.expectedStatus {
				t.Errorf("Expected status %d, got %d", tt.expectedStatus, w.Code)
			}
		})
	}
}

func TestWithGzipSkipsEmptyStatusBodies(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/304", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotModified)
	})
	mux.HandleFunc("/api/204", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/api/ok", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	h := WithGzip(mux)

	for _, tc := range []struct {
		path string
		code int
	}{
		{"/api/304", http.StatusNotModified},
		{"/api/204", http.StatusNoContent},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)

		if w.Code != tc.code {
			t.Fatalf("%s: expected status %d, got %d", tc.path, tc.code, w.Code)
		}
		if ce := w.Header().Get("Content-Encoding"); ce != "" {
			t.Fatalf("%s: expected empty Content-Encoding, got %q", tc.path, ce)
		}
		if w.Body.Len() != 0 {
			t.Fatalf("%s: expected empty body, got %d bytes", tc.path, w.Body.Len())
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/ok", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("/api/ok: unexpected status=%d ce=%q", w.Code, w.Header().Get("Content-Encoding"))
	}
	gr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader error: %v", err)
	}
	defer func() { _ = gr.Close() }()
	raw, err := io.ReadAll(gr)
	if err != nil {
		t.Fatalf("gzip read error: %v", err)
	}
	if string(raw) != `{"ok":true}` {
		t.Fatalf("expected compressed JSON payload, got %q", string(raw))
	}
}

func TestTunnelEffectiveIPPINIsolation(t *testing.T) {
	s := server.New(filepath.Join(t.TempDir(), "config.json"), nil)
	if err := s.UpdateConfig(func(cfg *config.Config) {
		cfg.Security.PINEnabled = true
		cfg.Security.PIN = "1234"
	}); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	store := storage.NewStore(nil)
	h := New(Deps{Config: s, Media: s, Session: s, Logger: s, Progress: store, Prefs: store, Favorites: store})

	// 5 failed attempts from attacker IP behind loopback tunnel.
	for i := 0; i < maxPINFailures; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/pin", strings.NewReader(`{"pin":"0000"}`))
		req.RemoteAddr = "127.0.0.1:43210"
		req.Header.Set("CF-Connecting-IP", "203.0.113.10")
		w := httptest.NewRecorder()
		h.HandlePIN(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("attempt %d: expected 200, got %d", i+1, w.Code)
		}
	}

	// Attacker IP is now locked (429), while a second tunnel user (203.0.113.11) is unaffected.
	reqLocked := httptest.NewRequest(http.MethodPost, "/api/pin", strings.NewReader(`{"pin":"1234"}`))
	reqLocked.RemoteAddr = "127.0.0.1:43210"
	reqLocked.Header.Set("CF-Connecting-IP", "203.0.113.10")
	wLocked := httptest.NewRecorder()
	h.HandlePIN(wLocked, reqLocked)
	if wLocked.Code != http.StatusTooManyRequests {
		t.Fatalf("attacker IP should be 429, got %d", wLocked.Code)
	}

	reqOther := httptest.NewRequest(http.MethodPost, "/api/pin", strings.NewReader(`{"pin":"1234"}`))
	reqOther.RemoteAddr = "127.0.0.1:43211"
	reqOther.Header.Set("CF-Connecting-IP", "203.0.113.11")
	wOther := httptest.NewRecorder()
	h.HandlePIN(wOther, reqOther)
	if wOther.Code != http.StatusOK {
		t.Fatalf("other tunnel user should not be locked out, got %d", wOther.Code)
	}
	resetPINAttempt("203.0.113.10")
	resetPINAttempt("203.0.113.11")
}

func TestWithGzipPoolConcurrentIsolation(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/echo", func(w http.ResponseWriter, r *http.Request) {
		msg := r.URL.Query().Get("msg")
		w.Header().Set("Content-Type", "application/json")
		payload, _ := json.Marshal(map[string]string{"msg": msg})
		//nolint:gosec // G705: test-only JSON echo handler
		_, _ = w.Write(payload)
	})
	h := WithGzip(mux)

	const workers = 16
	const rounds = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers*rounds)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < rounds; j++ {
				token := fmt.Sprintf("w%d-r%d-%s", id, j, strings.Repeat("x", 32))
				req := httptest.NewRequest(http.MethodGet, "/api/echo?msg="+token, nil)
				req.Header.Set("Accept-Encoding", "gzip")
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "gzip" {
					errCh <- fmt.Errorf("%s: bad status=%d ce=%q", token, w.Code, w.Header().Get("Content-Encoding"))
					return
				}
				gr, err := gzip.NewReader(w.Body)
				if err != nil {
					errCh <- fmt.Errorf("%s: gzip.NewReader: %w", token, err)
					return
				}
				raw, err := io.ReadAll(gr)
				_ = gr.Close()
				if err != nil {
					errCh <- fmt.Errorf("%s: read gzip: %w", token, err)
					return
				}
				want := `{"msg":"` + token + `"}`
				if string(raw) != want {
					errCh <- fmt.Errorf("got %q, want %q", string(raw), want)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}
