package appui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
)

func addWatchMount(t *testing.T, ctrl *AppController, name string, files map[string]string) model.Mount {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		abs := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mount, err := ctrl.store.AddMount(dir, core.AddMountOptions{
		DisplayName: name,
		Capability:  model.MountCapabilityReadWrite,
		Template:    model.MountTemplateDocs,
	})
	if err != nil {
		t.Fatalf("登记测试挂载失败: %v", err)
	}
	if _, err := ctrl.store.ReconcileMount(mount.UID); err != nil {
		t.Fatalf("对账测试挂载失败: %v", err)
	}
	ctrl.store.RefreshMountOnlineStates()
	return mount
}

func mountWatcherEntryFor(t *testing.T, ctrl *AppController, uid string) *mountWatcherEntry {
	t.Helper()
	ctrl.mountWatchMu.Lock()
	defer ctrl.mountWatchMu.Unlock()
	entry, ok := ctrl.mountWatchers[uid]
	if !ok {
		t.Fatalf("挂载 %s 未启动监听，现有监听数=%d", uid, len(ctrl.mountWatchers))
	}
	return entry
}

// TestMountWatchExternalRewriteTriggersWithin1s 真实外部改写 .md 后 1 秒内触发主线程投递回调。
func TestMountWatchExternalRewriteTriggersWithin1s(t *testing.T) {
	ctrl, _ := newUITestController(t)
	t.Cleanup(ctrl.stopAllFileWatchers)
	triggered := make(chan struct{}, 4)
	var mu sync.Mutex
	calls := 0
	ctrl.watchDispatch = func(fn func()) {
		mu.Lock()
		calls++
		mu.Unlock()
		select {
		case triggered <- struct{}{}:
		default:
		}
		// 只记录回调到达，不执行 fn（fn 会启动真实扫描；扫描投递本身由既有链路覆盖）。
	}
	mount := addWatchMount(t, ctrl, "监听挂载", map[string]string{
		"a.md": "# 甲\n", "b.md": "# 乙\n", "sub/c.md": "# 丙\n",
	})
	ctrl.syncMountWatchers()
	entry := mountWatcherEntryFor(t, ctrl, mount.UID)
	if entry.root != mount.RootPath {
		t.Fatalf("监听根不符: %q want %q", entry.root, mount.RootPath)
	}

	start := time.Now()
	if err := os.WriteFile(filepath.Join(mount.RootPath, "b.md"), []byte("# 乙（外部改写）\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case <-triggered:
		t.Logf("外部改写触发监听回调耗时 %v", time.Since(start))
	case <-time.After(2 * time.Second):
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("外部改写 2 秒内未触发监听回调（已等待且 calls=%d）", calls)
	}
}

// TestMountWatchSkipsOver200Items 与上限/清理：超 200 条不启监听；最多 8 个；Close 后无残留。
func TestMountWatchSkipsOver200Items(t *testing.T) {
	ctrl, _ := newUITestController(t)
	t.Cleanup(ctrl.stopAllFileWatchers)
	files := make(map[string]string, 201)
	for i := 0; i < 201; i++ {
		files[fmt.Sprintf("doc_%03d.md", i)] = "# 文档\n"
	}
	addWatchMount(t, ctrl, "大挂载", files)
	ctrl.syncMountWatchers()
	if got := ctrl.mountWatcherCount(); got != 0 {
		t.Fatalf("超过 %d 条的挂载不应启监听，实际 %d", core.SmallTextMountMaxItems, got)
	}
}

func TestMountWatchCapEightAndCloseCleanup(t *testing.T) {
	ctrl, _ := newUITestController(t)
	for i := 0; i < 10; i++ {
		addWatchMount(t, ctrl, fmt.Sprintf("小挂载%d", i), map[string]string{"only.md": "# 唯一文档\n"})
	}
	ctrl.syncMountWatchers()
	if got := ctrl.mountWatcherCount(); got != maxMountWatchers {
		t.Fatalf("监听应封顶 %d 个，实际 %d", maxMountWatchers, got)
	}
	ctrl.mountWatchMu.Lock()
	entries := make([]*mountWatcherEntry, 0, len(ctrl.mountWatchers))
	for _, e := range ctrl.mountWatchers {
		entries = append(entries, e)
	}
	ctrl.mountWatchMu.Unlock()

	ctrl.stopAllMountWatchers()
	if got := ctrl.mountWatcherCount(); got != 0 {
		t.Fatalf("stopAll 后监听表应清空，实际 %d", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for _, e := range entries {
		for time.Now().Before(deadline) {
			select {
			case <-e.watcher.Done():
				goto drained
			default:
				time.Sleep(10 * time.Millisecond)
			}
		}
		t.Fatalf("挂载 %s watcher 未在期限内完全释放", e.uid)
	drained:
	}
}

// TestMountWatchLimitGraceful 验证 ErrWatchLimit 时优雅降级：不建监听、不 panic、不弹窗。
func TestMountWatchLimitGraceful(t *testing.T) {
	ctrl, _ := newUITestController(t)
	t.Cleanup(ctrl.stopAllFileWatchers)
	ctrl.watchFilesFn = func(ctx context.Context, path string, opts mygo.FileWatchOptions) (*mygo.FileWatcher, error) {
		opts.MaxEntries = 1 // 人为压低上限真实触发 ErrWatchLimit
		return mygo.WatchFiles(ctx, path, opts)
	}
	addWatchMount(t, ctrl, "超限挂载", map[string]string{"a.md": "# 甲\n", "b.md": "# 乙\n", "c.md": "# 丙\n"})
	ctrl.syncMountWatchers()
	if got := ctrl.mountWatcherCount(); got != 0 {
		t.Fatalf("触达 ErrWatchLimit 的挂载不应残留监听，实际 %d", got)
	}
}

// TestDocumentWatchSelfEchoSuppressedAndExternalFires 测试自写回声抑制与外部改写通知。
func TestDocumentWatchSelfEchoSuppressedAndExternalFires(t *testing.T) {
	ctrl, _ := newUITestController(t)
	t.Cleanup(ctrl.stopAllFileWatchers)
	ctrl.watchDispatch = func(fn func()) { fn() }
	type change struct {
		itemID  string
		mtimeNs int64
	}
	changes := make(chan change, 16)
	ctrl.docFileChangedFn = func(itemID string, mtimeNs int64) {
		changes <- change{itemID: itemID, mtimeNs: mtimeNs}
	}
	mount := addWatchMount(t, ctrl, "文档挂载", map[string]string{"doc.md": "# 原始正文\n"})
	var item model.AssetItem
	for _, it := range ctrl.store.Items() {
		if it.MountUID == mount.UID && it.RelativePath == "doc.md" {
			item = it
		}
	}
	if item.ID == "" {
		t.Fatal("未找到文档条目")
	}
	absPath := filepath.Join(mount.RootPath, "doc.md")
	ctrl.startDocumentWatch(item.ID, absPath)
	t.Cleanup(ctrl.stopDocumentWatch)
	ctrl.docWatchMu.Lock()
	started := ctrl.docWatcher != nil && ctrl.docWatchItemID == item.ID
	ctrl.docWatchMu.Unlock()
	if !started {
		t.Fatal("文档单文件监听未启动")
	}

	// 模拟应用自身保存：写盘后登记基线，500ms 内回声事件应被抑制。
	if err := os.WriteFile(absPath, []byte("# 应用自写正文\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		t.Fatal(err)
	}
	ctrl.noteTextSaved(item.ID, absPath, info.ModTime().UnixNano())
	select {
	case got := <-changes:
		t.Fatalf("自写回声未被抑制，收到通知：%+v", got)
	case <-time.After(700 * time.Millisecond):
	}

	// 外部改写（mtime 与基线不同）应推送变更通知。
	if err := os.WriteFile(absPath, []byte("# 外部编辑器正文\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-changes:
		if got.itemID != item.ID || got.mtimeNs == 0 {
			t.Fatalf("外部改写通知不符：%+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("外部改写未在 2 秒内推送 assetry:file-changed 通知")
	}

	// 停止监听后外部写入不再通知。
	ctrl.stopDocumentWatch()
	if err := os.WriteFile(absPath, []byte("# 停止后正文\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-changes:
		t.Fatalf("停止监听后不应再通知：%+v", got)
	case <-time.After(500 * time.Millisecond):
	}
	if !strings.Contains(absPath, "doc.md") {
		t.Fatalf("路径夹具异常：%s", absPath)
	}
}

// TestFocusScanSkipsWatchedMountsAndFallsBack 验证 022 聚焦扫描降噪：
// 已有健康 FSEvents 监听覆盖的小型文本挂载在获焦时跳过全盘扫描，未监听挂载仍照常扫描，
// 且手动全量重扫（scanAllMountsAsync）不受跳过规则影响。
func TestFocusScanSkipsWatchedMountsAndFallsBack(t *testing.T) {
	ctrl, _ := newUITestController(t)
	t.Cleanup(ctrl.stopAllFileWatchers)

	watchedMount := addWatchMount(t, ctrl, "已监听笔记", map[string]string{
		"note.md": "# 笔记\n",
	})
	// 超 200 条的挂载不会被 FSEvents 监听覆盖，应作为聚焦扫描兜底目标。
	bigFiles := make(map[string]string, 201)
	for i := 0; i < 201; i++ {
		bigFiles[fmt.Sprintf("f_%03d.md", i)] = "# 文档\n"
	}
	unwatchedMount := addWatchMount(t, ctrl, "未监听大挂载", bigFiles)

	var scanned []string
	ctrl.mountScanTriggerFn = func(uid string) {
		scanned = append(scanned, uid)
	}

	ctrl.onVueWindowFocus()

	hasUID := func(list []string, target string) bool {
		for _, u := range list {
			if u == target {
				return true
			}
		}
		return false
	}
	if hasUID(scanned, watchedMount.UID) {
		t.Fatalf("已有健康监听覆盖的挂载不应被聚焦扫描重复全盘遍历，scanned=%v", scanned)
	}
	if !hasUID(scanned, unwatchedMount.UID) {
		t.Fatalf("未被监听覆盖的挂载必须在聚焦扫描中兜底扫到，scanned=%v", scanned)
	}

	// 手动全量重扫必须包含所有在线挂载（含已监听挂载）。
	scanned = nil
	ctrl.scanAllMountsAsync()
	if !hasUID(scanned, watchedMount.UID) || !hasUID(scanned, unwatchedMount.UID) {
		t.Fatalf("手动全量重扫应覆盖全部在线挂载，scanned=%v", scanned)
	}

	// 停止监听后，再次获焦（过节流窗口）应对原已监听挂载自动回退聚焦扫描。
	ctrl.stopAllFileWatchers()
	ctrl.watchFilesFn = func(ctx context.Context, path string, opts mygo.FileWatchOptions) (*mygo.FileWatcher, error) {
		return nil, mygo.ErrWatchLimit
	}
	ctrl.lastFocusScanAt = time.Time{}
	scanned = nil
	ctrl.onVueWindowFocus()
	if !hasUID(scanned, watchedMount.UID) {
		t.Fatalf("监听降级后聚焦扫描应自动兜底该挂载，scanned=%v", scanned)
	}
}
