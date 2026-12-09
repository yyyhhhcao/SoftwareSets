// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

// fqBatchState tracks the single active offline batch-cache job and TXT export
// dialog in MyFanqie.
type fqBatchState struct {
	running   bool
	exporting bool
	bookKey   string
	sourceID  string
	bookID    string
	title     string
	progress  fq.BatchCacheProgress
	cancel    context.CancelFunc
	gen       int
	opts      fq.BatchCacheOptions // zero uses fq defaults; overridden in tests
}

func fqDetailDirectorySnapshot(d *fqDetailState) *fq.Directory {
	if d == nil || len(d.chapters) == 0 {
		return nil
	}
	chs := append([]fq.ChapterMeta(nil), d.chapters...)
	return &fq.Directory{
		BookID:   d.bookID,
		SourceID: d.sourceID,
		Chapters: chs,
	}
}

// fqDetailBatchActions renders the compact offline-cache and TXT-export pills
// inside the book detail hero action row.
func (a *app) fqDetailBatchActions(c *ui.Context, f *fqApp, d *fqDetailState, sum fq.BookSummary) {
	if f == nil || d == nil || d.bookID == "" {
		return
	}
	key := fqBookKey(d.sourceID, d.bookID)
	thisRunning := f.batch.running && f.batch.bookKey == key

	cacheLabel := "缓存全部"
	if thisRunning {
		if f.batch.progress.Total > 0 {
			cacheLabel = fmt.Sprintf("缓存中 %d/%d · 取消", f.batch.progress.Done, f.batch.progress.Total)
		} else {
			cacheLabel = "缓存中 · 取消"
		}
	}
	if fqActionPill(c, "fq-detail-batch-cache", iconDownload, cacheLabel, thisRunning).Clicked() {
		if thisRunning {
			a.fqCancelBatchCache()
		} else {
			a.fqStartBatchCache(d, sum)
		}
	}

	exportLabel := onOff(f.batch.exporting, "导出中…", "导出 TXT")
	if fqActionPill(c, "fq-detail-export-txt", fqIconExport, exportLabel, false).Clicked() {
		a.fqExportBookTXTAction(d, sum)
	}
}

// fqCancelBatchCache cancels any running offline batch-cache job cleanly.
func (a *app) fqCancelBatchCache() {
	if a.fq == nil || a.fq.batch.cancel == nil {
		return
	}
	cancel := a.fq.batch.cancel
	a.fq.batch.cancel = nil
	cancel()
}

func (a *app) fqStartBatchCache(d *fqDetailState, sum fq.BookSummary) {
	if d == nil || d.bookID == "" {
		return
	}
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		a.toast = "番茄小说服务未就绪"
		return
	}
	key := fqBookKey(d.sourceID, d.bookID)
	if f.batch.running {
		if f.batch.bookKey == key {
			a.fqCancelBatchCache()
			return
		}
		a.toast = "已有另一本书正在缓存，请先完成或取消"
		return
	}

	stats := f.svc.CacheStats()
	if !stats.Enabled || stats.LimitBytes <= 0 {
		a.toast = "离线缓存已关闭，请先在设置中调高缓存上限"
		return
	}
	if est := f.svc.EstimateBookCacheBytes(d.chapterTotal()); est > 0 && est > stats.LimitBytes {
		a.toast = fmt.Sprintf("预计需要约 %s，超过当前缓存上限 %s，较早章节可能会被自动清理", fqBytesLabel(est), fqBytesLabel(stats.LimitBytes))
	}

	ctx, cancel := context.WithCancel(context.Background())
	f.batch.gen++
	gen := f.batch.gen
	srcID := fqNormSource(d.sourceID)
	bookID := d.bookID
	f.batch.running = true
	f.batch.bookKey = key
	f.batch.sourceID = srcID
	f.batch.bookID = bookID
	f.batch.title = fqFirstNonEmpty(sum.Title, bookID)
	f.batch.cancel = cancel
	f.batch.progress = fq.BatchCacheProgress{Total: len(d.chapters)}

	svc := f.svc
	opts := f.batch.opts
	dir := fqDetailDirectorySnapshot(d)

	// Coalesce intermediate progress updates so large already-cached books never
	// flood the UI thread or block bounded test queues.
	var progMu sync.Mutex
	var latest fq.BatchCacheProgress
	var scheduled bool

	go func() {
		res := svc.BatchCacheBook(ctx, srcID, bookID, dir, opts, func(p fq.BatchCacheProgress) {
			if p.Finished {
				return
			}
			progMu.Lock()
			latest = p
			if scheduled {
				progMu.Unlock()
				return
			}
			scheduled = true
			progMu.Unlock()
			a.post(func() {
				progMu.Lock()
				snap := latest
				scheduled = false
				progMu.Unlock()
				if a.fq == f && f.batch.gen == gen && f.batch.running {
					f.batch.progress = snap
				}
			})
		})
		cancel()
		a.post(func() {
			if a.fq != f || f.batch.gen != gen {
				return
			}
			f.batch.running = false
			f.batch.cancel = nil
			f.batch.progress = res
			f.cacheStats = svc.CacheStats()
			a.toast = fqBatchSummaryToast(res)
		})
	}()
}

