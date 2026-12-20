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

const (
	maxMountWatchers, mountWatchMaxEntries                   = 8, 2000
	mountWatchDebounce, docWatchDebounce, selfSaveEchoWindow = 300 * time.Millisecond, 200 * time.Millisecond, 500 * time.Millisecond
)

type mountWatcherEntry struct {
	uid, root string
	ctx       context.Context
	cancel    context.CancelFunc
	watcher   *mygo.FileWatcher
}

func (a *AppController) watchFiles(ctx context.Context, p string, opts mygo.FileWatchOptions) (*mygo.FileWatcher, error) {
	return pick(a.watchFilesFn != nil, a.watchFilesFn, mygo.WatchFiles)(ctx, p, opts)
}

func (a *AppController) syncMountWatchers() {
	if a == nil || a.store == nil || !a.store.IsHubMode() || a.quittingAtomic.Load() {
		return
	}
	mounts, items := a.store.Mounts(), a.store.ReadItemsView()
	desired, order := make(map[string]model.Mount, len(mounts)), make([]string, 0, len(mounts))
	for _, m := range mounts {
		if len(order) >= maxMountWatchers {
			break
		}
		if m.State != model.MountStateOnline || m.IsSystemHidden() || strings.TrimSpace(m.RootPath) == "" || !core.IsSmallTextMount(m, items) {
			continue
		}
		desired[m.UID], order = m, append(order, m.UID)
	}
	var stale []*mountWatcherEntry
	withLock(&a.mountWatchMu, func() {
		when(a.mountWatchers == nil, func() { a.mountWatchers = make(map[string]*mountWatcherEntry) })
		for uid, entry := range a.mountWatchers {
			if want, ok := desired[uid]; !ok || want.RootPath != entry.root {
				stale = append(stale, entry)
				delete(a.mountWatchers, uid)
			}
		}
	})
	for _, e := range stale {
		e.cancel()
		_ = e.watcher.Close()
	}
	for _, uid := range order {
		m := desired[uid]
		if lockGet(&a.mountWatchMu, func() bool { _, ok := a.mountWatchers[uid]; return ok }) || a.quittingAtomic.Load() {
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		watcher, err := a.watchFiles(ctx, m.RootPath, mygo.FileWatchOptions{
			Recursive: true, Debounce: mountWatchDebounce, MaxEntries: mountWatchMaxEntries,
			Ignore: func(relPath string, isDir bool) bool {
				if idx := strings.LastIndex(relPath, "/"); idx >= 0 {
					relPath = relPath[idx+1:]
				}
				return libfs.ShouldExcludeMountEntry(relPath, isDir, m.ExcludeRules)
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
		if !lockGet(&a.mountWatchMu, func() bool {
			if a.quittingAtomic.Load() || a.mountWatchers[uid] != nil {
				return false
			}
			when(a.mountWatchers == nil, func() { a.mountWatchers = make(map[string]*mountWatcherEntry) })
			a.mountWatchers[uid] = entry
			return true
		}) {
			cancel()
			_ = watcher.Close()
			continue
		}
		go a.monitorMountWatcher(entry)
	}
}

func (a *AppController) monitorMountWatcher(entry *mountWatcherEntry) {
	for {
		events, err := entry.watcher.Next(entry.ctx)
		if err != nil {
			when(!errors.Is(err, io.EOF) && !errors.Is(err, context.Canceled), func() {
				log.Printf("assetry/watch: 挂载 %s 监听结束：%v（已回退聚焦扫描）", entry.uid, err)
			})
			withLock(&a.mountWatchMu, func() { when(a.mountWatchers[entry.uid] == entry, func() { delete(a.mountWatchers, entry.uid) }) })
			return
		}
		when(len(events) > 0, func() {
			uid := entry.uid
			a.runOnMainSafe(a.watchDispatch, func() { when(!a.quittingAtomic.Load(), func() { a.scanSingleMountAsync(uid) }) })
		})
	}
}

func (a *AppController) stopAllMountWatchers() {
	entries := lockGet(&a.mountWatchMu, func() []*mountWatcherEntry {
		out := make([]*mountWatcherEntry, 0, len(a.mountWatchers))
		for _, e := range a.mountWatchers {
			out = append(out, e)
		}
		clear(a.mountWatchers)
		return out
	})
	for _, e := range entries {
		e.cancel()
		_ = e.watcher.Close()
	}
}
func (a *AppController) mountWatcherCount() int {
	return lockGet(&a.mountWatchMu, func() int { return len(a.mountWatchers) })
}

func (a *AppController) startDocumentWatch(itemID, absPath string) {
	a.stopDocumentWatch()
	itemID, absPath = strings.TrimSpace(itemID), strings.TrimSpace(absPath)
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
	withLock(&a.docWatchMu, func() {
		a.docWatcher, a.docWatchCancel, a.docWatchItemID, a.docWatchPath = watcher, cancel, itemID, absPath
	})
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
		var mtimeNs int64
		if info, err := os.Stat(absPath); err == nil {
			mtimeNs = info.ModTime().UnixNano()
		}
		if a.isSelfSaveEcho(absPath, mtimeNs) {
			continue
		}
		a.runOnMainSafe(a.watchDispatch, func() { a.notifyDocumentFileChanged(itemID, mtimeNs) })
	}
}

func (a *AppController) isSelfSaveEcho(absPath string, mtimeNs int64) bool {
	return lockGet(&a.docWatchMu, func() bool {
		return a.lastSelfSavePath == absPath && a.lastSelfSaveMtimeNs != 0 && !a.lastSelfSaveAt.IsZero() && time.Since(a.lastSelfSaveAt) <= selfSaveEchoWindow && mtimeNs == a.lastSelfSaveMtimeNs
	})
}
func (a *AppController) noteTextSaved(_ string, absPath string, mtimeNs int64) {
	withLock(&a.docWatchMu, func() { a.lastSelfSavePath, a.lastSelfSaveMtimeNs, a.lastSelfSaveAt = absPath, mtimeNs, time.Now() })
}
func (a *AppController) notifyDocumentFileChanged(itemID string, mtimeNs int64) {
	when(a.docFileChangedFn != nil, func() { a.docFileChangedFn(itemID, mtimeNs) })
	when(a.vueWin != nil && !a.quittingAtomic.Load(), func() {
		a.emitVueEvent(vueFileChangedEvent, map[string]string{"itemId": itemID, "mtimeNs": strconv.FormatInt(mtimeNs, 10)})
	})
}
func (a *AppController) stopDocumentWatch() {
	var (
		w *mygo.FileWatcher
		c context.CancelFunc
	)
	withLock(&a.docWatchMu, func() {
		w, c, a.docWatcher, a.docWatchCancel, a.docWatchItemID, a.docWatchPath = a.docWatcher, a.docWatchCancel, nil, nil, "", ""
	})
	when(c != nil, func() { c() })
	when(w != nil, func() { _ = w.Close() })
}
func (a *AppController) stopAllFileWatchers() { a.stopAllMountWatchers(); a.stopDocumentWatch() }
