package appui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"assetry/internal/core/identity"
	"assetry/internal/facade"
	"assetry/internal/plugin"
)

// newPluginWiringController 构造带同步主线程投递的测试控制器并开库（含插件管理器初始化）。
func newPluginWiringController(t *testing.T) (*AppController, string, *pluginHostBackend) {
	t.Helper()
	ctrl, hubDir := newTestHubController(t)
	ctrl.pluginDispatch = func(fn func()) { fn() }
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}
	ctrl.initPluginManager()
	if ctrl.currentPluginManager() == nil {
		t.Fatal("插件管理器未初始化")
	}
	return ctrl, hubDir, &pluginHostBackend{ctrl: ctrl}
}

func TestPluginHostInfoThemeAndLocale(t *testing.T) {
	ctrl, _, backend := newPluginWiringController(t)
	if got := backend.HostInfo(); got.Theme != "light" || got.Locale != "zh-CN" || got.HostVersion == "" {
		t.Fatalf("默认浅色 HostInfo 异常: %+v", got)
	}
	ctrl.prefs.Appearance.Preset = AppearancePresetGraphite
	if got := backend.HostInfo(); got.Theme != "dark" {
		t.Fatalf("graphite 预设应为 dark，got=%q", got.Theme)
	}
}

func TestPluginBackendCreateSearchReadNoAbsPath(t *testing.T) {
	ctrl, hubDir, backend := newPluginWiringController(t)
	ctx := context.Background()

	created, err := backend.CreateTextAsset(ctx, plugin.CreateTextAssetRequest{
		Target: "inbox", Name: "插件测试便签.md", Content: "# 插件测试便签\n\nhello plugin-wiring\n", Kind: "text",
	})
	if err != nil {
		t.Fatalf("CreateTextAsset 失败: %v", err)
	}
	if _, ok := identity.ParseULID(created.UID); !ok {
		t.Fatalf("created.uid 不是合法 ULID: %q", created.UID)
	}
	if strings.HasPrefix(created.RelativePath, "/") || strings.Contains(created.RelativePath, hubDir) {
		t.Fatalf("RelativePath 泄漏绝对路径: %q (hub=%q)", created.RelativePath, hubDir)
	}
	// 文件真实落库且可在收件箱挂载下找到。
	item, err := ctrl.findPluginItem(created.UID)
	if err != nil {
		t.Fatalf("落库后按 UID 找不到条目: %v", err)
	}
	if item.RelativePath != created.RelativePath {
		t.Fatalf("条目相对路径不一致: %q vs %q", item.RelativePath, created.RelativePath)
	}

	// 检索：分页与零绝对路径泄漏。
	res, err := backend.SearchAssets(ctx, plugin.AssetSearchRequest{Query: "插件测试便签", Limit: 10})
	if err != nil {
		t.Fatalf("SearchAssets 失败: %v", err)
	}
	found := false
	for _, s := range res.Items {
		if s.UID == created.UID {
			found = true
		}
		if strings.HasPrefix(s.RelativePath, "/") || strings.Contains(s.RelativePath, hubDir) {
			t.Fatalf("AssetSummary 泄漏绝对路径: %q", s.RelativePath)
		}
	}
	if !found {
		t.Fatalf("检索未命中新建条目: %+v", res)
	}

	detail, err := backend.GetAsset(ctx, created.UID)
	if err != nil {
		t.Fatalf("GetAsset 失败: %v", err)
	}
	if strings.HasPrefix(detail.RelativePath, "/") {
		t.Fatalf("AssetDetail 泄漏绝对路径: %q", detail.RelativePath)
	}
	if _, err := backend.GetAsset(ctx, "01ARZ3NDEKTSV4RRFFQ69G5FAV"); !errors.Is(err, plugin.ErrNotFound) {
		t.Fatalf("缺失条目应映射 ErrNotFound，got=%v", err)
	}

	text, err := backend.ReadAssetText(ctx, created.UID)
	if err != nil {
		t.Fatalf("ReadAssetText 失败: %v", err)
	}
	if !strings.Contains(text.Content, "hello plugin-wiring") || text.Sha256 == "" || text.MtimeNs == "0" || text.MtimeNs == "" {
		t.Fatalf("ReadAssetText 基线不完整: %+v", text)
	}
	_ = ctrl
}

