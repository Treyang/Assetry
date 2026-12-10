package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

// TestPrepareLibraryStructureCreatesAllDirs 验证建库目录结构（files/ + .assetry/{thumbs,backups,tmp}）。
func TestPrepareLibraryStructureCreatesAllDirs(t *testing.T) {
	root := t.TempDir()
	loc := libfs.NewLibraryLocation(root)
	if err := libfs.PrepareLibraryStructure(loc); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{loc.FilesDirPath(), loc.MetaDirPath(), loc.ThumbsDirPath(), loc.BackupsDirPath(), loc.TmpDirPath()} {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Fatalf("目录未创建: %s (%v)", dir, err)
		}
	}
}

// TestPersistenceRoundtripAcrossCloseAndReopen 验证条目/标签/备注/OCR 跨 Close 重开完整恢复。
func TestPersistenceRoundtripAcrossCloseAndReopen(t *testing.T) {
	root := t.TempDir()
	ext := t.TempDir() // 库外文件源

	store := NewLibraryStore()
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载失败: %s", store.OnboardingErrorMessage)
	}

	// 图片（库外复制进库，OCR pending）
	imgSrc := filepath.Join(ext, "海报.png")
	if err := os.WriteFile(imgSrc, []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, 0o644); err != nil {
		t.Fatal(err)
	}
	img := store.IngestFiles([]string{imgSrc}, false)
	if len(img) != 1 {
		t.Fatalf("图片入库失败: %v", img)
	}
	if img[0].OCR.Kind != model.OCRStatusPending {
		t.Fatalf("新入库图片 OCR 应为 pending: got %s", img[0].OCR.Kind)
	}
	if _, err := os.Stat(filepath.Join(root, "files", "海报.png")); err != nil {
		t.Fatalf("图片未复制进 files/: %v", err)
	}
	imgID := img[0].ID
	store.AddTag(imgID, "设计")
	store.AddTag(imgID, "排版")

	// 笔记（文本片段）
	note := store.IngestTextOrURL("分布式锁选型笔记：etcd 与 Redis 红锁对比", false)
	if note == nil || note.Kind != model.AssetKindNote {
		t.Fatalf("文本片段应识别为 note: %+v", note)
	}
	store.UpdateNote(note.ID, "编辑后的备注：Redlock 论战要点")
	if updated := findItemByID(store, note.ID); updated == nil || updated.BodyRuneCount != 19 {
		t.Fatalf("会话内编辑笔记后应即时同步正文字数: %+v", updated)
	}

	// 链接
	link := store.IngestTextOrURL("https://go.dev/doc", false)
	if link == nil || link.Kind != model.AssetKindLink {
		t.Fatalf("链接应识别为 link: %+v", link)
	}

	// 重复收容同一个链接与同一时刻多条笔记：验证 rel_path 为 NULL 不触发唯一索引冲突
	dupLink := store.IngestTextOrURL("https://go.dev/doc", false)
	if dupLink == nil || dupLink.Kind != model.AssetKindLink {
		t.Fatalf("重复链接收容不应因唯一索引失败: %+v", dupLink)
	}
	store.DeleteItem(dupLink.ID)
	store.deleteUndoStack = nil
	// 写 OCR 结果（模拟 Helper 完成）
	if err := store.SetItemOCR(imgID, model.OCRStatus{Kind: model.OCRStatusReady, Text: "海报主标题文字"}); err != nil {
		t.Fatalf("写入 OCR 失败: %v", err)
	}

	// 关闭（checkpoint + close），重开同一目录
	store.Close()

	store2 := NewLibraryStore()
	if !store2.SelectDirectory(root, false) {
		t.Fatalf("重开挂载失败: %s", store2.OnboardingErrorMessage)
	}
	t.Cleanup(func() { store2.Close() })

	if got := store2.TotalCount(); got != 3 {
		t.Fatalf("重开后条目数不对: got %d want 3", got)
	}

	var imgItem, noteItem, linkItem *model.AssetItem
	for _, it := range store2.Items() {
		switch it.ID {
		case imgID:
			cp := it
			imgItem = &cp
		case note.ID:
			cp := it
			noteItem = &cp
		case link.ID:
			cp := it
			linkItem = &cp
		}
	}
	if imgItem == nil || noteItem == nil || linkItem == nil {
		t.Fatalf("重开后 ID 未完整恢复: img=%v note=%v link=%v", imgItem, noteItem, linkItem)
	}

	if imgItem.OCR.Kind != model.OCRStatusReady || imgItem.OCR.Text != "海报主标题文字" {
		t.Fatalf("OCR 状态与正文未恢复: %+v", imgItem.OCR)
	}
	if len(imgItem.Tags) != 2 || !containsTag(imgItem.Tags, "设计") || !containsTag(imgItem.Tags, "排版") {
		t.Fatalf("标签未恢复: %v", imgItem.Tags)
	}
	if noteItem.Kind != model.AssetKindNote || noteItem.Note != "编辑后的备注：Redlock 论战要点" {
		t.Fatalf("笔记备注未恢复: kind=%s note=%q", noteItem.Kind, noteItem.Note)
	}
	if noteItem.BodyRuneCount != 19 {
		t.Fatalf("编辑笔记后的正文字数在重开前后应一致为 19 字: got %d", noteItem.BodyRuneCount)
	}
	if linkItem.Kind != model.AssetKindLink || linkItem.SourceURL != "https://go.dev/doc" {
		t.Fatalf("链接未恢复: %+v", linkItem)
	}
	if imgItem.LocalFilePath == "" {
		t.Fatal("图片本地路径未恢复")
	}

	// 删除 + 撤回后再重开，验证软删除/撤回真实落库
	store2.DeleteItem(noteItem.ID)
	store2.UndoLastDelete()
	store2.Close()

	store3 := NewLibraryStore()
	if !store3.SelectDirectory(root, false) {
		t.Fatalf("第三次挂载失败: %s", store3.OnboardingErrorMessage)
	}
	t.Cleanup(func() { store3.Close() })
	if got := store3.TotalCount(); got != 3 {
		t.Fatalf("撤回后重开条目数不对: got %d want 3", got)
	}
	// 软删除不撤回的情况
	store3.DeleteItem(noteItem.ID)
	store3.Close()

	store4 := NewLibraryStore()
	if !store4.SelectDirectory(root, false) {
		t.Fatalf("第四次挂载失败: %s", store4.OnboardingErrorMessage)
	}
	t.Cleanup(func() { store4.Close() })
	if got := store4.TotalCount(); got != 2 {
		t.Fatalf("软删除后重开条目数不对: got %d want 2", got)
	}
}

