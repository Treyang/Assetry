package appui

import (
	"assetry/internal/core/ocrhelper"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"assetry/internal/core"
	"assetry/internal/core/model"
)

// viewTestNotifier 把 core 通知直接投递给指定 ViewState，并记录最后一条主窗文案。
type viewTestNotifier struct {
	mu   sync.Mutex
	view *ViewState
	last string
}

// Notice 实现 core.Notifier。
func (n *viewTestNotifier) Notice(notice model.Notice) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.view != nil {
		n.view.ApplyNotice(notice)
	}
	if notice.Channel == model.NoticeChannelMain && notice.Text != "" {
		n.last = notice.Text
	}
}

func (n *viewTestNotifier) lastText() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.last
}

// newViewTestNotifier 返回不绑定视图的通知记录者。
func newViewTestNotifier() *viewTestNotifier { return &viewTestNotifier{} }

// bindView 让通知同时写入指定视图状态。
func (n *viewTestNotifier) bindView(v *ViewState) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.view = v
}

// TestNotchStateMachineTransitions 用迁移表验证顶部面板状态机的全部迁移规则。
func TestNotchStateMachineTransitions(t *testing.T) {
	store := core.NewLibraryStore()
	store.SetNotifier(newViewTestNotifier())
	if !store.SelectDirectory(t.TempDir(), false) {
		t.Fatalf("挂载测试库失败: %s", store.OnboardingErrorMessage)
	}
	t.Cleanup(store.Close)

	cases := []struct {
		name    string
		start   NotchPresentationState
		pin     bool
		run     func(v *ViewState)
		want    NotchPresentationState
		wantPin bool
	}{
		{
			name:  "展开：收起态 -> 展开",
			start: NotchPresentationState{Kind: NotchCollapsed},
			run:   func(v *ViewState) { v.ExpandNotch(store) },
			want:  NotchPresentationState{Kind: NotchExpanded},
		},
		{
			name:  "展开：整理小条保持不动",
			start: NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: "a-1"},
			run:   func(v *ViewState) { v.ExpandNotch(store) },
			want:  NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: "a-1"},
		},
		{
			name:  "未钉住移出 -> 收起并清空搜索与提示",
			start: NotchPresentationState{Kind: NotchExpanded},
			run: func(v *ViewState) {
				v.IsNotchSearchExpanded = true
				v.IsNotchQuickTextOpen = true
				v.NotchStatusHint = "提示"
				v.CollapseNotchIfUnpinned()
			},
			want: NotchPresentationState{Kind: NotchCollapsed},
		},
		{
			name:    "钉住移出 -> 保持展开",
			start:   NotchPresentationState{Kind: NotchExpanded},
			pin:     true,
			run:     func(v *ViewState) { v.CollapseNotchIfUnpinned() },
			want:    NotchPresentationState{Kind: NotchExpanded},
			wantPin: true,
		},
		{
			name:  "强制收起 -> 解除钉住并收起",
			start: NotchPresentationState{Kind: NotchExpanded},
			pin:   true,
			run:   func(v *ViewState) { v.ForceCollapseNotch() },
			want:  NotchPresentationState{Kind: NotchCollapsed},
		},
		{
			name:  "进入拖入目标态",
			start: NotchPresentationState{Kind: NotchExpanded},
			run:   func(v *ViewState) { v.EnterNotchDropTarget(store) },
			want:  NotchPresentationState{Kind: NotchDropTarget},
		},
		{
			name:  "离开拖入态：未钉住 -> 收起",
			start: NotchPresentationState{Kind: NotchDropTarget},
			run:   func(v *ViewState) { v.ExitNotchDropTarget() },
			want:  NotchPresentationState{Kind: NotchCollapsed},
		},
		{
			name:    "离开拖入态：钉住 -> 展开",
			start:   NotchPresentationState{Kind: NotchDropTarget},
			pin:     true,
			run:     func(v *ViewState) { v.ExitNotchDropTarget() },
			want:    NotchPresentationState{Kind: NotchExpanded},
			wantPin: true,
		},
		{
			name:  "离开拖入态：其他状态不变",
			start: NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: "a-1"},
			run:   func(v *ViewState) { v.ExitNotchDropTarget() },
			want:  NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: "a-1"},
		},
		{
			name:    "钉住：收起态自动展开",
			start:   NotchPresentationState{Kind: NotchCollapsed},
			run:     func(v *ViewState) { v.ToggleNotchPin() },
			want:    NotchPresentationState{Kind: NotchExpanded},
			wantPin: true,
		},
		{
			name:  "取消钉住：已展开保持展开",
			start: NotchPresentationState{Kind: NotchExpanded},
			pin:   true,
			run:   func(v *ViewState) { v.ToggleNotchPin() },
			want:  NotchPresentationState{Kind: NotchExpanded},
		},
		{
			name:  "关闭整理小条 -> 展开",
			start: NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: "a-1"},
			run:   func(v *ViewState) { v.DismissOrganizeToast() },
			want:  NotchPresentationState{Kind: NotchExpanded},
		},
		{
			name:  "收容成功（顶部）-> 整理小条并清空快速输入",
			start: NotchPresentationState{Kind: NotchExpanded},
			run: func(v *ViewState) {
				v.IsNotchQuickTextOpen = true
				v.AfterIngest(model.AssetItem{ID: "a-9"}, true)
			},
			want: NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: "a-9"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := NewViewState()
			v.NotchState = tc.start
			v.IsNotchPinned = tc.pin
			tc.run(v)
			if v.NotchState != tc.want {
				t.Fatalf("状态迁移不符: got %+v want %+v", v.NotchState, tc.want)
			}
			if v.IsNotchPinned != tc.wantPin {
				t.Fatalf("钉住状态不符: got %v want %v", v.IsNotchPinned, tc.wantPin)
			}
		})
	}
}

