package plugin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupHandler(t *testing.T, backend *fakeBackend) (*Manager, *Handler, string) {
	t.Helper()
	hub := t.TempDir()
	mgr := newTestManager(t, hub, backend)
	h := NewHandler(mgr, handlerIdentity)
	return mgr, h, hub
}

func TestRPCKVHappyPath(t *testing.T) {
	backend := newFakeBackend()
	_, h, _ := setupHandler(t, backend)
	id := BuiltinQuickNoteID

	code, env := postRPC(t, h, id, id, "kv.set", map[string]any{"key": "notes", "value": []any{map[string]any{"text": "你好"}}})
	if code != 200 || !env.OK {
		t.Fatalf("kv.set 失败 code=%d env=%+v", code, env)
	}
	code, env = postRPC(t, h, id, id, "kv.get", map[string]any{"key": "notes"})
	if code != 200 || !env.OK {
		t.Fatalf("kv.get 失败 code=%d env=%+v", code, env)
	}
	resultJSON, _ := json.Marshal(env.Result)
	if !strings.Contains(string(resultJSON), `"found":true`) || !strings.Contains(string(resultJSON), "你好") {
		t.Fatalf("kv.get 结果异常: %s", resultJSON)
	}
	code, env = postRPC(t, h, id, id, "kv.list", map[string]any{"prefix": "no"})
	if code != 200 || !env.OK {
		t.Fatalf("kv.list 失败: %+v", env)
	}
	code, env = postRPC(t, h, id, id, "host.info", map[string]any{})
	if code != 200 || !env.OK {
		t.Fatalf("host.info 失败: %+v", env)
	}
}

func TestRPCOpenSidebarPageValidatesManifest(t *testing.T) {
	backend := newFakeBackend()
	_, h, _ := setupHandler(t, backend)
	id := BuiltinQuickNoteID
	// 合法侧栏页 id=board（便签板）：应回调宿主 OpenSidebarPage。
	code, env := postRPC(t, h, id, id, "ui.openSidebarPage", map[string]any{"pageId": "board"})
	if code != 200 || !env.OK {
		t.Fatalf("ui.openSidebarPage(board) 应成功，code=%d env=%+v", code, env)
	}
	if len(backend.sidebarOpened) != 1 || backend.sidebarOpened[0] != id+"/board" {
		t.Fatalf("宿主未收到打开侧栏页回调: %v", backend.sidebarOpened)
	}
	// 未声明的 pageId 应被拒绝且不回调。
	code, env = postRPC(t, h, id, id, "ui.openSidebarPage", map[string]any{"pageId": "not-declared"})
	if code != http.StatusBadRequest || env.OK || len(backend.sidebarOpened) != 1 {
		t.Fatalf("未声明 pageId 应 400 且不回调，code=%d env=%+v opened=%v", code, env, backend.sidebarOpened)
	}
}

func TestRPCRejectsForgedIdentity(t *testing.T) {
	_, h, _ := setupHandler(t, newFakeBackend())
	// 调用页登记为 dev.evil.test，却请求 quicknote 的 host —— 跨插件伪造写请求。
	code, env := postRPC(t, h, BuiltinQuickNoteID, "dev.evil.test", "kv.set", map[string]any{"key": "x", "value": 1})
	if code != http.StatusForbidden || env.OK {
		t.Fatalf("伪造身份应 403，code=%d env=%+v", code, env)
	}
}

func TestRPCDisabledPluginForbidden(t *testing.T) {
	backend := newFakeBackend()
	hub := t.TempDir()
	writeExternalPlugin(t, hub, "dev.test.off", baseManifestMap("dev.test.off"), nil)
	mgr := newTestManager(t, hub, backend)
	h := NewHandler(mgr, handlerIdentity)
	code, env := postRPC(t, h, "dev.test.off", "dev.test.off", "kv.get", map[string]any{"key": "x"})
	if code != http.StatusForbidden || env.Error == nil || env.Error.Code != CodeHostUnavailable {
		t.Fatalf("未启用插件应 403 host_unavailable，code=%d env=%+v", code, env)
	}
}

