package appui

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
)

// 017 M1-B1 实时文件监听参数：挂载递归防抖 300ms/上限 8 个/2000 条目，文档单文件防抖 200ms。
const (
	maxMountWatchers     = 8
	mountWatchDebounce   = 300 * time.Millisecond
	mountWatchMaxEntries = 2000
	docWatchDebounce     = 200 * time.Millisecond
	selfSaveEchoWindow   = 500 * time.Millisecond
)

type mountWatcherEntry struct {
	uid     string
	root    string
	ctx     context.Context
	cancel  context.CancelFunc
	watcher *mygo.FileWatcher
}

func (a *AppController) watchFiles(ctx context.Context, path string, opts mygo.FileWatchOptions) (*mygo.FileWatcher, error) {
	if a.watchFilesFn != nil {
		return a.watchFilesFn(ctx, path, opts)
	}
	return mygo.WatchFiles(ctx, path, opts)
}

// syncMountWatchers 差分对齐小型文本挂载监听集合（幂等）：
// 仅在线、非隐藏且 IsSmallTextMount 的挂载开启递归监听，全局最多 8 个；
// 目标外或根路径变更的旧监听取消释放，ErrWatchLimit/离线优雅回退聚焦扫描不打扰用户。
func (a *AppController) syncMountWatchers() {
	if a == nil || a.store == nil || !a.store.IsHubMode() || a.quittingAtomic.Load() {
		return
	}
	mounts := a.store.Mounts()
	items := a.store.ReadItemsView()
	desired := make(map[string]model.Mount, len(mounts))
	order := make([]string, 0, len(mounts))
	for _, m := range mounts {
		if len(order) >= maxMountWatchers {
			break
		}
		if m.State != model.MountStateOnline || m.IsSystemHidden() || strings.TrimSpace(m.RootPath) == "" {
			continue
		}
		if !core.IsSmallTextMount(m, items) {
			continue
		}
		desired[m.UID] = m
		order = append(order, m.UID)
	}

	a.mountWatchMu.Lock()
	if a.mountWatchers == nil {
		a.mountWatchers = make(map[string]*mountWatcherEntry)
	}
	var stale []*mountWatcherEntry
	for uid, entry := range a.mountWatchers {
		want, ok := desired[uid]
		if !ok || want.RootPath != entry.root {
			stale = append(stale, entry)
			delete(a.mountWatchers, uid)
		}
	}
	a.mountWatchMu.Unlock()
	for _, entry := range stale {
		entry.cancel()
		_ = entry.watcher.Close()
	}

	for _, uid := range order {
		m := desired[uid]
		a.mountWatchMu.Lock()
		_, exists := a.mountWatchers[uid]
		a.mountWatchMu.Unlock()
		if exists || a.quittingAtomic.Load() {
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		watcher, err := a.watchFiles(ctx, m.RootPath, mygo.FileWatchOptions{
			Recursive:  true,
			Debounce:   mountWatchDebounce,
			MaxEntries: mountWatchMaxEntries,
			Ignore: func(relPath string, isDir bool) bool {
				name := relPath
				if idx := strings.LastIndex(relPath, "/"); idx >= 0 {
					name = relPath[idx+1:]
				}
				return libfs.ShouldExcludeMountEntry(name, isDir, m.ExcludeRules)
			},
		})
		if err != nil {
			cancel()
			if errors.Is(err, mygo.ErrWatchLimit) {
				log.Printf("assetry/watch: 挂载「%s」条目超过监听上限，已回退聚焦扫描", m.DisplayName)
			} else {
				log.Printf("assetry/watch: 挂载「%s」监听启动失败，已回退聚焦扫描：%v", m.DisplayName, err)
			}
			continue
		}
		entry := &mountWatcherEntry{uid: uid, root: m.RootPath, ctx: ctx, cancel: cancel, watcher: watcher}
		a.mountWatchMu.Lock()
		if a.quittingAtomic.Load() {
			a.mountWatchMu.Unlock()
			cancel()
			_ = watcher.Close()
			continue
		}
		if _, exists := a.mountWatchers[uid]; exists {
			a.mountWatchMu.Unlock()
			cancel()
			_ = watcher.Close()
			continue
		}
		if a.mountWatchers == nil {
			a.mountWatchers = make(map[string]*mountWatcherEntry)
		}
		a.mountWatchers[uid] = entry
		a.mountWatchMu.Unlock()
		go a.monitorMountWatcher(entry)
	}
}

func (a *AppController) monitorMountWatcher(entry *mountWatcherEntry) {
	for {
		events, err := entry.watcher.Next(entry.ctx)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, context.Canceled) {
				log.Printf("assetry/watch: 挂载 %s 监听结束：%v（已回退聚焦扫描）", entry.uid, err)
			}
			a.mountWatchMu.Lock()
			if current, ok := a.mountWatchers[entry.uid]; ok && current == entry {
				delete(a.mountWatchers, entry.uid)
			}
			a.mountWatchMu.Unlock()
			return
		}
		if len(events) == 0 {
			continue
		}
		uid := entry.uid
		a.runOnMainSafe(a.watchDispatch, func() {
			if a.quittingAtomic.Load() {
				return
			}
			a.scanSingleMountAsync(uid)
		})
	}
}

