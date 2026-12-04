package core

import (
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// queryRows 在测试库连接上执行原始 SQL 查询，用于核对真实落库结果。
func queryRows(t *testing.T, store *LibraryStore, sqlText string, args ...any) [][]any {
	t.Helper()
	if store.db == nil {
		t.Fatalf("数据库连接未建立，无法执行查询: %s", sqlText)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := store.db.Query(ctx, sqlText, args...)
	if err != nil {
		t.Fatalf("查询失败 %s: %v", sqlText, err)
	}
	return rows.Values
}

// queryInt 返回首行首列的整数值（无结果返回 0）。
func queryInt(t *testing.T, store *LibraryStore, sqlText string, args ...any) int64 {
	t.Helper()
	rows := queryRows(t, store, sqlText, args...)
	if len(rows) == 0 || len(rows[0]) == 0 || rows[0][0] == nil {
		return 0
	}
	if n, ok := rows[0][0].(int64); ok {
		return n
	}
	return 0
}

// queryText 返回首行首列的字符串值（NULL 或空返回空串）。
func queryText(t *testing.T, store *LibraryStore, sqlText string, args ...any) string {
	t.Helper()
	rows := queryRows(t, store, sqlText, args...)
	if len(rows) == 0 || len(rows[0]) == 0 || rows[0][0] == nil {
		return ""
	}
	if s, ok := rows[0][0].(string); ok {
		return s
	}
	return ""
}

// sha256OfBytes 计算测试样本的期望 sha256。
func sha256OfBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// tempTrashRoot 返回注入测试库的临时废纸篓根目录（普通单测绝不触碰真实系统废纸篓）。
func tempTrashRoot(t *testing.T, store *LibraryStore) string {
	t.Helper()
	svc, ok := store.trash.(*tempTrashService)
	if !ok {
		t.Fatalf("测试库未注入临时废纸篓实现: %T", store.trash)
	}
	return svc.root
}

// TestS2MultiFormatManagedIngest 覆盖 mp3/mp4/.go/.html/.zip 入库：类型判定、sha256、托管复制与正文抽取。
func TestS2MultiFormatManagedIngest(t *testing.T) {
	store := newTestLibraryStore(t)
	srcDir := t.TempDir()

	type sample struct {
		name string
		data []byte
		kind model.AssetKind
	}
	samples := []sample{
		{"studio-track.mp3", []byte("\xFF\xFB\x90\x44 假音频字节 fake-mp3-payload"), model.AssetKindAudio},
		{"screen-clip.mp4", []byte("\x00\x00\x00\x18ftypmp42 假视频字节 fake-mp4-payload"), model.AssetKindVideo},
		{"wal_pool.go", []byte("package pool\n\n// 资产入库池\nfunc Warm() {}\n"), model.AssetKindCode},
		{"dashboard.html", []byte("<html><head><style>.a{color:red}</style></head><body><h1>资产 管家</h1></body></html>"), model.AssetKindWeb},
		{"snapshot.zip", []byte("PK\x03\x04 假压缩包字节 fake-zip-payload"), model.AssetKindArchive},
	}

	for _, s := range samples {
		p := filepath.Join(srcDir, s.name)
		if err := os.WriteFile(p, s.data, 0o644); err != nil {
			t.Fatalf("写入源文件 %s 失败: %v", s.name, err)
		}
		created := store.IngestFiles([]string{p}, false)
		if len(created) != 1 {
			t.Fatalf("%s 未成功入库: %+v", s.name, created)
		}
		item := created[0]
		if item.Kind != s.kind {
			t.Fatalf("%s 类型判定错误: got %s want %s", s.name, item.Kind, s.kind)
		}
		if item.Storage != "managed" {
			t.Fatalf("%s 应为 managed 存储: got %q", s.name, item.Storage)
		}
		if item.RelativePath != "files/"+s.name {
			t.Fatalf("%s 相对路径应为平铺 files/: got %q", s.name, item.RelativePath)
		}
		wantSha := sha256OfBytes(s.data)
		if item.Sha256 != wantSha {
			t.Fatalf("%s sha256 不符: got %q want %q", s.name, item.Sha256, wantSha)
		}

		// 真实文件必须已复制进库内 files/ 且内容一致
		copied := filepath.Join(store.CurrentLocation.FilesDirPath(), s.name)
		gotBytes, err := os.ReadFile(copied)
		if err != nil {
			t.Fatalf("%s 未复制进 files/: %v", s.name, err)
		}
		if sha256OfBytes(gotBytes) != wantSha {
			t.Fatalf("%s 复制后内容被改动", s.name)
		}

		// 数据库列真实落库
		dbID := parseDBID(item.ID)
		if got := queryText(t, store, `SELECT storage FROM items WHERE id = ?`, dbID); got != "managed" {
			t.Fatalf("%s storage 未落库: %q", s.name, got)
		}
		if got := queryText(t, store, `SELECT rel_path FROM items WHERE id = ?`, dbID); got != "files/"+s.name {
			t.Fatalf("%s rel_path 未落库: %q", s.name, got)
		}
		if got := queryText(t, store, `SELECT sha256 FROM items WHERE id = ?`, dbID); got != wantSha {
			t.Fatalf("%s sha256 未落库: %q", s.name, got)
		}
		if got := queryInt(t, store, `SELECT size FROM items WHERE id = ?`, dbID); got != int64(len(s.data)) {
			t.Fatalf("%s 大小未落库: got %d want %d", s.name, got, len(s.data))
		}
	}

	// 文本类正文抽取：.go 原样前 256 KB；.html 去标签后入正文
	goItem := findItemByTitle(store, "wal_pool")
	if goItem == nil {
		t.Fatal("找不到 .go 条目")
	}
	dbID := parseDBID(goItem.ID)
	if body := queryText(t, store, `SELECT body FROM items WHERE id = ?`, dbID); !strings.Contains(body, "package pool") {
		t.Fatalf(".go 正文未抽取: %q", body)
	}
	htmlItem := findItemByTitle(store, "dashboard")
	if htmlItem == nil {
		t.Fatal("找不到 .html 条目")
	}
	htmlBody := queryText(t, store, `SELECT body FROM items WHERE id = ?`, parseDBID(htmlItem.ID))
	if !strings.Contains(htmlBody, "资产 管家") || strings.Contains(htmlBody, "<h1>") {
		t.Fatalf(".html 正文未按去标签抽取: %q", htmlBody)
	}

	// tmp 目录不留残留
	assertTmpDirEmpty(t, store)
}

// TestS2ManagedIngestClonesOnSameVolume 验证同卷托管复制走 clonefile（真实 syscall，非模拟）。
func TestS2ManagedIngestClonesOnSameVolume(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "clone-src.bin")
	payload := strings.Repeat("assetry-clonefile-payload-", 4096)
	if err := os.WriteFile(src, []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "clone-dst.bin")
	strategy, err := libfs.CloneOrCopyFile(src, dst)
	if err != nil {
		t.Fatalf("克隆复制失败: %v", err)
	}
	if strategy != libfs.CopyStrategyClone {
		t.Fatalf("同 APFS 卷应走 clonefile: got %q", strategy)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != payload {
		t.Fatalf("克隆产物内容不一致: len=%d err=%v", len(got), err)
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	dstInfo, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(srcInfo, dstInfo) {
		t.Fatal("克隆产物不应与源文件是同一 inode")
	}

	// 入库路径同样走克隆
	store := newTestLibraryStore(t)
	created := store.IngestFiles([]string{src}, false)
	if len(created) != 1 {
		t.Fatalf("克隆源入库失败: %+v", created)
	}
	if store.lastManagedCopyStrategy != libfs.CopyStrategyClone {
		t.Fatalf("managed 收容未走 clonefile: got %q", store.lastManagedCopyStrategy)
	}
}

// TestS2InPlaceIngestIndexesWithoutCopying 验证库内文件原地索引，不产生 files/ 副本。
func TestS2InPlaceIngestIndexesWithoutCopying(t *testing.T) {
	store := newTestLibraryStore(t)
	subDir := filepath.Join(store.CurrentLocation.RootPath, "docs")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	data := []byte("# 库内笔记\n原地索引不复制\n")
	p := filepath.Join(subDir, "库内笔记.md")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}

	created := store.IngestFiles([]string{p}, false)
	if len(created) != 1 {
		t.Fatalf("库内文件原地索引失败: %+v", created)
	}
	item := created[0]
	if item.Storage != "in_place" {
		t.Fatalf("库内文件应为 in_place: got %q", item.Storage)
	}
	if item.RelativePath != "docs/库内笔记.md" {
		t.Fatalf("in_place 相对路径错误: %q", item.RelativePath)
	}
	if item.Sha256 != sha256OfBytes(data) {
		t.Fatalf("in_place sha256 错误: %q", item.Sha256)
	}
	// files/ 下不应出现副本
	entries, err := os.ReadDir(store.CurrentLocation.FilesDirPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == "库内笔记.md" {
			t.Fatal("in_place 文件不应复制进 files/")
		}
	}
	assertTmpDirEmpty(t, store)
}

// TestS2ManagedCollisionSuffixCaseInsensitive 验证同名（含大小写变体）冲突生成后缀且都不丢。
func TestS2ManagedCollisionSuffixCaseInsensitive(t *testing.T) {
	store := newTestLibraryStore(t)
	dirA := t.TempDir()
	dirB := t.TempDir()
	a := filepath.Join(dirA, "报表.pdf")
	b := filepath.Join(dirB, "报表.pdf")
	c := filepath.Join(dirB, "报表.PDF")
	for path, payload := range map[string]string{a: "第一份", b: "第二份", c: "第三份"} {
		if err := os.WriteFile(path, []byte(payload), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	first := store.IngestFiles([]string{a}, false)
	second := store.IngestFiles([]string{b}, false)
	third := store.IngestFiles([]string{c}, false)
	if len(first) != 1 || len(second) != 1 || len(third) != 1 {
		t.Fatalf("同名文件入库失败: %d/%d/%d", len(first), len(second), len(third))
	}
	if first[0].RelativePath != "files/报表.pdf" {
		t.Fatalf("首个文件应保留原名: %q", first[0].RelativePath)
	}
	if second[0].RelativePath != "files/报表 (2).pdf" {
		t.Fatalf("同名冲突应加后缀: %q", second[0].RelativePath)
	}
	if third[0].RelativePath != "files/报表 (3).PDF" {
		t.Fatalf("大小写变体也算冲突: %q", third[0].RelativePath)
	}
	for _, item := range []model.AssetItem{first[0], second[0], third[0]} {
		abs := filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(item.RelativePath))
		if _, err := os.Stat(abs); err != nil {
			t.Fatalf("冲突命名后的文件不存在: %s (%v)", abs, err)
		}
	}
}

// TestS2ClipboardBytesSameSecondKeepsBoth 验证同一秒（同一毫秒）两次粘贴字节都入库且不冲突。
func TestS2ClipboardBytesSameSecondKeepsBoth(t *testing.T) {
	store := newTestLibraryStore(t)
	frozen := time.Date(2026, 11, 27, 15, 4, 5, 128*int(time.Millisecond), time.Local)
	store.SetClock(func() time.Time { return frozen })

	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x01, 0x02, 0x03}
	first := store.IngestImageBytes(pngBytes, ".png", false)
	second := store.IngestImageBytes(pngBytes, ".png", false)
	if first == nil || second == nil {
		t.Fatalf("剪贴板字节入库失败: first=%+v second=%+v", first, second)
	}
	if first.ID == second.ID {
		t.Fatal("两次粘贴不应复用同一条目")
	}
	if first.RelativePath == second.RelativePath {
		t.Fatalf("同一毫秒两次粘贴文件名冲突: %q", first.RelativePath)
	}
	if !strings.Contains(first.RelativePath, "20261127-150405.128") {
		t.Fatalf("剪贴板文件应使用毫秒时间戳命名: %q", first.RelativePath)
	}
	if second.RelativePath != "files/剪贴板-20261127-150405.128 (2).png" {
		t.Fatalf("同毫秒第二份应加冲突后缀: %q", second.RelativePath)
	}
	for _, item := range []model.AssetItem{*first, *second} {
		abs := filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(item.RelativePath))
		got, err := os.ReadFile(abs)
		if err != nil {
			t.Fatalf("剪贴板图片未落库内文件: %s (%v)", abs, err)
		}
		if sha256OfBytes(got) != sha256OfBytes(pngBytes) {
			t.Fatalf("剪贴板图片内容被改动: %s", abs)
		}
		if item.Kind != model.AssetKindImage || item.OCR.Kind != model.OCRStatusPending {
			t.Fatalf("剪贴板图片类型/OCR 状态错误: kind=%s ocr=%s", item.Kind, item.OCR.Kind)
		}
	}
	if store.TotalCount() != 2 {
		t.Fatalf("同一毫秒两次粘贴应保留两条: got %d", store.TotalCount())
	}
	assertTmpDirEmpty(t, store)

	// 空字节必须温和拒收，不产生空文件
	if item := store.IngestImageBytes(nil, ".png", false); item != nil {
		t.Fatal("空字节不应生成条目")
	}
	if store.TotalCount() != 2 {
		t.Fatalf("空字节拒收后条目数异常: %d", store.TotalCount())
	}
}

// TestS2StorageAndShaPersistAfterReopen 验证重开同一库后 storage / rel_path / sha256 仍在。
func TestS2StorageAndShaPersistAfterReopen(t *testing.T) {
	root := t.TempDir()
	store := NewLibraryStore()
	store.SetClock(func() time.Time { return time.Now() })
	store.SetTrashService(newTempTrashService(t))
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载测试库失败: %s", store.OnboardingErrorMessage)
	}

	managedSrc := filepath.Join(t.TempDir(), "外部素材.tar")
	managedData := []byte("fake-tar-payload")
	if err := os.WriteFile(managedSrc, managedData, 0o644); err != nil {
		t.Fatal(err)
	}
	managed := store.IngestFiles([]string{managedSrc}, false)
	if len(managed) != 1 {
		t.Fatalf("托管文件入库失败: %+v", managed)
	}

	inPlaceData := []byte("原地索引内容")
	inPlacePath := filepath.Join(root, "已有素材.txt")
	if err := os.WriteFile(inPlacePath, inPlaceData, 0o644); err != nil {
		t.Fatal(err)
	}
	inPlace := store.IngestFiles([]string{inPlacePath}, false)
	if len(inPlace) != 1 {
		t.Fatalf("原地索引入库失败: %+v", inPlace)
	}
	store.Close()

	reopened := NewLibraryStore()
	reopened.SetClock(func() time.Time { return time.Now() })
	reopened.SetTrashService(newTempTrashService(t))
	if !reopened.SelectDirectory(root, false) {
		t.Fatalf("重开失败: %s", reopened.OnboardingErrorMessage)
	}
	t.Cleanup(func() { reopened.Close() })

	gotManaged := findItemByID(reopened, managed[0].ID)
	if gotManaged == nil {
		t.Fatal("重开后托管条目丢失")
	}
	if gotManaged.Storage != "managed" || gotManaged.RelativePath != "files/外部素材.tar" {
		t.Fatalf("重开后托管语义丢失: %+v", gotManaged)
	}
	if gotManaged.Sha256 != sha256OfBytes(managedData) {
		t.Fatalf("重开后 sha256 丢失: %q", gotManaged.Sha256)
	}
	gotInPlace := findItemByID(reopened, inPlace[0].ID)
	if gotInPlace == nil {
		t.Fatal("重开后原地索引条目丢失")
	}
	if gotInPlace.Storage != "in_place" || gotInPlace.RelativePath != "已有素材.txt" {
		t.Fatalf("重开后原地索引语义丢失: %+v", gotInPlace)
	}
	if gotInPlace.Sha256 != sha256OfBytes(inPlaceData) {
		t.Fatalf("重开后 in_place sha256 丢失: %q", gotInPlace.Sha256)
	}
}

