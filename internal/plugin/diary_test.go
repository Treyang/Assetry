package plugin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiaryStoragePreservesFrontmatterAndLegacy(t *testing.T) {
	dir := t.TempDir()
	svc := newDiaryService(dir)
	orig := strings.Join([]string{
		"---",
		"cssclasses:",
		"  - diary",
		"date: 2026-09-10",
		"custom_key: keep-me",
		"tags:",
		"  - 日记",
		"---",
		"",
		"# 2026-09-10 · 星期四",
		"",
		"【今日完成】",
		"旧正文第一行。",
		"",
		"## 卡片",
		"",
		"- 旧卡片",
		"",
		"#学习",
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "2026-09-10.md"), []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}

	// 更新天气：其他 frontmatter 与正文原样保留
	w, err := svc.setWeather("2026-09-10", "晴  6~17°")
	if err != nil || w != "晴 6~17°" {
		t.Fatalf("setWeather 异常: w=%q err=%v", w, err)
	}
	entry, err := svc.readEntry("2026-09-10")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Weather != "晴 6~17°" {
		t.Fatalf("读取天气不匹配: %q", entry.Weather)
	}
	rawAfterWeather, _ := os.ReadFile(filepath.Join(dir, "2026-09-10.md"))
	if !strings.Contains(string(rawAfterWeather), "custom_key: keep-me") || !strings.Contains(string(rawAfterWeather), "【今日完成】") {
		t.Fatalf("天气写入破坏了原有字段或旧正文:\n%s", string(rawAfterWeather))
	}

	// 更新卡片：旧正文保留，卡片与图片引用按原格式落盘
	cards := []diaryCard{
		{Content: "早起跑了三公里\n![](_assets/20260910-080000-abcd.png)", Tags: []string{"#运动", "晨间"}},
		{Content: "   ", Tags: []string{"忽略空卡"}},
	}
	if _, err := svc.writeCards("2026-09-10", cards); err != nil {
		t.Fatal(err)
	}
	rawAfterCards, _ := os.ReadFile(filepath.Join(dir, "2026-09-10.md"))
	got := string(rawAfterCards)
	if !strings.Contains(got, "custom_key: keep-me") || !strings.Contains(got, "weather: \"晴 6~17°\"") {
		t.Fatalf("卡片写入丢失 frontmatter:\n%s", got)
	}
	if !strings.Contains(got, "【今日完成】\n旧正文第一行。") {
		t.Fatalf("卡片写入破坏旧正文:\n%s", got)
	}
	if !strings.Contains(got, "- 早起跑了三公里\n  ![](_assets/20260910-080000-abcd.png)\n\n#运动 #晨间") {
		t.Fatalf("卡片序列化不符合格式:\n%s", got)
	}
	parsed := diaryParseCards(got)
	if len(parsed) != 1 || len(parsed[0].Tags) != 2 || parsed[0].Tags[0] != "运动" {
		t.Fatalf("卡片回读不一致: %+v", parsed)
	}
	if _, err := svc.setWeather("2026-09-10", ""); err != nil {
		t.Fatal(err)
	}
	rawCleared, _ := os.ReadFile(filepath.Join(dir, "2026-09-10.md"))
	if strings.Contains(string(rawCleared), "weather:") {
		t.Fatalf("清空天气应删除 weather 行:\n%s", string(rawCleared))
	}
}

