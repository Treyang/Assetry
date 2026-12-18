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

// isMountActivelyWatched 判断挂载是否已由健康递归文件监听覆盖且根路径一致。
func (a *AppController) isMountActivelyWatched(uid, root string) bool {
	if a == nil || uid == "" || root == "" {
		return false
	}
	a.mountWatchMu.Lock()
	defer a.mountWatchMu.Unlock()
	entry, ok := a.mountWatchers[uid]
	return ok && entry != nil && entry.root == root
}

// scanAllMountsAsync 启动/手动重扫入口：全量扫描所有在线挂载（含已被实时监听覆盖的挂载）。
func (a *AppController) scanAllMountsAsync() {
	a.scanMountsAsync(false)
}

// scanUnwatchedMountsAsync 窗口获焦扫描入口：跳过已有健康 FSEvents 监听覆盖的小型文本挂载，
// 降低高频切窗带来的重复扫盘；监听超限或失效降级时会自动恢复扫描兜底。
func (a *AppController) scanUnwatchedMountsAsync() {
	a.scanMountsAsync(true)
}

func (a *AppController) scanMountsAsync(skipWatched bool) {
	if a.store == nil || !a.store.IsHubMode() || a.quitting {
		return
	}
	a.store.RefreshMountOnlineStates()
	for _, m := range a.store.Mounts() {
		if m.State != model.MountStateOnline {
			continue
		}
		if skipWatched && a.isMountActivelyWatched(m.UID, m.RootPath) {
			continue
		}
		a.scanSingleMountAsync(m.UID)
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
	a.mountScanMu.Lock()
	if a.mountScanInProgress == nil {
		a.mountScanInProgress = make(map[string]bool)
	}
	if a.mountScanInProgress[m.UID] {
		a.mountScanMu.Unlock()
		return
	}
	a.mountScanInProgress[m.UID] = true
	a.mountScanMu.Unlock()

	go func(mount model.Mount) {
		defer func() {
			a.mountScanMu.Lock()
			delete(a.mountScanInProgress, mount.UID)
			a.mountScanMu.Unlock()
		}()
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
			if res.Added > 0 || res.Updated > 0 || res.Missing > 0 || res.Restored > 0 || res.Renamed > 0 || res.Purged > 0 {
				a.notifyVueStateChanged("mount:scan")
				a.invalidateNotch()
				a.pumpOCR()
				a.pumpThumb()
				a.pumpEmbeddings()
			}
			a.syncMountWatchers()
		})
	}(m)
}

func (a *AppController) onVueWindowFocus() {
	if m := a.paceMonitor(); m != nil {
		m.SetFocused(true)
	}
	if a.quitting || a.store == nil || !a.store.IsHubMode() {
		return
	}
	// 017 M4：每次聚焦先感知运行期外部篡改（不受下方扫描节流影响）。
	a.checkCaptureExternalOverride()
	now := time.Now()
	if !a.lastFocusScanAt.IsZero() && now.Sub(a.lastFocusScanAt) < focusScanMinInterval {
		return
	}
	a.lastFocusScanAt = now
	a.syncMountWatchers()
	a.scanUnwatchedMountsAsync()
}
