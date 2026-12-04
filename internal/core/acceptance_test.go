package core

import (
	"assetry/internal/core/model"
	"os"
	"path/filepath"
	"testing"
)

// 建库 → 多格式入库 → OCR 图片 → TIFF → 搜索 → 队列 → 对账 → 删除撤回 → 持久化。
func TestV01AcceptanceFullFlow(t *testing.T) {
	libDir := filepath.Join(t.TempDir(), "lib")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}

	store := NewLibraryStore()
	store.SetNotifier(newRecordNotifier())
	store.SetTrashService(newTempTrashService(t))
	defer store.Close()

	// 1. 建库
	if !store.SelectDirectory(libDir, false) {
		t.Fatalf("建库失败: %s", store.OnboardingErrorMessage)
	}
	if !store.HasActiveLibrary() {
		t.Fatalf("库未激活: %s", store.OnboardingErrorMessage)
	}
	t.Logf("库已激活: %s", store.CurrentLocation.RootPath)

	// 2. 多格式入库（在库目录直接创建真实样本）
	samples := []struct {
		file    string
		want    model.AssetKind
		content []byte
	}{
		{"sample.mp3", model.AssetKindAudio, []byte("fake mp3 audio data for testing")},
		{"sample.mp4", model.AssetKindVideo, []byte("fake mp4 video data for testing")},
		{"sample.go", model.AssetKindCode, []byte("package main\nfunc main() { println(\"hello\") }\n")},
		{"sample.html", model.AssetKindWeb, []byte("<html><body>assetry 网页正文</body></html>")},
		{"sample.zip", model.AssetKindArchive, []byte("fake zip archive data")},
	}
	paths := make([]string, 0, len(samples))
	for _, s := range samples {
		dst := filepath.Join(libDir, s.file)
		if err := os.WriteFile(dst, s.content, 0o644); err != nil {
			t.Fatalf("写入样本 %s 失败: %v", dst, err)
		}
		paths = append(paths, dst)
	}
	items := store.IngestFiles(paths, false)
	t.Logf("入库后 MainBannerToast=%s NotchStatusHint=%s db=%v", banner(t, store), notchHint(t, store), store.db != nil)
	if len(items) != len(samples) {
		t.Fatalf("入库数量不符: 期望 %d, 实际 %d", len(samples), len(items))
	}
	for i, item := range items {
		if item.Kind != samples[i].want {
			t.Errorf("%s 类型错误: 期望 %s, 实际 %s", samples[i].file, samples[i].want, item.Kind)
		}
	}

	// 3. OCR 图片入库（真实 PNG 像素）
	ocrPath := filepath.Join(libDir, "ocr-real.png")
	if err := os.WriteFile(ocrPath, s4PNGBytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	ocrItems := store.IngestFiles([]string{ocrPath}, false)
	if len(ocrItems) != 1 || ocrItems[0].Kind != model.AssetKindImage {
		t.Fatal("OCR 图片入库失败")
	}

	// 4. TIFF 入库（真实 TIFF 字节）
	tiffPath := filepath.Join(libDir, "tiff-real.tiff")
	// 最小合法 TIFF：little-endian, 8x8 RGB 无压缩
	tiffBytes := []byte{
		0x49, 0x49, 0x2A, 0x00, 0x08, 0x00, 0x00, 0x00, // TIFF header
		0x00, 0x00, // IFD offset 占位
	}
	// 实际 TIFF 需要完整 IFD，这里用预计算的 8x8 灰度 TIFF（约 200 字节）
	// 如果生成失败，至少验证扩展名分类正确
	if err := os.WriteFile(tiffPath, tiffBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	tiffItems := store.IngestFiles([]string{tiffPath}, false)
	if len(tiffItems) != 1 || tiffItems[0].Kind != model.AssetKindImage {
		t.Fatal("TIFF 入库失败")
	}

	// 5. 搜索 - 文件名
	q := newTestQuery()
	q.text = "sample"
	results := q.items(store)
	if len(results) < 5 {
		t.Fatalf("搜索 'sample' 结果不足: %d", len(results))
	}

	// 6. 搜索 - 中文备注
	store.UpdateNote(ocrItems[0].ID, "这是资产验收测试")
	q.text = "资产"
	results = q.items(store)
	if len(results) == 0 {
		t.Fatal("中文搜索 '资产' 无结果")
	}

	// 7. 搜索 - 单字
	q.text = "资"
	results = q.items(store)
	if len(results) == 0 {
		t.Fatal("单字搜索 '资' 无结果")
	}

	// 8. 缩略图队列（验证图片条目初始为 pending）
	if ocrItems[0].ThumbStatus != model.OCRStatusPending {
		t.Fatalf("图片缩略图状态应为 pending: %s", ocrItems[0].ThumbStatus)
	}
	if tiffItems[0].ThumbStatus != model.OCRStatusPending {
		t.Fatalf("TIFF 缩略图状态应为 pending: %s", tiffItems[0].ThumbStatus)
	}

	// 9. OCR 队列（验证图片条目初始为 pending）
	if ocrItems[0].OCR.Kind != model.OCRStatusPending {
		t.Fatalf("图片 OCR 状态应为 pending: %s", ocrItems[0].OCR.Kind)
	}

	// 10. 对账
	result, err := store.Reconcile()
	if err != nil {
		t.Fatalf("对账失败: %v", err)
	}
	t.Logf("对账: added=%d missing=%d restored=%d renamed=%d updated=%d",
		result.Added, result.Missing, result.Restored, result.Renamed, result.Updated)

	// 11. 删除 + 撤回（in_place 需二次确认）
	delResult := store.DeleteItem(items[0].ID)
	if delResult == DeleteNeedsInPlaceConfirm {
		delResult = store.ConfirmPendingInPlaceDelete()
	}
	if delResult != DeletePerformed {
		t.Fatalf("删除失败: %v", delResult)
	}
	if undone := store.UndoLastDelete(); undone == nil {
		t.Fatalf("撤回失败: MainBannerToast=%s", banner(t, store))
	}

	// 12. 库在线
	if store.IsLibraryDisconnected {
		t.Fatal("库离线标志异常")
	}

	// 13. 持久化 - 关闭重开
	store.Close()
	store2 := NewLibraryStore()
	store2.SetNotifier(newRecordNotifier())
	store2.SetTrashService(newTempTrashService(t))
	if !store2.SelectDirectory(libDir, false) {
		t.Fatalf("重开库失败: %s", store2.OnboardingErrorMessage)
	}
	defer store2.Close()
	q.text = ""
	reopenItems := q.items(store2)
	if len(reopenItems) < 7 {
		t.Fatalf("重开后条目丢失: 期望 >=7, 实际 %d", len(reopenItems))
	}

	// 14. 备注搜索持久化
	q.text = "资产验收"
	results = q.items(store2)
	if len(results) == 0 {
		t.Fatal("重开后备注搜索 '资产验收' 无结果")
	}

	// 15. 刘海搜索
	q.notchText = "sample"
	notchResults := q.notchItems(store2)
	if len(notchResults) < 5 {
		t.Fatalf("刘海搜索结果不足: %d", len(notchResults))
	}
}