// TestNotchExpandRequiresLibrary 验证未绑定资产库时展开只提示并呼出引导窗，不切换面板状态。
func TestNotchExpandRequiresLibrary(t *testing.T) {
	store := core.NewLibraryStore()
	v := NewViewState()
	v.ExpandNotch(store)
	if v.NotchState.Kind != NotchCollapsed {
		t.Fatalf("未绑定库时不应展开: %+v", v.NotchState)
	}
	if v.NotchStatusHint != "请先选择一个资产库" {
		t.Fatalf("提示文案不符: %q", v.NotchStatusHint)
	}
	if !store.ShowOnboardingWindow {
		t.Fatal("未绑定库时应呼出引导窗")
	}
}

// TestCanUndoFromBannerConditions 验证提示条「撤回」按钮的全部显示条件。
func TestCanUndoFromBannerConditions(t *testing.T) {
	store := core.NewLibraryStore()
	notifier := newViewTestNotifier()
	store.SetNotifier(notifier)
	if !store.SelectDirectory(t.TempDir(), false) {
		t.Fatalf("挂载测试库失败: %s", store.OnboardingErrorMessage)
	}
	t.Cleanup(store.Close)

	v := NewViewState()
	notifier.bindView(v)

	item := store.IngestTextOrURL("提示条撤回条件", false)
	if item == nil {
		t.Fatal("收容失败")
	}
	if v.CanUndoFromBanner(store) {
		t.Fatal("没有删除记录时不应显示撤回")
	}

	if outcome := store.DeleteItem(item.ID); outcome != core.DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}
	if !v.CanUndoFromBanner(store) {
		t.Fatalf("删除成功后应显示撤回: toast=%q binding=%q", v.MainBannerToast, v.bannerUndoToast)
	}

	v.MainBannerToast = ""
	if v.CanUndoFromBanner(store) {
		t.Fatal("提示条为空时不应显示撤回")
	}

	v.MainBannerToast = "已复制到剪贴板"
	if v.CanUndoFromBanner(store) {
		t.Fatal("非删除文案不应显示撤回")
	}

	v.MainBannerToast = notifier.lastText()
	if !v.CanUndoFromBanner(store) {
		t.Fatal("恢复删除文案后应再次显示撤回")
	}

	// in_place 待确认期间隐藏撤回
	store.PendingInPlaceDelete = &core.PendingInPlaceDelete{ItemID: "a-1"}
	if v.CanUndoFromBanner(store) {
		t.Fatal("in_place 待确认期间不应显示撤回")
	}
	store.PendingInPlaceDelete = nil

	// 撤回栈清空后隐藏
	store.UndoLastDelete()
	if v.CanUndoFromBanner(store) {
		t.Fatal("撤回栈为空时不应显示撤回")
	}
}