func TestRPCPermissionDenied(t *testing.T) {
	_, h, _ := setupHandler(t, newFakeBackend())
	// quicknote 未声明 assets:read。
	code, env := postRPC(t, h, BuiltinQuickNoteID, BuiltinQuickNoteID, "assets.search", map[string]any{"query": "x"})
	if code != http.StatusForbidden || env.Error == nil || env.Error.Code != CodePermissionDenied {
		t.Fatalf("缺权限应 permission_denied，code=%d env=%+v", code, env)
	}
}

func TestRPCInvalidParamsAndQuotaAndConflict(t *testing.T) {
	_, h, _ := setupHandler(t, newFakeBackend())
	id := BuiltinQuickNoteID

	code, env := postRPC(t, h, id, id, "kv.set", map[string]any{"key": "x"})
	if code != http.StatusBadRequest || env.Error.Code != CodeInvalidParams {
		t.Fatalf("缺 value 应 invalid_params，code=%d env=%+v", code, env)
	}
	big := strings.Repeat("a", 70*1024)
	code, env = postRPC(t, h, id, id, "kv.set", map[string]any{"key": "big", "value": big})
	if code != http.StatusTooManyRequests || env.Error.Code != CodeQuotaExceeded {
		t.Fatalf("超额 value 应 quota_exceeded，code=%d env=%+v", code, env)
	}
	code, _ = postRPC(t, h, id, id, "kv.set", map[string]any{"key": "c", "value": 1})
	if code != 200 {
		t.Fatal("预置失败")
	}
	code, env = postRPC(t, h, id, id, "kv.transact", map[string]any{
		"ops":        []any{map[string]any{"op": "set", "key": "c2", "value": 2}},
		"ifRevision": 999,
	})
	if code != http.StatusConflict || env.Error.Code != CodeConflict {
		t.Fatalf("过期 revision 应 conflict，code=%d env=%+v", code, env)
	}
	code, env = postRPC(t, h, id, id, "no.such.method", map[string]any{})
	if env.Error == nil || env.Error.Code != CodeInvalidParams {
		t.Fatalf("未知方法应 invalid_params: code=%d env=%+v", code, env)
	}
}

