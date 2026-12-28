package handler

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// hlsFileRe whitelists files servable from an HLS session directory. Segments
// are named seg_%05d.ts by ffmpeg; anything else is rejected to block path
// traversal / arbitrary file reads.
var hlsFileRe = regexp.MustCompile(`^(index\.m3u8|seg_\d{5}\.ts)$`)

// waitForFile polls until path exists on disk, ctx is canceled, or timeout elapses.
// The first HLS segment/playlist takes a short time to appear after ffmpeg
// starts, and the player may request it immediately.
func waitForFile(ctx context.Context, path string, timeout time.Duration) bool {
	if _, err := os.Stat(path); err == nil { //nolint:gosec // path 已由调用方正则 + Clean 校验
		return true
	}
	if timeout <= 0 {
		return false
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		case <-ticker.C:
			if _, err := os.Stat(path); err == nil { //nolint:gosec // path 已由调用方正则 + Clean 校验
				return true
			}
		}
	}
}

// HandleHLS serves m3u8 playlists and TS segments for HLS transcode sessions,
// and allows stopping a session when switching media or closing the player:
//
//	GET /api/hls/<sessionID>/index.m3u8
//	GET /api/hls/<sessionID>/seg_00000.ts
//	DELETE /api/hls/<sessionID>
//	POST /api/hls/<sessionID>/stop
//
// Sessions are created via GET /api/stream?id=...&transcode=1&hls=1.
func (h *Handler) HandleHLS(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/hls/")
	parts := strings.SplitN(rest, "/", 2)
	sid := parts[0]
	file := ""
	if len(parts) == 2 {
		file = parts[1]
	}

	if r.Method == http.MethodDelete || (r.Method == http.MethodPost && file == "stop") {
		if sid == "" || (r.Method == http.MethodDelete && file != "") {
			writeError(w, http.StatusBadRequest, "bad hls path")
			return
		}
		if h.processor == nil {
			writeError(w, http.StatusServiceUnavailable, "media processor unavailable")
			return
		}
		h.processor.StopHLSSession(sid)
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	if sid == "" || file == "" {
		writeError(w, http.StatusBadRequest, "bad hls path")
		return
	}

	if h.processor == nil {
		writeError(w, http.StatusServiceUnavailable, "media processor unavailable")
		return
	}
	session := h.processor.HLSSession(sid)
	if session == nil {
		writeError(w, http.StatusNotFound, "hls session not found")
		return
	}
	session.Touch()

	if !hlsFileRe.MatchString(file) {
		writeError(w, http.StatusBadRequest, "invalid hls file")
		return
	}

	full := filepath.Join(session.Dir, file)
	if file == "index.m3u8" {
		if !waitForFile(r.Context(), full, 10*time.Second) {
			writeError(w, http.StatusNotFound, "hls playlist not ready")
			return
		}
	} else if _, err := os.Stat(full); err != nil { //nolint:gosec // file 经正则白名单，路径在会话目录内
		writeError(w, http.StatusNotFound, "hls segment not found")
		return
	}

	// 双重防护：正则已限制文件名，这里再确保 Clean 后仍在会话目录内
	clean := filepath.Clean(full)
	if clean != full || !strings.HasPrefix(clean, session.Dir+string(os.PathSeparator)) {
		writeError(w, http.StatusBadRequest, "invalid hls file")
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	//nolint:gosec // full 已通过正则白名单 + Clean 前缀双重校验
	http.ServeFile(w, r, full)
}
