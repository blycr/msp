package media

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"msp/internal/config"
	"msp/internal/constants"
	"msp/internal/domain"
	"msp/internal/scanner"
	"msp/internal/util"

	"gorm.io/gorm"
)

var lastScanID atomic.Int64

func nextScanID() int64 {
	now := time.Now().UnixNano()
	for {
		prev := lastScanID.Load()
		next := now
		if next <= prev {
			next = prev + 1
		}
		if lastScanID.CompareAndSwap(prev, next) {
			return next
		}
	}
}

// LoadMediaFromDB 从数据库加载媒体列表。
func (mp *MediaProcessor) LoadMediaFromDB(ctx context.Context, cacheKey string, shares []domain.Share) (domain.MediaResponse, time.Time, bool, error) {
	if !mp.IsDBAvailable() {
		return domain.MediaResponse{}, time.Time{}, false, nil
	}
	scan, ok, err := mp.db.GetScanMeta(ctx, cacheKey)
	if err != nil || !ok || scan.ScanID <= 0 || scan.BuiltAt <= 0 {
		return domain.MediaResponse{}, time.Time{}, false, err
	}
	resp, err := mp.LoadMediaResponseFromDBScan(ctx, scan.ScanID, shares)
	if err != nil {
		return domain.MediaResponse{}, time.Time{}, false, err
	}
	return resp, time.Unix(0, scan.BuiltAt), true, nil
}

func (mp *MediaProcessor) ReindexAndLoadMedia(ctx context.Context, cacheKey string, shares []domain.Share, blacklist config.BlacklistConfig, maxItems int) (domain.MediaResponse, time.Time, error) {
	if !mp.IsDBAvailable() {
		return domain.MediaResponse{}, time.Time{}, nil
	}
	scanID, builtAt, _, err := mp.IndexMediaToDB(ctx, cacheKey, shares, blacklist, maxItems)
	if err != nil {
		return domain.MediaResponse{}, time.Time{}, err
	}
	resp, err := mp.LoadMediaResponseFromDBScan(ctx, scanID, shares)
	if err != nil {
		return domain.MediaResponse{}, time.Time{}, err
	}
	mp.notifyScanComplete(resp)
	return resp, builtAt, nil
}

// SetPostScanHook 注册扫描回调：每次扫描成功完成后以本次扫描的媒体条目
// （视频/音频/图片）调用；新扫描开始或服务关闭时以 nil 调用，用于停止上一轮
// 扫描派生的后台工作（如缩略图预热）。传 nil 可注销。
func (mp *MediaProcessor) SetPostScanHook(hook func(items []domain.MediaItem)) {
	if mp == nil {
		return
	}
	mp.postScan.mu.Lock()
	mp.postScan.hook = hook
	mp.postScan.mu.Unlock()
}

// CancelPostScanHook 以 nil 调用已注册的扫描回调，通知其停止上一轮扫描派生
// 的后台工作。在新扫描开始时和服务关闭时调用。
func (mp *MediaProcessor) CancelPostScanHook() {
	if mp == nil {
		return
	}
	mp.postScan.mu.RLock()
	hook := mp.postScan.hook
	mp.postScan.mu.RUnlock()
	if hook != nil {
		hook(nil)
	}
}

// notifyScanComplete 以本次扫描的视频/音频/图片条目调用已注册的扫描回调。
func (mp *MediaProcessor) notifyScanComplete(resp domain.MediaResponse) {
	mp.postScan.mu.RLock()
	hook := mp.postScan.hook
	mp.postScan.mu.RUnlock()
	if hook == nil {
		return
	}
	items := make([]domain.MediaItem, 0, len(resp.Videos)+len(resp.Audios)+len(resp.Images))
	items = append(items, resp.Videos...)
	items = append(items, resp.Audios...)
	items = append(items, resp.Images...)
	hook(items)
}