func TestRPCRateLimited(t *testing.T) {
	_, h, _ := setupHandler(t, newFakeBackend())
	id := BuiltinQuickNoteID
	limited := false
	for i := 0; i < 160; i++ {
		code, env := postRPC(t, h, id, id, "kv.get", map[string]any{"key": "x"})
		if code == http.StatusTooManyRequests && env.Error != nil && env.Error.Code == CodeRateLimited {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("突发 100 后应触发 rate_limited（50 rps / burst 100）")
	}
}

func TestRPCAssetsCreateAndOwnedGuard(t *testing.T) {
	backend := newFakeBackend()
	mgr, h, _ := setupHandler(t, backend)
	id := BuiltinQuickNoteID

	code, env := postRPC(t, h, id, id, "assets.createText", map[string]any{
		"target": "inbox", "name": "便签-20261210-120000.md", "content": "# 便签\n正文", "kind": "text",
	})
	if code != 200 || !env.OK {
		t.Fatalf("createText 应成功 code=%d env=%+v", code, env)
	}
	if backend.createdReq == nil || backend.createdReq.Target != "inbox" {
		t.Fatalf("宿主未收到 createText: %+v", backend.createdReq)
	}
	if !mgr.Owns(id, backend.createdUID) {
		t.Fatal("创建成功后应登记 owned.json")
	}
	// 更新己方条目成功。
	code, env = postRPC(t, h, id, id, "assets.updateText", map[string]any{
		"uid": backend.createdUID, "content": "新正文",
		"expected": map[string]any{"sha256": "abc", "size": 3, "mtimeNs": "1"},
	})
	if code != 200 || !env.OK {
		t.Fatalf("updateText 己方应成功 code=%d env=%+v", code, env)
	}
	// 更新他人条目拒绝。
	code, env = postRPC(t, h, id, id, "assets.updateText", map[string]any{
		"uid": "SOMEONE-ELSE-UID", "content": "篡改",
		"expected": map[string]any{"sha256": "abc"},
	})
	if code != http.StatusForbidden || env.Error.Code != CodePermissionDenied {
		t.Fatalf("越权更新应 permission_denied，code=%d env=%+v", code, env)
	}
	// 目标不在白名单拒绝。
	code, env = postRPC(t, h, id, id, "assets.createText", map[string]any{
		"target": "mount-other", "name": "x.md", "content": "y", "kind": "text",
	})
	if env.Error == nil || env.Error.Code != CodePermissionDenied {
		t.Fatalf("白名单外目标应 permission_denied，code=%d env=%+v", code, env)
	}
	// 文件名路径穿越拒绝。
	code, _ = postRPC(t, h, id, id, "assets.createText", map[string]any{
		"target": "inbox", "name": "../evil.md", "content": "y", "kind": "text",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("穿越文件名应 invalid_params，code=%d", code)
	}
}

func TestRPCSearchLimitClampedAndNoAbsPath(t *testing.T) {
	backend := newFakeBackend()
	// 用声明了 assets:read 的外部插件验证限额钳制。
	hub := t.TempDir()
	m := baseManifestMap("dev.test.reader")
	m["permissions"] = []string{"assets:read", "kv:own"}
	writeExternalPlugin(t, hub, "dev.test.reader", m, nil)
	mgr := newTestManager(t, hub, backend)
	if err := mgr.Enable("dev.test.reader", nil); err != nil {
		t.Fatal(err)
	}
	h2 := NewHandler(mgr, handlerIdentity)
	code, env := postRPC(t, h2, "dev.test.reader", "dev.test.reader", "assets.search", map[string]any{"query": "x", "limit": 500})
	if code != 200 || !env.OK {
		t.Fatalf("search 应成功 code=%d env=%+v", code, env)
	}
	if backend.lastSearchLimit != 100 {
		t.Fatalf("limit 应钳制到 100，实际 %d", backend.lastSearchLimit)
	}
	resultJSON, _ := json.Marshal(env.Result)
	if strings.Contains(string(resultJSON), "/Users/") || strings.Contains(string(resultJSON), "/Volumes/") {
		t.Fatalf("检索结果严禁泄露绝对路径: %s", resultJSON)
	}
	if !strings.Contains(string(resultJSON), "inbox/a.md") {
		t.Fatalf("应返回相对路径: %s", resultJSON)
	}
}

func TestRPCNotchBadgeAndUI(t *testing.T) {
	backend := newFakeBackend()
	mgr, h, _ := setupHandler(t, backend)
	id := BuiltinQuickNoteID
	code, env := postRPC(t, h, id, id, "notch.setBadge", map[string]any{"key": "compose", "count": 2})
	if code != 200 || !env.OK {
		t.Fatalf("setBadge 应成功: code=%d env=%+v", code, env)
	}
	st, ok := mgr.EntryRuntimeState("dev.assetry.quicknote:compose")
	if !ok || st.Badge == nil || *st.Badge != 2 {
		t.Fatalf("角标未同步到运行时状态: %+v ok=%v", st, ok)
	}
	code, _ = postRPC(t, h, id, id, "notch.setSummary", map[string]any{"key": "compose", "summary": "2 条待沉淀"})
	if code != 200 {
		t.Fatal("setSummary 应成功")
	}
	code, _ = postRPC(t, h, id, id, "ui.toast", map[string]any{"text": "已保存"})
	if code != 200 || len(backend.toasts) == 0 {
		t.Fatal("ui.toast 应到达宿主")
	}
	code, _ = postRPC(t, h, id, id, "ui.resize", map[string]any{"height": 480})
	if code != 200 || len(backend.resized) == 0 || backend.resized[0] != 480 {
		t.Fatal("ui.resize 应到达宿主")
	}
}

func TestStaticServingCSPAndTraversal(t *testing.T) {
	_, h, hub := setupHandler(t, newFakeBackend())
	id := BuiltinQuickNoteID

	req := httptest.NewRequest(http.MethodGet, "assetry-plugin://"+id+"/mini.html", nil)
	req.Host = id
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("mini.html 应 200，得到 %d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != PluginCSP {
		t.Fatalf("CSP 头不符:\n got=%q\nwant=%q", got, PluginCSP)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("应有 nosniff 头")
	}
	body := rec.Body.String()
	if strings.Contains(body, "<script>") && !strings.Contains(body, `<script src=`) {
		t.Fatal("样板页面不应含内联脚本")
	}
	if !strings.Contains(body, "/__host/sdk.js") {
		t.Fatal("页面应加载 Host SDK")
	}

	// 路径穿越：构造含 .. 的 Path（NewRequest 会规范化，手动改回）。
	req2 := httptest.NewRequest(http.MethodGet, "assetry-plugin://"+id+"/x.html", nil)
	req2.Host = id
	req2.URL.Path = "/../manifest.json"
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code == 200 {
		t.Fatal("路径穿越不应返回 200")
	}
	// 白名单外扩展名拒绝。
	req3 := httptest.NewRequest(http.MethodGet, "assetry-plugin://"+id+"/evil.exe", nil)
	req3.Host = id
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code == 404 {
		// 预期
	} else {
		t.Fatalf("白名单外类型应 404，得到 %d", rec3.Code)
	}
	_ = hub
}

func TestSDKScriptServed(t *testing.T) {
	_, h, _ := setupHandler(t, newFakeBackend())
	id := BuiltinQuickNoteID
	req := httptest.NewRequest(http.MethodGet, "assetry-plugin://"+id+"/__host/sdk.js", nil)
	req.Host = id
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("sdk.js 应 200，得到 %d", rec.Code)
	}
	for _, want := range []string{"window.assetry", "kv.transact", "assets.createText", "notch.setBadge", "__host/v1/rpc"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("SDK 缺 %q", want)
		}
	}
	if rec.Header().Get("Content-Security-Policy") != PluginCSP {
		t.Fatal("SDK 响应应带 CSP 头")
	}
}

