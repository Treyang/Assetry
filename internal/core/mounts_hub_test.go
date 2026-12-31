package core

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/appconfig"
	"assetry/internal/core/identity"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
)

func TestM1HubOpenMultiMountScanFilterDualTierAndRelations(t *testing.T) {
	base := t.TempDir()
	hubDir := filepath.Join(base, "assetry-hub")
	diaryDir := filepath.Join(base, "日记库")
	researchDir := filepath.Join(base, "科研库")
	for _, d := range []string{
		diaryDir,
		filepath.Join(diaryDir, ".git"),
		researchDir,
		filepath.Join(researchDir, "node_modules", "pkg"),
		filepath.Join(researchDir, "Demo.app"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 两个目录各自放同名 README.md，以及应排除的隐藏文件、node_modules、macOS 包目录和 0 字节文件
	mustWrite := func(p, content string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(filepath.Join(diaryDir, "README.md"), "日记库说明：记录每日思考与沉淀")
	mustWrite(filepath.Join(diaryDir, "2026-12-06.md"), "今天完成多文件夹挂载架构设计")
	mustWrite(filepath.Join(diaryDir, ".git", "config"), "should-be-excluded")
	mustWrite(filepath.Join(diaryDir, "empty.txt"), "")

	mustWrite(filepath.Join(researchDir, "README.md"), "科研库说明：存放原始论文与精读笔记")
	mustWrite(filepath.Join(researchDir, "paper1.pdf"), "%PDF-1.4 fake pdf payload 1")
	mustWrite(filepath.Join(researchDir, "paper2.pdf"), "%PDF-1.4 fake pdf payload 2")
	mustWrite(filepath.Join(researchDir, "node_modules", "pkg", "index.js"), "console.log('skip')")
	mustWrite(filepath.Join(researchDir, "Demo.app", "Info.plist"), "skip bundle")

	store := NewLibraryStore()
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	defer store.Close()

	if !store.IsHubMode() {
		t.Fatalf("OpenHub 后 IsHubMode 应为 true")
	}
	if _, ok := store.InboxMount(); !ok {
		t.Fatalf("OpenHub 必须自动登记内置收件箱挂载")
	}
	if _, ok := store.CollectionsMount(); !ok {
		t.Fatalf("OpenHub 必须自动登记内置收藏夹挂载")
	}

	// 登记两个用户挂载：日记库(asset + journal) 与 科研库(mixed + docs)，均默认 read_write
	diaryMount, err := store.AddMount(diaryDir, AddMountOptions{
		DisplayName: "日记库",
		DefaultTier: model.MountDefaultTierAsset,
		Template:    model.MountTemplateJournal,
	})
	if err != nil {
		t.Fatalf("挂载日记库失败: %v", err)
	}
	if diaryMount.Capability != model.MountCapabilityReadWrite {
		t.Fatalf("默认权限应为 read_write，实际 %s", diaryMount.Capability)
	}

	researchMount, err := store.AddMount(researchDir, AddMountOptions{
		DisplayName: "科研库",
		DefaultTier: model.MountDefaultTierMixed,
		Template:    model.MountTemplateDocs,
	})
	if err != nil {
		t.Fatalf("挂载科研库失败: %v", err)
	}
	if researchMount.Capability != model.MountCapabilityReadWrite {
		t.Fatalf("混合/原始资料文件夹默认权限也应为 read_write，实际 %s", researchMount.Capability)
	}

	// 验证外部挂载目录绝不产生 .assetry
	for _, dir := range []string{diaryDir, researchDir} {
		if _, err := os.Stat(filepath.Join(dir, libfs.MetaDirName)); !os.IsNotExist(err) {
			t.Fatalf("外部挂载目录绝不能出现 .assetry 目录: %s", dir)
		}
	}

	// 执行多挂载扫描对账
	res1, err := store.ReconcileMount(diaryMount.UID)
	if err != nil {
		t.Fatalf("扫描日记库失败: %v", err)
	}
	if res1.Added != 2 {
		t.Fatalf("日记库应只扫入 2 个有效文件（跳过 .git 与 0 字节），实际 Added=%d", res1.Added)
	}
	res2, err := store.ReconcileMount(researchMount.UID)
	if err != nil {
		t.Fatalf("扫描科研库失败: %v", err)
	}
	if res2.Added != 3 {
		t.Fatalf("科研库应只扫入 3 个有效文件（跳过 node_modules 与 .app），实际 Added=%d", res2.Added)
	}

	// 两个挂载的 README.md 均已入库且 ItemAbsPath 指向各自目录
	allItems := store.Items()
	if len(allItems) != 5 {
		t.Fatalf("总条目数应为 5，实际 %d", len(allItems))
	}
	readmeCount := 0
	var paper1, paper2, diaryNote model.AssetItem
	for _, it := range allItems {
		if it.RelativePath == "README.md" {
			readmeCount++
		}
		if it.RelativePath == "paper1.pdf" {
			paper1 = it
		}
		if it.RelativePath == "paper2.pdf" {
			paper2 = it
		}
		if it.RelativePath == "2026-12-06.md" {
			diaryNote = it
		}
		abs := store.ItemAbsPath(it)
		if _, statErr := os.Stat(abs); statErr != nil {
			t.Fatalf("ItemAbsPath 无法定位真实文件 %s: %v", abs, statErr)
		}
	}
	if readmeCount != 2 {
		t.Fatalf("跨挂载同名 README.md 应并存 2 条，实际 %d", readmeCount)
	}

	// 025 规格：双层解耦验证——即使日记库默认 asset，扫入文件也统一落 source，需显式精选才进入资产层。
	assets := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterAssets}})
	sources := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterSources}})
	if len(assets) != 0 || len(sources) != 5 {
		t.Fatalf("双层归属计数不符: assets=%d(want 0) sources=%d(want 5)", len(assets), len(sources))
	}

	// 原地把 paper1.pdf 标为资产（零复制，原文件不动，tier_locked=1）
	if err := store.SetItemAssetTier(paper1.ID, model.AssetTierAsset); err != nil {
		t.Fatalf("原地标为资产失败: %v", err)
	}
	assetsAfter := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterAssets}})
	if len(assetsAfter) != 1 {
		t.Fatalf("原地标为资产后资产总数应为 1，实际 %d", len(assetsAfter))
	}
	// 修改科研库默认归属为 source，不能覆盖已锁定的 paper1.pdf
	if err := store.UpdateMountDefaultTier(researchMount.UID, model.MountDefaultTierSource); err != nil {
		t.Fatalf("修改科研库默认归属失败: %v", err)
	}
	p1Reloaded, ok := store.ItemByUID(paper1.UID)
	if !ok || p1Reloaded.AssetTier != model.AssetTierAsset || !p1Reloaded.TierLocked {
		t.Fatalf("用户已锁定的条目不应被修改文件夹默认归属覆盖: %+v", p1Reloaded)
	}

	// 6 大类 + 扩展名 + 中文 FTS 组合检索
	pdfHits := store.FilterItems(model.ItemQuery{
		KindGroup: model.KindGroupDocument,
		Exts:      []string{".pdf"},
	})
	if len(pdfHits) != 2 {
		t.Fatalf("文档大类 + .pdf 过滤应命中 2 条，实际 %d", len(pdfHits))
	}
	ftsDiary := store.FilterItems(model.ItemQuery{
		Text:      "挂载架构",
		MountUIDs: []string{diaryMount.UID},
		KindGroup: model.KindGroupDocument,
		Exts:      []string{"md"},
	})
	if len(ftsDiary) != 1 || ftsDiary[0].UID != diaryNote.UID {
		t.Fatalf("组合 FTS+挂载+大类+扩展名检索未命中预期日记: %+v", ftsDiary)
	}

	// 双向血缘（1 对多）：diaryNote 同时 derived_from paper1 与 paper2
	if err := store.AddItemRelation(diaryNote.UID, paper1.UID, model.RelationDerivedFrom); err != nil {
		t.Fatalf("写入血缘 1 失败: %v", err)
	}
	if err := store.AddItemRelation(diaryNote.UID, paper2.UID, model.RelationDerivedFrom); err != nil {
		t.Fatalf("写入血缘 2 失败: %v", err)
	}
	// 自环必须被拒绝
	if err := store.AddItemRelation(diaryNote.UID, diaryNote.UID, model.RelationDerivedFrom); err == nil {
		t.Fatalf("自环血缘必须被拒绝")
	}
	noteSources, noteDerived, err := store.RelationsForUID(diaryNote.UID)
	if err != nil || len(noteSources) != 2 || len(noteDerived) != 0 {
		t.Fatalf("日记血缘查询异常: sources=%d derived=%d err=%v", len(noteSources), len(noteDerived), err)
	}
	_, p1Derived, err := store.RelationsForUID(paper1.UID)
	if err != nil || len(p1Derived) != 1 || p1Derived[0].FromUID != diaryNote.UID {
		t.Fatalf("论文反向血缘查询异常: derived=%+v err=%v", p1Derived, err)
	}

	// URI 解析
	uri, err := identity.AssetURI(store.LibraryUID(), diaryNote.UID)
	if err != nil {
		t.Fatalf("构造 AssetURI 失败: %v", err)
	}
	if found, ok := store.ItemByURI(uri); !ok || found.UID != diaryNote.UID {
		t.Fatalf("ItemByURI(%q) 未命中目标条目", uri)
	}

	// 再次重新打开同一个 Hub，验证幂等且系统挂载不重复
	store.Close()
	reopened := NewLibraryStore()
	if err := reopened.OpenHub(hubDir); err != nil {
		t.Fatalf("重新 OpenHub 失败: %v", err)
	}
	defer reopened.Close()
	if len(reopened.Mounts()) != 5 {
		t.Fatalf("重开后挂载总数应保持 5（收件箱 + 收藏夹 + 截屏 + 2 用户），实际 %d", len(reopened.Mounts()))
	}
	if len(reopened.VisibleMounts()) != 4 {
		t.Fatalf("侧栏可见挂载应为 4（截屏 + 收件箱 + 2 用户），实际 %d", len(reopened.VisibleMounts()))
	}
}