func (a *AppController) stopAllMountWatchers() {
	a.mountWatchMu.Lock()
	entries := make([]*mountWatcherEntry, 0, len(a.mountWatchers))
	for _, entry := range a.mountWatchers {
		entries = append(entries, entry)
	}
	clear(a.mountWatchers)
	a.mountWatchMu.Unlock()
	for _, entry := range entries {
		entry.cancel()
		_ = entry.watcher.Close()
	}
}

func (a *AppController) mountWatcherCount() int {
	a.mountWatchMu.Lock()
	defer a.mountWatchMu.Unlock()
	return len(a.mountWatchers)
}

// startDocumentWatch 为当前编辑文档启停单文件监听（空 itemID/absPath 表示停止）。
func (a *AppController) startDocumentWatch(itemID, absPath string) {
	a.stopDocumentWatch()
	itemID = strings.TrimSpace(itemID)
	absPath = strings.TrimSpace(absPath)
	if itemID == "" || absPath == "" || a.quittingAtomic.Load() {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	watcher, err := a.watchFiles(ctx, absPath, mygo.FileWatchOptions{Debounce: docWatchDebounce})
	if err != nil {
		cancel()
		log.Printf("assetry/watch: 文档 %s 监听启动失败：%v", itemID, err)
		return
	}
	a.docWatchMu.Lock()
	a.docWatcher = watcher
	a.docWatchCancel = cancel
	a.docWatchItemID = itemID
	a.docWatchPath = absPath
	a.docWatchMu.Unlock()
	go a.monitorDocumentWatcher(itemID, absPath, ctx, watcher)
}

func (a *AppController) monitorDocumentWatcher(itemID, absPath string, ctx context.Context, watcher *mygo.FileWatcher) {
	for {
		events, err := watcher.Next(ctx)
		if err != nil {
			return
		}
		if len(events) == 0 {
			continue
		}
		mtimeNs := int64(0)
		if info, statErr := os.Stat(absPath); statErr == nil {
			mtimeNs = info.ModTime().UnixNano()
		}
		if a.isSelfSaveEcho(absPath, mtimeNs) {
			continue
		}
		a.runOnMainSafe(a.watchDispatch, func() {
			a.notifyDocumentFileChanged(itemID, mtimeNs)
		})
	}
}

// isSelfSaveEcho 判定本次事件是否为应用自身保存的回声：500ms 窗内且磁盘 mtime 与保存基线一致。
func (a *AppController) isSelfSaveEcho(absPath string, mtimeNs int64) bool {
	a.docWatchMu.Lock()
	basePath, baseMtime, baseAt := a.lastSelfSavePath, a.lastSelfSaveMtimeNs, a.lastSelfSaveAt
	a.docWatchMu.Unlock()
	if basePath != absPath || baseMtime == 0 || baseAt.IsZero() {
		return false
	}
	if time.Since(baseAt) > selfSaveEchoWindow {
		return false
	}
	return mtimeNs == baseMtime
}

// noteTextSaved 由 facade.SaveTextFile 成功后回调，登记自写基线供回声抑制。
func (a *AppController) noteTextSaved(itemID, absPath string, mtimeNs int64) {
	_ = itemID
	a.docWatchMu.Lock()
	a.lastSelfSavePath = absPath
	a.lastSelfSaveMtimeNs = mtimeNs
	a.lastSelfSaveAt = time.Now()
	a.docWatchMu.Unlock()
}

func (a *AppController) notifyDocumentFileChanged(itemID string, mtimeNs int64) {
	if a.docFileChangedFn != nil {
		a.docFileChangedFn(itemID, mtimeNs)
	}
	if a.vueWin != nil && !a.quittingAtomic.Load() {
		_ = vueFileChangedEvent.Emit(a.vueWin, map[string]string{
			"itemId":  itemID,
			"mtimeNs": strconv.FormatInt(mtimeNs, 10),
		})
	}
}

func (a *AppController) stopDocumentWatch() {
	a.docWatchMu.Lock()
	watcher, cancel := a.docWatcher, a.docWatchCancel
	a.docWatcher, a.docWatchCancel = nil, nil
	a.docWatchItemID, a.docWatchPath = "", ""
	a.docWatchMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if watcher != nil {
		_ = watcher.Close()
	}
}

// stopAllFileWatchers 释放挂载与文档全部监听（切库/退出时调用，无 goroutine 泄漏）。
func (a *AppController) stopAllFileWatchers() {
	a.stopAllMountWatchers()
	a.stopDocumentWatch()
}