func TestMediaRequiresReadPermAndDowngradesDangerous(t *testing.T) {
	backend := newFakeBackend()
	hub := t.TempDir()
	m := baseManifestMap("dev.test.reader")
	m["permissions"] = []string{"assets:read", "kv:own"}
	writeExternalPlugin(t, hub, "dev.test.reader", m, nil)
	mgr := newTestManager(t, hub, backend)
	if err := mgr.Enable("dev.test.reader", nil); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(mgr, handlerIdentity)

	picPath := filepath.Join(t.TempDir(), "pic.png")
	if err := os.WriteFile(picPath, []byte{0x89, 0x50, 0x4E, 0x47}, 0o644); err != nil {
		t.Fatal(err)
	}
	backend.mediaFiles["item/UID1"] = picPath
	// quicknote 无 assets:read → 403（即便身份合法）。
	_, hBuiltin, _ := setupHandler(t, backend)
	req := httptest.NewRequest(http.MethodGet, "assetry-plugin://"+BuiltinQuickNoteID+"/__media/item/UID1", nil)
	req.Host = BuiltinQuickNoteID
	req = req.WithContext(withCaller(req.Context(), BuiltinQuickNoteID))
	rec := httptest.NewRecorder()
	hBuiltin.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("无 assets:read 媒体应 403，得到 %d", rec.Code)
	}
	// reader 有权限 → 200 + nosniff。
	req2 := httptest.NewRequest(http.MethodGet, "assetry-plugin://dev.test.reader/__media/item/UID1", nil)
	req2.Host = "dev.test.reader"
	req2 = req2.WithContext(withCaller(req.Context(), "dev.test.reader"))
	req2 = req2.WithContext(withCaller(req2.Context(), "dev.test.reader"))
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != 200 {
		t.Fatalf("有权限媒体应 200，得到 %d body=%s", rec2.Code, rec2.Body.String())
	}
	if rec2.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("媒体应带 nosniff")
	}
	// 危险 Web 资产降级 text/plain。
	htmlPath := filepath.Join(t.TempDir(), "evil.html")
	if err := os.WriteFile(htmlPath, []byte("<html><script>alert(1)</script></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	backend.mediaFiles["item/UID2"] = htmlPath
	req3 := httptest.NewRequest(http.MethodGet, "assetry-plugin://dev.test.reader/__media/item/UID2", nil)
	req3.Host = "dev.test.reader"
	req3 = req3.WithContext(withCaller(req3.Context(), "dev.test.reader"))
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != 200 {
		t.Fatalf("危险资产应降级输出而非拒绝，得到 %d", rec3.Code)
	}
	if ct := rec3.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("危险资产应降级 text/plain，得到 %q", ct)
	}
	// 伪造身份媒体拒绝。
	req4 := httptest.NewRequest(http.MethodGet, "assetry-plugin://dev.test.reader/__media/item/UID1", nil)
	req4.Host = "dev.test.reader"
	req4 = req4.WithContext(withCaller(req4.Context(), "dev.evil.test"))
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusForbidden {
		t.Fatalf("伪造身份媒体应 403，得到 %d", rec4.Code)
	}
}

