package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const minGzipBytes = 256

type cachedAsset struct {
	contentType  string
	etag         string
	raw          []byte
	gz           []byte
	compressible bool
}

// EmbeddedHandler serves static assets from an fs.FS with per-path cached
// content, strong ETags, immutable caching for hashed assets/, and lazy gzip.
type EmbeddedHandler struct {
	fsys  fs.FS
	cache sync.Map // map[string]*cachedAsset
}

// NewEmbeddedHandler creates an HTTP handler backed by webFS.
func NewEmbeddedHandler(webFS fs.FS) http.Handler {
	return &EmbeddedHandler{fsys: webFS}
}

func (h *EmbeddedHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	name, contentType, cacheControl, ok := resolveEmbeddedRoute(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}

	var asset *cachedAsset
	if cached, found := h.cache.Load(name); found {
		asset = cached.(*cachedAsset)
	} else {
		var err error
		asset, err = loadEmbeddedAsset(h.fsys, name, contentType)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		actual, _ := h.cache.LoadOrStore(name, asset)
		asset = actual.(*cachedAsset)
	}

	serveCachedAsset(w, r, asset, cacheControl)
}

func resolveEmbeddedRoute(urlPath string) (name, contentType, cacheControl string, ok bool) {
	p := path.Clean("/" + urlPath)
	if p == "/" || p == "/index.html" {
		return "index.html", "text/html; charset=utf-8", "no-store", true
	}
	if strings.HasPrefix(p, "/api/") {
		return "", "", "", false
	}
	name = strings.TrimPrefix(p, "/")
	if strings.HasPrefix(name, "assets/") {
		return name, "", "public, max-age=31536000, immutable", true
	}
	ext := strings.ToLower(filepath.Ext(name))
	cache := "no-store"
	switch ext {
	case ".css", ".js", ".mjs", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".ico", ".woff2", ".ttf", ".json", ".webmanifest":
		cache = "no-cache"
	}
	return name, "", cache, true
}

func isCompressibleExt(ext string) bool {
	switch ext {
	case ".html", ".js", ".mjs", ".css", ".svg", ".json", ".webmanifest", ".xml", ".txt", ".vtt", ".lrc", ".srt":
		return true
	default:
		return false
	}
}

func detectContentType(name, contentType string) string {
	if contentType != "" {
		return contentType
	}
	ext := strings.ToLower(filepath.Ext(name))
	ct := mime.TypeByExtension(ext)
	if ct != "" {
		return ct
	}
	switch ext {
	case ".vtt":
		return "text/vtt; charset=utf-8"
	case ".lrc", ".srt":
		return "text/plain; charset=utf-8"
	case ".webmanifest":
		return "application/manifest+json; charset=utf-8"
	case ".mjs":
		return "text/javascript; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}

func loadEmbeddedAsset(fsys fs.FS, name, contentType string) (*cachedAsset, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return nil, fs.ErrNotExist
	}

	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}

	ext := strings.ToLower(filepath.Ext(st.Name()))
	sum := sha256.Sum256(raw)
	asset := &cachedAsset{
		contentType:  detectContentType(st.Name(), contentType),
		etag:         fmt.Sprintf("\"%x\"", sum[:8]),
		raw:          raw,
		compressible: isCompressibleExt(ext),
	}

	if asset.compressible && len(raw) >= minGzipBytes {
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		if _, err := gw.Write(raw); err == nil && gw.Close() == nil && buf.Len() < len(raw) {
			asset.gz = buf.Bytes()
		}
	}
	return asset, nil
}

func etagMatches(header, etag string) bool {
	if header == "" || etag == "" {
		return false
	}
	for _, candidate := range strings.Split(header, ",") {
		c := strings.TrimSpace(candidate)
		if c == "*" || c == etag || strings.TrimPrefix(c, "W/") == etag {
			return true
		}
	}
	return false
}

func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		enc, params, _ := strings.Cut(part, ";")
		if strings.TrimSpace(strings.ToLower(enc)) != "gzip" {
			continue
		}
		if qVal := strings.TrimSpace(params); qVal != "" {
			if strings.HasPrefix(strings.ToLower(qVal), "q=") {
				if q, err := strconv.ParseFloat(strings.TrimSpace(qVal[2:]), 64); err == nil && q <= 0 {
					return false
				}
			}
		}
		return true
	}
	return false
}

func serveCachedAsset(w http.ResponseWriter, r *http.Request, asset *cachedAsset, cacheControl string) {
	if cacheControl != "" {
		w.Header().Set("Cache-Control", cacheControl)
	}
	if asset.etag != "" {
		w.Header().Set("ETag", asset.etag)
	}
	if asset.compressible {
		w.Header().Add("Vary", "Accept-Encoding")
	}

	if cacheControl != "no-store" && etagMatches(r.Header.Get("If-None-Match"), asset.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	w.Header().Set("Content-Type", asset.contentType)
	body := asset.raw
	if len(asset.gz) > 0 && acceptsGzip(r.Header.Get("Accept-Encoding")) {
		w.Header().Set("Content-Encoding", "gzip")
		body = asset.gz
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusOK)
	//nolint:gosec // G705: body is loaded from embedded static fs.FS assets
	_, _ = w.Write(body)
}

func ServeEmbeddedWeb(w http.ResponseWriter, r *http.Request, webFS fs.FS) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	name, contentType, cacheControl, ok := resolveEmbeddedRoute(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	asset, err := loadEmbeddedAsset(webFS, name, contentType)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	serveCachedAsset(w, r, asset, cacheControl)
}

func ServeEmbeddedFSFile(w http.ResponseWriter, r *http.Request, fsys fs.FS, name string, contentType string, cacheControl string) {
	f, err := fsys.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()

	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", detectContentType(st.Name(), contentType))
	if cacheControl != "" {
		w.Header().Set("Cache-Control", cacheControl)
	}
	http.ServeContent(w, r, st.Name(), st.ModTime(), readSeeker{f})
}

type readSeeker struct {
	f fs.File
}

func (r readSeeker) Read(p []byte) (int, error) {
	return r.f.Read(p)
}

func (r readSeeker) Seek(offset int64, whence int) (int64, error) {
	if s, ok := r.f.(io.Seeker); ok {
		return s.Seek(offset, whence)
	}
	return 0, errors.New("seek not supported")
}