func TestPluginBackendUpdateConflictMapping(t *testing.T) {
	_, _, backend := newPluginWiringController(t)
	ctx := context.Background()
	created, err := backend.CreateTextAsset(ctx, plugin.CreateTextAssetRequest{
		Target: "inbox", Name: "冲突测试.md", Content: "第一版正文\n", Kind: "text",
	})
	if err != nil {
		t.Fatalf("CreateTextAsset 失败: %v", err)
	}
	before, err := backend.ReadAssetText(ctx, created.UID)
	if err != nil {
		t.Fatalf("ReadAssetText 失败: %v", err)
	}
	baseline := plugin.TextBaseline{Size: before.SizeBytes, MtimeNs: before.MtimeNs, Sha256: before.Sha256}
	updated, err := backend.UpdateTextAsset(ctx, plugin.UpdateTextAssetRequest{UID: created.UID, Content: "第二版正文\n", Expected: baseline})
	if err != nil {
		t.Fatalf("UpdateTextAsset（正确基线）失败: %v", err)
	}
	if updated.Sha256 == before.Sha256 {
		t.Fatalf("更新后 sha256 应变化，before=%q after=%q", before.Sha256, updated.Sha256)
	}
	// 旧基线再更新必须冲突映射。
	if _, err := backend.UpdateTextAsset(ctx, plugin.UpdateTextAssetRequest{UID: created.UID, Content: "第三版\n", Expected: baseline}); !errors.Is(err, plugin.ErrAssetConflict) {
		t.Fatalf("过期基线应映射 ErrAssetConflict，got=%v", err)
	}
	// 内容应保持第二版（冲突未写入）。
	after, err := backend.ReadAssetText(ctx, created.UID)
	if err != nil || after.Content != "第二版正文\n" {
		t.Fatalf("冲突更新不应落盘，content=%q err=%v", after.Content, err)
	}
	// 缺失条目映射 ErrNotFound。
	if _, err := backend.UpdateTextAsset(ctx, plugin.UpdateTextAssetRequest{
		UID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", Content: "x",
		Expected: plugin.TextBaseline{Size: 1, MtimeNs: "1", Sha256: "abc"},
	}); !errors.Is(err, plugin.ErrNotFound) {
		t.Fatalf("缺失条目应映射 ErrNotFound，got=%v", err)
	}
}