func containsTag(tags []string, want string) bool {
	for _, tag := range tags {
		if tag == want {
			return true
		}
	}
	return false
}

// TestSameNameConflictSuffix 验证同名文件冲突生成「名 (2).ext」后缀（大小写不敏感）。
func TestSameNameConflictSuffix(t *testing.T) {
	root := t.TempDir()
	ext := t.TempDir()

	store := NewLibraryStore()
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载失败: %s", store.OnboardingErrorMessage)
	}
	t.Cleanup(func() { store.Close() })

	srcA := filepath.Join(ext, "素材.png")
	srcB := filepath.Join(ext, "素材.png")      // 同名不同路径
	srcC := filepath.Join(ext, "素材 copy.png") // 独立第三张
	for _, p := range []string{srcA, srcB, srcC} {
		if err := os.WriteFile(p, []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, byte(len(p))}, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	created := store.IngestFiles([]string{srcA, srcB, srcC}, false)
	if len(created) != 3 {
		t.Fatalf("同名三文件应全部入库: got %d", len(created))
	}
	filesDir := store.CurrentLocation.FilesDirPath()
	for _, name := range []string{"素材.png", "素材 (2).png", "素材 copy.png"} {
		if _, err := os.Stat(filepath.Join(filesDir, name)); err != nil {
			t.Fatalf("冲突后缀目标文件不存在: %s (%v)", name, err)
		}
	}

	// 大小写不敏感判重：已入库 CASE.png 后，同名仅大小写不同的 case.png 也应生成后缀
	if err := libfs.CopyFileAtomic(srcA, filepath.Join(ext, "case.tmp"), filepath.Join(filesDir, "CASE.png")); err != nil {
		t.Fatal(err)
	}
	resolved, err := libfs.ResolveManagedTargetName(*store.CurrentLocation, "case.png")
	if err != nil {
		t.Fatal(err)
	}
	if resolved != "case (2).png" {
		t.Fatalf("大小写不敏感判重失败: got %q want %q", resolved, "case (2).png")
	}
}