func fqBatchSummaryToast(res fq.BatchCacheProgress) string {
	switch {
	case errors.Is(res.Err, fq.ErrCacheDisabled):
		return "离线缓存已关闭，请先在设置中调高缓存上限"
	case res.Canceled:
		return fmt.Sprintf("已取消缓存（已缓存 %d/%d 章）", res.Cached+res.Fetched, res.Total)
	case res.Err != nil:
		return fmt.Sprintf("缓存中断（成功 %d，失败 %d）：%s", res.Cached+res.Fetched, res.Failed, res.Err.Error())
	case res.Total == 0:
		return "暂无可缓存的章节"
	case res.SkippedLocked > 0 || res.Failed > 0:
		return fmt.Sprintf("缓存完成：新下载 %d 章，已有 %d 章，跳过锁定 %d 章，失败 %d 章", res.Fetched, res.Cached, res.SkippedLocked, res.Failed)
	default:
		return fmt.Sprintf("缓存完成：新下载 %d 章，已有 %d 章", res.Fetched, res.Cached)
	}
}

func (a *app) fqExportBookTXTAction(d *fqDetailState, sum fq.BookSummary) {
	if d == nil || d.bookID == "" {
		return
	}
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		a.toast = "番茄小说服务未就绪"
		return
	}
	if f.batch.exporting {
		return
	}
	stats := f.svc.CacheStats()
	if !stats.Enabled || stats.LimitBytes <= 0 {
		a.toast = "离线缓存已关闭，暂无可导出的章节"
		return
	}

	f.batch.exporting = true
	win := a.win
	saveFn := fqSaveDialogFn
	svc := f.svc
	srcID := fqNormSource(d.sourceID)
	bookID := d.bookID
	dir := fqDetailDirectorySnapshot(d)
	defaultName := fq.SanitizeTXTFileName(fqFirstNonEmpty(sum.Title, bookID)) + ".txt"
	filters := []mygo.FileFilter{{Name: tl("TXT 文本"), Extensions: []string{"txt"}}}

	go func() {
		dest, err := saveFn(mygo.SaveDialogOptions{
			Parent:      win,
			Title:       tl("导出 TXT"),
			DefaultPath: defaultName,
			Filters:     filters,
		})
		var exported int
		if err == nil && dest != "" {
			exported, err = svc.ExportBookTXT(srcID, bookID, sum, dir, dest)
		}
		a.post(func() {
			if a.fq == f {
				f.batch.exporting = false
			}
			switch {
			case errors.Is(err, fq.ErrNoCachedChapters):
				a.toast = "暂无已缓存的章节，请先点击「缓存全部」"
			case errors.Is(err, fq.ErrCacheDisabled):
				a.toast = "离线缓存已关闭，暂无可导出的章节"
			case err != nil:
				a.toast = "导出 TXT 失败：" + err.Error()
			case dest != "":
				a.toast = fmt.Sprintf("已导出 %d 章", exported)
			}
		})
	}()
}
