package appui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo/ui"
)

func TestM4WorkbenchJournalDocsEditorConflictAndReadOnly(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}

	// 1. 建一个日记模板文件夹（asset + journal + read_write）
	journalDir := filepath.Join(t.TempDir(), "my-journal")
	if err := os.MkdirAll(journalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jm, err := ctrl.store.AddMount(journalDir, core.AddMountOptions{
		DisplayName: "日记库",
		DefaultTier: model.MountDefaultTierAsset,
		Template:    model.MountTemplateJournal,
		Capability:  model.MountCapabilityReadWrite,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterByMount, MountUID: jm.UID}
	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()
	if _, ok := tester.Find("今天日记"); !ok {
		t.Fatal("日记模板可写文件夹应展示「今天日记」按钮")
	}
	if err := tester.Click("今天日记"); err != nil {
		t.Fatalf("点击今天日记失败: %v", err)
	}
	tester.Frame()
	if ctrl.editorItemID == "" || ctrl.editorState == nil || ctrl.editorState.Buffer == nil {
		t.Fatal("点击「今天日记」后应自动新建并在原生 mygo/ui/editor 打开")
	}
	todayRel := time.Now().Format("2006/01/2006-01-02.md")
	journalItem, ok := ctrl.store.ItemByID(ctrl.editorItemID)
	if !ok || journalItem.RelativePath != todayRel {
		t.Fatalf("日记相对路径不符: got=%q want=%q", journalItem.RelativePath, todayRel)
	}
	if _, err := os.Stat(filepath.Join(journalDir, ".assetry")); !os.IsNotExist(err) {
		t.Fatalf("日记文件夹内绝不能残留 .assetry: err=%v", err)
	}

	// 2. 在原生 editor 中编辑保存并验证 FTS5 可立刻搜到
	ctrl.editorState.Buffer.Set("# 今日复盘\n原生编辑器保存成功验证关键词\n")
	if !ctrl.saveWorkbenchEditor() {
		t.Fatalf("原生编辑器保存失败: %s", ctrl.editorStatusText)
	}
	hits := ctrl.store.FilterItems(model.ItemQuery{Text: "保存成功验证关键词", Filter: model.SidebarFilter{Kind: model.FilterAssets}})
	if len(hits) != 1 || hits[0].ID != journalItem.ID {
		t.Fatalf("编辑保存后应即时更新 FTS5 可搜: got=%d", len(hits))
	}

	// 3. 外部程序修改该文件后在编辑器保存：必须触发冲突卡且原外部内容绝不被覆盖
	absPath := ctrl.store.ItemAbsPath(journalItem)
	externalContent := "# 外部编辑器写入的珍贵内容\n绝不能被覆盖\n"
	if err := os.WriteFile(absPath, []byte(externalContent), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.editorState.Buffer.Set("# 本地滞后草稿\n")
	if ctrl.saveWorkbenchEditor() {
		t.Fatal("外部修改后保存必须拦截并报冲突")
	}
	if !ctrl.editorConflictActive {
		t.Fatal("冲突后应激活冲突卡")
	}
	tester.Frame()
	if _, ok := tester.Find("重新载入"); !ok {
		t.Fatal("冲突卡必须提供「重新载入」按钮")
	}
	if _, ok := tester.Find("另存为副本"); !ok {
		t.Fatal("冲突卡必须提供「另存为副本」按钮")
	}
	diskNow, _ := os.ReadFile(absPath)
	if string(diskNow) != externalContent {
		t.Fatalf("冲突拦截后原外部文件内容被破坏！got=%q", string(diskNow))
	}
	// 点「另存为副本」应成功建新副本且原文件依然完好
	if err := tester.Click("另存为副本"); err != nil {
		t.Fatalf("点击另存为副本失败: %v", err)
	}
	tester.Frame()
	if ctrl.editorItemID == journalItem.ID {
		t.Fatal("另存为副本后应切换到新生成的副本条目")
	}
	diskNow2, _ := os.ReadFile(absPath)
	if string(diskNow2) != externalContent {
		t.Fatalf("另存为副本后原文件仍必须保持外部内容完好: got=%q", string(diskNow2))
	}

	// 回归：内嵌文档工作台点击右上角「关闭」按钮，同帧绝不向 editor.View 传 nil 导致 SIGSEGV
	if err := tester.Click("关闭"); err != nil {
		t.Fatalf("内嵌工作台点击「关闭」按钮失败: %v", err)
	}
	tester.Frame()
	if ctrl.editorItemID != "" || ctrl.editorState != nil {
		t.Fatalf("点击「关闭」后编辑器状态应彻底清空: itemID=%q state=%v", ctrl.editorItemID, ctrl.editorState)
	}

	// 回归：在非工作台视图（资产总览）以弹窗覆层打开编辑器后点击「关闭」，同样不得崩溃
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterAssets}
	if !ctrl.openWorkbenchEditor(journalItem.ID) {
		t.Fatal("在资产总览视图打开弹窗编辑器失败")
	}
	tester.Frame()
	if err := tester.Click("关闭"); err != nil {
		t.Fatalf("弹窗覆层编辑器点击「关闭」按钮失败: %v", err)
	}
	tester.Frame()
	if ctrl.editorItemID != "" || ctrl.editorState != nil {
		t.Fatalf("弹窗编辑器点击「关闭」后状态应彻底清空: itemID=%q state=%v", ctrl.editorItemID, ctrl.editorState)
	}

	// 4. 基于原始资料新建笔记（混合目录就地新建，自动写双向血缘，检查器可跳）
	mixedDir := filepath.Join(t.TempDir(), "research-mixed")
	_ = os.MkdirAll(mixedDir, 0o755)
	_ = os.WriteFile(filepath.Join(mixedDir, "paper.txt"), []byte("原始论文正文"), 0o644)
	mm, err := ctrl.store.AddMount(mixedDir, core.AddMountOptions{
		DisplayName: "科研库",
		DefaultTier: model.MountDefaultTierMixed,
		Template:    model.MountTemplateDocs,
		Capability:  model.MountCapabilityReadWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.store.ReconcileMount(mm.UID); err != nil {
		t.Fatal(err)
	}
	var paperItem model.AssetItem
	for _, it := range ctrl.store.Items() {
		if it.MountUID == mm.UID && it.Title == "paper" {
			paperItem = it
		}
	}
	if paperItem.UID == "" || paperItem.AssetTier != model.AssetTierSource {
		t.Fatalf("混合目录扫入外部文件应为原始资料: %+v", paperItem)
	}
	ctrl.openNewMarkdownModal(mm.UID, paperItem.ID)
	ctrl.newMdTitleDraft = "论文精读提炼"
	ctrl.confirmCreateMarkdown()
	if ctrl.isNewMdModalOpen {
		t.Fatalf("基于资料新建笔记失败: %s", ctrl.newMdErrText)
	}
	noteItem, ok := ctrl.store.ItemByID(ctrl.editorItemID)
	if !ok || noteItem.AssetTier != model.AssetTierAsset {
		t.Fatalf("混合目录内新建笔记应默认归为正式资产: %+v", noteItem)
	}
	sources, _, err := ctrl.store.RelationsForUID(noteItem.UID)
	if err != nil || len(sources) != 1 || sources[0].ToUID != paperItem.UID {
		t.Fatalf("新建笔记应自动写入 derived_from 血缘: sources=%+v err=%v", sources, err)
	}

	// 5. 重命名保留 uid 不变
	origUID := noteItem.UID
	ctrl.inspRenameDraft = "论文精读定稿.md"
	ctrl.confirmRenameMountItem(noteItem.ID)
	renamed, ok := ctrl.store.ItemByID(noteItem.ID)
	if !ok || renamed.UID != origUID || !strings.HasSuffix(renamed.RelativePath, "论文精读定稿.md") {
		t.Fatalf("重命名后应保留 UID 且更新路径: uid=%s want=%s rel=%q", renamed.UID, origUID, renamed.RelativePath)
	}

	// 6. read_only 挂载绝对零写入口
	roDir := filepath.Join(t.TempDir(), "readonly-archive")
	_ = os.MkdirAll(roDir, 0o755)
	_ = os.WriteFile(filepath.Join(roDir, "spec.md"), []byte("# 只读文档"), 0o644)
	rm, err := ctrl.store.AddMount(roDir, core.AddMountOptions{
		DisplayName: "只读归档",
		DefaultTier: model.MountDefaultTierAsset,
		Template:    model.MountTemplateDocs,
		Capability:  model.MountCapabilityReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.store.ReconcileMount(rm.UID); err != nil {
		t.Fatal(err)
	}
	ctrl.closeWorkbenchEditor()
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterByMount, MountUID: rm.UID}
	ctrl.view.SyncSelectionAfterReload(ctrl.store)
	tester.Frame()
	for _, forbidden := range []string{"＋ 新建笔记", "＋ 建子目录", "重命名文件", "保存 (⌘S)"} {
		if _, found := tester.Find(forbidden); found {
			t.Fatalf("read_only 挂载绝不应展示写入口 %q", forbidden)
		}
	}
}
