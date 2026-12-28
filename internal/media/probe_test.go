package media

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestSetProbeCacheTTL(t *testing.T) {
	mp := NewMediaProcessor(nil, nil)

	mp.SetProbeCacheTTL(10 * time.Minute)
	assert.Equal(t, int64(10*time.Minute), mp.probeTTL.Load())

	mp.SetProbeCacheTTL(1 * time.Second)
	assert.Equal(t, int64(1*time.Second), mp.probeTTL.Load())
}

func TestClearProbeCache(t *testing.T) {
	mp := NewMediaProcessor(nil, nil)
	mp.probeCache.Store("test-key", probeCacheEntry{
		info:   CodecInfo{VideoCodec: "h264"},
		mtime:  12345,
		expire: time.Now().Add(5 * time.Minute),
	})

	mp.ClearProbeCache()

	_, ok := mp.probeCache.Load("test-key")
	assert.False(t, ok, "cache should be cleared")
}

func TestGetCacheKey(t *testing.T) {
	tests := []struct {
		name  string
		path  string
		mtime int64
	}{
		{"normal path", "/path/to/file.mp4", 1234567890},
		{"empty path", "", 0},
		{"with special chars", "/path/with spaces/file.mp4", 9999},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key := getCacheKey(tt.path, tt.mtime)
			assert.Contains(t, key, tt.path)
		})
	}
}

func TestGetFileMtime(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.txt")
	assert.NoError(t, os.WriteFile(testFile, []byte("test"), 0600))

	mtime := getFileMtime(testFile)
	assert.Greater(t, mtime, int64(0))

	assert.Equal(t, int64(0), getFileMtime("/nonexistent/file"))
}

func TestProbeCacheExpiry(t *testing.T) {
	mp := NewMediaProcessor(nil, nil)
	mp.SetProbeCacheTTL(100 * time.Millisecond)

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.mp4")
	assert.NoError(t, os.WriteFile(testFile, []byte("fake"), 0600))

	mtime := getFileMtime(testFile)
	cacheKey := getCacheKey(testFile, mtime)

	mp.probeCache.Store(cacheKey, probeCacheEntry{
		info:   CodecInfo{VideoCodec: "cached"},
		mtime:  mtime,
		expire: time.Now().Add(100 * time.Millisecond),
	})

	cached, ok := mp.probeCache.Load(cacheKey)
	assert.True(t, ok)
	entry := cached.(probeCacheEntry)
	assert.Equal(t, "cached", entry.info.VideoCodec)

	time.Sleep(150 * time.Millisecond)

	cached, ok = mp.probeCache.Load(cacheKey)
	if ok {
		entry = cached.(probeCacheEntry)
		assert.True(t, time.Now().After(entry.expire), "cache should be expired")
	}
}

func TestCheckFFmpegWithoutPanic(t *testing.T) {
	mp := NewMediaProcessor(nil, nil)
	assert.NotPanics(t, func() {
		_ = mp.CheckFFmpeg()
	})
}

func TestCheckFFprobeWithoutPanic(t *testing.T) {
	mp := NewMediaProcessor(nil, nil)
	assert.NotPanics(t, func() {
		_ = mp.CheckFFprobe()
	})
}

func TestFFmpegPathDiscovery(t *testing.T) {
	mp := NewMediaProcessor(nil, nil)

	assert.NotPanics(t, func() {
		_ = mp.FFmpegPath()
	})

	assert.NotPanics(t, func() {
		_ = mp.FFprobePath()
	})

	path := mp.FFmpegPath()
	assert.Equal(t, path != "", mp.FFmpegAvailable())
}

func TestExeName(t *testing.T) {
	name := exeName("ffmpeg")
	if runtime.GOOS == "windows" {
		assert.Equal(t, "ffmpeg.exe", name)
	} else {
		assert.Equal(t, "ffmpeg", name)
	}
}

func TestLocalCandidatePaths(t *testing.T) {
	paths := localCandidatePaths("ffmpeg")
	assert.NotEmpty(t, paths)

	foundExe := false
	foundCwd := false
	for _, p := range paths {
		if filepath.Base(p) == "ffmpeg" || filepath.Base(p) == "ffmpeg.exe" {
			if strings.Contains(p, "bin") {
				foundExe = true
			} else {
				foundCwd = true
			}
		}
	}
	assert.True(t, foundCwd || foundExe, "should contain at least one candidate path")
}