// TestApplyNoticeMapsKinds 验证各类通知对提示文案与撤回绑定的影响。
func TestApplyNoticeMapsKinds(t *testing.T) {
	store := core.NewLibraryStore()
	notifier := newViewTestNotifier()
	store.SetNotifier(notifier)
	if !store.SelectDirectory(t.TempDir(), false) {
		t.Fatalf("挂载测试库失败: %s", store.OnboardingErrorMessage)
	}
	t.Cleanup(store.Close)

	v := NewViewState()
	notifier.bindView(v)

	store.IngestTextOrURL("通知映射", false)
	item := store.Items()[0]
	if outcome := store.DeleteItem(item.ID); outcome != core.DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}
	if v.bannerUndoToast == "" {
		t.Fatal("删除成功应绑定撤回文案")
	}

	v.ApplyNotice(model.Notice{Channel: model.NoticeChannelMain, Kind: model.NoticeClearUndoBinding})
	if v.bannerUndoToast != "" {
		t.Fatal("解除绑定后撤回文案应清空")
	}

	v.ApplyNotice(model.Notice{Channel: model.NoticeChannelNotch, Kind: model.NoticeInfo, Text: "顶部提示"})
	if v.NotchStatusHint != "顶部提示" {
		t.Fatalf("顶部提示未写入: %q", v.NotchStatusHint)
	}

	v.NotchState = NotchPresentationState{Kind: NotchDropTarget}
	v.ApplyNotice(model.Notice{Channel: model.NoticeChannelNotch, Kind: model.NoticeError, Text: "写入失败"})
	if v.NotchState.Kind != NotchExpanded {
		t.Fatalf("顶部错误应让面板从拖入态回到展开态: %+v", v.NotchState)
	}
	if v.NotchStatusHint != "写入失败" {
		t.Fatalf("顶部错误提示未写入: %q", v.NotchStatusHint)
	}
}

// TestNotchPinAndAnomalyRecovery 迁自 main 上 internal/core/store_test.go 的同名测试（spec 006 搬迁）：
// 刘海钉住 / 强制收起、空库演练无损恢复、原文件缺失演练后重连真实文件恢复，断言语义保持不变。
func TestNotchPinAndAnomalyRecovery(t *testing.T) {
	root := t.TempDir()
	store := core.NewLibraryStore()
	store.SetNotifier(newViewTestNotifier())
	libRoot := filepath.Join(root, "lib")
	if err := os.MkdirAll(libRoot, 0o755); err != nil {
		t.Fatalf("建库目录失败: %v", err)
	}
	if !store.SelectDirectory(libRoot, false) {
		t.Fatalf("挂载测试库失败: %s", store.OnboardingErrorMessage)
	}
	t.Cleanup(store.Close)

	srcDir := filepath.Join(root, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatalf("建样本目录失败: %v", err)
	}
	var paths []string
	for i := 0; i < 10; i++ {
		p := filepath.Join(srcDir, fmt.Sprintf("样本-%02d.png", i))
		if err := os.WriteFile(p, []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, byte(i)}, 0o644); err != nil {
			t.Fatalf("写样本失败: %v", err)
		}
		paths = append(paths, p)
	}
	store.IngestFiles(paths, false)

	view := NewViewState()
	base := view.TotalCount(store)
	if base != 10 {
		t.Fatalf("样本应写入 10 条: got %d", base)
	}

	view.ExpandNotch(store)
	if view.NotchState.Kind != NotchExpanded {
		t.Fatal("刘海应展开")
	}
	view.ToggleNotchPin()
	view.CollapseNotchIfUnpinned()
	if view.NotchState.Kind != NotchExpanded {
		t.Fatal("钉住状态下移出不应收起")
	}
	view.ForceCollapseNotch()
	if view.NotchState.Kind != NotchCollapsed || view.IsNotchPinned {
		t.Fatal("强制收起应解除钉住并收起")
	}

	view.ApplyAnomalyMode(store, AnomalyEmptyLibrary)
	if view.TotalCount(store) != 0 {
		t.Fatal("空库演练应返回 0 条")
	}
	view.ApplyAnomalyMode(store, AnomalyNone)
	if view.TotalCount(store) != base {
		t.Fatal("切回正常态应无损恢复底层数据")
	}

	// 原文件缺失演练 -> 重连真实文件恢复
	view.ApplyAnomalyMode(store, AnomalyMissingFiles)
	var missingID string
	for _, it := range view.Items(store) {
		if it.FileHealth.Missing {
			missingID = it.ID
			break
		}
	}
	if missingID == "" {
		t.Fatal("原文件缺失演练未标出缺失条目")
	}
	replacement := filepath.Join(root, "recovered.png")
	if err := os.WriteFile(replacement, []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, 0o644); err != nil {
		t.Fatalf("写替换文件失败: %v", err)
	}
	if !store.RelinkMissingFile(missingID, replacement) {
		t.Fatal("重连真实文件失败")
	}
	view.AfterRelink(missingID)
	for _, it := range view.Items(store) {
		if it.ID == missingID && (it.FileHealth.Missing || it.LocalFilePath != replacement) {
			t.Fatalf("重连后状态未刷新: %+v", it)
		}
	}
}

