package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log/slog"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"msp/internal/config"
	"msp/internal/constants"
	"msp/internal/domain"
	"msp/internal/media"
	"msp/internal/util"
)

type pendingBuild struct {
	key       string
	shares    []domain.Share
	blacklist config.BlacklistConfig
	maxItems  int
}

type MediaCache struct {
	mu            sync.Mutex
	cond          *sync.Cond
	key           string
	builtAt       time.Time
	ttl           time.Duration
	resp          domain.MediaResponse
	respJSON      []byte
	etag          string
	building      bool
	gen           uint64
	pending       *pendingBuild
	cacheFilePath string
	bg            sync.WaitGroup
	bgCtx         context.Context
	processor     *media.MediaProcessor
}

func NewMediaCache(processor *media.MediaProcessor, cacheFilePath string, ttl time.Duration) *MediaCache {
	c := &MediaCache{
		cacheFilePath: cacheFilePath,
		ttl:           ttl,
		processor:     processor,
		bgCtx:         context.Background(),
	}
	c.cond = sync.NewCond(&c.mu)
	return c
}

// SetBackgroundContext sets the context governing all background rebuilds and
// disk writes. It must be called before the cache serves traffic; cancelling
// it stops background work (e.g. during shutdown). A nil ctx is ignored.
func (c *MediaCache) SetBackgroundContext(ctx context.Context) {
	if ctx == nil {
		return
	}
	c.mu.Lock()
	c.bgCtx = ctx
	c.mu.Unlock()
}

// background returns the context for background work. Never returns nil.
func (c *MediaCache) background() context.Context {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bgCtx
}

func (c *MediaCache) runBg(fn func()) {
	c.bg.Add(1)
	go func() {
		defer c.bg.Done()
		fn()
	}()
}

func (c *MediaCache) WaitForBackground() {
	c.bg.Wait()
}

func (c *MediaCache) copyRespLocked() domain.MediaResponse {
	if len(c.respJSON) > 0 && c.resp.Videos == nil && c.resp.Audios == nil && c.resp.Images == nil && c.resp.Others == nil && c.resp.Shares == nil {
		var r domain.MediaResponse
		if err := json.Unmarshal(c.respJSON, &r); err != nil {
			slog.Warn("cache unmarshal error", "err", err)
		}
		c.resp = r
	}
	return c.resp
}

func (c *MediaCache) Invalidate() {
	c.mu.Lock()
	c.gen++
	c.key = ""
	c.etag = ""
	c.builtAt = time.Time{}
	c.resp = domain.MediaResponse{}
	c.respJSON = nil
	c.pending = nil
	c.mu.Unlock()
	_ = os.Remove(c.cacheFilePath)
}

func (c *MediaCache) PeekETag() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.etag != "" && !c.builtAt.IsZero() {
		return c.etag, true
	}
	return "", false
}

func (c *MediaCache) GetOrBuild(ctx context.Context, shares []domain.Share, blacklist config.BlacklistConfig, refresh bool, maxItems int) (domain.MediaResponse, string) {
	resp, _, etag := c.GetOrBuildRaw(ctx, shares, blacklist, refresh, maxItems)
	return resp, etag
}