func TestExternalStaticSymlinkRejected(t *testing.T) {
	backend := newFakeBackend()
	hub := t.TempDir()
	dir := writeExternalPlugin(t, hub, "dev.test.reader", baseManifestMap("dev.test.reader"), nil)
	// 在插件目录内放一个符号链接文件指向外部（绕过扫描期检查的运行时逃逸）。
	outside := filepath.Join(t.TempDir(), "secret.html")
	if err := os.WriteFile(outside, []byte("TOPSECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "leak.html")); err != nil {
		t.Fatal(err)
	}
	mgr := newTestManager(t, hub, backend)
	// 扫描期会拒此插件（目录内符号链接）——静态层同样不得漏出。
	if err := mgr.Enable("dev.test.reader", nil); err != nil {
		// 加载失败时 Enable 报错，同样证明被拒；静态请求应非 200。
		t.Logf("扫描期已拒符号链接插件（预期路径）: %v", err)
	}
	h := NewHandler(mgr, handlerIdentity)
	req := httptest.NewRequest(http.MethodGet, "assetry-plugin://dev.test.reader/leak.html", nil)
	req.Host = "dev.test.reader"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code == 200 || strings.Contains(rec.Body.String(), "TOPSECRET") {
		t.Fatalf("符号链接静态文件严禁漏出，code=%d", rec.Code)
	}
}

func TestContentRulesJSONBlocksExternal(t *testing.T) {
	js := BuildPluginContentRulesJSON()
	var rules []map[string]any
	if err := json.Unmarshal([]byte(js), &rules); err != nil {
		t.Fatal(err)
	}
	if len(rules) < 6 {
		t.Fatalf("应至少 6 条阻断规则，得到 %d: %s", len(rules), js)
	}
	for _, frag := range []string{"http://", "https://", "ws://", "wss://", "assetry-app://", "assetry-media://"} {
		if !strings.Contains(js, frag) {
			t.Fatalf("Content Rules 缺 %q: %s", frag, js)
		}
	}
}

func TestRPCNotchBadgeRejectsForgedKeys(t *testing.T) {
	backend := newFakeBackend()
	mgr, h, _ := setupHandler(t, backend)
	id := BuiltinQuickNoteID
	for _, forged := range []string{
		"builtin:journal",               // 内置完整键伪造
		"dev.other.plugin:compose",      // 他家插件完整键伪造
		"dev.assetry.quicknote:compose", // 自家完整键也不放行（只收裸 ID）
		"not-declared",                  // 未声明条目
	} {
		code, env := postRPC(t, h, id, id, "notch.setBadge", map[string]any{"key": forged, "count": 9})
		if code != http.StatusBadRequest || env.Error == nil || env.Error.Code != CodeInvalidParams {
			t.Fatalf("伪造键 %q 应 invalid_params，code=%d env=%+v", forged, code, env)
		}
	}
	for _, forged := range []string{"builtin:journal", "dev.other.plugin:compose"} {
		code, env := postRPC(t, h, id, id, "notch.setSummary", map[string]any{"key": forged, "summary": "伪造摘要"})
		if code != http.StatusBadRequest || env.Error == nil || env.Error.Code != CodeInvalidParams {
			t.Fatalf("伪造摘要键 %q 应 invalid_params，code=%d env=%+v", forged, code, env)
		}
		if _, ok := mgr.EntryRuntimeState(forged); ok {
			t.Fatalf("伪造键 %q 绝不能写入 runtime", forged)
		}
	}
	// 合法裸 ID 仍可写且只落自家规范键。
	code, env := postRPC(t, h, id, id, "notch.setBadge", map[string]any{"key": "compose", "count": 4})
	if code != 200 || !env.OK {
		t.Fatalf("合法裸 ID 应成功，code=%d env=%+v", code, env)
	}
	if st, ok := mgr.EntryRuntimeState("dev.assetry.quicknote:compose"); !ok || st.Badge == nil || *st.Badge != 4 {
		t.Fatalf("合法角标应落自家规范键: %+v ok=%v", st, ok)
	}
}

func TestRPCNotchBadgeRequiresDeclaredBadgeFlag(t *testing.T) {
	backend := newFakeBackend()
	hub := t.TempDir()
	m := baseManifestMap("dev.test.nobadge")
	m["permissions"] = []string{"kv:own", "notch:badge"}
	contrib, _ := m["contributes"].(map[string]any)
	entry := map[string]any{
		"id": "quiet", "title": "安静入口", "icon": "icon.svg",
		"action":       map[string]any{"type": "mini", "page": "mini.html", "width": 320, "height": 400},
		"defaultStyle": map[string]any{"size": "M", "skin": "minimal"},
		"badge":        false,
	}
	contrib["notchEntries"] = []any{entry}
	writeExternalPlugin(t, hub, "dev.test.nobadge", m, nil)
	mgr := newTestManager(t, hub, backend)
	if err := mgr.Enable("dev.test.nobadge", nil); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(mgr, handlerIdentity)
	code, env := postRPC(t, h, "dev.test.nobadge", "dev.test.nobadge", "notch.setBadge", map[string]any{"key": "quiet", "count": 1})
	if code != http.StatusBadRequest || env.Error == nil || env.Error.Code != CodeInvalidParams {
		t.Fatalf("未声明 badge 的条目设置角标应 invalid_params，code=%d env=%+v", code, env)
	}
	// 管理器层未声明键直写同样不得建运行时项（防无界增长）。
	count := 7
	mgr.SetEntryBadge("dev.evil.test:ghost", &count)
	if _, ok := mgr.EntryRuntimeState("dev.evil.test:ghost"); ok {
		t.Fatal("未声明条目键绝不能写入 runtime")
	}
	mgr.SetEntrySummary("builtin:journal", "伪造", nil)
	if _, ok := mgr.EntryRuntimeState("builtin:journal"); ok {
		t.Fatal("未登记内置键绝不能由插件侧直写 runtime")
	}
}

func TestMapBackendErrSanitizesUnknownErrors(t *testing.T) {
	leaky := &os.PathError{Op: "open", Path: "/Users/secret/assetry/index.db", Err: os.ErrPermission}
	mapped := mapBackendErr(leaky)
	if mapped.Code != CodeHostUnavailable {
		t.Fatalf("未知错误应映射 host_unavailable，实际 %s", mapped.Code)
	}
	if strings.Contains(mapped.Message, "/Users/secret") || strings.Contains(mapped.Message, "index.db") {
		t.Fatalf("错误消息绝不能泄露磁盘绝对路径: %q", mapped.Message)
	}
	// RPC 层同样脱敏（经真实后端错误返回）。
	backend := newFakeBackend()
	backend.getErr = leaky
	hub := t.TempDir()
	m := baseManifestMap("dev.test.reader2")
	m["permissions"] = []string{"assets:read", "kv:own"}
	writeExternalPlugin(t, hub, "dev.test.reader2", m, nil)
	mgr := newTestManager(t, hub, backend)
	if err := mgr.Enable("dev.test.reader2", nil); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(mgr, handlerIdentity)
	_, env := postRPC(t, h, "dev.test.reader2", "dev.test.reader2", "assets.get", map[string]any{"uid": "01ARZ3NDEKTSV4RRFFQ69G5FAV"})
	if env.Error == nil {
		t.Fatalf("应返回结构化错误: %+v", env)
	}
	if strings.Contains(env.Error.Message, "/Users/secret") || strings.Contains(env.Error.Message, "index.db") {
		t.Fatalf("RPC 错误绝不能泄露磁盘绝对路径: %q", env.Error.Message)
	}
}