// TestNotchOrganizeToastEndToEnd 验证顶部快速文本收容 → 整理小条 → 撤回刚收容的完整链路（store→controller→view）。
func TestNotchOrganizeToastEndToEnd(t *testing.T) {
	ctrl, _ := newUITestController(t)
	ctrl.notchQuickDraft = "端到端验证整理小条"
	ctrl.submitNotchQuickText()

	items := ctrl.store.Items()
	if len(items) != 1 {
		t.Fatalf("应入库 1 条笔记: got %d", len(items))
	}
	item := items[0]
	if ctrl.view.NotchState.Kind != NotchOrganizeToast || ctrl.view.NotchState.OrganizeItemID != item.ID {
		t.Fatalf("收容后顶部应进入整理小条并绑定新条目: state=%+v, wantID=%s", ctrl.view.NotchState, item.ID)
	}
	if ctrl.view.SelectedItemID != item.ID {
		t.Fatalf("收容后主窗应同步选中新条目: got=%s, want=%s", ctrl.view.SelectedItemID, item.ID)
	}
	if ctrl.notchQuickDraft != "" {
		t.Fatalf("提交后草稿应清空: %q", ctrl.notchQuickDraft)
	}

	ctrl.undoJustCaptured(item.ID)
	if ctrl.view.NotchState.Kind != NotchExpanded || ctrl.view.NotchState.OrganizeItemID != "" {
		t.Fatalf("撤回刚收容后顶部应回到展开态: state=%+v", ctrl.view.NotchState)
	}
	if len(ctrl.store.Items()) != 0 {
		t.Fatalf("撤回后库中条目应移除: got %d", len(ctrl.store.Items()))
	}
	if ctrl.view.SelectedItemID != "" {
		t.Fatalf("撤回唯一条目后选中项应清空: got=%q", ctrl.view.SelectedItemID)
	}
	if ctrl.view.NotchStatusHint == "" {
		t.Fatal("撤回刚收容后顶部应给出撤回提示")
	}
}

// TestSwitchLibraryResetsSelectionToFirst 验证跨库切换时即使存在相同 rowid（a-1），也选中新库首条而非误留旧 ID。
func TestSwitchLibraryResetsSelectionToFirst(t *testing.T) {
	ctrl, _ := newUITestController(t)
	// 库 A 写入 3 条，选中最早的一条（a-1）
	ctrl.store.IngestTextOrURL("库A-1", false)
	ctrl.store.IngestTextOrURL("库A-2", false)
	ctrl.store.IngestTextOrURL("库A-3", false)
	itemsA := ctrl.store.Items()
	oldestA := itemsA[len(itemsA)-1]
	ctrl.view.SelectedItemID = oldestA.ID

	// 建库 B 并写入 3 条（rowid 同样是 a-1/a-2/a-3）
	libB := filepath.Join(t.TempDir(), "libB")
	if err := os.MkdirAll(libB, 0o755); err != nil {
		t.Fatal(err)
	}
	seed := core.NewLibraryStore()
	if !seed.SelectDirectory(libB, false) {
		t.Fatalf("建库 B 失败: %s", seed.OnboardingErrorMessage)
	}
	seed.IngestTextOrURL("库B-1", false)
	seed.IngestTextOrURL("库B-2", false)
	seed.IngestTextOrURL("库B-3", false)
	newestB := seed.Items()[0].ID
	seed.Close()

	if !ctrl.selectLibrary(libB, false) {
		t.Fatalf("切到库 B 失败: %s", ctrl.store.OnboardingErrorMessage)
	}
	if ctrl.view.SelectedItemID != newestB {
		t.Fatalf("换库后应选中新库最新条目 %s，实际误留为 %s", newestB, ctrl.view.SelectedItemID)
	}
}

