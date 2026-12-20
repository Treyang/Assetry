package appui

import (
	"context"
	"log"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/model"
)

const focusScanMinInterval = 5 * time.Second

func (a *AppController) isMountActivelyWatched(uid, root string) bool {
	if a == nil || uid == "" || root == "" {
		return false
	}
	return lockGet(&a.mountWatchMu, func() bool { e := a.mountWatchers[uid]; return e != nil && e.root == root })
}
func (a *AppController) scanAllMountsAsync()       { a.scanMountsAsync(false) }
func (a *AppController) scanUnwatchedMountsAsync() { a.scanMountsAsync(true) }

func (a *AppController) scanMountsAsync(skipWatched bool) {
	if a.store == nil || !a.store.IsHubMode() || a.quitting {
		return
	}
	a.store.RefreshMountOnlineStates()
	for _, m := range a.store.Mounts() {
		when(m.State == model.MountStateOnline && (!skipWatched || !a.isMountActivelyWatched(m.UID, m.RootPath)), func() { a.scanSingleMountAsync(m.UID) })
	}
}

func (a *AppController) scanSingleMountAsync(mountUID string) {
	if a.store == nil || !a.store.IsHubMode() || a.quitting {
		return
	}
	m, ok := a.store.MountByUID(strings.TrimSpace(mountUID))
	if !ok || m.State != model.MountStateOnline || strings.TrimSpace(m.RootPath) == "" {
		return
	}
	if a.mountScanTriggerFn != nil {
		a.mountScanTriggerFn(m.UID)
		return
	}
	if !lockGet(&a.mountScanMu, func() bool {
		when(a.mountScanInProgress == nil, func() { a.mountScanInProgress = make(map[string]bool) })
		if a.mountScanInProgress[m.UID] {
			return false
		}
		a.mountScanInProgress[m.UID] = true
		return true
	}) {
		return
	}
	go func(mount model.Mount) {
		defer withLock(&a.mountScanMu, func() { delete(a.mountScanInProgress, mount.UID) })
		snap, err := core.ScanMountFilesAsync(context.Background(), mount, core.DefaultMountScanMaxFiles)
		if err != nil {
			log.Printf("assetry/mount: 扫描挂载 %s 失败: %v", mount.DisplayName, err)
			return
		}
		a.runOnMainSafe(nil, func() {
			if a.quitting || a.store == nil {
				return
			}
			res, applyErr := a.store.ApplyMountScanSnapshot(snap)
			if applyErr != nil {
				log.Printf("assetry/mount: 应用扫描快照 %s 失败: %v", mount.DisplayName, applyErr)
				return
			}
			when(res.Added > 0 || res.Updated > 0 || res.Missing > 0 || res.Restored > 0 || res.Renamed > 0 || res.Purged > 0, func() {
				a.notifyVueStateChanged("mount:scan")
				a.invalidateNotch()
				a.pumpOCR()
				a.pumpThumb()
				a.pumpEmbeddings()
			})
			a.syncMountWatchers()
		})
	}(m)
}

func (a *AppController) onVueWindowFocus() {
	when(a.paceMonitor() != nil, func() { a.paceMonitor().SetFocused(true) })
	if a.quitting || a.store == nil || !a.store.IsHubMode() {
		return
	}
	a.checkCaptureExternalOverride()
	now := time.Now()
	if !a.lastFocusScanAt.IsZero() && now.Sub(a.lastFocusScanAt) < focusScanMinInterval {
		return
	}
	a.lastFocusScanAt = now
	a.syncMountWatchers()
	a.scanUnwatchedMountsAsync()
}