// TestDailyBackupAndRetention 验证每日首开备份：当天不覆盖 + 跨 9 天只留最近 7 份。
func TestDailyBackupAndRetention(t *testing.T) {
	root := t.TempDir()
	loc := libfs.NewLibraryLocation(root)
	if err := libfs.PrepareLibraryStructure(loc); err != nil {
		t.Fatal(err)
	}

	// 建一个真实库
	ctx := context.Background()
	db, err := sqlite.Open(ctx, loc.DatabasePath(), sqlite.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.MigrateDatabase(ctx, db, schema.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	db.Close()

	base := time.Date(2026, 11, 20, 9, 0, 0, 0, time.Local)

	// 第一天首次打开：应建备份
	created, _, err := libfs.BackupDatabaseOnOpen(loc, base)
	if err != nil || !created {
		t.Fatalf("首开备份失败: created=%v err=%v", created, err)
	}
	// 同一天再开：绝不覆盖
	created2, _, err := libfs.BackupDatabaseOnOpen(loc, base.Add(3*time.Hour))
	if err != nil || created2 {
		t.Fatalf("同一天不应覆盖备份: created=%v err=%v", created2, err)
	}
	// 验证当天只有一份
	if names, _ := libfs.ListBackupNames(loc); len(names) != 1 || names[0] != "20261120.db" {
		t.Fatalf("当日备份命名错误: %v", names)
	}

	// 跨 9 天：每天首开各生成一份
	for i := 1; i <= 8; i++ {
		day := base.AddDate(0, 0, i)
		if _, _, err := libfs.BackupDatabaseOnOpen(loc, day); err != nil {
			t.Fatalf("第 %d 天备份失败: %v", i, err)
		}
		if err := libfs.PruneBackups(loc); err != nil {
			t.Fatalf("第 %d 天清理失败: %v", i, err)
		}
	}
	names, err := libfs.ListBackupNames(loc)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != libfs.BackupKeepCount {
		t.Fatalf("备份保留份数错误: got %d want %d (%v)", len(names), libfs.BackupKeepCount, names)
	}
	// 共 9 天（20~28）只保留最近 7 份：22..28
	wantOldest := "20261122.db"
	if names[0] != wantOldest {
		t.Fatalf("最旧备份应为 %s: got %s", wantOldest, names[0])
	}
	if names[len(names)-1] != "20261128.db" {
		t.Fatalf("最新备份应为 20261128.db: got %s", names[len(names)-1])
	}
	// 20261120 与 20261121 应已被清理
	for _, stale := range []string{"20261120.db", "20261121.db"} {
		if _, err := os.Stat(filepath.Join(loc.BackupsDirPath(), stale)); !os.IsNotExist(err) {
			t.Fatalf("超出保留份数的旧备份未清理: %s", stale)
		}
	}
}

// TestCorruptDetectionDoesNotPolluteBackupAndRestore 验证损坏检测不污染备份 + 从最近备份恢复。
func TestCorruptDetectionDoesNotPolluteBackupAndRestore(t *testing.T) {
	root := t.TempDir()

	// 正常建库并写入一条数据
	store := NewLibraryStore()
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载失败: %s", store.OnboardingErrorMessage)
	}
	if item := store.IngestTextOrURL("损坏测试前的重要笔记", false); item == nil {
		t.Fatal("写入测试条目失败")
	}
	// 备份目录手动放一份“昨天的备份”（保证日期早于今天，避免当天不覆盖规则误判）
	loc := *store.CurrentLocation
	yesterday := time.Now().AddDate(0, 0, -1)
	backupPath := filepath.Join(loc.BackupsDirPath(), yesterday.Format("20060102")+".db")
	if err := libfs.CopyFileAtomic(loc.DatabasePath(), filepath.Join(loc.TmpDirPath(), "seed.tmp"), backupPath); err != nil {
		t.Fatal(err)
	}
	// 把昨日备份里的数据补齐（直接用当天的库复制是不含最新写入的，重新用 store 生成一份）
	store.Close()
	if err := libfs.CopyFileAtomic(loc.DatabasePath(), filepath.Join(loc.TmpDirPath(), "seed2.tmp"), backupPath); err != nil {
		t.Fatal(err)
	}
	// 验证备份可读
	if err := schema.CheckDatabaseFile(backupPath); err != nil {
		t.Fatalf("昨日备份应可用: %v", err)
	}

	// 破坏主库文件
	if err := os.WriteFile(loc.DatabasePath(), []byte("SQLite format 3\x00但是后面全是垃圾数据 garbage garbage garbage"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 重新挂载：应返回 false 并停留在引导窗展示损坏恢复卡片，绝不把坏库复制进备份，绝不静默重建空库
	store2 := NewLibraryStore()
	if store2.SelectDirectory(root, false) {
		t.Fatal("损坏库未恢复前 SelectDirectory 应返回 false 以保持引导窗展示损坏卡片")
	}
	t.Cleanup(func() { store2.Close() })

	if !store2.ShowOnboardingWindow || store2.HasActiveLibrary() {
		t.Fatalf("损坏库未恢复前应保持引导窗打开且不视为已激活库: show=%v active=%v", store2.ShowOnboardingWindow, store2.HasActiveLibrary())
	}

	if !store2.CorruptState.IsActive {
		t.Fatal("损坏库应进入损坏待处理状态")
	}
	if store2.CorruptState.LatestBackupPath == "" {
		t.Fatal("损坏状态应携带最新可用备份路径")
	}
	if store2.IsLibraryReadOnly {
		t.Fatal("初始挂载损坏库时不应自动切只读保护模式（由用户选择）")
	}

	// 当天不应出现被污染的备份（backups 里仍只有昨天那份）
	if names, _ := libfs.ListBackupNames(loc); len(names) != 1 {
		t.Fatalf("损坏库被复制进了备份目录: %v", names)
	}

	// 从最近备份恢复
	if !store2.RestoreFromLatestBackup() {
		t.Fatalf("从备份恢复失败: %s", store2.CorruptState.ErrorText)
	}
	if store2.TotalCount() != 1 {
		t.Fatalf("恢复后条目数不对: got %d want 1", store2.TotalCount())
	}
	if store2.CorruptState.IsActive {
		t.Fatal("恢复成功后损坏状态应清除")
	}
	// 坏文件应改名留存
	matches, _ := filepath.Glob(loc.DatabasePath() + ".corrupt-*")
	if len(matches) == 0 {
		t.Fatal("损坏主库未改名留存备查")
	}
}

// TestCorruptNoBackupReadOnlyProtection 验证无备份时只读保护模式拦截写入。
func TestCorruptNoBackupReadOnlyProtection(t *testing.T) {
	root := t.TempDir()
	store := NewLibraryStore()
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载失败: %s", store.OnboardingErrorMessage)
	}
	if store.IngestTextOrURL("无备份场景测试", false) == nil {
		t.Fatal("写入失败")
	}
	loc := *store.CurrentLocation
	store.Close()

	// 清空备份目录，然后损坏主库
	if err := os.RemoveAll(loc.BackupsDirPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(loc.BackupsDirPath(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(loc.DatabasePath(), []byte("这不是一个 SQLite 数据库"), 0o644); err != nil {
		t.Fatal(err)
	}

	store2 := NewLibraryStore()
	store2.SetNotifier(newRecordNotifier())
	if store2.SelectDirectory(root, false) {
		t.Fatal("损坏库未恢复前 SelectDirectory 应返回 false")
	}
	if !store2.CorruptState.IsActive || store2.CorruptState.LatestBackupPath != "" {
		t.Fatalf("损坏状态异常: %+v", store2.CorruptState)
	}

	// 只读保护模式打开（打不开则空列表只读展示）
	if !store2.OpenInReadOnlyProtection() {
		t.Fatal("只读保护模式应成功进入")
	}
	if !store2.IsLibraryReadOnly {
		t.Fatal("应处于只读保护模式")
	}

	// 所有写操作被拦截并给出中文提示
	if item := store2.IngestTextOrURL("尝试写入", false); item != nil {
		t.Fatal("只读模式不应允许收容文本")
	}
	if !strings.Contains(banner(t, store2), "只读保护模式") {
		t.Fatalf("只读拦截提示缺失: %q", banner(t, store2))
	}
	store2.UpdateTitle("a-1", "尝试改标题")
	if !strings.Contains(banner(t, store2), "只读保护模式") {
		t.Fatalf("只读编辑拦截提示缺失: %q", banner(t, store2))
	}
	t.Cleanup(func() { store2.Close() })
}

// TestStartupCleansTmpDir 验证每次可写打开库时清空 .assetry/tmp/ 残留。
func TestStartupCleansTmpDir(t *testing.T) {
	root := t.TempDir()
	store := NewLibraryStore()
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载失败: %s", store.OnboardingErrorMessage)
	}
	loc := *store.CurrentLocation
	store.Close()

	// 人为放残留临时文件（含子目录）
	junkFile := filepath.Join(loc.TmpDirPath(), "ingest-123.tmp")
	if err := os.WriteFile(junkFile, []byte("残留"), 0o644); err != nil {
		t.Fatal(err)
	}
	junkDir := filepath.Join(loc.TmpDirPath(), "stale-dir")
	if err := os.MkdirAll(junkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// files/ 放一个真实文件，验证 tmp 清理不会误伤
	guardFile := filepath.Join(loc.FilesDirPath(), "real.txt")
	if err := os.WriteFile(guardFile, []byte("真实文件"), 0o644); err != nil {
		t.Fatal(err)
	}

	store2 := NewLibraryStore()
	if !store2.SelectDirectory(root, false) {
		t.Fatalf("重开失败: %s", store2.OnboardingErrorMessage)
	}
	t.Cleanup(func() { store2.Close() })

	if _, err := os.Stat(junkFile); !os.IsNotExist(err) {
		t.Fatalf("tmp 残留文件未清理: %v", err)
	}
	if _, err := os.Stat(junkDir); !os.IsNotExist(err) {
		t.Fatalf("tmp 残留目录未清理: %v", err)
	}
	if _, err := os.Stat(guardFile); err != nil {
		t.Fatalf("files/ 真实文件被误删: %v", err)
	}
}

// TestSelfCheckRunsRealMigrateAndQuickCheck 验证 SelfCheck 在 :memory: 真实跑通 V1 建表迁移。
func TestSelfCheckRunsRealMigrateAndQuickCheck(t *testing.T) {
	if err := schema.SelfCheck(); err != nil {
		t.Fatalf("SelfCheck 未通过: %v", err)
	}
}

// TestMigrationIdempotent 验证迁移幂等：已迁移库重复执行不报错不重复建表。
func TestMigrationIdempotent(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "migrate.sqlite"), sqlite.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := schema.MigrateDatabase(ctx, db, schema.MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := schema.MigrateDatabase(ctx, db, schema.MigrateOptions{}); err != nil {
		t.Fatalf("重复迁移应幂等: %v", err)
	}
	// user_version 正确写入
	rows, err := db.Query(ctx, "PRAGMA user_version")
	if err != nil {
		t.Fatal(err)
	}
	if got := rows.Values[0][0].(int64); got != schema.DatabaseUserVersion {
		t.Fatalf("user_version 不对: got %d want %d", got, schema.DatabaseUserVersion)
	}
}

// TestFTSTokenizeAndMatch 验证中文单字切分与 FTS 短语查询。
func TestFTSTokenizeAndMatch(t *testing.T) {
	tokenized := schema.TokenizeForFTS("资产管家 assetry 2026")
	if tokenized != "资 产 管 家 assetry 2026" {
		t.Fatalf("中文单字切分错误: %q", tokenized)
	}

	store := newTestLibraryStore(t)
	store.IngestTextOrURL("资管产品净值曲线研究笔记", false)
	q := newTestQuery()

	// 两字中文查询
	q.text = "净值"
	if got := q.items(store); len(got) != 1 {
		t.Fatalf("两字中文查询未命中: %d", len(got))
	}
	// 单字中文查询
	q.text = "曲"
	if got := q.items(store); len(got) != 1 {
		t.Fatalf("单字中文查询未命中: %d", len(got))
	}
	// 不命中
	q.text = "不存在词"
	if got := q.items(store); len(got) != 0 {
		t.Fatalf("不应命中: %d", len(got))
	}
}

// TestReadOnlyLibraryBlocksAllWrites 验证只读保护模式对所有写路径的拦截。
func TestReadOnlyLibraryBlocksAllWrites(t *testing.T) {
	store := newTestLibraryStore(t)
	store.IngestTextOrURL("只读拦截测试条目", false)
	item := store.Items()[0]

	store.IsLibraryReadOnly = true

	store.UpdateTitle(item.ID, "改标题")
	if item2 := findItemByID(store, item.ID); item2 != nil && item2.Title == "改标题" {
		t.Fatal("只读模式标题被修改")
	}
	store.AddTag(item.ID, "新标签")
	if item2 := findItemByID(store, item.ID); item2 != nil && len(item2.Tags) != 0 {
		t.Fatal("只读模式标签被添加")
	}
	store.DeleteItem(item.ID)
	if store.TotalCount() != 1 {
		t.Fatal("只读模式删除未被拦截")
	}
	if !strings.Contains(banner(t, store), "只读保护模式") {
		t.Fatalf("拦截提示缺失: %q", banner(t, store))
	}
	// 剪贴板文件粘贴在只读模式下也必须保留只读拦截提示，不能被“空剪贴板”覆盖
	clipFile := filepath.Join(t.TempDir(), "clip.png")
	_ = os.WriteFile(clipFile, []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, 0o644)
	if got := store.IngestClipboardContent("", []string{clipFile}, false); got != nil {
		t.Fatal("只读模式剪贴板文件入库应被拦截")
	}
	if !strings.Contains(banner(t, store), "只读保护模式") {
		t.Fatalf("只读剪贴板文件拦截提示被错误覆盖: %q", banner(t, store))
	}
}

func findItemByID(store *LibraryStore, id string) *model.AssetItem {
	for _, it := range store.Items() {
		if it.ID == id {
			cp := it
			return &cp
		}
	}
	return nil
}

// TestLinkNoteDoNotCreateFiles 验证 link/note 不落文件（files/ 保持为空）。
func TestLinkNoteDoNotCreateFiles(t *testing.T) {
	root := t.TempDir()
	store := NewLibraryStore()
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载失败: %s", store.OnboardingErrorMessage)
	}
	t.Cleanup(func() { store.Close() })

	store.IngestTextOrURL("纯文本笔记内容", false)
	store.IngestTextOrURL("https://example.com/page", false)

	entries, err := os.ReadDir(store.CurrentLocation.FilesDirPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("link/note 不应落文件: %v", entries)
	}
}

// TestAssetKindCoverage 验证全部类型判定与展示名。
func TestAssetKindCoverage(t *testing.T) {
	cases := map[string]model.AssetKind{
		".png": model.AssetKindImage, ".mp4": model.AssetKindVideo, ".mp3": model.AssetKindAudio,
		".pdf": model.AssetKindPDF, ".docx": model.AssetKindDoc, ".go": model.AssetKindCode,
		".txt": model.AssetKindText, ".html": model.AssetKindWeb, ".zip": model.AssetKindArchive,
		// Pond 特殊格式矩阵扩充面（QL 缩略图/图标可视化）：图像新格式、相机raw、办公开放格式、网页归档、压缩包变体、代码文本。
		".avif": model.AssetKindImage, ".svg": model.AssetKindImage, ".arw": model.AssetKindImage, ".dng": model.AssetKindImage,
		".odt": model.AssetKindDoc, ".epub": model.AssetKindDoc, ".rtf": model.AssetKindDoc,
		".csv": model.AssetKindText, ".ics": model.AssetKindText, ".mhtml": model.AssetKindWeb,
		".tgz": model.AssetKindArchive, ".7z": model.AssetKindArchive, ".css": model.AssetKindCode,
		".json": model.AssetKindCode, ".xml": model.AssetKindCode, ".mpg": model.AssetKindVideo,
		".flac": model.AssetKindAudio, ".psd": model.AssetKindOther, ".ttf": model.AssetKindOther,
		".unknown": model.AssetKindOther,
	}
	for ext, want := range cases {
		if got := model.AssetKindFromFileExt(ext); got != want {
			t.Fatalf("类型判定错误 %s: got %s want %s", ext, got, want)
		}
	}
	for _, kind := range model.AllAssetKinds() {
		if kind.DisplayName() == "" || kind.ShortLabel() == "" {
			t.Fatalf("类型 %s 缺少中文展示名", kind)
		}
	}
	// OCR 状态覆盖
	for _, st := range []model.OCRStatusKind{model.OCRStatusPending, model.OCRStatusProcessing, model.OCRStatusReady, model.OCRStatusNoText, model.OCRStatusFailed, model.OCRStatusNotApplicable} {
		if st == "" {
			t.Fatalf("OCR 状态 %s 为空", st)
		}
	}
}

// TestNewImageOcrIsPendingNotFakeReady 验证新入库图片 OCR 为 pending，绝无假 ready 与占位正文。
func TestNewImageOcrIsPendingNotFakeReady(t *testing.T) {
	root := t.TempDir()
	ext := t.TempDir()
	store := NewLibraryStore()
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载失败: %s", store.OnboardingErrorMessage)
	}
	t.Cleanup(func() { store.Close() })

	src := filepath.Join(ext, "测试图.png")
	if err := os.WriteFile(src, []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, 0o644); err != nil {
		t.Fatal(err)
	}
	created := store.IngestFiles([]string{src}, false)
	if len(created) != 1 {
		t.Fatal("图片入库失败")
	}
	if created[0].OCR.Kind != model.OCRStatusPending {
		t.Fatalf("新图 OCR 应为 pending: %s", created[0].OCR.Kind)
	}
	if created[0].OCR.Text != "" {
		t.Fatalf("pending 状态不应带正文: %q", created[0].OCR.Text)
	}
	if strings.Contains(created[0].Note, "待 Swift Vision Helper") {
		t.Fatalf("残留假正文占位文案: %q", created[0].Note)
	}
	_ = fmt.Sprint() // 保持 fmt 引用（失败信息使用）
}

// TestBackupWALFailureRollsBackAndAllowsSameDayRetry 验证 WAL 备份失败不会留下残缺当日 .db 阻断同日重试，且带 WAL 的备份可完整恢复。
func TestBackupWALFailureRollsBackAndAllowsSameDayRetry(t *testing.T) {
	root := t.TempDir()
	store := NewLibraryStore()
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载失败: %s", store.OnboardingErrorMessage)
	}
	loc := *store.CurrentLocation
	if store.IngestTextOrURL("仅存在于未 checkpoint WAL 的最新笔记", false) == nil {
		t.Fatal("写入笔记失败")
	}
	// 注意：保持连接未调用 store.Close()，使最新事务留在 -wal 中（模拟上次异常退出残留非空 -wal）
	walPath := loc.DatabasePath() + "-wal"
	if info, err := os.Stat(walPath); err != nil || info.Size() == 0 {
		store.Close()
		t.Fatalf("前置条件未满足：期望存在非空 WAL，got err=%v", err)
	}

	day := time.Date(2026, 11, 27, 10, 0, 0, 0, time.Local)
	targetBackup := filepath.Join(loc.BackupsDirPath(), "20261127.db")
	targetBackupWal := targetBackup + "-wal"

	// 人为在目标 .db-wal 位置放一个非空目录，迫使 WAL 备份落位失败
	if err := os.MkdirAll(filepath.Join(targetBackupWal, "blocker"), 0o755); err != nil {
		store.Close()
		t.Fatal(err)
	}

	created, _, err := libfs.BackupDatabaseOnOpen(loc, day)
	if err == nil || created {
		store.Close()
		t.Fatalf("WAL 落位失败时 BackupDatabaseOnOpen 应返回错误: created=%v err=%v", created, err)
	}
	// 关键断言：正式 .db 绝不能残留在 backups/ 下阻断同日重试
	if _, statErr := os.Stat(targetBackup); !os.IsNotExist(statErr) {
		store.Close()
		t.Fatalf("备份失败后残留了缺 WAL 的当日 .db: %v", statErr)
	}

	// 移除阻碍后在同一天重试备份：应成功生成 .db 与 .db-wal
	if err := os.RemoveAll(targetBackupWal); err != nil {
		store.Close()
		t.Fatal(err)
	}
	createdRetry, gotPath, err := libfs.BackupDatabaseOnOpen(loc, day.Add(10*time.Minute))
	store.Close()
	if err != nil || !createdRetry || gotPath != targetBackup {
		t.Fatalf("同日重试备份失败: created=%v path=%s err=%v", createdRetry, gotPath, err)
	}
	if _, err := os.Stat(targetBackupWal); err != nil {
		t.Fatalf("重试成功后应一并生成备份 WAL: %v", err)
	}

	// 进一步验证：主库与旧 WAL 同时损坏时，从这份含 WAL 的备份恢复并重开仍能完整找回最新笔记
	if err := os.WriteFile(loc.DatabasePath(), []byte("corrupted main db"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(loc.DatabasePath()+"-wal", []byte("corrupted stale wal"), 0o644); err != nil {
		t.Fatal(err)
	}

	store2 := NewLibraryStore()
	if store2.SelectDirectory(root, false) {
		t.Fatal("损坏库不应直接挂载成功")
	}
	if !store2.RestoreFromLatestBackup() {
		t.Fatalf("从含 WAL 的备份恢复失败: %s", store2.CorruptState.ErrorText)
	}
	// 验证损坏的主库与损坏的 -wal 均被完整留存备查，未被 sqlite.Open 或改名覆盖丢失
	corruptMainMatches, _ := filepath.Glob(loc.DatabasePath() + ".corrupt-*")
	hasCorruptDB, hasCorruptWAL := false, false
	for _, m := range corruptMainMatches {
		if strings.HasSuffix(m, "-wal") {
			hasCorruptWAL = true
		} else if !strings.HasSuffix(m, "-shm") {
			hasCorruptDB = true
		}
	}
	if !hasCorruptDB || !hasCorruptWAL {
		t.Fatalf("损坏主库与损坏 WAL 应同时留存备查: matches=%v", corruptMainMatches)
	}
	store2.Close()

	store3 := NewLibraryStore()
	if !store3.SelectDirectory(root, false) {
		t.Fatalf("恢复并重开后挂载失败: %s", store3.OnboardingErrorMessage)
	}
	t.Cleanup(func() { store3.Close() })
	if store3.TotalCount() != 1 || !strings.Contains(store3.Items()[0].Note, "仅存在于未 checkpoint WAL") {
		t.Fatalf("从含 WAL 备份恢复的数据不完整: count=%d items=%+v", store3.TotalCount(), store3.Items())
	}
}

// TestRestoreFailurePreservesMainDBAndRejectsUncleanableWAL 验证恢复失败或旧 WAL 无法移走时自动回滚，绝不丢掉原主库或带脏 WAL 继续。
func TestRestoreFailurePreservesMainDBAndRejectsUncleanableWAL(t *testing.T) {
	root := t.TempDir()
	store := NewLibraryStore()
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载失败: %s", store.OnboardingErrorMessage)
	}
	if store.IngestTextOrURL("恢复回滚保护验证", false) == nil {
		t.Fatal("写入失败")
	}
	loc := *store.CurrentLocation
	store.Close()

	// 先生成一份合法备份
	day := time.Date(2026, 11, 26, 9, 0, 0, 0, time.Local)
	if _, _, err := libfs.BackupDatabaseOnOpen(loc, day); err != nil {
		t.Fatalf("生成合法备份失败: %v", err)
	}

	// 场景 A：备份本身已损坏，调用 RestoreFromBackup 时原主库文件必须原封不动保留在原路径
	origBytes := []byte("original-corrupt-db-must-stay-if-restore-fails")
	if err := os.WriteFile(loc.DatabasePath(), origBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	badBackup := filepath.Join(loc.BackupsDirPath(), "20261127.db")
	if err := os.WriteFile(badBackup, []byte("broken-backup-file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := libfs.RestoreFromBackup(loc, day, schema.VerifyAndCheckpointStagedDB); err == nil {
		t.Fatal("损坏的备份不应恢复成功")
	}
	afterBytes, err := os.ReadFile(loc.DatabasePath())
	if err != nil || string(afterBytes) != string(origBytes) {
		t.Fatalf("恢复失败后原主库丢失或被改写: err=%v got=%q", err, string(afterBytes))
	}
	_ = os.Remove(badBackup)

	// 场景 B：备份完好（20261126.db），但旧主库旁边的 -wal 异常是个非空目录无法按文件清理 -> 必须中止恢复并把原主库回滚归位
	if err := os.Remove(loc.DatabasePath() + "-wal"); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(loc.DatabasePath()+"-wal", "locked"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := libfs.RestoreFromBackup(loc, day, schema.VerifyAndCheckpointStagedDB); err == nil {
		t.Fatal("旧 WAL 异常无法安全移走时必须中止恢复")
	}
	afterRollback, err := os.ReadFile(loc.DatabasePath())
	if err != nil || string(afterRollback) != string(origBytes) {
		t.Fatalf("旧 WAL 移走失败后原主库未回滚归位: err=%v got=%q", err, string(afterRollback))
	}

	// 移除异常目录后再次恢复应成功
	if err := os.RemoveAll(loc.DatabasePath() + "-wal"); err != nil {
		t.Fatal(err)
	}
	if err := libfs.RestoreFromBackup(loc, day, schema.VerifyAndCheckpointStagedDB); err != nil {
		t.Fatalf("排除异常后恢复应成功: %v", err)
	}
	if err := schema.CheckDatabaseFile(loc.DatabasePath()); err != nil {
		t.Fatalf("恢复后的主库完整性校验失败: %v", err)
	}
}