// TestViewStateGroupProjectionAndSidebarCounts 验证 X 多图组卡的视图投影、搜索第 3 张图 OCR 还原完整组与侧栏按组去重计数。
func TestViewStateGroupProjectionAndSidebarCounts(t *testing.T) {
	ctrl, libDir := newUITestController(t)

	// 1. 同步 1 条 4 图 X 推文（共 4 行 items，共享标签 x-bookmark）
	pngPath := writeTestPNG(t, libDir, "seed-group.png")
	pngBytes, err := os.ReadFile(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	syncItems := make([]model.ExternalSyncItem, 0, 4)
	for i := 0; i < 4; i++ {
		idx := i
		syncItems = append(syncItems, model.ExternalSyncItem{
			ExternalID:   "9001#" + string(rune('0'+i)),
			TweetID:      "9001",
			Kind:         "image",
			Name:         "tweet-9001-" + string(rune('1'+i)) + ".png",
			Note:         "4 图推文正文",
			URL:          "https://x.com/demo/status/9001",
			AuthorHandle: "demo",
			MediaIndex:   &idx,
			MediaTotal:   4,
			Image: &model.ExternalImageInput{
				URL:      "https://pbs.twimg.com/media/9001-" + string(rune('0'+i)) + ".png",
				FileName: "tweet-9001-" + string(rune('1'+i)) + ".png",
				Bytes:    pngBytes,
			},
		})
	}
	report, err := ctrl.store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source:     model.ExternalSourceXBookmark,
		FolderName: "灵感",
		Tags:       []string{"x-bookmark"},
		Items:      syncItems,
	})
	if err != nil || report.Inserted != 4 {
		t.Fatalf("同步 4 图推文失败: report=%+v err=%v", report, err)
	}

	// 2. 再加 1 条普通笔记 + 1 张单图（均未打标）
	ctrl.store.IngestTextOrURL("独立笔记卡片", false)
	singleImgPath := writeTestPNG(t, libDir, "single-untagged.png")
	ctrl.store.IngestFiles([]string{singleImgPath}, false)

	// 3. 给第 3 张图（9001#2）写入独有 OCR 文字（走真实 NextOCRJob → CompleteOCR 流程）
	var thirdID string
	for _, it := range ctrl.store.Items() {
		if it.ExternalID == "9001#2" {
			thirdID = it.ID
			break
		}
	}
	if thirdID == "" {
		t.Fatal("未找到第 3 张推文图片 9001#2")
	}
	for {
		job, ok, err := ctrl.store.NextOCRJob()
		if err != nil {
			t.Fatalf("领取 OCR 任务失败: %v", err)
		}
		if !ok {
			break
		}
		res := ocrhelper.OCRHelperResult{Status: "no_text"}
		if job.ItemID == thirdID {
			res = ocrhelper.OCRHelperResult{Status: "ready", Text: "火星基地视觉规范"}
		}
		if err := ctrl.store.CompleteOCR(job, res, nil); err != nil {
			t.Fatalf("写入 OCR 结果失败: %v", err)
		}
	}

	// 4. 侧栏计数按组去重：4 图推文只计 1 组且归属收藏夹；素材库含 1 条笔记 + 1 张单图
	if got := ctrl.view.TotalCount(ctrl.store); got != 3 {
		t.Fatalf("TotalCount 应按组去重为 3: got=%d", got)
	}
	if got := ctrl.view.MaterialsCount(ctrl.store); got != 2 {
		t.Fatalf("MaterialsCount 应为 2（1 条笔记 + 1 张单图）: got=%d", got)
	}
	if got := ctrl.view.CollectionsCount(ctrl.store); got != 1 {
		t.Fatalf("CollectionsCount 应为 1（4 图推文按组计 1）: got=%d", got)
	}
	if got := ctrl.view.CountForKind(ctrl.store, model.AssetKindImage); got != 1 {
		t.Fatalf("图片类型计数应只统计素材库为 1（不含收藏夹推文）: got=%d", got)
	}
	if got := ctrl.view.CountForKind(ctrl.store, model.AssetKindNote); got != 1 {
		t.Fatalf("笔记类型计数应为 1: got=%d", got)
	}
	if got := ctrl.view.UntaggedCount(ctrl.store); got != 2 {
		t.Fatalf("未打标计数应为 2（推文组已有标签不算未打标）: got=%d", got)
	}
	tagCounts := ctrl.view.AllTagsWithCounts(ctrl.store)
	foundTag := false
	for _, tc := range tagCounts {
		if tc.Tag == "x-bookmark" {
			foundTag = true
			if tc.Count != 1 {
				t.Fatalf("同组 4 成员共享标签 x-bookmark 应只计 1 次: got=%d", tc.Count)
			}
		}
	}
	if !foundTag {
		t.Fatalf("AllTagsWithCounts 缺少 x-bookmark: %+v", tagCounts)
	}

	// 5. 在收藏夹搜第 3 张图 OCR 文字命中完整 4 图组（保留 4 成员而非残缺 1/1）
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterCollections}
	ctrl.view.SearchQuery = "火星基地视觉规范"
	fg := ctrl.view.FilteredGroups(ctrl.store)
	if len(fg) != 1 {
		t.Fatalf("搜第 3 张图文字应命中 1 张组卡: got=%d", len(fg))
	}
	if len(fg[0].Members) != 4 || fg[0].Cover.ExternalID != "9001#0" || !fg[0].HasOCR {
		t.Fatalf("命中组卡应保留完整 4 张图且封面为 #0、HasOCR=true: got=%+v", fg[0])
	}

	// 刘海搜索同样按组去重并还原完整组
	ctrl.view.NotchSearchQuery = "火星基地视觉规范"
	nfg := ctrl.view.NotchFilteredGroups(ctrl.store)
	if len(nfg) != 1 || len(nfg[0].Members) != 4 {
		t.Fatalf("刘海搜第 3 张图文字应返回完整 4 成员组: got=%+v", nfg)
	}

	// 选中非封面成员 #2，SelectedGroup 依然返回完整组
	ctrl.view.SelectedItemID = thirdID
	sg := ctrl.view.SelectedGroup(ctrl.store)
	if sg == nil || len(sg.Members) != 4 || sg.Cover.ExternalID != "9001#0" {
		t.Fatalf("选中组内第 3 张图时 SelectedGroup 应返回完整 4 成员组: got=%+v", sg)
	}
}