// assertTmpDirEmpty 断言收容临时目录没有残留。
func assertTmpDirEmpty(t *testing.T, store *LibraryStore) {
	t.Helper()
	entries, err := os.ReadDir(store.CurrentLocation.TmpDirPath())
	if err != nil {
		t.Fatalf("读取 tmp 目录失败: %v", err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("tmp 目录有残留: %v", names)
	}
}

// findItemByTitle 按标题模糊查找条目（测试辅助）。
func findItemByTitle(store *LibraryStore, titlePart string) *model.AssetItem {
	for _, item := range store.Items() {
		if strings.Contains(item.Title, titlePart) {
			cp := item
			return &cp
		}
	}
	return nil
}

// TestS2ManagedIngestUnicodeNormalizationCollisionKeepsBoth 验证文件名 NFC/NFD 规范化
// 形式不同但文件系统视为同名时，新文件绝不覆盖已有文件。断言不依赖具体文件系统：
// 无论文件系统是否把两种形式视为同一路径，原文件内容都必须不变，两份内容都必须完整保留。
func TestS2ManagedIngestUnicodeNormalizationCollisionKeepsBoth(t *testing.T) {
	const (
		nfcName = "caf\u00e9-素材.txt"
		nfdName = "cafe\u0301-素材.txt"
	)
	cases := []struct {
		name       string
		first      string
		firstData  string
		second     string
		secondData string
	}{
		{"NFD 先入 NFC 后入", nfdName, "第一份：NFD 原件", nfcName, "第二份：NFC 新件"},
		{"NFC 先入 NFD 后入", nfcName, "第一份：NFC 原件", nfdName, "第二份：NFD 新件"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestLibraryStore(t)
			firstSrc := filepath.Join(t.TempDir(), tc.first)
			secondSrc := filepath.Join(t.TempDir(), tc.second)
			if err := os.WriteFile(firstSrc, []byte(tc.firstData), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(secondSrc, []byte(tc.secondData), 0o644); err != nil {
				t.Fatal(err)
			}

			first := store.IngestFiles([]string{firstSrc}, false)
			second := store.IngestFiles([]string{secondSrc}, false)
			if len(first) != 1 || len(second) != 1 {
				t.Fatalf("两份文件都应入库: first=%d second=%d banner=%q", len(first), len(second), banner(t, store))
			}
			firstAbs := filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(first[0].RelativePath))
			secondAbs := filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(second[0].RelativePath))
			firstBytes, err := os.ReadFile(firstAbs)
			if err != nil {
				t.Fatalf("第一份文件丢失: %v", err)
			}
			if string(firstBytes) != tc.firstData {
				t.Fatalf("原文件被覆盖: got %q want %q", firstBytes, tc.firstData)
			}
			secondBytes, err := os.ReadFile(secondAbs)
			if err != nil {
				t.Fatalf("第二份文件丢失: %v", err)
			}
			if string(secondBytes) != tc.secondData {
				t.Fatalf("新文件内容错误: got %q want %q", secondBytes, tc.secondData)
			}
			firstInfo, err := os.Stat(firstAbs)
			if err != nil {
				t.Fatalf("第一份文件状态读取失败: %v", err)
			}
			secondInfo, err := os.Stat(secondAbs)
			if err != nil {
				t.Fatalf("第二份文件状态读取失败: %v", err)
			}
			if os.SameFile(firstInfo, secondInfo) {
				t.Fatalf("两份文件不应指向同一文件: %q / %q", firstAbs, secondAbs)
			}
			if store.TotalCount() != 2 {
				t.Fatalf("两份文件都应保留条目: %d", store.TotalCount())
			}
		})
	}
}

// TestRemoveResidualFoldsCleanupError 验证清理残留文件失败时，错误里必须带上原始错误
// 与残留文件路径，绝不静默吞掉清理失败。
func TestRemoveResidualFoldsCleanupError(t *testing.T) {
	dir := t.TempDir()
	residual := filepath.Join(dir, "residual-dir")
	if err := os.MkdirAll(residual, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(residual, "keep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("原始失败")
	err := libfs.RemoveResidual(residual, cause)
	if !errors.Is(err, cause) {
		t.Fatalf("原始错误未保留: %v", err)
	}
	if !strings.Contains(err.Error(), residual) {
		t.Fatalf("错误未写出残留文件路径: %v", err)
	}
	if !strings.Contains(err.Error(), "残留文件") {
		t.Fatalf("错误未说明残留: %v", err)
	}
}