func TestPluginRPCCreateTextRegistersOwnedAndUpdateGuard(t *testing.T) {
	ctrl, _, backend := newPluginWiringController(t)
	mgr := ctrl.currentPluginManager()
	identityFn := func(ctx context.Context) (string, plugin.PageContext, bool) {
		return plugin.BuiltinQuickNoteID, plugin.PageContext{PluginID: plugin.BuiltinQuickNoteID, EntryID: "board", Page: "board.html"}, true
	}
	handler := plugin.NewHandler(mgr, identityFn)
	id := plugin.BuiltinQuickNoteID

	post := func(method string, params map[string]any) (int, map[string]any) {
		body, _ := json.Marshal(map[string]any{"method": method, "params": params})
		req := httptest.NewRequest(http.MethodPost, "http://"+id+"/__host/v1/rpc", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var env map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		return rec.Code, env
	}

	code, env := post("assets.createText", map[string]any{
		"target": "inbox", "name": "RPC沉淀便签.md", "content": "rpc created body\n", "kind": "text",
	})
	if code != 200 || env["ok"] != true {
		t.Fatalf("RPC createText 应成功，code=%d env=%v", code, env)
	}
	result, _ := env["result"].(map[string]any)
	uid, _ := result["uid"].(string)
	if uid == "" {
		t.Fatalf("RPC createText 未返回 uid: %v", env)
	}
	if !mgr.Owns(id, uid) {
		t.Fatalf("createText 成功后 owned.json 应登记 uid=%s", uid)
	}
	// owned 条目可经 RPC updateText 以正确基线更新。
	textRes, err := backend.ReadAssetText(context.Background(), uid)
	if err != nil {
		t.Fatalf("ReadAssetText 失败: %v", err)
	}
	code, env = post("assets.updateText", map[string]any{
		"uid": uid, "content": "rpc updated body\n",
		"expected": map[string]any{"size": textRes.SizeBytes, "mtimeNs": textRes.MtimeNs, "sha256": textRes.Sha256},
	})
	if code != 200 || env["ok"] != true {
		t.Fatalf("RPC updateText（owned+正确基线）应成功，code=%d env=%v", code, env)
	}
	// 非 owned 条目（另建一个普通条目）必须被 RPC 层拒绝（403 permission_denied）。
	other, err := backend.CreateTextAsset(context.Background(), plugin.CreateTextAssetRequest{
		Target: "inbox", Name: "非插件条目.md", Content: "not owned\n", Kind: "text",
	})
	if err != nil {
		t.Fatalf("CreateTextAsset(other) 失败: %v", err)
	}
	code, env = post("assets.updateText", map[string]any{
		"uid": other.UID, "content": "hijack\n",
		"expected": map[string]any{"size": 1, "mtimeNs": "1", "sha256": "x"},
	})
	if code != http.StatusForbidden {
		t.Fatalf("非 owned 更新应 403，code=%d env=%v", code, env)
	}
}

func TestPluginResolveMediaFileLockFree(t *testing.T) {
	ctrl, _, backend := newPluginWiringController(t)
	ctx := context.Background()
	created, err := backend.CreateTextAsset(ctx, plugin.CreateTextAssetRequest{
		Target: "inbox", Name: "媒体解析.md", Content: "media body\n", Kind: "text",
	})
	if err != nil {
		t.Fatalf("CreateTextAsset 失败: %v", err)
	}
	target, err := backend.ResolveMediaFile("item", created.UID)
	if err != nil {
		t.Fatalf("ResolveMediaFile(item) 失败: %v", err)
	}
	info, err := os.Stat(target)
	if err != nil || info.IsDir() {
		t.Fatalf("解析目标不是普通文件: %q err=%v", target, err)
	}
	inbox, ok := ctrl.store.InboxMount()
	if !ok {
		t.Fatal("收件箱挂载不可用")
	}
	if !strings.HasPrefix(target, inbox.RootPath) {
		t.Fatalf("解析目标不在收件箱根下: %q root=%q", target, inbox.RootPath)
	}
	if _, err := backend.ResolveMediaFile("item", "01ARZ3NDEKTSV4RRFFQ69G5FAV"); !errors.Is(err, plugin.ErrNotFound) {
		t.Fatalf("缺失媒体应 ErrNotFound，got=%v", err)
	}
	if _, err := backend.ResolveMediaFile("item", "../secret"); !errors.Is(err, plugin.ErrNotFound) {
		t.Fatalf("非法 uid 应 ErrNotFound，got=%v", err)
	}
	if _, err := backend.ResolveMediaFile("thumb", created.UID); !errors.Is(err, plugin.ErrNotFound) {
		t.Fatalf("非图片 thumb 应 ErrNotFound，got=%v", err)
	}
}

func TestPluginSlotVisibilityAndRecycleTimers(t *testing.T) {
	ctrl, _, _ := newPluginWiringController(t)
	var nowNs atomic.Int64
	base := time.Now().Truncate(time.Second)
	nowNs.Store(base.UnixNano())
	ctrl.pluginNowFn = func() time.Time { return time.Unix(0, nowNs.Load()) }

	type timerCall struct {
		delay time.Duration
		fn    func()
	}
	var timersMu sync.Mutex
	var timers []timerCall
	ctrl.pluginAfterFunc = func(d time.Duration, fn func()) func() {
		timersMu.Lock()
		timers = append(timers, timerCall{delay: d, fn: fn})
		timersMu.Unlock()
		return func() {}
	}

	visibleReq := facade.PluginSlotRequest{
		PluginID: plugin.BuiltinQuickNoteID, PageID: "board", Page: "board.html",
		X: 220, Y: 96, Width: 640, Height: 480, Visible: true,
	}
	ctrl.setPluginSlot(visibleReq)
	st, _ := ctrl.pluginSlotSnapshot()
	if !st.Visible || !st.HiddenSince.IsZero() {
		t.Fatalf("可见槽状态异常: %+v", st)
	}
	if blank, destroy := pluginSlotRecycleDue(st, base); blank || destroy {
		t.Fatalf("可见状态不应触发回收: blank=%v destroy=%v", blank, destroy)
	}

	hiddenReq := visibleReq
	hiddenReq.Visible = false
	ctrl.setPluginSlot(hiddenReq)
	st, _ = ctrl.pluginSlotSnapshot()
	if st.Visible || st.HiddenSince != base {
		t.Fatalf("隐藏槽应记录 HiddenSince=base，got=%+v", st)
	}
	timersMu.Lock()
	captured := append([]timerCall(nil), timers...)
	timersMu.Unlock()
	if len(captured) != 2 || captured[0].delay != pluginSlotBlankAfter || captured[1].delay != pluginSlotDestroyAfter {
		t.Fatalf("回收定时器延迟异常: %+v", captured)
	}
	if blank, destroy := pluginSlotRecycleDue(st, base.Add(31*time.Second)); !blank || destroy {
		t.Fatalf("31s 应 blank 不 destroy: blank=%v destroy=%v", blank, destroy)
	}
	if blank, destroy := pluginSlotRecycleDue(st, base.Add(6*time.Minute)); !blank || !destroy {
		t.Fatalf("6min 应 blank+destroy: blank=%v destroy=%v", blank, destroy)
	}

	// 重新可见后，旧定时器回调必须因代次失效而无效果（不能误回收活动槽）。
	ctrl.setPluginSlot(visibleReq)
	nowNs.Store(base.Add(time.Hour).UnixNano())
	for _, tc := range captured {
		tc.fn()
	}
	st, _ = ctrl.pluginSlotSnapshot()
	if !st.Visible {
		t.Fatalf("旧定时器不应回收可见槽: %+v", st)
	}
	// 定时回调本身不得 panic（无窗口环境）且状态保持一致。
	if blank, destroy := pluginSlotRecycleDue(st, time.Unix(0, nowNs.Load())); blank || destroy {
		t.Fatalf("可见槽永不回收: blank=%v destroy=%v", blank, destroy)
	}
}

// TestPluginSlotConcurrentAccessRace 并发上报矩形/快照/隐藏，-race 下验证槽状态无竞争。
func TestPluginSlotConcurrentAccessRace(t *testing.T) {
	ctrl, _, _ := newPluginWiringController(t)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				ctrl.setPluginSlot(facade.PluginSlotRequest{
					PluginID: plugin.BuiltinQuickNoteID, PageID: "board", Page: "board.html",
					X: float64(i), Y: 10, Width: 200, Height: 120, Visible: i%2 == 0,
				})
				_, _ = ctrl.pluginSlotSnapshot()
			}
		}(g)
	}
	wg.Wait()
	ctrl.cleanupPluginSlot()
	st, wv := ctrl.pluginSlotSnapshot()
	if wv != nil {
		t.Fatalf("cleanup 后不应残留插件槽 WebView")
	}
	_ = st
}