func TestPlatformCandidatePaths(t *testing.T) {
	paths := platformCandidatePaths("ffmpeg")
	assert.NotEmpty(t, paths)

	for _, p := range paths {
		assert.True(t,
			strings.HasSuffix(p, "ffmpeg") || strings.HasSuffix(p, "ffmpeg.exe"),
			"platform path should end with executable name: %s", p)
	}
}

func TestGetCodecInfoWithFakeFile(t *testing.T) {
	mp := NewMediaProcessor(nil, nil)
	if !mp.CheckFFprobe() {
		t.Skip("FFprobe not installed, skipping test")
	}

	tmpDir := t.TempDir()
	fakeFile := filepath.Join(tmpDir, "fake.mp4")
	assert.NoError(t, os.WriteFile(fakeFile, []byte("not a real video"), 0600))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	info, err := mp.GetCodecInfo(ctx, fakeFile)
	if err == nil {
		assert.Empty(t, info.VideoCodec)
		assert.Empty(t, info.AudioCodec)
	}
}

func TestProbeCacheHit(t *testing.T) {
	mp := NewMediaProcessor(nil, nil)
	mp.SetProbeCacheTTL(5 * time.Minute)

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "cached.mp4")
	assert.NoError(t, os.WriteFile(testFile, []byte("fake"), 0600))

	mtime := getFileMtime(testFile)
	cacheKey := getCacheKey(testFile, mtime)

	expected := CodecInfo{VideoCodec: "h264", AudioCodec: "aac"}
	mp.probeCache.Store(cacheKey, probeCacheEntry{
		info:   expected,
		mtime:  mtime,
		expire: time.Now().Add(5 * time.Minute),
	})

	ctx := context.Background()
	info, err := mp.GetCodecInfo(ctx, testFile)
	assert.NoError(t, err)
	assert.Equal(t, expected, info)
}

func TestParseProbeJSONWithSubtitles(t *testing.T) {
	// 注意：language / title 在 ffprobe 的 JSON 里嵌套于 streams[].tags，
	// 不是顶层字段。之前这里写成扁平字段，等于在测一个 ffprobe 不会产出的
	// 形状，所以内嵌字幕的标签一直是空的却测不出来。
	data := []byte(`{
		"streams": [
			{"index": 0, "codec_name": "h264", "codec_type": "video"},
			{"index": 1, "codec_name": "aac", "codec_type": "audio"},
			{"index": 2, "codec_name": "subrip", "codec_type": "subtitle", "tags": {"language": "chi", "title": "简体中文"}},
			{"index": 3, "codec_name": "ass", "codec_type": "subtitle", "tags": {"language": "eng"}},
			{"index": 4, "codec_name": "hdmv_pgs_subtitle", "codec_type": "subtitle", "tags": {"language": "eng"}},
			{"index": 5, "codec_name": "dvd_subtitle", "codec_type": "subtitle"}
		]
	}`)

	info, err := parseProbeJSON(data)
	assert.NoError(t, err)
	assert.Equal(t, "h264", info.VideoCodec)
	assert.Equal(t, "aac", info.AudioCodec)
	// 图像字幕（PGS/DVD）被过滤，只保留文本字幕
	assert.Len(t, info.Subtitles, 2)
	assert.Equal(t, 2, info.Subtitles[0].Index)
	assert.Equal(t, "chi", info.Subtitles[0].Language)
	assert.Equal(t, "简体中文", info.Subtitles[0].Title)
	assert.Equal(t, "ass", info.Subtitles[1].CodecName)
	assert.Equal(t, "eng", info.Subtitles[1].Language)
}