func TestM1MountReadOnlyGuardDeleteUndoOfflineRelocateAndRemove(t *testing.T) {
	base := t.TempDir()
	hubDir := filepath.Join(base, "hub")
	workDir := filepath.Join(base, "work")
	relocatedDir := filepath.Join(base, "work-moved")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	docPath := filepath.Join(workDir, "memo.md")
	if err := os.WriteFile(docPath, []byte("可编辑原稿内容"), 0o644); err != nil {
		t.Fatal(err)
	}

	store := NewLibraryStore()
	store.SetTrashService(newTempTrashService(t))

	if err := store.OpenHub(hubDir); err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	m, err := store.AddMount(workDir, AddMountOptions{DisplayName: "工作台"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReconcileMount(m.UID); err != nil {
		t.Fatal(err)
	}
	items := store.Items()
	if len(items) != 1 {
		t.Fatalf("应扫描出 1 条 memo.md，实际 %d", len(items))
	}
	origUID := items[0].UID
	origID := items[0].ID

	// 1. 切只读保护后删除必须被拦截，原文件完好
	if err := store.UpdateMountCapability(m.UID, model.MountCapabilityReadOnly); err != nil {
		t.Fatal(err)
	}
	if outcome := store.DeleteItem(origID); outcome != DeleteFailed {
		t.Fatalf("只读挂载删除必须返回 DeleteFailed，实际 %v", outcome)
	}
	if _, err := os.Stat(docPath); err != nil {
		t.Fatalf("只读挂载被拦截后原文件必须完好: %v", err)
	}

	// 2. 切回 read_write：删除需二次确认 → 确认进废纸篓 → Cmd+Z 原样放回且 UID 不变
	if err := store.UpdateMountCapability(m.UID, model.MountCapabilityReadWrite); err != nil {
		t.Fatal(err)
	}
	if outcome := store.DeleteItem(origID); outcome != DeleteNeedsInPlaceConfirm {
		t.Fatalf("挂载目录原有文件删除应触发二次确认，实际 %v", outcome)
	}
	if outcome := store.ConfirmPendingInPlaceDelete(); outcome != DeletePerformed {
		t.Fatalf("确认删除应成功，实际 %v", outcome)
	}
	if _, err := os.Stat(docPath); !os.IsNotExist(err) {
		t.Fatalf("删除后原文件应已移入废纸篓")
	}
	restored := store.UndoLastDelete()
	if restored == nil || restored.UID != origUID {
		t.Fatalf("撤回删除应恢复原条目且 UID 不变: got=%+v wantUID=%s", restored, origUID)
	}
	if _, err := os.Stat(docPath); err != nil {
		t.Fatalf("撤回后原文件应放回挂载目录原位: %v", err)
	}

	// 3. 模拟目录搬家/拔盘 -> 离线保护不标缺失 -> RelocateMount 恢复在线且 UID 不变
	if err := os.Rename(workDir, relocatedDir); err != nil {
		t.Fatal(err)
	}
	if !store.RefreshMountOnlineStates() {
		t.Fatalf("目录消失后 RefreshMountOnlineStates 应感知状态变化")
	}
	offlineMount, _ := store.MountByUID(m.UID)
	if offlineMount.State != model.MountStateOffline {
		t.Fatalf("消失目录状态应为 offline，实际 %s", offlineMount.State)
	}
	// 离线状态下扫描对账绝不标记缺失
	if _, err := store.ReconcileMount(m.UID); err != nil {
		t.Fatalf("离线挂载扫描不应报错: %v", err)
	}
	if err := store.reloadItemsFromDB(); err != nil {
		t.Fatal(err)
	}
	offlineItem, ok := store.ItemByUID(origUID)
	if !ok || offlineItem.FileHealth.Missing {
		t.Fatalf("离线挂载条目必须保留且不得标记 missing: %+v", offlineItem)
	}
	// 离线时删除必须被拦截
	if outcome := store.DeleteItem(origID); outcome != DeleteFailed {
		t.Fatalf("离线挂载删除必须被拦截，实际 %v", outcome)
	}

	// 重新指定位置 -> 恢复在线、路径切到新目录、UID 不变
	relocatedMount, err := store.RelocateMount(m.UID, relocatedDir)
	if err != nil {
		t.Fatalf("重定位挂载失败: %v", err)
	}
	if relocatedMount.State != model.MountStateOnline {
		t.Fatalf("重定位后挂载应恢复 online，实际 %s", relocatedMount.State)
	}
	relinkedItem, ok := store.ItemByUID(origUID)
	if !ok || relinkedItem.LocalFilePath != filepath.Join(relocatedMount.RootPath, "memo.md") {
		t.Fatalf("重定位后条目路径未更新到新目录: %+v", relinkedItem)
	}

	// 4. 移除挂载：只清理索引与 FTS，磁盘上的原文件一根毛不动
	if err := store.RemoveMount(m.UID); err != nil {
		t.Fatalf("移除挂载失败: %v", err)
	}
	if len(store.Items()) != 0 {
		t.Fatalf("移除挂载后活跃条目应清零，实际 %d", len(store.Items()))
	}
	if _, err := os.Stat(filepath.Join(relocatedDir, "memo.md")); err != nil {
		t.Fatalf("移除挂载绝不能删磁盘原文件: %v", err)
	}

	// 5. 扫描上限保护测试
	snap, err := ScanMountFilesAsync(context.Background(), model.Mount{ID: 99, RootPath: relocatedDir}, 1)
	if err == nil {
		// 刚好 1 个文件等于 maxFiles 时允许，写第 2 个文件必须触发 ErrMountScanLimitExceeded
		if err := os.WriteFile(filepath.Join(relocatedDir, "second.md"), []byte("second"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err = ScanMountFilesAsync(context.Background(), model.Mount{ID: 99, RootPath: relocatedDir}, 1)
		if err == nil {
			t.Fatalf("超过 maxFiles 时必须返回 ErrMountScanLimitExceeded (snap=%d)", len(snap.Files))
		}
	}
}

func TestM1ReviewBlockingRegressions(t *testing.T) {
	base := t.TempDir()
	hubDir := filepath.Join(base, "hub")
	dirA := filepath.Join(base, "mountA")
	dirB := filepath.Join(base, "mountB")
	unrelatedDir := filepath.Join(base, "unrelated")
	copiedADir := filepath.Join(base, "mountA-copy")
	for _, d := range []string{
		filepath.Join(dirA, "files"),
		filepath.Join(dirB, "files"),
		unrelatedDir,
		filepath.Join(copiedADir, "files"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dirA, "files", "same.md"), []byte("A 内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "files", "same.md"), []byte("B 内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unrelatedDir, "other.md"), []byte("无关文件"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copiedADir, "files", "same.md"), []byte("A 内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 在 Hub 根目录放一个与测试条目同名的文件，验证 B4/B7 绝不误碰或误扫 Hub 根文件
	hubStrayFile := filepath.Join(hubDir, "stray.txt")

	store := NewLibraryStore()
	store.SetTrashService(newTempTrashService(t))
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := os.WriteFile(hubStrayFile, []byte("hub 根文件，不得被误删或无挂载扫入"), 0o644); err != nil {
		t.Fatal(err)
	}

	mA, err := store.AddMount(dirA, AddMountOptions{DisplayName: "目录A"})
	if err != nil {
		t.Fatal(err)
	}
	mB, err := store.AddMount(dirB, AddMountOptions{DisplayName: "目录B"})
	if err != nil {
		t.Fatal(err)
	}

	// B3: 挂载 A 的 files/same.md 登记在途时，只跳过挂载 A，挂载 B 的同名 files/same.md 必须正常入库
	store.ingestRuntime.RegisterMountInflight(mA.ID, "files/same.md")
	resA, err := store.ReconcileMount(mA.UID)
	if err != nil || resA.SkippedInFlight != 1 || resA.Added != 0 {
		t.Fatalf("挂载 A 在途文件应被跳过: res=%+v err=%v", resA, err)
	}
	resB, err := store.ReconcileMount(mB.UID)
	if err != nil || resB.Added != 1 || resB.SkippedInFlight != 0 {
		t.Fatalf("挂载 B 同名文件不应受挂载 A 在途影响: res=%+v err=%v", resB, err)
	}
	store.ingestRuntime.RemoveMountInflight(mA.ID, "files/same.md")
	if _, err := store.ReconcileMount(mA.UID); err != nil {
		t.Fatal(err)
	}

	// B7: Hub 模式下调用 Reconcile() 必须走多挂载路径，不误标 missing、不把 Hub 根杂文件扫入库
	recAll, err := store.Reconcile()
	if err != nil || recAll.Missing != 0 || recAll.Added != 0 {
		t.Fatalf("Hub 模式 Reconcile() 异常: res=%+v err=%v", recAll, err)
	}
	if len(store.Items()) != 2 {
		t.Fatalf("Hub 根杂文件不应被扫入库，条目数应保持 2，实际 %d", len(store.Items()))
	}

	// 建议 4: 血缘写入必须拒绝悬空不存在的 UID
	fakeUID := identity.NewULID(store.nowFn())
	if err := store.AddItemRelation(store.Items()[0].UID, fakeUID, model.RelationDerivedFrom); err == nil {
		t.Fatalf("指向不存在条目的悬空血缘必须被拒绝")
	}

	// B1: RelocateMount 指向无关目录必须拒绝；指向内容一致的拷贝目录应允许
	if _, err := store.RelocateMount(mA.UID, unrelatedDir); err == nil {
		t.Fatalf("RelocateMount 指向无关目录必须被拒绝")
	}
	if _, err := store.RelocateMount(mA.UID, copiedADir); err != nil {
		t.Fatalf("RelocateMount 指向含相同样本文件的拷贝目录应成功: %v", err)
	}

	// B2: 旧路径的晚到快照必须被直接丢弃，不误标 missing、不改在线态
	staleSnap := MountScanSnapshot{
		MountID:   mA.ID,
		MountUID:  mA.UID,
		RootPath:  mA.RootPath, // 旧路径 dirA，现已重定位到 copiedADir
		RootDev:   mA.RootDev,
		RootInode: mA.RootInode,
		Offline:   true,
		Files:     map[string]diskFileStat{},
	}
	if _, err := store.ApplyMountScanSnapshot(staleSnap); err != nil {
		t.Fatalf("丢弃过期快照不应报错: %v", err)
	}
	curMA, _ := store.MountByUID(mA.UID)
	if curMA.State != model.MountStateOnline {
		t.Fatalf("旧路径晚到离线快照绝不能把已重定位的在线挂载改回 offline")
	}

	// B4: Hub 模式下带路径但缺失有效挂载归属的孤儿条目，路径解析与删除均必须失败关闭，绝不碰 Hub 根同名文件
	orphan := model.AssetItem{
		ID:           "a-999999",
		UID:          identity.NewULID(store.nowFn()),
		Title:        "stray",
		Kind:         model.AssetKindText,
		Storage:      "managed",
		RelativePath: "stray.txt",
		MountID:      0,
	}
	store.baseItems = append(store.baseItems, orphan)
	if _, ok := store.MountRootForItem(orphan); ok {
		t.Fatalf("Hub 模式下缺失挂载归属的条目绝不能回退到 Hub 根")
	}
	if outcome := store.DeleteItem(orphan.ID); outcome != DeleteFailed {
		t.Fatalf("Hub 模式下孤儿归属条目删除必须失败关闭，实际 %v", outcome)
	}
	if _, err := os.Stat(hubStrayFile); err != nil {
		t.Fatalf("Hub 根同名文件绝不能被误删: %v", err)
	}
	store.baseItems = store.baseItems[:len(store.baseItems)-1]

	// B5: 离线挂载禁止元数据修改（SetItemAssetTier / UpdateMountDefaultTier / AddTag）且 OCR 队列跳过离线图片
	imgPath := filepath.Join(dirB, "pic.png")
	if err := os.WriteFile(imgPath, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReconcileMount(mB.UID); err != nil {
		t.Fatal(err)
	}
	var bItem model.AssetItem
	for _, it := range store.Items() {
		if it.MountUID == mB.UID && it.RelativePath == "files/same.md" {
			bItem = it
		}
	}
	// 移除 dirB 模拟外接盘拔出
	movedB := filepath.Join(base, "dirB-unplugged")
	if err := os.Rename(dirB, movedB); err != nil {
		t.Fatal(err)
	}
	store.RefreshMountOnlineStates()
	if err := store.SetItemAssetTier(bItem.ID, model.AssetTierSource); err == nil {
		t.Fatalf("离线挂载条目必须拒绝 SetItemAssetTier")
	}
	if err := store.UpdateMountDefaultTier(mB.UID, model.MountDefaultTierSource); err == nil {
		t.Fatalf("离线挂载必须拒绝 UpdateMountDefaultTier")
	}
	store.AddTag(bItem.ID, "不应写入")
	recheckB, _ := store.ItemByUID(bItem.UID)
	if len(recheckB.Tags) != 0 {
		t.Fatalf("离线挂载条目必须拦截 AddTag 写入，实际 tags=%v", recheckB.Tags)
	}
	if _, ok, err := store.NextOCRJob(); err != nil || ok {
		t.Fatalf("离线挂载中的待 OCR 图片不得被 NextOCRJob 领取: ok=%v err=%v", ok, err)
	}
}

func TestM1Round2EndToEndIngestInflightUndoAndZeroIdentityGuards(t *testing.T) {
	base := t.TempDir()
	hubDir := filepath.Join(base, "hub")
	dirA := filepath.Join(base, "mountA")
	dirB := filepath.Join(base, "mountB")
	extDir := filepath.Join(base, "external")
	for _, d := range []string{dirA, dirB, extDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	extFile := filepath.Join(extDir, "hello.md")
	if err := os.WriteFile(extFile, []byte("来自外部的新文档"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "hello.md"), []byte("目录 B 原有同名文档"), 0o644); err != nil {
		t.Fatal(err)
	}

	store := NewLibraryStore()
	trash := newTempTrashService(t)
	store.SetTrashService(trash)
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	mA, err := store.AddMount(dirA, AddMountOptions{DisplayName: "目录A"})
	if err != nil {
		t.Fatal(err)
	}
	mB, err := store.AddMount(dirB, AddMountOptions{DisplayName: "目录B"})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 真实 BeginMountFileIngest → RunIngestJob（落盘在途未提交）→ 双挂载同时扫描对账 → CommitIngest
	_, jobs, err := store.BeginMountFileIngest(mA.UID, []string{extFile}, false)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("BeginMountFileIngest 失败: len=%d err=%v", len(jobs), err)
	}
	prepared, err := ingest.RunIngestJob(jobs[0])
	if err != nil || !prepared.Placed {
		t.Fatalf("RunIngestJob 失败: prepared=%+v err=%v", prepared, err)
	}
	// 验证文件平铺落在了挂载 A 根目录（绝不建 files/ 或 .assetry/）
	if _, err := os.Stat(filepath.Join(dirA, "hello.md")); err != nil {
		t.Fatalf("落位文件未平铺到挂载根目录: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirA, libfs.FilesDirName)); !os.IsNotExist(err) {
		t.Fatalf("用户挂载目录绝不能建 files/ 子目录")
	}
	// 此时尚未 CommitIngest：挂载 A 扫描必须跳过在途 hello.md，挂载 B 的同名 hello.md 必须正常入库
	resA, err := store.ReconcileMount(mA.UID)
	if err != nil || resA.SkippedInFlight != 1 || resA.Added != 0 {
		t.Fatalf("真实在途期间挂载 A 应跳过 hello.md: res=%+v err=%v", resA, err)
	}
	resB, err := store.ReconcileMount(mB.UID)
	if err != nil || resB.Added != 1 || resB.SkippedInFlight != 0 {
		t.Fatalf("挂载 B 同名 hello.md 不应被挂载 A 在途阻断: res=%+v err=%v", resB, err)
	}
	// 提交后在途键必须注销，条目正式落库并归属挂载 A
	saved, outcome, err := store.CommitIngest(context.Background(), prepared)
	if err != nil || outcome != ingest.CommitInserted || saved.MountID != mA.ID {
		t.Fatalf("CommitIngest 失败: outcome=%v mountID=%d err=%v", outcome, saved.MountID, err)
	}
	if store.ingestRuntime.IsMountPathInflight(mA.ID, prepared.RelativePath) {
		t.Fatalf("CommitIngest 完成后必须注销按挂载隔离的在途键")
	}

	// 2. B2 零值目录身份（RootInode=0）快照必须失败关闭丢弃，不得误标 missing
	zeroIDSnap := MountScanSnapshot{
		MountID:   mA.ID,
		MountUID:  mA.UID,
		RootPath:  mA.RootPath,
		RootDev:   0,
		RootInode: 0,
		Offline:   false,
		Files:     map[string]diskFileStat{},
	}
	if res, err := store.ApplyMountScanSnapshot(zeroIDSnap); err != nil || res.Missing != 0 {
		t.Fatalf("零值目录身份快照必须直接丢弃不得误标 missing: res=%+v err=%v", res, err)
	}
	if refreshed, ok := store.ItemByUID(saved.UID); !ok || refreshed.FileHealth.Missing {
		t.Fatalf("零值目录身份快照后条目不得变 missing: %+v", refreshed)
	}

	// 3. B4 撤回路径 Hub 失败关闭：缺失有效挂载归属的陈旧快照绝不能把废纸篓文件放回 Hub 根
	trashedFile := filepath.Join(trash.root, "evil.txt")
	if err := os.WriteFile(trashedFile, []byte("must not restore to hub root"), 0o644); err != nil {
		t.Fatal(err)
	}
	store.pushUndoEntry(&deletedSnapshot{
		item:        model.AssetItem{ID: "a-888888", UID: identity.NewULID(store.nowFn()), Title: "evil", RelativePath: "evil.txt"},
		index:       0,
		relPath:     "evil.txt",
		trashPath:   trashedFile,
		libraryRoot: store.CurrentLocation.RootPath,
	})
	if restored := store.UndoLastDelete(); restored != nil {
		t.Fatalf("Hub 模式下无有效挂载归属的撤回快照必须失败关闭，实际返回 %+v", restored)
	}
	if _, err := os.Stat(filepath.Join(hubDir, "evil.txt")); !os.IsNotExist(err) {
		t.Fatalf("废纸篓文件绝不能被恢复到 Hub 根目录")
	}
}

// mustRealPath 解析真实路径，用于和库里记录的挂载根路径（已解析符号链接）比较。
func mustRealPath(t *testing.T, path string) string {
	t.Helper()
	real, err := libfs.EvalRealPath(path)
	if err != nil {
		t.Fatalf("解析真实路径失败(%s): %v", path, err)
	}
	return real
}

// seedHubSampleData 在 Hub 中准备「一个「全部」文件 + 一个用户挂载文件」，返回用户挂载与条目数。
func seedHubSampleData(t *testing.T, store *LibraryStore, hubDir, workDir string) (model.Mount, int) {
	t.Helper()
	inbox, ok := store.InboxMount()
	if !ok {
		t.Fatalf("内置「全部」挂载缺失")
	}
	if wantFiles := filepath.Join(mustRealPath(t, hubDir), libfs.FilesDirName); inbox.RootPath != wantFiles {
		t.Fatalf("「全部」挂载应指向 files/ 兜底目录: got=%q want=%q", inbox.RootPath, wantFiles)
	}
	if err := os.WriteFile(filepath.Join(inbox.RootPath, "全部样本.md"), []byte("全部样本内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReconcileMount(inbox.UID); err != nil {
		t.Fatalf("扫描「全部」目录失败: %v", err)
	}
	m, err := store.AddMount(workDir, AddMountOptions{DisplayName: "工作目录"})
	if err != nil {
		t.Fatalf("登记用户挂载失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "memo.md"), []byte("工作目录日记内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReconcileMount(m.UID); err != nil {
		t.Fatalf("扫描用户挂载失败: %v", err)
	}
	return m, len(store.Items())
}

// corruptHubDatabase 把 hub.sqlite 覆盖成垃圾字节并清掉残留 WAL/SHM，模拟真实损坏现场。
func corruptHubDatabase(t *testing.T, loc libfs.LibraryLocation) {
	t.Helper()
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(loc.HubDatabasePath() + suffix); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	junk := []byte("SQLite format 3\x00但后面全是垃圾字节，这不是一个有效的数据库 garbage garbage garbage")
	if err := os.WriteFile(loc.HubDatabasePath(), junk, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHubCorruptDatabaseRestoreAndReadOnlyProtection(t *testing.T) {
	base := t.TempDir()
	hubDir := filepath.Join(base, "hub")
	workDir := filepath.Join(base, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	store := NewLibraryStore()
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	workMount, wantItems := seedHubSampleData(t, store, hubDir, workDir)
	store.Close()

	loc := libfs.NewLibraryLocation(hubDir)
	backupPath := filepath.Join(loc.BackupsDirPath(), "20260101.db")
	if err := libfs.CopyFileAtomic(loc.HubDatabasePath(), filepath.Join(loc.TmpDirPath(), "seed-hub-backup.tmp"), backupPath); err != nil {
		t.Fatalf("种子备份失败: %v", err)
	}
	if err := schema.CheckDatabaseFile(backupPath); err != nil {
		t.Fatalf("种子备份不可用: %v", err)
	}

	corruptHubDatabase(t, loc)

	store2 := NewLibraryStore()
	// 损坏的 hub.sqlite：可写打开必须失败，并停留在损坏待处理状态（不再指向 assetry.sqlite）
	if err := store2.OpenHub(hubDir); err == nil {
		t.Fatal("损坏 hub.sqlite 的可写打开必须失败")
	}
	if !store2.CorruptState.IsActive {
		t.Fatalf("损坏状态未激活: %+v", store2.CorruptState)
	}
	if store2.CorruptState.LatestBackupPath == "" {
		t.Fatal("损坏状态必须携带最近可用备份路径")
	}
	if !store2.IsHubMode() {
		t.Fatal("损坏后仍应保持 Hub 模式，恢复目标必须是 hub.sqlite")
	}
	// 完全损坏时只读保护模式也必须能安全进入（空列表只读展示），绝不 panic
	if !store2.OpenInReadOnlyProtection() {
		t.Fatal("损坏库也必须能进入只读保护模式")
	}
	if !store2.IsLibraryReadOnly {
		t.Fatal("应标记只读保护")
	}
	// 只读残留状态后仍能走 Hub 备份恢复，并重载 mounts 与 items
	if !store2.RestoreFromLatestBackup() {
		t.Fatalf("Hub 备份恢复失败: %s", store2.CorruptState.ErrorText)
	}
	if store2.IsLibraryReadOnly || store2.CorruptState.IsActive {
		t.Fatalf("恢复成功后应回到可写状态: readOnly=%v corrupt=%+v", store2.IsLibraryReadOnly, store2.CorruptState)
	}
	if got := len(store2.Items()); got != wantItems {
		t.Fatalf("恢复后条目数不符: got=%d want=%d", got, wantItems)
	}
	if len(store2.Mounts()) != 4 {
		t.Fatalf("恢复后挂载数应保持 4（收件箱 + 收藏夹 + 截屏 + 工作目录），实际 %d", len(store2.Mounts()))
	}
	if restoredMount, ok := store2.MountByUID(workMount.UID); !ok || restoredMount.RootPath != workMount.RootPath {
		t.Fatalf("恢复后用户挂载丢失或路径变化: %+v", restoredMount)
	}
	for _, item := range store2.Items() {
		abs := store2.ItemAbsPath(item)
		if abs == "" {
			t.Fatalf("恢复后条目无法解析绝对路径: %+v", item)
		}
		if _, err := os.Stat(abs); err != nil {
			t.Fatalf("恢复后条目指向的文件不存在: %s (%v)", abs, err)
		}
	}
	if matches, _ := filepath.Glob(loc.HubDatabasePath() + ".corrupt-*"); len(matches) == 0 {
		t.Fatal("损坏的 hub.sqlite 应改名留存备查")
	}
	store2.Close()

	// 模拟「可写打开失败（tmp 清理被阻塞）、但 hub.sqlite 本身完好」：随后必须能进只读保护模式并重载挂载与条目
	stuckDir := filepath.Join(loc.TmpDirPath(), "stuck")
	if err := os.MkdirAll(stuckDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stuckDir, "keep.tmp"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stuckDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(stuckDir, 0o755)
	})

	pointerPath := filepath.Join(base, "config", "assetry", "last-library.json")
	store3 := NewLibraryStore()
	store3.SetLibraryPointerPath(pointerPath)
	if err := store3.OpenHub(hubDir); err == nil {
		t.Fatal("tmp 清理失败时的可写打开必须报错")
	}
	// 解除阻塞（相当于用户放弃可写打开、选择只读保护）
	if err := os.Chmod(stuckDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(stuckDir); err != nil {
		t.Fatal(err)
	}
	store3.ShowOnboardingWindow = true
	if !store3.OpenInReadOnlyProtection() {
		t.Fatal("Hub 只读保护模式打开失败")
	}
	defer store3.Close()
	if !store3.IsLibraryReadOnly {
		t.Fatal("应处于只读保护模式")
	}
	if store3.ShowOnboardingWindow {
		t.Fatal("只读保护模式应直接进主窗")
	}
	if got := len(store3.Items()); got != wantItems {
		t.Fatalf("只读保护必须重载全部条目: got=%d want=%d", got, wantItems)
	}
	if len(store3.Mounts()) != 4 {
		t.Fatalf("只读保护必须重载挂载列表（收件箱 + 收藏夹 + 截屏 + 工作目录），实际 %d", len(store3.Mounts()))
	}
	if _, ok := store3.InboxMount(); !ok {
		t.Fatal("只读保护下内置收件箱必须可见")
	}
	// Hub 模式绝不写旧库指针 last-library.json（它是老 V3 库导入线索）
	if _, err := os.Stat(pointerPath); !os.IsNotExist(err) {
		t.Fatalf("Hub 只读保护模式不得写入 last-library.json: err=%v", err)
	}
	// 只读保护下全部写入被拦截
	if item := store3.IngestTextOrURL("尝试写入只读库", false); item != nil {
		t.Fatal("只读保护模式不应允许收容文本")
	}
}

func TestMigrateHubDataDirCopiesStructureAndRejectsUnsafeTargets(t *testing.T) {
	base := t.TempDir()
	oldHub := filepath.Join(base, "hub-old")
	newHub := filepath.Join(base, "hub-new")
	workDir := filepath.Join(base, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	pointerPath := filepath.Join(base, "config", "assetry", "hub-dir.json")
	if err := appconfig.SaveHubPointer(pointerPath, oldHub, time.Now()); err != nil {
		t.Fatal(err)
	}
	store := NewLibraryStore()
	store.SetHubPointerPath(pointerPath)
	if err := store.OpenHub(""); err != nil {
		t.Fatalf("按 hub-dir.json 指针打开旧数据目录失败: %v", err)
	}
	defer store.Close()
	workMount, wantItems := seedHubSampleData(t, store, oldHub, workDir)
	itemUIDs := make([]string, 0, wantItems)
	for _, item := range store.Items() {
		itemUIDs = append(itemUIDs, item.UID)
	}
	sort.Strings(itemUIDs)
	mountCount := len(store.Mounts())

	if err := store.MigrateHubDataDir(newHub); err != nil {
		t.Fatalf("MigrateHubDataDir 失败: %v", err)
	}
	realNew, err := libfs.EvalRealPath(newHub)
	if err != nil {
		t.Fatal(err)
	}
	if store.HubDataDir() != realNew {
		t.Fatalf("迁移后当前数据目录未切换: got=%q want=%q", store.HubDataDir(), realNew)
	}
	if !store.IsDatabaseOpen() {
		t.Fatal("迁移后数据库必须已打开")
	}
	if got := len(store.Items()); got != wantItems {
		t.Fatalf("迁移后条目数不符: got=%d want=%d", got, wantItems)
	}
	if len(store.Mounts()) != mountCount {
		t.Fatalf("迁移后挂载数不符: got=%d want=%d", len(store.Mounts()), mountCount)
	}
	afterUIDs := make([]string, 0, wantItems)
	for _, item := range store.Items() {
		afterUIDs = append(afterUIDs, item.UID)
	}
	sort.Strings(afterUIDs)
	if strings.Join(afterUIDs, ",") != strings.Join(itemUIDs, ",") {
		t.Fatalf("迁移不得改变条目 uid: got=%v want=%v", afterUIDs, itemUIDs)
	}
	pointerTarget, ok, err := appconfig.LoadHubPointer(pointerPath)
	if err != nil || !ok || pointerTarget != realNew {
		t.Fatalf("迁移后 hub-dir.json 指针未指向新目录: target=%q ok=%v err=%v", pointerTarget, ok, err)
	}
	for _, rel := range []string{
		filepath.Join(".assetry", libfs.HubDatabaseFileName),
		filepath.Join(libfs.FilesDirName, "全部样本.md"),
		filepath.Join(libfs.CollectionsDirName, libfs.CollectionsMediaSubdirName),
	} {
		if _, err := os.Stat(filepath.Join(realNew, rel)); err != nil {
			t.Fatalf("新数据目录缺少 %s: %v", rel, err)
		}
	}
	// 旧条目路径必须指向新数据目录内的文件（收件箱条目跟着数据目录迁移）
	for _, item := range store.Items() {
		abs := store.ItemAbsPath(item)
		if abs == "" {
			t.Fatalf("迁移后条目无法解析绝对路径: %+v", item)
		}
		if _, err := os.Stat(abs); err != nil {
			t.Fatalf("迁移后条目文件不可达: %s (%v)", abs, err)
		}
		if item.MountUID == workMount.UID {
			continue // 用户挂载目录不搬移，仍在原位置
		}
		if !strings.HasPrefix(abs, realNew+string(os.PathSeparator)) {
			t.Fatalf("数据目录内条目应随迁移指向新目录: %s", abs)
		}
	}
	// 旧数据目录原样保留（复制而非搬移，可回滚）
	for _, rel := range []string{
		filepath.Join(".assetry", libfs.HubDatabaseFileName),
		filepath.Join(libfs.FilesDirName, "全部样本.md"),
	} {
		if _, err := os.Stat(filepath.Join(oldHub, rel)); err != nil {
			t.Fatalf("迁移绝不能删除旧数据目录内容（%s）: %v", rel, err)
		}
	}

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	nonEmptyTarget := filepath.Join(base, "non-empty-target")
	if err := os.MkdirAll(nonEmptyTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	nonEmptyFile := filepath.Join(nonEmptyTarget, "已有文件.txt")
	if err := os.WriteFile(nonEmptyFile, []byte("不得覆盖"), 0o644); err != nil {
		t.Fatal(err)
	}
	rejectCases := []struct {
		name   string
		target string
	}{
		{"嵌套在当前数据目录内", filepath.Join(realNew, "inner")},
		{"与已有挂载嵌套", filepath.Join(workMount.RootPath, "inner")},
		{"系统根目录", string(filepath.Separator)},
		{"家目录", home},
		{"系统资源库目录", filepath.Join(home, "Library")},
		{"iCloud Drive", filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs", "assetry-migrate-test")},
		{"非空目标目录", nonEmptyTarget},
	}
	for _, tc := range rejectCases {
		if err := store.MigrateHubDataDir(tc.target); err == nil {
			t.Fatalf("%s 必须拒绝迁移: %s", tc.name, tc.target)
		}
		if store.HubDataDir() != realNew {
			t.Fatalf("%s 被拒绝后当前数据目录不得变化: %q", tc.name, store.HubDataDir())
		}
		if !store.IsDatabaseOpen() || len(store.Items()) != wantItems {
			t.Fatalf("%s 被拒绝后数据库与条目必须保持可用", tc.name)
		}
		if _, err := os.Stat(filepath.Join(realNew, "inner")); !os.IsNotExist(err) {
			t.Fatalf("%s 被拒绝后不得创建任何目标目录内容", tc.name)
		}
	}
	if data, err := os.ReadFile(nonEmptyFile); err != nil || string(data) != "不得覆盖" {
		t.Fatalf("非空目标目录中的已有文件必须原样保留: data=%q err=%v", string(data), err)
	}

	// 复制阶段失败必须自动回滚：在 .assetry/thumbs 放入符号链接使复制明确失败，随后重新打开原数据目录
	symlinkPath := filepath.Join(realNew, libfs.MetaDirName, "thumbs", "broken-link")
	if err := os.Symlink(filepath.Join(base, "does-not-exist.png"), symlinkPath); err != nil {
		t.Fatal(err)
	}
	rollbackTarget := filepath.Join(base, "hub-rollback-target")
	if err := store.MigrateHubDataDir(rollbackTarget); err == nil {
		t.Fatal("复制失败时必须报错并回滚")
	}
	if store.HubDataDir() != realNew {
		t.Fatalf("回滚后必须重新打开原数据目录: got=%q want=%q", store.HubDataDir(), realNew)
	}
	if !store.IsDatabaseOpen() || len(store.Items()) != wantItems {
		t.Fatal("回滚后数据库与条目必须保持完整可用")
	}
	if pointerTarget, ok, err := appconfig.LoadHubPointer(pointerPath); err != nil || !ok || pointerTarget != realNew {
		t.Fatalf("回滚后 hub-dir.json 指针必须回到原数据目录: target=%q ok=%v err=%v", pointerTarget, ok, err)
	}
	if err := os.Remove(symlinkPath); err != nil {
		t.Fatal(err)
	}
}

func TestHubDefaultIngestRoutesToInboxAndCollection(t *testing.T) {
	base := t.TempDir()
	hubDir := filepath.Join(base, "hub")
	mountDir := filepath.Join(base, "work")
	extDir := filepath.Join(base, "external")
	for _, dir := range []string{mountDir, extDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	extFile := filepath.Join(extDir, "拖入文档.md")
	if err := os.WriteFile(extFile, []byte("从外部拖入的文档内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	inMountFile := filepath.Join(mountDir, "原地笔记.md")
	if err := os.WriteFile(inMountFile, []byte("已在挂载目录内的笔记"), 0o644); err != nil {
		t.Fatal(err)
	}

	store := NewLibraryStore()
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	inbox, ok := store.InboxMount()
	if !ok {
		t.Fatal("内置收件箱缺失")
	}
	m, err := store.AddMount(mountDir, AddMountOptions{DisplayName: "工作目录"})
	if err != nil {
		t.Fatal(err)
	}
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3, 4}

	inboxEntryCount := func() int {
		entries, err := os.ReadDir(inbox.RootPath)
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	countBefore := inboxEntryCount()

	// 1. 普通外部文件：默认平铺落入内置收件箱，绝不写 Hub 根的 files/
	_, jobs, err := store.BeginFileIngest([]string{extFile}, false)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("BeginFileIngest 失败: jobs=%d err=%v", len(jobs), err)
	}
	if jobs[0].Ticket.MountUID != inbox.UID || jobs[0].Ticket.MountRoot != inbox.RootPath {
		t.Fatalf("Hub 模式外部文件票据未绑定内置收件箱: %+v", jobs[0].Ticket)
	}
	prepared, err := ingest.RunIngestJob(jobs[0])
	if err != nil || !prepared.Placed {
		t.Fatalf("收容准备失败: prepared=%+v err=%v", prepared, err)
	}
	inboxTarget := filepath.Join(inbox.RootPath, filepath.Base(extFile))
	if _, err := os.Stat(inboxTarget); err != nil {
		t.Fatalf("外部文件未落入内置收件箱: %v", err)
	}
	if _, err := os.Stat(filepath.Join(hubDir, libfs.InboxDirName)); !os.IsNotExist(err) {
		t.Fatal("统一兜底目录是 files/，Hub 模式绝不能创建旧「收件箱」目录")
	}
	saved, outcome, err := store.CommitIngest(context.Background(), prepared)
	if err != nil || outcome != ingest.CommitInserted {
		t.Fatalf("提交收件箱文件失败: outcome=%v err=%v", outcome, err)
	}
	if saved.MountUID != inbox.UID || saved.Space != model.ItemSpaceMount || saved.AssetTier != model.AssetTierSource {
		t.Fatalf("收件箱条目归属/空间/阶段不符: %+v", saved)
	}
	if saved.LocalFilePath != inboxTarget {
		t.Fatalf("收件箱条目绝对路径不符: got=%q want=%q", saved.LocalFilePath, inboxTarget)
	}

	// 2. 粘贴图片字节：同样默认落内置收件箱
	_, job, err := store.BeginImageBytesIngest(pngBytes, ".png", false)
	if err != nil {
		t.Fatalf("BeginImageBytesIngest 失败: %v", err)
	}
	if job.Ticket.MountUID != inbox.UID {
		t.Fatalf("粘贴图片票据未绑定内置收件箱: %+v", job.Ticket)
	}
	imgPrepared, err := ingest.RunIngestJob(job)
	if err != nil || !imgPrepared.Placed {
		t.Fatalf("图片收容准备失败: %+v err=%v", imgPrepared, err)
	}
	imgSaved, outcome, err := store.CommitIngest(context.Background(), imgPrepared)
	if err != nil || outcome != ingest.CommitInserted {
		t.Fatalf("提交粘贴图片失败: outcome=%v err=%v", outcome, err)
	}
	if imgSaved.MountUID != inbox.UID || imgSaved.Kind != model.AssetKindImage {
		t.Fatalf("粘贴图片未归内置收件箱: %+v", imgSaved)
	}
	if !strings.HasPrefix(imgSaved.LocalFilePath, inbox.RootPath+string(os.PathSeparator)) {
		t.Fatalf("粘贴图片未落入收件箱目录: %s", imgSaved.LocalFilePath)
	}
	if inboxEntryCount() != countBefore+2 {
		t.Fatalf("收件箱应新增 2 个文件，实际 %d", inboxEntryCount()-countBefore)
	}

	// 3. 纯文本 / 链接：Hub 模式下默认落独立收藏夹空间
	note := store.IngestTextOrURL("收藏夹速记：Hub 模式默认落点", false)
	if note == nil || note.Space != model.ItemSpaceCollection || note.AssetTier != "" || note.MountID != 0 {
		t.Fatalf("Hub 模式纯文本必须落 space=collection 且无资产阶段: %+v", note)
	}
	link := store.IngestTextOrURL("https://go.dev/doc", false)
	if link == nil || link.Space != model.ItemSpaceCollection {
		t.Fatalf("Hub 模式链接必须落 space=collection: %+v", link)
	}

	// 4. 已在可写挂载内的文件：原地索引，不复制进收件箱
	countBeforeInPlace := inboxEntryCount()
	_, inPlaceJobs, err := store.BeginFileIngest([]string{inMountFile}, false)
	if err != nil || len(inPlaceJobs) != 1 {
		t.Fatalf("BeginFileIngest(挂载内文件) 失败: %v", err)
	}
	if inPlaceJobs[0].Ticket.MountUID != m.UID {
		t.Fatalf("挂载内文件票据必须绑定所属挂载: %+v", inPlaceJobs[0].Ticket)
	}
	inPlacePrepared, err := ingest.RunIngestJob(inPlaceJobs[0])
	if err != nil {
		t.Fatal(err)
	}
	if inPlacePrepared.Record.Storage != "in_place" {
		t.Fatalf("挂载内文件应原地索引（不复制）: %+v", inPlacePrepared.Record)
	}
	inPlaceSaved, outcome, err := store.CommitIngest(context.Background(), inPlacePrepared)
	if err != nil || outcome != ingest.CommitInserted {
		t.Fatalf("提交原地索引失败: outcome=%v err=%v", outcome, err)
	}
	if inPlaceSaved.MountUID != m.UID || inPlaceSaved.RelativePath != filepath.Base(inMountFile) {
		t.Fatalf("原地索引条目归属不符: %+v", inPlaceSaved)
	}
	if _, err := os.Stat(inMountFile); err != nil {
		t.Fatalf("原地索引绝不能移动用户原文件: %v", err)
	}
	if inboxEntryCount() != countBeforeInPlace {
		t.Fatal("挂载内文件原地索引不得复制进收件箱")
	}

	// 5. 显式指定挂载的图片字节收容：平铺落位到目标挂载根
	_, mountJob, err := store.BeginMountImageBytesIngest(m.UID, pngBytes, ".png", false)
	if err != nil {
		t.Fatalf("BeginMountImageBytesIngest 失败: %v", err)
	}
	if mountJob.Ticket.MountID != m.ID || mountJob.Ticket.MountRoot != m.RootPath || mountJob.Ticket.DefaultTier != m.DefaultTier.DefaultTierForScannedFile() {
		t.Fatalf("指定挂载图片票据字段不符: %+v", mountJob.Ticket)
	}
	mountPrepared, err := ingest.RunIngestJob(mountJob)
	if err != nil || !mountPrepared.Placed {
		t.Fatalf("指定挂载图片准备失败: %+v err=%v", mountPrepared, err)
	}
	mountSaved, outcome, err := store.CommitIngest(context.Background(), mountPrepared)
	if err != nil || outcome != ingest.CommitInserted {
		t.Fatalf("提交指定挂载图片失败: outcome=%v err=%v", outcome, err)
	}
	if mountSaved.MountUID != m.UID {
		t.Fatalf("指定挂载图片未归属目标挂载: %+v", mountSaved)
	}
	if filepath.Dir(mountSaved.LocalFilePath) != m.RootPath {
		t.Fatalf("指定挂载图片必须平铺落在挂载根目录: %s", mountSaved.LocalFilePath)
	}

	// 6. 只读保护挂载：显式收容被拒绝；默认拖入改落收件箱（复制而不写只读目录）
	if err := store.UpdateMountCapability(m.UID, model.MountCapabilityReadOnly); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.BeginMountImageBytesIngest(m.UID, pngBytes, ".png", false); err == nil {
		t.Fatal("只读挂载的显式图片收容必须被拒绝")
	}
	_, readOnlyJobs, err := store.BeginFileIngest([]string{inMountFile}, false)
	if err != nil || len(readOnlyJobs) != 1 {
		t.Fatalf("只读挂载内文件默认拖入失败: %v", err)
	}
	if readOnlyJobs[0].Ticket.MountUID != inbox.UID {
		t.Fatalf("只读挂载内文件必须改落内置收件箱: %+v", readOnlyJobs[0].Ticket)
	}
	if err := store.UpdateMountCapability(m.UID, model.MountCapabilityReadWrite); err != nil {
		t.Fatal(err)
	}
}