func (mp *MediaProcessor) IndexMediaToDB(ctx context.Context, cacheKey string, shares []domain.Share, blacklist config.BlacklistConfig, maxItems int) (scanID int64, builtAt time.Time, complete bool, err error) {
	if !mp.IsDBAvailable() {
		return 0, time.Time{}, false, nil
	}

	// 新扫描开始：停止上一轮扫描派生的后台工作（如缩略图预热）。
	mp.CancelPostScanHook()

	builtAt = time.Now()
	scanID = nextScanID()

	validShares, shareRoots := prepareShares(shares)

	// Walk filesystem shares BEFORE starting the SQLite write transaction so slow
	// disks / large libraries never hold SQLite's single-writer lock during I/O
	// and starve progress / favorites / prefs writes.
	items, err := mp.collectScanItems(ctx, scanID, validShares, blacklist, maxItems)
	if err != nil {
		return 0, time.Time{}, false, err
	}

	tx := mp.db.DB().WithContext(ctx).Begin()
	if tx.Error != nil {
		return 0, time.Time{}, false, tx.Error
	}
	defer func() {
		_ = tx.Rollback()
	}()

	limit := maxItems
	if limit <= 0 {
		limit = constants.DBScanLimit
	}

	if err := mp.cleanupStaleData(ctx, tx, scanID, shareRoots); err != nil {
		return 0, time.Time{}, false, err
	}

	const batchSize = 200
	for start := 0; start < len(items); start += batchSize {
		end := start + batchSize
		if end > len(items) {
			end = len(items)
		}
		if err := mp.db.UpsertMediaItems(ctx, tx, items[start:end]); err != nil {
			return 0, time.Time{}, false, fmt.Errorf("batch upsert media items: %w", err)
		}
	}
	complete = len(items) < limit

	if err := mp.db.SetScanMeta(ctx, tx, cacheKey, domain.MediaScan{ScanID: scanID, BuiltAt: builtAt.UnixNano(), Complete: complete}); err != nil {
		return 0, time.Time{}, false, err
	}

	if err := tx.Commit().Error; err != nil {
		return 0, time.Time{}, false, err
	}
	return scanID, builtAt, complete, nil
}

func prepareShares(shares []domain.Share) (validShares []domain.Share, shareRoots []string) {
	shareRoots = make([]string, 0, len(shares))
	validShares = make([]domain.Share, 0, len(shares))
	for _, sh := range shares {
		root := util.NormalizePath(sh.Path)
		if root == "" || !util.IsExistingDir(root) {
			continue
		}
		shareRoots = append(shareRoots, root)
		sh.Path = root
		validShares = append(validShares, sh)
	}
	return validShares, shareRoots
}

func (mp *MediaProcessor) collectScanItems(ctx context.Context, scanID int64, shares []domain.Share, blacklist config.BlacklistConfig, maxItems int) ([]domain.MediaItem, error) {
	limit := maxItems
	if limit <= 0 {
		limit = constants.DBScanLimit
	}

	var items []domain.MediaItem
	seenPaths := make(map[string]bool)

	cb := func(item domain.MediaItem, path string, root string) error {
		if seenPaths[path] {
			return nil
		}
		seenPaths[path] = true
		item.ScanID = scanID
		item.ShareRoot = root
		item.Path = path
		items = append(items, item)
		return nil
	}

	if err := scanner.WalkShares(ctx, shares, blacklist, limit, cb, mp.idCodec); err != nil {
		return nil, fmt.Errorf("walk shares: %w", err)
	}
	return items, nil
}

func (mp *MediaProcessor) cleanupStaleData(ctx context.Context, tx *gorm.DB, scanID int64, shareRoots []string) error {
	if err := mp.db.DeleteStaleByScan(ctx, tx, scanID, shareRoots); err != nil {
		return fmt.Errorf("delete stale scan data: %w", err)
	}
	if err := mp.db.DeleteByShareRootsNotIn(ctx, tx, shareRoots); err != nil {
		return fmt.Errorf("delete orphaned share data: %w", err)
	}
	return nil
}

// LoadMediaResponseFromDBScan 从指定的扫描会话加载媒体响应。
func (mp *MediaProcessor) LoadMediaResponseFromDBScan(ctx context.Context, scanID int64, shares []domain.Share) (domain.MediaResponse, error) {
	resp := newMediaResponse(shares)
	copy(resp.Shares, shares)

	videos, err := mp.db.QueryMediaItems(ctx, scanID, "video")
	if err != nil {
		return domain.MediaResponse{}, err
	}
	audios, err := mp.db.QueryMediaItems(ctx, scanID, "audio")
	if err != nil {
		return domain.MediaResponse{}, err
	}
	images, err := mp.db.QueryMediaItems(ctx, scanID, "image")
	if err != nil {
		return domain.MediaResponse{}, err
	}
	others, err := mp.db.QueryMediaItems(ctx, scanID, "other")
	if err != nil {
		return domain.MediaResponse{}, err
	}

	resp.Videos = videos
	resp.Audios = audios
	resp.Images = images
	resp.Others = others
	return resp, nil
}