// GetOrBuildRaw returns the cached/built MediaResponse along with its pre-marshaled
// JSON bytes (when available) and ETag so callers serving the full library can
// stream bytes directly without re-marshaling.
func (c *MediaCache) GetOrBuildRaw(ctx context.Context, shares []domain.Share, blacklist config.BlacklistConfig, refresh bool, maxItems int) (domain.MediaResponse, []byte, string) {
	key := CacheKey(shares, blacklist)
	bgCtx := c.background()

	c.mu.Lock()
	if c.key == key && !c.builtAt.IsZero() && !refresh {
		if time.Since(c.builtAt) >= c.ttl && !c.building {
			c.building = true
			buildGen := c.gen
			c.mu.Unlock()
			c.runBg(func() { c.rebuild(bgCtx, buildGen, key, shares, blacklist, maxItems) })
			c.mu.Lock()
		}
		r := c.copyRespLocked()
		raw := c.respJSON
		etag := c.etag
		c.mu.Unlock()
		return r, raw, etag
	}

	if c.building {
		if refresh || c.key != key {
			c.pending = &pendingBuild{
				key:       key,
				shares:    append([]domain.Share(nil), shares...),
				blacklist: blacklist,
				maxItems:  maxItems,
			}
		}
		r := c.copyRespLocked()
		r.Scanning = true
		etag := c.etag
		c.mu.Unlock()
		return r, nil, etag
	}

	if refresh {
		c.building = true
		buildGen := c.gen
		c.runBg(func() { c.rebuild(bgCtx, buildGen, key, shares, blacklist, maxItems) })
		r := c.copyRespLocked()
		r.Scanning = true
		etag := c.etag
		c.mu.Unlock()
		return r, nil, etag
	}

	if c.key != key {
		loadGen := c.gen
		c.mu.Unlock()
		if resp, builtAt, ok, dbErr := c.processor.LoadMediaFromDB(ctx, key, shares); ok && !builtAt.IsZero() {
			if dbErr != nil {
				slog.Warn("LoadMediaFromDB error", "err", dbErr)
			}
			etag := WeakETag(key, builtAt)
			resp.VideosTotal = len(resp.Videos)
			resp.AudiosTotal = len(resp.Audios)
			resp.ImagesTotal = len(resp.Images)
			resp.OthersTotal = len(resp.Others)
			b, err := json.Marshal(resp)
			if err != nil {
				slog.Warn("cache marshal error", "err", err)
			}
			c.mu.Lock()
			if c.gen == loadGen && !c.building {
				c.resp = resp
				c.respJSON = b
				c.key = key
				c.builtAt = builtAt
				c.etag = etag
			}
			c.mu.Unlock()
			return resp, b, etag
		}
		c.mu.Lock()
	}

	// First build: run the build on the background context so a client
	// disconnect never kills an in-progress scan. The request ctx only bounds
	// how long this caller waits for the result.
	c.building = true
	buildGen := c.gen
	c.mu.Unlock()
	c.runBg(func() { c.rebuild(bgCtx, buildGen, key, shares, blacklist, maxItems) })
	r, etag := c.waitForBuild(ctx, key)
	c.mu.Lock()
	var raw []byte
	if !r.Scanning && c.key == key {
		raw = c.respJSON
	}
	c.mu.Unlock()
	return r, raw, etag
}

// waitForBuild blocks until the in-flight build finishes or ctx is done.
// Cancelling ctx only stops the wait (the caller walks away); the build
// itself runs on the cache's background context and always completes.
func (c *MediaCache) waitForBuild(ctx context.Context, key string) (domain.MediaResponse, string) {
	stopWait := context.AfterFunc(ctx, func() {
		c.mu.Lock()
		c.cond.Broadcast()
		c.mu.Unlock()
	})
	defer stopWait()

	c.mu.Lock()
	defer c.mu.Unlock()
	for c.building && ctx.Err() == nil {
		c.cond.Wait()
	}
	if c.building {
		// Request ctx cancelled while the build is still running.
		r := c.copyRespLocked()
		r.Scanning = true
		return r, c.etag
	}
	if c.key == key && !c.builtAt.IsZero() {
		return c.copyRespLocked(), c.etag
	}
	// Build failed; nothing usable in cache.
	return domain.MediaResponse{}, ""
}

