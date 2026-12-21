package handler

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"msp/internal/config"
	"msp/internal/domain"
)

var (
	lastRefreshTime time.Time
	refreshMu       sync.Mutex
	refreshCooldown = 30 * time.Second
)

func (h *Handler) HandleMedia(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	refresh := r.URL.Query().Get("refresh") == "1"

	// Fast path: If-None-Match matches cached ETag — return 304 without building.
	// Skip when refresh is requested to force a fresh build.
	// Note: there is a benign TOCTOU gap between PeekMediaETag and the
	// subsequent GetOrBuildMediaCache call — a stale 304 is harmless since
	// the client can always force-refresh with ?refresh=1.
	if !refresh {
		if match := strings.TrimSpace(r.Header.Get("If-None-Match")); match != "" {
			if etag, ok := h.media.PeekMediaETag(); ok && etag == match {
				w.Header().Set("ETag", etag)
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
	}

	cfg := h.config.Config()
	shares := append([]domain.Share(nil), cfg.Shares...)
	blacklist := cfg.Blacklist

	if refresh && getAccessLevelFromRequest(r) != AccessLocal {
		refreshMu.Lock()
		if time.Since(lastRefreshTime) < refreshCooldown {
			refreshMu.Unlock()
			writeError(w, http.StatusTooManyRequests, "refresh cooldown")
			return
		}
		lastRefreshTime = time.Now()
		refreshMu.Unlock()
	}
	var (
		resp domain.MediaResponse
		raw  []byte
		etag string
	)
	type rawMediaCacheProvider interface {
		GetOrBuildMediaCacheRaw(ctx context.Context, shares []domain.Share, blacklist config.BlacklistConfig, refresh bool) (domain.MediaResponse, []byte, string)
	}
	limit := parseLimitParam(r)
	if limit <= 0 {
		if rawProv, ok := h.media.(rawMediaCacheProvider); ok {
			resp, raw, etag = rawProv.GetOrBuildMediaCacheRaw(r.Context(), shares, blacklist, refresh)
		} else {
			resp, etag = h.media.GetOrBuildMediaCache(r.Context(), shares, blacklist, refresh)
		}
	} else {
		resp, etag = h.media.GetOrBuildMediaCache(r.Context(), shares, blacklist, refresh)
	}

	resp.VideosTotal = len(resp.Videos)
	resp.AudiosTotal = len(resp.Audios)
	resp.ImagesTotal = len(resp.Images)
	resp.OthersTotal = len(resp.Others)

	if applyLimit(&resp, limit) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, resp)
		return
	}

	if writeNotModifiedIfMatch(w, r, etag, refresh) {
		return
	}
	if len(raw) > 0 && !resp.Scanning {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if w.Header().Get("Cache-Control") == "" {
			w.Header().Set("Cache-Control", "private, max-age=0, must-revalidate")
		}
		w.WriteHeader(http.StatusOK)
		//nolint:gosec // G705: pre-marshaled JSON bytes written with application/json Content-Type
		_, _ = w.Write(raw)
		_, _ = w.Write([]byte{'\n'})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func parseLimitParam(r *http.Request) int {
	v := strings.TrimSpace(r.URL.Query().Get("limit"))
	if v == "" {
		return 0
	}
	limit, err := strconv.Atoi(v)
	if err != nil || limit < 0 {
		return 0
	}
	return limit
}

func applyLimit(resp *domain.MediaResponse, limit int) bool {
	if limit <= 0 {
		return false
	}
	limited := false
	if len(resp.Videos) > limit {
		resp.Videos = resp.Videos[:limit]
		limited = true
	}
	if len(resp.Audios) > limit {
		resp.Audios = resp.Audios[:limit]
		limited = true
	}
	if len(resp.Images) > limit {
		resp.Images = resp.Images[:limit]
		limited = true
	}
	if len(resp.Others) > limit {
		resp.Others = resp.Others[:limit]
		limited = true
	}
	resp.Limited = limited
	return limited
}

func writeNotModifiedIfMatch(w http.ResponseWriter, r *http.Request, etag string, refresh bool) bool {
	if etag == "" {
		return false
	}
	w.Header().Set("ETag", etag)
	if refresh {
		return false
	}
	if strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	return false
}
