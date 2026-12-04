package core

import (
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// s5ItemByRelPath 按库内相对路径从内存列表取条目（不存在时直接失败）。
func s5ItemByRelPath(t *testing.T, store *LibraryStore, relPath string) model.AssetItem {
	t.Helper()
	for _, item := range store.baseItems {
		if item.RelativePath == relPath {
			return item
		}
	}
	t.Fatalf("内存列表里找不到相对路径 %s 的条目（现有 %d 条）", relPath, len(store.baseItems))
	return model.AssetItem{}
}

// TestS5ReconcileAddsUnknownFile 覆盖「新文件→新增 in_place」：不算哈希但写入 inode 与 FTS 文件名。
func TestS5ReconcileAddsUnknownFile(t *testing.T) {
	store := newTestLibraryStore(t)
	loc := *store.CurrentLocation
	rel := "files/新图.png"
	abs := filepath.Join(loc.RootPath, filepath.FromSlash(rel))
	if err := os.WriteFile(abs, s4PNGBytes(), 0o644); err != nil {
		t.Fatalf("写入未知文件失败: %v", err)
	}

	res, err := store.Reconcile()
	if err != nil {
		t.Fatalf("对账失败: %v", err)
	}
	if res.Added != 1 || res.Missing != 0 || res.Restored != 0 || res.Renamed != 0 || res.Updated != 0 {
		t.Fatalf("对账计数错误: %+v", res)
	}

	added := s5ItemByRelPath(t, store, rel)
	if added.Storage != "in_place" {
		t.Fatalf("对账新增文件应为 in_place: got %q", added.Storage)
	}
	if added.Kind != model.AssetKindImage {
		t.Fatalf("按扩展名应为图片: got %q", added.Kind)
	}
	if added.Title != "新图" {
		t.Fatalf("标题应取文件名主体: got %q", added.Title)
	}
	if added.FileHealth.Missing {
		t.Fatalf("新增条目不应是缺失态: %+v", added.FileHealth)
	}
	if added.LocalFilePath != abs {
		t.Fatalf("本地路径应指向真实文件: got %q want %q", added.LocalFilePath, abs)
	}
	if added.ThumbStatus != model.OCRStatusPending || added.OCR.Kind != model.OCRStatusPending {
		t.Fatalf("新增图片应同时排队 OCR 与缩略图: ocr=%q thumb=%q", added.OCR.Kind, added.ThumbStatus)
	}
	if got := queryInt(t, store, `SELECT inode FROM items WHERE id = ?`, parseDBID(added.ID)); got == 0 {
		t.Fatalf("对账新增条目必须写入 inode（改名识别依赖它）")
	}

	// 新增条目立即可搜（文件名进 FTS）
	if hits := store.FilterItems(model.ItemQuery{Text: "新图"}); len(hits) != 1 || hits[0].ID != added.ID {
		t.Fatalf("按新文件名搜索未命中: %+v", hits)
	}

	// 再对账一次不应有任何变更（幂等）
	res, err = store.Reconcile()
	if err != nil {
		t.Fatalf("二次对账失败: %v", err)
	}
	if res != (ReconcileResult{}) {
		t.Fatalf("二次对账应无变更: %+v", res)
	}
}

// TestS5ReconcileMarksMissingThenRestores 覆盖「消失→missing=1 保留记录」「重新出现→missing=0」，
// 且标签与备注在缺失期间原样保留。
func TestS5ReconcileMarksMissingThenRestores(t *testing.T) {
	store := newTestLibraryStore(t)
	loc := *store.CurrentLocation
	rel := "笔记.txt"
	id := s5IngestInPlaceFile(t, store, rel, []byte("第一版正文，对账期间不应丢失"))
	store.AddTag(id, "对账测试")
	store.UpdateNote(id, "这条备注在文件缺失期间必须保留")

	// 基线对账：只补写 inode/mtime，不产生任何变更计数
	if res, err := store.Reconcile(); err != nil || res != (ReconcileResult{}) {
		t.Fatalf("基线对账应无变更: res=%+v err=%v", res, err)
	}
	abs := filepath.Join(loc.RootPath, filepath.FromSlash(rel))
	before, err := os.Stat(abs)
	if err != nil {
		t.Fatalf("读取测试文件状态失败: %v", err)
	}

	// 文件离开库（模拟外部移走/盘未挂上）：只标记缺失，记录与用户数据全部保留
	parkedDir := t.TempDir()
	parked := filepath.Join(parkedDir, "笔记.txt")
	if err := os.Rename(abs, parked); err != nil {
		t.Fatalf("移出测试文件失败: %v", err)
	}
	res, err := store.Reconcile()
	if err != nil {
		t.Fatalf("缺失对账失败: %v", err)
	}
	if res.Missing != 1 || res.Added != 0 || res.Renamed != 0 {
		t.Fatalf("缺失对账计数错误: %+v", res)
	}
	missing := s5ItemByRelPath(t, store, rel)
	if !missing.FileHealth.Missing || missing.FileHealth.ExpectedRelativePath != rel {
		t.Fatalf("条目应标记为缺失并保留期望路径: %+v", missing.FileHealth)
	}
	if missing.Note != "这条备注在文件缺失期间必须保留" || len(missing.Tags) != 1 || missing.Tags[0] != "对账测试" {
		t.Fatalf("缺失期间备注与标签必须保留: %+v", missing)
	}
	if got := queryInt(t, store, `SELECT missing FROM items WHERE id = ?`, parseDBID(id)); got != 1 {
		t.Fatalf("数据库 missing 应为 1: got %d", got)
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE deleted_at IS NULL`); got == 0 {
		t.Fatalf("缺失时绝不能清表")
	}

	// 原文件回到原处（inode/mtime/size 都没变）：清除缺失标记，不重排 OCR/缩略图
	if err := os.Rename(parked, abs); err != nil {
		t.Fatalf("放回测试文件失败: %v", err)
	}
	if err := os.Chtimes(abs, before.ModTime(), before.ModTime()); err != nil {
		t.Fatalf("还原测试文件 mtime 失败: %v", err)
	}
	res, err = store.Reconcile()
	if err != nil {
		t.Fatalf("恢复对账失败: %v", err)
	}
	if res.Restored != 1 || res.Updated != 0 || res.Added != 0 || res.Missing != 0 {
		t.Fatalf("恢复对账计数错误: %+v", res)
	}
	restored := s5ItemByRelPath(t, store, rel)
	if restored.FileHealth.Missing {
		t.Fatalf("恢复后不应再是缺失态: %+v", restored.FileHealth)
	}
	if restored.Note != "这条备注在文件缺失期间必须保留" || len(restored.Tags) != 1 {
		t.Fatalf("恢复后备注与标签必须保留: %+v", restored)
	}
	if got := queryInt(t, store, `SELECT missing FROM items WHERE id = ?`, parseDBID(id)); got != 0 {
		t.Fatalf("数据库 missing 应清零: got %d", got)
	}
}

// TestS5ReconcileDetectsRename 覆盖「同 inode 且 size/mtime 一致 + 一旧路径消失一新路径出现」识别为改名：
// 保留标签/备注，更新 rel_path/文件名与 FTS 文件名。
func TestS5ReconcileDetectsRename(t *testing.T) {
	store := newTestLibraryStore(t)
	loc := *store.CurrentLocation
	id := s5IngestInPlaceFile(t, store, "原图.png", s4PNGBytes())
	store.AddTag(id, "改名测试")
	store.UpdateNote(id, "改名后备注不能丢")

	if res, err := store.Reconcile(); err != nil || res != (ReconcileResult{}) {
		t.Fatalf("基线对账应无变更: res=%+v err=%v", res, err)
	}

	if err := os.Rename(filepath.Join(loc.RootPath, "原图.png"), filepath.Join(loc.RootPath, "新名.png")); err != nil {
		t.Fatalf("改名测试文件失败: %v", err)
	}
	res, err := store.Reconcile()
	if err != nil {
		t.Fatalf("改名对账失败: %v", err)
	}
	if res.Renamed != 1 || res.Added != 0 || res.Missing != 0 || res.Updated != 0 {
		t.Fatalf("改名对账计数错误: %+v", res)
	}

	renamed := s4FindItem(t, store, id)
	if renamed.RelativePath != "新名.png" {
		t.Fatalf("改名后 rel_path 应更新: got %q", renamed.RelativePath)
	}
	if renamed.Title != "新名" {
		t.Fatalf("改名后标题应换成新文件名主体: got %q", renamed.Title)
	}
	if renamed.Note != "改名后备注不能丢" || len(renamed.Tags) != 1 || renamed.Tags[0] != "改名测试" {
		t.Fatalf("改名后备注与标签必须保留: %+v", renamed)
	}
	if renamed.FileHealth.Missing {
		t.Fatalf("改名后不应是缺失态: %+v", renamed.FileHealth)
	}
	if got := queryText(t, store, `SELECT rel_path FROM items WHERE id = ?`, parseDBID(id)); got != "新名.png" {
		t.Fatalf("数据库 rel_path 应更新: got %q", got)
	}
	if got := queryText(t, store, `SELECT name FROM items WHERE id = ?`, parseDBID(id)); got != "新名" {
		t.Fatalf("数据库 name 应更新: got %q", got)
	}

	// FTS 文件名同步更新：旧名搜不到，新名能搜到
	if hits := store.FilterItems(model.ItemQuery{Text: "新名"}); len(hits) != 1 || hits[0].ID != id {
		t.Fatalf("按新文件名搜索未命中: %+v", hits)
	}
	if hits := store.FilterItems(model.ItemQuery{Text: "原图"}); len(hits) != 0 {
		t.Fatalf("旧文件名不应再被搜到: %+v", hits)
	}
}

// TestS5ReconcileRequeuesChangedFile 覆盖「size/mtime 变化→刷新字段并重排 OCR/缩略图为 pending」。
func TestS5ReconcileRequeuesChangedFile(t *testing.T) {
	store := newTestLibraryStore(t)
	loc := *store.CurrentLocation
	id := s5IngestInPlaceFile(t, store, "截图.png", s4PNGBytes())

	// 先让 OCR 与缩略图都跑到 ready
	store.SetOCRClient(&stubOCRClient{})
	if _, ok := runS4OCRWorkerOnce(t, store); !ok {
		t.Fatalf("应能领取 OCR 任务")
	}
	store.SetThumbClient(&s5ThumbClient{})
	if _, ok := runS5ThumbWorkerOnce(t, store); !ok {
		t.Fatalf("应能领取缩略图任务")
	}
	if ready := s4FindItem(t, store, id); ready.OCR.Kind != model.OCRStatusReady || ready.ThumbStatus != model.OCRStatusReady {
		t.Fatalf("测试前提不成立：OCR/缩略图应已就绪: ocr=%q thumb=%q", ready.OCR.Kind, ready.ThumbStatus)
	}
	if res, err := store.Reconcile(); err != nil || res != (ReconcileResult{}) {
		t.Fatalf("基线对账应无变更: res=%+v err=%v", res, err)
	}

	// 原文件被外部改写（大小变化）
	abs := filepath.Join(loc.RootPath, filepath.FromSlash("截图.png"))
	changed := append(s4PNGBytes(), []byte("more-bytes-after-external-edit")...)
	if err := os.WriteFile(abs, changed, 0o644); err != nil {
		t.Fatalf("改写测试文件失败: %v", err)
	}
	if err := os.Chtimes(abs, time.Now().Add(2*time.Second), time.Now().Add(2*time.Second)); err != nil {
		t.Fatalf("刷新测试文件 mtime 失败: %v", err)
	}

	res, err := store.Reconcile()
	if err != nil {
		t.Fatalf("变更对账失败: %v", err)
	}
	if res.Updated != 1 || res.Added != 0 || res.Missing != 0 || res.Renamed != 0 {
		t.Fatalf("变更对账计数错误: %+v", res)
	}
	updated := s4FindItem(t, store, id)
	if updated.OCR.Kind != model.OCRStatusPending {
		t.Fatalf("内容变化后 OCR 应重排为 pending: got %q", updated.OCR.Kind)
	}
	if updated.ThumbStatus != model.OCRStatusPending || updated.ThumbPath != "" {
		t.Fatalf("内容变化后缩略图应重排为 pending 且不展示旧缩略图: status=%q path=%q", updated.ThumbStatus, updated.ThumbPath)
	}
	if got := queryText(t, store, `SELECT ocr_status FROM items WHERE id = ?`, parseDBID(id)); got != string(model.OCRStatusPending) {
		t.Fatalf("数据库 ocr_status 应为 pending: got %q", got)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(id)); got != string(model.OCRStatusPending) {
		t.Fatalf("数据库 thumb_status 应为 pending: got %q", got)
	}
	if n := queryInt(t, store, `SELECT COUNT(*) FROM ocr_text WHERE item_id = ?`, parseDBID(id)); n != 0 {
		t.Fatalf("重排 OCR 时应清掉过期正文: got %d 行", n)
	}
	if got := queryInt(t, store, `SELECT size FROM items WHERE id = ?`, parseDBID(id)); got != int64(len(changed)) {
		t.Fatalf("数据库 size 应刷新为最新大小: got %d want %d", got, len(changed))
	}
}

// TestS5ReconcileOfflineKeepsRecords 覆盖库离线：不清表、不标记缺失，根恢复后清除标志并正常对账。
func TestS5ReconcileOfflineKeepsRecords(t *testing.T) {
	store := newTestLibraryStore(t)
	loc := *store.CurrentLocation
	id := s5IngestInPlaceFile(t, store, "离线.png", s4PNGBytes())
	if res, err := store.Reconcile(); err != nil || res != (ReconcileResult{}) {
		t.Fatalf("基线对账应无变更: res=%+v err=%v", res, err)
	}
	beforeItems := len(store.baseItems)
	beforeRows := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE deleted_at IS NULL`)

	// 库根整体不可达（外接盘拔出 / 目录被移走）
	movedRoot := loc.RootPath + "-unplugged"
	if err := os.Rename(loc.RootPath, movedRoot); err != nil {
		t.Fatalf("移走库根失败: %v", err)
	}
	res, err := store.Reconcile()
	if !errors.Is(err, errLibraryOffline) {
		t.Fatalf("库根不可达应返回 errLibraryOffline: got %v", err)
	}
	if res != (ReconcileResult{}) {
		t.Fatalf("离线对账不应产生任何变更: %+v", res)
	}
	if !store.IsLibraryDisconnected {
		t.Fatalf("库离线应置 IsLibraryDisconnected")
	}
	if store.DisconnectedPathText != loc.RootPath {
		t.Fatalf("离线应记录库根路径: got %q", store.DisconnectedPathText)
	}
	if len(store.baseItems) != beforeItems {
		t.Fatalf("离线下内存条目数不得变化: got %d want %d", len(store.baseItems), beforeItems)
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE deleted_at IS NULL`); got != beforeRows {
		t.Fatalf("离线下不得清表: got %d want %d", got, beforeRows)
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE missing <> 0`); got != 0 {
		t.Fatalf("离线下不得标记缺失: got %d 条被标记", got)
	}
	if got := queryInt(t, store, `SELECT missing FROM items WHERE id = ?`, parseDBID(id)); got != 0 {
		t.Fatalf("条目 missing 必须保持 0: got %d", got)
	}

	// 库根恢复可达：清除标志并正常对账一次（无变更）
	if err := os.Rename(movedRoot, loc.RootPath); err != nil {
		t.Fatalf("放回库根失败: %v", err)
	}
	res, err = store.Reconcile()
	if err != nil {
		t.Fatalf("库恢复可达后对账应成功: %v", err)
	}
	if store.IsLibraryDisconnected {
		t.Fatalf("库恢复可达后应清除 IsLibraryDisconnected")
	}
	if res != (ReconcileResult{}) {
		t.Fatalf("文件没变，恢复对账不应有变更: %+v", res)
	}
}

// TestS5ReconcileSkipsMetadataDir 覆盖对账不把 .assetry 里的索引库/缩略图/临时文件当成资产内容。
func TestS5ReconcileSkipsMetadataDir(t *testing.T) {
	store := newTestLibraryStore(t)
	loc := *store.CurrentLocation
	if err := os.WriteFile(filepath.Join(loc.ThumbsDirPath(), "leftover.jpg"), s5JPEGBytes(), 0o644); err != nil {
		t.Fatalf("写入假缩略图失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(loc.TmpDirPath(), "ingest-leftover.tmp"), []byte("x"), 0o644); err != nil {
		t.Fatalf("写入 tmp 残留失败: %v", err)
	}

	res, err := store.Reconcile()
	if err != nil {
		t.Fatalf("对账失败: %v", err)
	}
	if res.Added != 0 {
		t.Fatalf(".assetry 下的文件不应被登记为资产: %+v", res)
	}
	for _, item := range store.baseItems {
		if strings.HasPrefix(item.RelativePath, libfs.MetaDirName) {
			t.Fatalf("对账不得索引元数据目录内容: %+v", item)
		}
	}
}

// TestS5ReconcileBlockedOnReadOnlyLibrary 覆盖只读保护：对账不得写库。
func TestS5ReconcileBlockedOnReadOnlyLibrary(t *testing.T) {
	store := newTestLibraryStore(t)
	s5IngestInPlaceFile(t, store, "只读.txt", []byte("只读保护下的文件"))
	store.IsLibraryReadOnly = true
	defer func() { store.IsLibraryReadOnly = false }()

	if _, err := store.Reconcile(); err == nil {
		t.Fatalf("只读保护模式下对账应报错而不是写库")
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items`); got != 1 {
		t.Fatalf("只读对账不得新增条目: got %d", got)
	}
}

// s5ChmodUnreadable 把路径改成不可读（文件/目录都适用），并确认当前环境真的会拒绝读取：
// root 或忽略权限位的沙箱里 chmod 0 依然可读，这时无法构造真实权限失败，只能如实跳过。
func s5ChmodUnreadable(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("读取测试路径状态失败: %v", err)
	}
	original := info.Mode().Perm()
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatalf("设置不可读权限失败: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, original) })

	if info.IsDir() {
		if _, err := os.ReadDir(path); err == nil {
			t.Skipf("当前环境忽略目录权限位（通常是以 root 运行），无法构造真实的不可读目录，跳过错权限用例: %s", path)
		}
		return
	}
	if f, err := os.Open(path); err == nil {
		f.Close()
		t.Skipf("当前环境忽略文件权限位（通常是以 root 运行），无法构造真实的不可读文件，跳过权限用例: %s", path)
	}
}

// TestS5ScanLibraryFailsOnUnreadableSubdir 覆盖扫描容错：子目录不可读时扫描必须整体报错，
// 而不是跳过该目录、返回一份「看起来文件都不见了」的不完整快照。
func TestS5ScanLibraryFailsOnUnreadableSubdir(t *testing.T) {
	store := newTestLibraryStore(t)
	loc := *store.CurrentLocation
	subDir := filepath.Join(loc.RootPath, "子目录")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("创建子目录失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "在库里.png"), s4PNGBytes(), 0o644); err != nil {
		t.Fatalf("写入子目录文件失败: %v", err)
	}
	s5ChmodUnreadable(t, subDir)

	found, err := scanLibraryFiles(loc)
	if err == nil {
		t.Fatalf("子目录不可读时扫描必须返回错误，实际拿到 %d 条快照", len(found))
	}
	if found != nil {
		t.Fatalf("扫描失败时不得返回任何快照: %+v", found)
	}
	if !strings.Contains(err.Error(), "读取路径") {
		t.Fatalf("错误信息应指明读取路径失败: %v", err)
	}
}

// TestS5ReconcileAbortsWhenScanIncomplete 覆盖「扫描局部失败 → 整次对账中止、不写任何库变更」：
// 不可读子目录里的条目绝不能被误标缺失，子目录外的未登记文件也不能被误新增。
func TestS5ReconcileAbortsWhenScanIncomplete(t *testing.T) {
	store := newTestLibraryStore(t)
	loc := *store.CurrentLocation
	subDir := filepath.Join(loc.RootPath, "子目录")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("创建子目录失败: %v", err)
	}
	insideID := s5IngestInPlaceFile(t, store, "子目录/笔记.txt", []byte("子目录里的正文"))
	if res, err := store.Reconcile(); err != nil || res != (ReconcileResult{}) {
		t.Fatalf("基线对账应无变更: res=%+v err=%v", res, err)
	}
	// 子目录外另有一个未登记文件：一旦真去对比磁盘，它会被当成新增（这正是要避免的副作用）
	if err := os.WriteFile(filepath.Join(loc.RootPath, "未登记.txt"), []byte("没进过库"), 0o644); err != nil {
		t.Fatalf("写入未登记文件失败: %v", err)
	}

	itemsBefore := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE deleted_at IS NULL`)
	s5ChmodUnreadable(t, subDir)

	res, err := store.Reconcile()
	if err == nil {
		t.Fatalf("子目录不可读时对账必须报错中止，实际成功: %+v", res)
	}
	if res != (ReconcileResult{}) {
		t.Fatalf("中止的对账不得报告任何变更计数: %+v", res)
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE deleted_at IS NULL`); got != itemsBefore {
		t.Fatalf("中止的对账不得新增/删除条目: got %d want %d", got, itemsBefore)
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE missing <> 0`); got != 0 {
		t.Fatalf("中止的对账不得把任何条目标成缺失: got %d 条", got)
	}
	if got := queryInt(t, store, `SELECT missing FROM items WHERE id = ?`, parseDBID(insideID)); got != 0 {
		t.Fatalf("不可读子目录里的条目必须保持 missing=0: got %d", got)
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE rel_path = ?`, "未登记.txt"); got != 0 {
		t.Fatalf("中止的对账不得把未登记文件新增进库: got %d", got)
	}
	if !strings.Contains(banner(t, store), "对账已中止") {
		t.Fatalf("中止对账必须如实提示用户: %q", banner(t, store))
	}

	// 权限恢复后对账回到正常路径：子目录条目仍存在，未登记文件这一次才被新增
	if err := os.Chmod(subDir, 0o755); err != nil {
		t.Fatalf("恢复子目录权限失败: %v", err)
	}
	res, err = store.Reconcile()
	if err != nil {
		t.Fatalf("权限恢复后对账应成功: %v", err)
	}
	if res.Added != 1 || res.Missing != 0 {
		t.Fatalf("权限恢复后应只新增那个未登记文件: %+v", res)
	}
	if got := queryInt(t, store, `SELECT missing FROM items WHERE id = ?`, parseDBID(insideID)); got != 0 {
		t.Fatalf("恢复后子目录条目仍应存在且非缺失: got %d", got)
	}
}

// TestS5ScanLibraryFailsOnUnresolvablePath 覆盖「无法归类的 stat 错误」：库内出现无法解析的路径
// （这里用符号链接自环制造真实 ELOOP）时，扫描必须报错中止，而不是把它当作「文件不存在」。
func TestS5ScanLibraryFailsOnUnresolvablePath(t *testing.T) {
	store := newTestLibraryStore(t)
	loc := *store.CurrentLocation
	if err := os.WriteFile(filepath.Join(loc.RootPath, "正常.txt"), []byte("正常正文"), 0o644); err != nil {
		t.Fatalf("写入正常文件失败: %v", err)
	}
	if res, err := store.Reconcile(); err != nil || res.Added != 1 {
		t.Fatalf("基线对账应新增正常文件: res=%+v err=%v", res, err)
	}

	loopPath := filepath.Join(loc.RootPath, "自环")
	if err := os.Symlink(loopPath, loopPath); err != nil {
		t.Fatalf("创建符号链接自环失败: %v", err)
	}
	res, err := store.Reconcile()
	if err == nil {
		t.Fatalf("存在无法解析的路径时对账必须报错中止: %+v", res)
	}
	if res != (ReconcileResult{}) {
		t.Fatalf("中止的对账不得报告任何变更: %+v", res)
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE missing <> 0`); got != 0 {
		t.Fatalf("中止的对账不得标记缺失: got %d", got)
	}

	// 路径修好后对账恢复（不残留任何污染）
	if err := os.Remove(loopPath); err != nil {
		t.Fatalf("移除符号链接自环失败: %v", err)
	}
	if res, err := store.Reconcile(); err != nil || res != (ReconcileResult{}) {
		t.Fatalf("路径修好后对账应无变更: res=%+v err=%v", res, err)
	}
}

// TestS5ReconcileKeepsOldBodyWhenBodyUnreadable 覆盖「正文读取失败不得用空正文覆盖旧索引」：
// 内容变化了但正文读不出来时，整次对账中止，旧 body / FTS / stat 字段原样保留。
func TestS5ReconcileKeepsOldBodyWhenBodyUnreadable(t *testing.T) {
	store := newTestLibraryStore(t)
	loc := *store.CurrentLocation
	const oldBody = "第一版正文：这段文字必须留在索引里"
	id := s5IngestInPlaceFile(t, store, "笔记.txt", []byte(oldBody))
	if res, err := store.Reconcile(); err != nil || res != (ReconcileResult{}) {
		t.Fatalf("基线对账应无变更: res=%+v err=%v", res, err)
	}
	if got := queryText(t, store, `SELECT body FROM items WHERE id = ?`, parseDBID(id)); got != oldBody {
		t.Fatalf("基线正文落库错误: got %q", got)
	}
	sizeBefore := queryInt(t, store, `SELECT size FROM items WHERE id = ?`, parseDBID(id))

	// 外部改写内容（size 变化，对账会判成「内容变了」），随后把文件改成不可读
	abs := filepath.Join(loc.RootPath, "笔记.txt")
	newBody := oldBody + " ——第二版追加内容"
	if err := os.WriteFile(abs, []byte(newBody), 0o644); err != nil {
		t.Fatalf("改写测试文件失败: %v", err)
	}
	s5ChmodUnreadable(t, abs)

	res, err := store.Reconcile()
	if err == nil {
		t.Fatalf("正文读取失败时对账必须报错中止，实际成功: %+v", res)
	}
	if !strings.Contains(err.Error(), "正文读取失败") {
		t.Fatalf("错误信息应说明正文读取失败: %v", err)
	}

	// 旧正文、旧 FTS、旧 stat 字段都必须原样保留
	if got := queryText(t, store, `SELECT body FROM items WHERE id = ?`, parseDBID(id)); got != oldBody {
		t.Fatalf("正文读取失败时绝不能覆盖旧正文: got %q", got)
	}
	if got := queryInt(t, store, `SELECT size FROM items WHERE id = ?`, parseDBID(id)); got != sizeBefore {
		t.Fatalf("中止的条目不得更新 size: got %d want %d", got, sizeBefore)
	}
	if hits := store.FilterItems(model.ItemQuery{Text: "第一版正文"}); len(hits) != 1 || hits[0].ID != id {
		t.Fatalf("旧正文必须仍可被搜索命中: %+v", hits)
	}
	if got := s4FindItem(t, store, id).OCR.Kind; got != model.OCRStatusNotApplicable {
		t.Fatalf("中止的条目不得改动 OCR 状态: got %q", got)
	}

	// 权限恢复后对账成功，正文才会被新内容替换
	if err := os.Chmod(abs, 0o644); err != nil {
		t.Fatalf("恢复文件权限失败: %v", err)
	}
	res, err = store.Reconcile()
	if err != nil {
		t.Fatalf("权限恢复后对账应成功: %v", err)
	}
	if res.Updated != 1 {
		t.Fatalf("权限恢复后应识别到 1 条内容变化: %+v", res)
	}
	if got := queryText(t, store, `SELECT body FROM items WHERE id = ?`, parseDBID(id)); got != newBody {
		t.Fatalf("恢复后正文应更新为新内容: got %q", got)
	}
}