func (c *MediaCache) buildAndUpdate(ctx context.Context, buildGen uint64, key string, shares []domain.Share, blacklist config.BlacklistConfig, maxItems int) (domain.MediaResponse, string, error) {
	var resp domain.MediaResponse
	builtAt := time.Now()
	var buildErr error

	if c.processor.IsDBAvailable() {
		r, bt, err := c.processor.ReindexAndLoadMedia(ctx, key, shares, blacklist, maxItems)
		if err == nil && !bt.IsZero() {
			resp = r
			builtAt = bt
		} else {
			if err != nil {
				buildErr = err
			}
			var berr error
			resp, berr = media.BuildMediaResponse(ctx, shares, blacklist, maxItems, c.processor.IDCodec())
			if berr != nil {
				buildErr = berr
			}
			builtAt = time.Now()
		}
	} else {
		var err error
		resp, err = media.BuildMediaResponse(ctx, shares, blacklist, maxItems, c.processor.IDCodec())
		if err != nil {
			buildErr = err
		}
	}

	if buildErr != nil {
		c.finishBuildLocked(ctx, buildGen, false, key, time.Time{}, "", domain.MediaResponse{}, nil)
		return domain.MediaResponse{}, "", buildErr
	}

	etag := WeakETag(key, builtAt)
	resp.VideosTotal = len(resp.Videos)
	resp.AudiosTotal = len(resp.Audios)
	resp.ImagesTotal = len(resp.Images)
	resp.OthersTotal = len(resp.Others)

	b, err := json.Marshal(resp)
	if err != nil {
		c.finishBuildLocked(ctx, buildGen, false, key, time.Time{}, "", domain.MediaResponse{}, nil)
		return domain.MediaResponse{}, "", fmt.Errorf("marshal cache: %w", err)
	}

	committed := c.finishBuildLocked(ctx, buildGen, true, key, builtAt, etag, resp, b)

	if committed && !c.processor.IsDBAvailable() {
		c.runBg(func() { c.saveToDisk(c.background(), key, builtAt, etag, resp) })
	}

	return resp, etag, nil
}

func (c *MediaCache) finishBuildLocked(ctx context.Context, buildGen uint64, ok bool, key string, builtAt time.Time, etag string, resp domain.MediaResponse, raw []byte) bool {
	c.mu.Lock()
	committed := false
	if ok && c.gen == buildGen {
		c.resp = resp
		c.respJSON = raw
		c.key = key
		c.builtAt = builtAt
		c.etag = etag
		committed = true
	}

	next := c.pending
	c.pending = nil
	if next != nil && ctx.Err() == nil {
		nextGen := c.gen
		c.building = true
		c.mu.Unlock()
		c.runBg(func() { c.rebuild(c.background(), nextGen, next.key, next.shares, next.blacklist, next.maxItems) })
		return committed
	}

	c.building = false
	c.cond.Broadcast()
	c.mu.Unlock()
	return committed
}

func (c *MediaCache) rebuild(ctx context.Context, buildGen uint64, key string, shares []domain.Share, blacklist config.BlacklistConfig, maxItems int) {
	_, _, err := c.buildAndUpdate(ctx, buildGen, key, shares, blacklist, maxItems)
	if err != nil {
		slog.Warn("MediaCache rebuild error", "err", err)
	}
}

// Refresh triggers an asynchronous rebuild for the given shares/blacklist,
// e.g. after a config hot-reload. If a build is already in progress, the latest
// request is queued as pending and runs immediately after the active build ends.
func (c *MediaCache) Refresh(shares []domain.Share, blacklist config.BlacklistConfig, maxItems int) {
	key := CacheKey(shares, blacklist)
	c.mu.Lock()
	c.gen++
	if c.building {
		c.pending = &pendingBuild{
			key:       key,
			shares:    append([]domain.Share(nil), shares...),
			blacklist: blacklist,
			maxItems:  maxItems,
		}
		c.mu.Unlock()
		return
	}
	c.building = true
	buildGen := c.gen
	c.mu.Unlock()
	c.runBg(func() { c.rebuild(c.background(), buildGen, key, shares, blacklist, maxItems) })
}