// TestAfterGroupRemovedKeepsSurvivingMembers 验证整组删除部分失败时，仍留在库中的成员不被误当成已删。
func TestAfterGroupRemovedKeepsSurvivingMembers(t *testing.T) {
	ctrl, _ := newUITestController(t)
	a := ctrl.store.IngestTextOrURL("保留成员", false)
	b := ctrl.store.IngestTextOrURL("已删成员", false)
	if a == nil || b == nil {
		t.Fatal("入库失败")
	}
	ctrl.store.DeleteItem(b.ID)

	ctrl.view.SelectedItemID = a.ID
	ctrl.view.QuickLookItemID = a.ID
	ctrl.view.NotchState = NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: a.ID}

	// 模拟整组删除把全部成员 ID 传入，但 a 实际仍留在库中
	ctrl.view.AfterGroupRemoved(ctrl.store, []string{a.ID, b.ID}, 0)
	if ctrl.view.SelectedItemID != a.ID {
		t.Fatalf("仍留在库中的成员应保持选中: got=%q want=%q", ctrl.view.SelectedItemID, a.ID)
	}
	if ctrl.view.QuickLookItemID != a.ID {
		t.Fatalf("仍留在库中的成员不应被关掉 Quick Look: got=%q want=%q", ctrl.view.QuickLookItemID, a.ID)
	}
	if ctrl.view.NotchState.Kind != NotchOrganizeToast || ctrl.view.NotchState.OrganizeItemID != a.ID {
		t.Fatalf("仍留在库中的成员不应被清掉整理小条: state=%+v", ctrl.view.NotchState)
	}
}