func TestDiaryTagsTodoRangeAndAssetsSecurity(t *testing.T) {
	dir := t.TempDir()
	svc := newDiaryService(dir)

	// 标签 CRUD
	if created, err := svc.addTagName("灵感"); err != nil || !created {
		t.Fatalf("添加标签失败: created=%v err=%v", created, err)
	}
	if created, err := svc.addTagName("灵感"); err != nil || created {
		t.Fatalf("重复标签不应再次创建: created=%v err=%v", created, err)
	}
	if tags := svc.readTags(); len(tags) != 1 || tags[0] != "灵感" {
		t.Fatalf("读取标签异常: %+v", tags)
	}
	if deleted, err := svc.removeTagName("灵感"); err != nil || !deleted {
		t.Fatalf("删除标签失败: deleted=%v err=%v", deleted, err)
	}

	// 待办 CRUD（未完成在前，已完成在后）
	if err := svc.addTodo("2026-09-12", "买牛奶"); err != nil {
		t.Fatal(err)
	}
	if err := svc.addTodo("2026-09-12", "写日记"); err != nil {
		t.Fatal(err)
	}
	if ok, err := svc.toggleTodo("2026-09-12", 0); err != nil || !ok {
		t.Fatalf("切换待办失败: ok=%v err=%v", ok, err)
	}
	td, err := svc.readTodo("2026-09-12")
	if err != nil || len(td.Items) != 2 || td.Items[0].Text != "买牛奶" || td.Items[0].Completed || !td.Items[1].Completed {
		t.Fatalf("待办排序异常: %+v err=%v", td.Items, err)
	}
	if err := svc.updateTodo("2026-09-12", 0, "买燕麦奶"); err != nil {
		t.Fatal(err)
	}
	if err := svc.deleteTodo("2026-09-12", 1); err != nil {
		t.Fatal(err)
	}
	td2, _ := svc.readTodo("2026-09-12")
	if len(td2.Items) != 1 || td2.Items[0].Text != "买燕麦奶" {
		t.Fatalf("更新/删除待办后结果异常: %+v", td2.Items)
	}

	// 区间统计与字数口径（排除【区块】）
	if _, err := svc.writeEntry("2026-09-01", "【工作】\n今天很开心"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.writeEntry("2026-09-02", "继续加油"); err != nil {
		t.Fatal(err)
	}
	r, err := svc.listRange("month", "2026-09-01")
	if err != nil {
		t.Fatal(err)
	}
	if r.Stats.Days != 2 || r.Stats.Chars != 9 || r.Stats.Streak != 2 || r.Stats.Best == nil || r.Stats.Best.Date != "2026-09-01" {
		t.Fatalf("统计口径异常: %+v", r.Stats)
	}

	// 附图上传与越界/符号链接拒绝
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	rel, n, err := svc.saveAsset("shot.png", base64.StdEncoding.EncodeToString(pngBytes))
	if err != nil || n != len(pngBytes) || !strings.HasPrefix(rel, "_assets/") {
		t.Fatalf("saveAsset 异常: rel=%q n=%d err=%v", rel, n, err)
	}
	abs, mime, size, err := svc.resolveAsset(rel)
	realDir, _ := filepath.EvalSymlinks(dir)
	if err != nil || mime != "image/png" || size != int64(len(pngBytes)) || !strings.HasPrefix(abs, filepath.Join(realDir, "_assets")) {
		t.Fatalf("resolveAsset 异常: abs=%q mime=%q size=%d err=%v", abs, mime, size, err)
	}
	for _, bad := range []string{"../2026-09-01.md", "_assets/../2026-09-01.md", "_assets\\foo.png", "2026-09-01.md"} {
		if _, _, _, err := svc.resolveAsset(bad); err == nil {
			t.Fatalf("越界路径 %q 应被拒绝", bad)
		}
	}
	outside := filepath.Join(t.TempDir(), "secret.png")
	_ = os.WriteFile(outside, pngBytes, 0o644)
	_ = os.Symlink(outside, filepath.Join(dir, "_assets", "evil.png"))
	if _, _, _, err := svc.resolveAsset("_assets/evil.png"); err == nil {
		t.Fatal("符号链接附图应被拒绝")
	}

	// SaveAssetFile 直读本地文件（含 HEIC/TIFF），拒绝目录/空文件/不支持格式
	srcDir := t.TempDir()
	heicPath := filepath.Join(srcDir, "IMG_001.HEIC")
	_ = os.WriteFile(heicPath, []byte("fake-heic"), 0o644)
	heicRel, heicSize, err := svc.SaveAssetFile(heicPath)
	if err != nil || heicSize != 9 || !strings.HasSuffix(heicRel, ".heic") {
		t.Fatalf("SaveAssetFile(HEIC) 失败: rel=%q size=%d err=%v", heicRel, heicSize, err)
	}
	tifPath := filepath.Join(srcDir, "scan.tiff")
	_ = os.WriteFile(tifPath, []byte("fake-tiff"), 0o644)
	if relTif, _, err := svc.SaveAssetFile(tifPath); err != nil || !strings.HasSuffix(relTif, ".tiff") {
		t.Fatalf("SaveAssetFile(TIFF) 失败: rel=%q err=%v", relTif, err)
	}
	pdfPath := filepath.Join(srcDir, "doc.pdf")
	_ = os.WriteFile(pdfPath, []byte("%PDF"), 0o644)
	if _, _, err := svc.SaveAssetFile(pdfPath); err == nil {
		t.Fatal("SaveAssetFile 应拒绝 PDF")
	}
	emptyPng := filepath.Join(srcDir, "empty.png")
	_ = os.WriteFile(emptyPng, nil, 0o644)
	if _, _, err := svc.SaveAssetFile(emptyPng); err == nil {
		t.Fatal("SaveAssetFile 应拒绝空文件")
	}
	if _, _, err := svc.SaveAssetFile(srcDir); err == nil {
		t.Fatal("SaveAssetFile 应拒绝目录")
	}
}

func TestDiaryRouteAuthIsolation(t *testing.T) {
	type diaryTestCallerKey struct{}
	withTestCaller := func(ctx context.Context, pid string) context.Context {
		return context.WithValue(ctx, diaryTestCallerKey{}, pid)
	}
	hub := t.TempDir()
	diaryDir := t.TempDir()
	mgr := newTestManager(t, hub, newFakeBackend())
	mgr.SetDiaryDir(diaryDir)
	idFn := func(ctx context.Context) (string, PageContext, bool) {
		pid, _ := ctx.Value(diaryTestCallerKey{}).(string)
		if pid == "" {
			return "", PageContext{}, false
		}
		return pid, PageContext{PluginID: pid}, true
	}
	h := NewHandler(mgr, idFn)

	// 第三方/快捷便签插件不可越权访问 /__diary/*
	reqEvil := httptest.NewRequest(http.MethodGet, "assetry-plugin://"+BuiltinQuickNoteID+"/__diary/meta", nil)
	reqEvil.Host = BuiltinQuickNoteID
	reqEvil = reqEvil.WithContext(withTestCaller(reqEvil.Context(), BuiltinQuickNoteID))
	recEvil := httptest.NewRecorder()
	h.ServeHTTP(recEvil, reqEvil)
	if recEvil.Code != http.StatusForbidden {
		t.Fatalf("非日记插件访问应返回 403，实际 %d", recEvil.Code)
	}

	// 伪造 caller 身份应拒绝
	reqSpoof := httptest.NewRequest(http.MethodGet, "assetry-plugin://"+BuiltinDiaryID+"/__diary/meta", nil)
	reqSpoof.Host = BuiltinDiaryID
	reqSpoof = reqSpoof.WithContext(withTestCaller(reqSpoof.Context(), BuiltinQuickNoteID))
	recSpoof := httptest.NewRecorder()
	h.ServeHTTP(recSpoof, reqSpoof)
	if recSpoof.Code != http.StatusForbidden {
		t.Fatalf("身份不匹配应返回 403，实际 %d", recSpoof.Code)
	}

	// 日记插件本身正常读写
	body := bytes.NewBufferString(`{"date":"2026-10-01","cards":[{"content":"测试卡片","tags":["随记"]}]}`)
	reqPut := httptest.NewRequest(http.MethodPut, "assetry-plugin://"+BuiltinDiaryID+"/__diary/cards", body)
	reqPut.Host = BuiltinDiaryID
	reqPut = reqPut.WithContext(withTestCaller(reqPut.Context(), BuiltinDiaryID))
	recPut := httptest.NewRecorder()
	h.ServeHTTP(recPut, reqPut)
	if recPut.Code != http.StatusOK {
		t.Fatalf("写入卡片失败: %d %s", recPut.Code, recPut.Body.String())
	}

	reqGet := httptest.NewRequest(http.MethodGet, "assetry-plugin://"+BuiltinDiaryID+"/__diary/entry?date=2026-10-01", nil)
	reqGet.Host = BuiltinDiaryID
	reqGet = reqGet.WithContext(withTestCaller(reqGet.Context(), BuiltinDiaryID))
	recGet := httptest.NewRecorder()
	h.ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusOK {
		t.Fatalf("读取条目失败: %d %s", recGet.Code, recGet.Body.String())
	}
	var payload struct {
		OK    bool        `json:"ok"`
		Cards []diaryCard `json:"cards"`
	}
	if err := json.Unmarshal(recGet.Body.Bytes(), &payload); err != nil || !payload.OK || len(payload.Cards) != 1 || payload.Cards[0].Content != "测试卡片" {
		t.Fatalf("返回结果异常: %s err=%v", recGet.Body.String(), err)
	}

	// 附图 HTTP POST 上传 + GET 回读闭环
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3, 4}
	assetReqBody, _ := json.Marshal(map[string]string{
		"name": "drop-test.png",
		"data": base64.StdEncoding.EncodeToString(pngBytes),
	})
	reqAssetPost := httptest.NewRequest(http.MethodPost, "assetry-plugin://"+BuiltinDiaryID+"/__diary/asset", bytes.NewReader(assetReqBody))
	reqAssetPost.Host = BuiltinDiaryID
	reqAssetPost.Header.Set("Content-Type", "application/json")
	reqAssetPost = reqAssetPost.WithContext(withTestCaller(reqAssetPost.Context(), BuiltinDiaryID))
	recAssetPost := httptest.NewRecorder()
	h.ServeHTTP(recAssetPost, reqAssetPost)
	if recAssetPost.Code != http.StatusOK {
		t.Fatalf("POST /__diary/asset 失败: %d %s", recAssetPost.Code, recAssetPost.Body.String())
	}
	var assetResp struct {
		OK    bool   `json:"ok"`
		Path  string `json:"path"`
		Bytes int    `json:"bytes"`
	}
	if err := json.Unmarshal(recAssetPost.Body.Bytes(), &assetResp); err != nil || !assetResp.OK || !strings.HasPrefix(assetResp.Path, "_assets/") || assetResp.Bytes != len(pngBytes) {
		t.Fatalf("POST /__diary/asset 响应异常: %s err=%v", recAssetPost.Body.String(), err)
	}
	reqAssetGet := httptest.NewRequest(http.MethodGet, "assetry-plugin://"+BuiltinDiaryID+"/__diary/asset?path="+assetResp.Path, nil)
	reqAssetGet.Host = BuiltinDiaryID
	reqAssetGet = reqAssetGet.WithContext(withTestCaller(reqAssetGet.Context(), BuiltinDiaryID))
	recAssetGet := httptest.NewRecorder()
	h.ServeHTTP(recAssetGet, reqAssetGet)
	if recAssetGet.Code != http.StatusOK || !bytes.Equal(recAssetGet.Body.Bytes(), pngBytes) || recAssetGet.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("GET /__diary/asset 回读异常: code=%d ct=%q len=%d", recAssetGet.Code, recAssetGet.Header().Get("Content-Type"), recAssetGet.Body.Len())
	}
}