// TestParseProbeJSONIgnoresAttachedPic 校验封面图不会被当成视频编码。
// 带封面的音频（.m4a/.mp3）第一个 video 流是 mjpeg + attached_pic=1，
// 若计为 VideoCodec，纯音频会被 decidePlaybackMode 判成需要转码。
func TestParseProbeJSONIgnoresAttachedPic(t *testing.T) {
	data := []byte(`{
		"streams": [
			{"index": 0, "codec_name": "mjpeg", "codec_type": "video", "disposition": {"attached_pic": 1}},
			{"index": 1, "codec_name": "aac", "codec_type": "audio"}
		]
	}`)

	info, err := parseProbeJSON(data)
	assert.NoError(t, err)
	assert.Equal(t, "", info.VideoCodec, "封面图必须被忽略")
	assert.Equal(t, "aac", info.AudioCodec)
}

func TestParseFFmpegVersionLine(t *testing.T) {
	cases := []struct {
		line  string
		major int
		minor int
		ok    bool
	}{
		{"ffmpeg version 7.1.2 Copyright (c) 2000-2024 the FFmpeg developers", 7, 1, true},
		{"ffmpeg version 2.6.2 Copyright (c) 2000-2016 the FFmpeg developers", 2, 6, true},
		{"ffmpeg version 2.4.10-0ubuntu0.18.04.1", 2, 4, true},
		{"ffmpeg version 6.0-full_build-www.gyan.dev", 6, 0, true},
		{"ffmpeg version 4.4.4", 4, 4, true},
		{"ffmpeg version N-123456-gabc123", 0, 0, false},
		{"ffmpeg version git-2024-01-01-abc123", 0, 0, false},
		{"not an ffmpeg line", 0, 0, false},
	}
	for _, c := range cases {
		major, minor, ok := parseFFmpegVersionLine(c.line)
		assert.Equal(t, c.ok, ok, "ok for %q", c.line)
		if c.ok {
			assert.Equal(t, c.major, major, "major for %q", c.line)
			assert.Equal(t, c.minor, minor, "minor for %q", c.line)
		}
	}
}

func TestEvictProbeCacheRemovesExpiredEntries(t *testing.T) {
	mp := NewMediaProcessor(nil, nil)
	now := time.Now()
	mp.storeProbeCache("expired", probeCacheEntry{
		info:   CodecInfo{VideoCodec: "h264"},
		expire: now.Add(-time.Second),
	})
	mp.storeProbeCache("fresh", probeCacheEntry{
		info:   CodecInfo{VideoCodec: "hevc"},
		expire: now.Add(time.Minute),
	})
	assert.Equal(t, int64(2), mp.probeCacheSize.Load())

	mp.evictProbeCache(now)

	_, hasExpired := mp.probeCache.Load("expired")
	_, hasFresh := mp.probeCache.Load("fresh")
	assert.False(t, hasExpired)
	assert.True(t, hasFresh)
	assert.Equal(t, int64(1), mp.probeCacheSize.Load())

	mp.ClearProbeCache()
	assert.Equal(t, int64(0), mp.probeCacheSize.Load())
}

func TestGetCodecInfoSingleflightAndContextCancel(t *testing.T) {
	mp := NewMediaProcessor(nil, nil)
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "inflight.mp4")
	assert.NoError(t, os.WriteFile(testFile, []byte("fake"), 0600))
	cacheKey := getCacheKey(testFile, getFileMtime(testFile))

	inFlight := &probeCall{done: make(chan struct{})}
	mp.probeInflight.mu.Lock()
	mp.probeInflight.calls[cacheKey] = inFlight
	mp.probeInflight.mu.Unlock()

	// Caller with canceled context returns immediately without deadlocking.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := mp.GetCodecInfo(canceledCtx, testFile)
	assert.ErrorIs(t, err, context.Canceled)

	// Concurrent callers wait on the shared in-flight call and receive its result.
	want := CodecInfo{VideoCodec: "h264", AudioCodec: "aac"}
	var wg sync.WaitGroup
	results := make([]CodecInfo, 3)
	errs := make([]error, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = mp.GetCodecInfo(context.Background(), testFile)
		}(i)
	}

	time.Sleep(20 * time.Millisecond)
	inFlight.info = want
	mp.probeInflight.mu.Lock()
	delete(mp.probeInflight.calls, cacheKey)
	mp.probeInflight.mu.Unlock()
	close(inFlight.done)

	wg.Wait()
	for i := 0; i < 3; i++ {
		assert.NoError(t, errs[i])
		assert.Equal(t, want, results[i])
	}
}