func TestPluginNavAllowed(t *testing.T) {
	id := "dev.assetry.quicknote"
	cases := []struct {
		url  string
		want bool
	}{
		{"assetry-plugin://dev.assetry.quicknote/board.html", true},
		{"assetry-plugin://dev.assetry.quicknote/__host/sdk.js", true},
		{"about:blank", true},
		{"assetry-plugin://dev.evil.test/x.html", false},
		{"assetry-app://app/", false},
		{"assetry-media://item/ABC", false},
		{"https://example.com/", false},
		{"http://127.0.0.1:41627/", false},
	}
	for _, tc := range cases {
		if got := pluginNavAllowed(tc.url, id); got != tc.want {
			t.Errorf("pluginNavAllowed(%q) = %v, want %v", tc.url, got, tc.want)
		}
	}
}

func writeExternalTestPlugin(t *testing.T, hubDir, pluginID, manifestJSON string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(hubDir, ".assetry", "plugins", pluginID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifestJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		target := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestFacadePluginManagementIPCAndUninstallKeepsAssets(t *testing.T) {
	ctrl, hubDir, backend := newPluginWiringController(t)
	ctx := context.Background()
	svc := ctrl.buildFacadeService()

	// 插件列表：内置快捷便签开箱可见且默认启用，含侧栏页贡献。
	list, err := svc.ListPlugins(ctx)
	if err != nil {
		t.Fatalf("ListPlugins 失败: %v", err)
	}
	var quick *facade.PluginInfoDTO
	for i := range list {
		if list[i].ID == plugin.BuiltinQuickNoteID {
			quick = &list[i]
		}
	}
	if quick == nil {
		t.Fatalf("列表缺少内置快捷便签: %+v", list)
	}
	if !quick.Enabled || quick.Source != "builtin" || len(quick.SidebarPages) != 1 || quick.SidebarPages[0].ID != "board" {
		t.Fatalf("快捷便签 DTO 异常: %+v", quick)
	}

	// 启停往返（内置插件停用保留授权快照，再启用恢复）。
	disabled, err := svc.DisablePlugin(ctx, plugin.BuiltinQuickNoteID)
	if err != nil || disabled.Enabled {
		t.Fatalf("DisablePlugin 异常: %+v err=%v", disabled, err)
	}
	enabled, err := svc.EnablePlugin(ctx, facade.EnablePluginRequest{PluginID: plugin.BuiltinQuickNoteID, Permissions: quick.Permissions})
	if err != nil || !enabled.Enabled {
		t.Fatalf("EnablePlugin 异常: %+v err=%v", enabled, err)
	}

	// 外部插件：扫描发现（默认停用）→ 挂载视图绑定往返。
	manifest := `{
	  "manifestVersion": 1,
	  "id": "dev.test.mountview",
	  "name": "挂载视图测试",
	  "version": "1.0.0",
	  "minHostVersion": "0.1.0-alpha",
	  "permissions": ["kv:own"],
	  "contributes": {
	    "mountViews": [{"id": "board", "title": "简报板", "page": "view.html", "match": {"kinds": ["text"]}}],
	    "inspectorSections": [{"id": "extra", "title": "扩展卡", "page": "view.html", "match": {"kinds": ["text"]}, "height": {"min": 120, "max": 320}}]
	  }
	}`
	extDir := writeExternalTestPlugin(t, hubDir, "dev.test.mountview", manifest, map[string]string{
		"view.html": "<!doctype html><title>view</title>",
	})
	list, err = svc.RescanPlugins(ctx)
	if err != nil {
		t.Fatalf("RescanPlugins 失败: %v", err)
	}
	var extDTO *facade.PluginInfoDTO
	for i := range list {
		if list[i].ID == "dev.test.mountview" {
			extDTO = &list[i]
		}
	}
	if extDTO == nil || extDTO.Enabled || len(extDTO.MountViews) != 1 || len(extDTO.InspectorSections) != 1 {
		t.Fatalf("外部插件扫描结果异常: %+v", extDTO)
	}
	mounts := ctrl.store.Mounts()
	if len(mounts) == 0 {
		t.Fatal("无挂载可测绑定")
	}
	mountUID := mounts[0].UID
	if err := svc.SetMountPluginView(ctx, facade.SetMountPluginViewRequest{MountUID: mountUID, ViewKey: "dev.test.mountview/board"}); err != nil {
		t.Fatalf("SetMountPluginView 失败: %v", err)
	}
	gotKey, err := svc.GetMountPluginView(ctx, mountUID)
	if err != nil || gotKey != "dev.test.mountview/board" {
		t.Fatalf("GetMountPluginView 异常: %q err=%v", gotKey, err)
	}

	// 卸载：目录与私有数据走注入废纸篓（测试替身），已沉淀资产文件不受影响。
	created, err := backend.CreateTextAsset(ctx, plugin.CreateTextAssetRequest{
		Target: "inbox", Name: "卸载保留资产.md", Content: "keep me\n", Kind: "text",
	})
	if err != nil {
		t.Fatalf("CreateTextAsset 失败: %v", err)
	}
	item, err := ctrl.findPluginItem(created.UID)
	if err != nil {
		t.Fatalf("找不到保留资产: %v", err)
	}
	inbox, _ := ctrl.store.InboxMount()
	assetAbs := filepath.Join(inbox.RootPath, filepath.FromSlash(item.RelativePath))

	trashDir := filepath.Join(t.TempDir(), "trash")
	ctrl.pluginTrashOverride = func(p string) error {
		if _, err := os.Stat(p); err != nil {
			return nil
		}
		if err := os.MkdirAll(trashDir, 0o755); err != nil {
			return err
		}
		return os.Rename(p, filepath.Join(trashDir, filepath.Base(p)+".bak"))
	}
	if err := svc.UninstallPlugin(ctx, facade.UninstallPluginRequest{PluginID: "dev.test.mountview", RemoveData: true}); err != nil {
		t.Fatalf("UninstallPlugin 失败: %v", err)
	}
	if _, err := os.Stat(extDir); !os.IsNotExist(err) {
		t.Fatalf("卸载后插件目录应已移走，stat err=%v", err)
	}
	if _, err := os.Stat(assetAbs); err != nil {
		t.Fatalf("卸载不应触碰已沉淀资产文件: %v", err)
	}
	list, err = svc.ListPlugins(ctx)
	if err != nil {
		t.Fatalf("卸载后 ListPlugins 失败: %v", err)
	}
	for _, dto := range list {
		if dto.ID == "dev.test.mountview" {
			t.Fatalf("卸载后列表不应包含该插件: %+v", dto)
		}
	}

	// SetPluginSlot 经 facade 主线程投递后槽状态可见。
	if err := svc.SetPluginSlot(ctx, facade.PluginSlotRequest{
		PluginID: plugin.BuiltinQuickNoteID, PageID: "board", Page: "board.html",
		X: 10, Y: 20, Width: 300, Height: 200, Visible: true,
	}); err != nil {
		t.Fatalf("SetPluginSlot 失败: %v", err)
	}
	st, _ := ctrl.pluginSlotSnapshot()
	if !st.Visible || st.Width != 300 {
		t.Fatalf("槽状态未生效: %+v", st)
	}
}

func TestPluginBackendCreateTextRecordsOwnedSynchronously(t *testing.T) {
	ctrl, _, backend := newPluginWiringController(t)
	mgr := ctrl.currentPluginManager()
	id := plugin.BuiltinQuickNoteID
	created, err := backend.CreateTextAsset(context.Background(), plugin.CreateTextAssetRequest{
		PluginID: id, Target: "inbox", Name: "同步登记便签.md", Content: "sync owned body\n", Kind: "text",
	})
	if err != nil {
		t.Fatalf("CreateTextAsset 失败: %v", err)
	}
	// 后端回调返回后归属必须已在同一主线程回调内登记（无 RPC 层后补窗口）。
	if !mgr.Owns(id, created.UID) {
		t.Fatalf("主线程提交落库的同一回调内应已登记归属 uid=%s", created.UID)
	}
}

func TestPluginSlotContainsRadiiAndOverlayToasts(t *testing.T) {
	ctrl, _, _ := newPluginWiringController(t)
	svc := ctrl.buildFacadeService()
	ctx := context.Background()

	if err := svc.SetPluginSlot(ctx, facade.PluginSlotRequest{
		PluginID: plugin.BuiltinDiaryID, PageID: "diary", Page: "index.html",
		X: 240, Y: 96, Width: 760, Height: 600, Radii: [4]float64{0, 0, 14, 0}, Visible: true,
	}); err != nil {
		t.Fatalf("SetPluginSlot 失败: %v", err)
	}
	st, _ := ctrl.pluginSlotSnapshot()
	if st.Radii != [4]float64{0, 0, 14, 0} {
		t.Fatalf("槽圆角未保留: %+v", st.Radii)
	}
	if !pluginSlotContains(st, 300, 200) {
		t.Fatal("槽内部坐标应命中 pluginSlotContains")
	}
	if pluginSlotContains(st, 100, 200) || pluginSlotContains(st, 300, 50) {
		t.Fatal("槽外部坐标不应命中 pluginSlotContains")
	}
	hidden := st
	hidden.Visible = false
	if pluginSlotContains(hidden, 300, 200) {
		t.Fatal("隐藏槽不应吞掉文件拖放")
	}

	// 原生顶层 Toast 同步与清空（避免被原生 WebView 遮挡）
	want := []facade.OverlayToastDTO{{ID: 7, Message: "保存失败", ShowUndo: false}}
	if err := svc.SetOverlayToasts(ctx, want); err != nil {
		t.Fatalf("SetOverlayToasts 失败: %v", err)
	}
	got := ctrl.overlayToastsSnapshot()
	if len(got) != 1 || got[0].ID != 7 || got[0].Message != "保存失败" {
		t.Fatalf("overlayToasts 同步异常: %+v", got)
	}
	if err := svc.SetOverlayToasts(ctx, nil); err != nil {
		t.Fatalf("清空 overlayToasts 失败: %v", err)
	}
	if len(ctrl.overlayToastsSnapshot()) != 0 {
		t.Fatal("清空后 overlayToasts 应为空")
	}

	// 原生顶层悬浮标签同步与清空（插件主页面贴实嵌入，绝不遮挡主窗悬浮标签）
	wantTip := facade.OverlayTooltipDTO{Visible: true, Text: "日记", X: 54, Y: 168}
	if err := svc.SetOverlayTooltip(ctx, wantTip); err != nil {
		t.Fatalf("SetOverlayTooltip 失败: %v", err)
	}
	if gotTip := ctrl.overlayTooltipSnapshot(); gotTip != wantTip {
		t.Fatalf("overlayTooltip 同步异常: got=%+v want=%+v", gotTip, wantTip)
	}
	if err := svc.SetOverlayTooltip(ctx, facade.OverlayTooltipDTO{Visible: false}); err != nil {
		t.Fatalf("清空 overlayTooltip 失败: %v", err)
	}
	if gotTip := ctrl.overlayTooltipSnapshot(); gotTip.Visible || gotTip.Text != "" {
		t.Fatalf("清空后 overlayTooltip 应为空: %+v", gotTip)
	}

	// 验证原生文件拖放管线：合法图片落入日记 _assets，不支持文件返回可读错误
	diaryDir := t.TempDir()
	mgr := ctrl.currentPluginManager()
	mgr.SetDiaryDir(diaryDir)
	srcImg := filepath.Join(t.TempDir(), "drop-from-finder.png")
	if err := os.WriteFile(srcImg, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, 0o644); err != nil {
		t.Fatal(err)
	}
	srcPdf := filepath.Join(t.TempDir(), "not-image.pdf")
	if err := os.WriteFile(srcPdf, []byte("%PDF"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel, n, err := mgr.SaveDiaryAssetFile(srcImg)
	if err != nil || n != 8 || !strings.HasPrefix(rel, "_assets/") {
		t.Fatalf("SaveDiaryAssetFile(png) 异常: rel=%q n=%d err=%v", rel, n, err)
	}
	if _, err := os.Stat(filepath.Join(diaryDir, filepath.FromSlash(rel))); err != nil {
		t.Fatalf("落盘后的日记配图不存在: %v", err)
	}
	if _, _, err := mgr.SaveDiaryAssetFile(srcPdf); err == nil {
		t.Fatal("SaveDiaryAssetFile 应拒绝 PDF")
	}
}

func TestBuiltinPluginPondAssets(t *testing.T) {
	ctrl, _, _ := newPluginWiringController(t)
	h := ctrl.pluginHandlerFor(ctrl.currentPluginManager())
	for _, id := range []string{plugin.BuiltinDiaryID, plugin.BuiltinQuickNoteID} {
		for _, path := range []string{"src/styles/ds/colors.css", "src/styles/ds/tokens.css", "src/assets/fonts/inter-variable.woff2", "pond.js"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "assetry-plugin://"+id+"/"+path, nil))
			if w.Code != 200 || w.Body.Len() == 0 {
				t.Errorf("%s/%s 资源不可用 %d", id, path, w.Code)
			}
		}
	}
}