func (c *MediaCache) LoadFromDisk(key string) bool {
	if c.processor != nil && c.processor.IsDBAvailable() {
		return false
	}
	c.mu.Lock()
	already := c.key == key && !c.builtAt.IsZero()
	c.mu.Unlock()
	if already {
		return true
	}

	b, err := os.ReadFile(c.cacheFilePath)
	if err != nil || len(b) == 0 {
		return false
	}
	var v mediaCacheOnDisk
	if err := json.Unmarshal(b, &v); err != nil {
		return false
	}
	if v.Key != key || v.BuiltAt <= 0 {
		return false
	}

	raw, err := json.Marshal(v.Resp)
	if err != nil {
		slog.Warn("cache marshal error", "err", err)
	}

	c.mu.Lock()
	c.key = v.Key
	c.builtAt = time.Unix(0, v.BuiltAt)
	c.etag = v.ETag
	c.resp = v.Resp
	c.respJSON = raw
	c.mu.Unlock()
	return true
}

// saveToDisk persists the cache via write-to-.tmp + atomic rename. If ctx is
// already cancelled the write is skipped entirely, so a cancelled save never
// leaves a .tmp residue; once the write starts it always completes the rename.
func (c *MediaCache) saveToDisk(ctx context.Context, key string, builtAt time.Time, etag string, resp domain.MediaResponse) {
	if ctx.Err() != nil {
		return
	}
	v := mediaCacheOnDisk{
		Key:     key,
		BuiltAt: builtAt.UnixNano(),
		ETag:    etag,
		Resp:    resp,
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	tmp := c.cacheFilePath + ".tmp"
	if err := os.WriteFile(tmp, b, constants.FilePerm); err != nil {
		return
	}
	_ = os.Rename(tmp, c.cacheFilePath)
}

type mediaCacheOnDisk struct {
	Key     string               `json:"key"`
	BuiltAt int64                `json:"builtAt"`
	ETag    string               `json:"etag"`
	Resp    domain.MediaResponse `json:"resp"`
}

func CacheKey(shares []domain.Share, blacklist config.BlacklistConfig) string {
	var b strings.Builder
	b.WriteString(sharesCacheKey(shares))

	exts := normRuleList(blacklist.Extensions)
	files := normRuleList(blacklist.Filenames)
	folders := normRuleList(blacklist.Folders)

	b.WriteString("blExt=")
	b.WriteString(strings.Join(exts, ","))
	b.WriteByte('\n')
	b.WriteString("blFile=")
	b.WriteString(strings.Join(files, ","))
	b.WriteByte('\n')
	b.WriteString("blFolder=")
	b.WriteString(strings.Join(folders, ","))
	b.WriteByte('\n')
	b.WriteString("blSize=")
	b.WriteString(strings.TrimSpace(strings.ToLower(blacklist.SizeRule)))
	b.WriteByte('\n')

	return b.String()
}

func normRuleList(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		v := strings.TrimSpace(s)
		if v == "" {
			continue
		}
		out = append(out, strings.ToLower(v))
	}
	sort.Strings(out)
	return out
}

func sharesCacheKey(shares []domain.Share) string {
	s := append([]domain.Share(nil), shares...)
	for i := range s {
		s[i].Path = util.NormalizePath(s[i].Path)
	}
	sort.Slice(s, func(i, j int) bool {
		return strings.ToLower(s[i].Path) < strings.ToLower(s[j].Path)
	})
	var b strings.Builder
	for _, sh := range s {
		b.WriteString(strings.ToLower(sh.Path))
		b.WriteByte('|')
		b.WriteString(strings.TrimSpace(sh.Label))
		b.WriteByte('\n')
	}
	return b.String()
}

func WeakETag(key string, builtAt time.Time) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	var t [8]byte
	//nolint:gosec // int64 timestamp to uint64 hash input is safe for build time
	n := uint64(builtAt.UnixNano())
	for i := 0; i < 8; i++ {
		t[i] = byte(n)
		n >>= 8
	}
	_, _ = h.Write(t[:])
	return `W/` + util.U64Base36(h.Sum64()) + ``
}

func FormatMediaCachePath(cfgPath string) string {
	return cfgPath + ".media_cache.json"
}
