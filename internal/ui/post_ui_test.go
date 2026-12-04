package appui

import (
	"fmt"
	"math"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"assetry/internal/core"
	"assetry/internal/core/bridge"

	"assetry/internal/core/model"
	"github.com/egoist/mygo/ui"
)

func TestComputeInspectorPreviewHeightClampsAndAdapts(t *testing.T) {
	const previewW float32 = 268
	cases := []struct {
		name string
		ar   float32
		want float32
	}{
		{name: "16:9横图", ar: 16.0 / 9.0, want: previewW / (16.0 / 9.0)},
		{name: "4:3常规图", ar: 4.0 / 3.0, want: previewW / (4.0 / 3.0)},
		{name: "1:1方图", ar: 1.0, want: 268},
		{name: "9:16竖图钳制420", ar: 9.0 / 16.0, want: 420},
		{name: "1:5超长图钳制420", ar: 0.2, want: 420},
		{name: "5:1超宽图钳制110", ar: 5.0, want: 110},
		{name: "非法比例回退1.38", ar: 0, want: previewW / 1.38},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := computeInspectorPreviewHeight(previewW, tc.ar)
			if math.Abs(float64(got-tc.want)) > 0.5 {
				t.Fatalf("computeInspectorPreviewHeight(%.0f, %.3f) = %.2f, want %.2f", previewW, tc.ar, got, tc.want)
			}
		})
	}
}

func TestXPostCardSummaryInspectorContentAndEditToggle(t *testing.T) {
	ctrl, _ := newUITestController(t)

	// 写入一条模拟旧库机器标题 + 带引用正文的纯文字 X 帖子
	tweetID := "2127818312345678901"
	res, err := ctrl.store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Tags:   []string{"x-bookmark"},
		Items: []model.ExternalSyncItem{
			{
				ExternalID:   tweetID,
				TweetID:      tweetID,
				Kind:         "note",
				Name:         "X-N1n3VASthR33H-" + tweetID,
				Text:         "🎉我的一周项目：《零基础 用AI制作3D动画》",
				Note:         "d!l3+ttant3 (@N1n3VASthR33H)\n\n🎉我的一周项目：《零基础 用AI制作3D动画》\n\n--- 引用 @someone ---\n参考工作流分享\nhttps://x.com/someone/status/1234567890",
				URL:          "https://x.com/N1n3VASthR33H/status/" + tweetID,
				AuthorName:   "d!l3+ttant3",
				AuthorHandle: "N1n3VASthR33H",
				QuotedTweet: &model.ExternalQuotedTweet{
					AuthorHandle: "someone",
					Text:         "参考工作流分享",
					URL:          "https://x.com/someone/status/1234567890",
				},
			},
		},
	})
	if err != nil || res.Inserted != 1 {
		t.Fatalf("同步测试 X 帖子失败: res=%+v err=%v", res, err)
	}

	items := ctrl.store.Items()
	if len(items) != 1 {
		t.Fatalf("期望 1 条记录，实际 %d", len(items))
	}
	ctrl.view.SelectedItemID = items[0].ID
	ctrl.view.IsInspectorVisible = true

	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()

	// 1. 绝不出现机器 ID 标题，也不再出现「有字」UI
	if _, ok := tester.Find("X-N1n3VASthR33H-"); ok {
		t.Fatal("画廊与详情页不应展示无信息量的机器 X-handle-id 标题")
	}
	if _, ok := tester.Find("有字"); ok {
		t.Fatal("卡片上不应再出现「有字」UI")
	}

	// 2. 详情页呈现紧凑来源头卡（打开原帖）与「帖子内容」区块（含引用块）
	if _, ok := tester.Find("打开原帖 ↗"); !ok {
		t.Fatal("无图 X 帖子详情页顶部应渲染紧凑来源头卡及「打开原帖 ↗」")
	}
	if _, ok := tester.Find("帖子内容"); !ok {
		t.Fatal("X 帖子详情页应呈现专属「帖子内容」区块")
	}
	if _, ok := tester.Find("参考工作流分享"); !ok {
		t.Fatal("X 帖子详情页应呈现引用推文正文")
	}

	// 3. 点「编辑」切编辑态，修改正文并切回阅读态后立即生效
	if err := tester.Click("编辑"); err != nil {
		t.Fatalf("点击详情页「编辑」按钮失败: %v", err)
	}
	tester.Frame()
	if !ctrl.inspEditingPostNote {
		t.Fatal("点击「编辑」后应进入编辑态")
	}
	ctrl.inspNoteDraft = "编辑后的精简帖子正文"
	ctrl.store.UpdateGroupNote(items[0].ID, ctrl.inspNoteDraft)

	if err := tester.Click("完成"); err != nil {
		t.Fatalf("点击编辑态「完成」按钮失败: %v", err)
	}
	tester.Frame()
	if ctrl.inspEditingPostNote {
		t.Fatal("点击「完成」后应退出编辑态")
	}
	if _, ok := tester.Find("编辑后的精简帖子正文"); !ok {
		t.Fatal("修改帖子正文切回阅读态后应立即展示新正文")
	}
}

func TestStartBridgeServerDynamicPortAndExplicitConflict(t *testing.T) {
	// 1. 显式端口被占时：给出明确端口占用提示
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("创建占位监听失败: %v", err)
	}
	defer occupied.Close()
	busyPort := occupied.Addr().(*net.TCPAddr).Port

	ctrlExplicit, _ := newUITestController(t)
	ctrlExplicit.bridge.pairingPath = filepath.Join(t.TempDir(), "pairing.json")
	ctrlExplicit.bridge.port = busyPort
	ctrlExplicit.startBridgeServer()
	defer ctrlExplicit.stopBridgeServer()

	if ctrlExplicit.bridge.server != nil {
		t.Fatal("显式锁定端口被占时桥接服务不应启动成功")
	}
	wantToast := fmt.Sprintf("本地桥接端口 %d 被占用", busyPort)
	if !strings.Contains(ctrlExplicit.view.MainBannerToast, wantToast) {
		t.Fatalf("显式端口冲突提示不符: got %q, want contains %q", ctrlExplicit.view.MainBannerToast, wantToast)
	}

	// 2. 动态模式（未显式设端口且未设环境变量）：即便 41627 已被占用，也能自动顺延成功且不弹占用横幅
	t.Setenv(bridge.PortEnvVar, "")
	ctrlDynamic, _ := newUITestController(t)
	ctrlDynamic.bridge.pairingPath = filepath.Join(t.TempDir(), "pairing-dyn.json")
	ctrlDynamic.bridge.runtimePortPath = filepath.Join(t.TempDir(), "runtime-port.json")
	ctrlDynamic.bridge.port = 0
	ctrlDynamic.startBridgeServer()
	defer ctrlDynamic.stopBridgeServer()

	if ctrlDynamic.bridge.server == nil {
		t.Fatalf("动态端口模式应成功启动，实际失败，toast=%q", ctrlDynamic.view.MainBannerToast)
	}
	if ctrlDynamic.bridge.server.Port() <= 0 {
		t.Fatalf("动态监听端口无效: %d", ctrlDynamic.bridge.server.Port())
	}
	if strings.Contains(ctrlDynamic.view.MainBannerToast, "被占用") {
		t.Fatalf("动态顺延成功后不应弹端口被占用警告: %q", ctrlDynamic.view.MainBannerToast)
	}
}

// TestXPostBridgeSyncFreshVsReopenAndUserNoteConsistency 覆盖审查 B2/B3/B4 回归：
// 1. B2：经 bridgeBackend.SyncBookmarks 同步含引用推文，新入库 QuotedText 与重启重开后完全一致；
// 2. B3：纯文字 X 帖子新入库与重启重开后，编辑草稿（均为空、不含脚手架）与 primaryCopyText（均为纯正文）完全一致；
// 3. B4：图片/文字帖写个人备注后，不覆盖 ParseExternalPost 原帖正文与摘要标题，详情页在帖子内容卡片底部单独展示备注。
func TestXPostBridgeSyncFreshVsReopenAndUserNoteConsistency(t *testing.T) {
	ctrl, libDir := newUITestController(t)
	ctrl.bridge.dispatch = func(fn func()) { fn() }

	tweetID := "2127818312345678999"
	backend := &bridgeBackend{ctrl: ctrl}
	call := bridge.NewCall()
	res, err := backend.SyncBookmarks(call, bridge.SyncBatch{
		Source: model.ExternalSourceXBookmark,
		Tags:   []string{"x-bookmark"},
		Items: []bridge.SyncItem{
			{
				ExternalSource: model.ExternalSourceXBookmark,
				ExternalID:     tweetID,
				TweetID:        tweetID,
				Kind:           "note",
				Name:           "X-demo-" + tweetID,
				Text:           "原帖核心观点：本地优先才踏实",
				Note:           "Demo (@demo)\n\n原帖核心观点：本地优先才踏实\n\n--- 引用 @quoted ---\n引用推文关键原话\nhttps://x.com/quoted/status/10001",
				URL:            "https://x.com/demo/status/" + tweetID,
				AuthorName:     "Demo",
				AuthorHandle:   "demo",
				QuotedTweet: &bridge.QuotedTweet{
					AuthorHandle: "quoted",
					Text:         "引用推文关键原话",
					URL:          "https://x.com/quoted/status/10001",
				},
			},
		},
	})
	if err != nil || res.Inserted != 1 {
		t.Fatalf("bridgeBackend.SyncBookmarks 失败: res=%+v err=%v", res, err)
	}

	assertConsistent := func(phase string, c *AppController) {
		t.Helper()
		items := c.store.Items()
		if len(items) != 1 {
			t.Fatalf("[%s] 期望 1 条记录，实际 %d", phase, len(items))
		}
		g, ok := c.store.GroupForItem(items[0].ID)
		if !ok {
			t.Fatalf("[%s] 找不到组卡", phase)
		}
		post := model.ParseGroupPost(g)
		if post.Text != "原帖核心观点：本地优先才踏实" {
			t.Fatalf("[%s] 原帖正文不符: %q", phase, post.Text)
		}
		if post.QuotedText != "引用推文关键原话" {
			t.Fatalf("[%s] 引用正文丢失（B2）: %q", phase, post.QuotedText)
		}
		if gotCopy := primaryCopyText(items[0]); gotCopy != "原帖核心观点：本地优先才踏实" {
			t.Fatalf("[%s] primaryCopyText 不一致（B3）: %q", phase, gotCopy)
		}
		c.view.SelectedItemID = items[0].ID
		c.syncInspectorGroupDrafts(&g)
		if c.inspNoteDraft != "" {
			t.Fatalf("[%s] 未手动备注时编辑草稿不应带脚手架（B3）: %q", phase, c.inspNoteDraft)
		}
	}

	// 新入库状态
	assertConsistent("fresh", ctrl)

	// 模拟应用完全重启重开同一个 SQLite 库
	ctrl.store.Close()
	reopened := core.NewLibraryStore()
	if !reopened.SelectDirectory(libDir, false) {
		t.Fatalf("重启打开库失败: %s", reopened.OnboardingErrorMessage)
	}
	defer reopened.Close()
	ctrl2 := &AppController{store: reopened, view: NewViewState(), bitmaps: newBitmapCache()}
	assertConsistent("reopen", ctrl2)

	// B4：写入用户个人备注后，原帖正文与摘要标题不被覆盖，且 ExtractGroupUserNote 返回个人备注
	itemID := ctrl2.store.Items()[0].ID
	ctrl2.store.UpdateGroupNote(itemID, "我的个人备注：周末参考")
	g2, _ := ctrl2.store.GroupForItem(itemID)
	postAfterNote := model.ParseGroupPost(g2)
	if postAfterNote.Text != "原帖核心观点：本地优先才踏实" {
		t.Fatalf("个人备注不应覆盖原帖正文（B4）: got %q", postAfterNote.Text)
	}
	if userNote := model.ExtractGroupUserNote(g2); userNote != "我的个人备注：周末参考" {
		t.Fatalf("应准确提取用户个人备注: got %q", userNote)
	}
	if title := model.DisplayTitleForGroup(g2); strings.Contains(title, "我的个人备注") {
		t.Fatalf("摘要标题不应被个人备注污染（B4）: got %q", title)
	}
}

// TestLegacyXPostWithoutMetaTextPreservesOriginalBodyWhenAddingNote 覆盖审查 Round 2 B4 残余：
// 模拟 008 及以前入库的旧库 X 帖子（external_meta 无 text，原帖正文只存在 Note 中），
// 用户写入个人备注后：① 原帖正文与引用被原子回填进 external_meta 永不丢失；
// ② 摘要标题不被个人备注污染；③ 重启重开后原帖正文、引用与个人备注全部完整保留。
func TestLegacyXPostWithoutMetaTextPreservesOriginalBodyWhenAddingNote(t *testing.T) {
	ctrl, libDir := newUITestController(t)
	tweetID := "2127818312345678777"
	// 先用正常途径写入一条，再用裸库模拟 008 老数据（去掉 external_meta 里的 text 与 quoted_tweet.text，仅保留 Note）
	res, err := ctrl.store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Tags:   []string{"x-bookmark"},
		Items: []model.ExternalSyncItem{
			{
				ExternalID:   tweetID + "#0",
				TweetID:      tweetID,
				Kind:         "link",
				Name:         "X-olduser-" + tweetID,
				Text:         "", // 故意留空，模拟旧版入库 external_meta 没有 text 字段
				Note:         "Old User (@olduser)\n\n这是旧库里唯一一份原帖正文\n\n--- 引用 @q ---\n旧库引用原话\nhttps://x.com/q/status/777",
				URL:          "https://x.com/olduser/status/" + tweetID,
				AuthorName:   "Old User",
				AuthorHandle: "olduser",
				MediaType:    "video",
			},
		},
	})
	if err != nil || res.Inserted != 1 {
		t.Fatalf("写入旧库样本失败: res=%+v err=%v", res, err)
	}

	item := ctrl.store.Items()[0]
	if item.ExternalPostText != "" {
		t.Fatalf("前置条件不符：应模拟 external_meta 无 text，实际 %q", item.ExternalPostText)
	}
	gBefore, _ := ctrl.store.GroupForItem(item.ID)
	if got := model.ParseGroupPost(gBefore).Text; got != "这是旧库里唯一一份原帖正文" {
		t.Fatalf("编辑前应从旧 Note 解析原帖正文: %q", got)
	}

	// 用户写入个人备注
	ctrl.store.UpdateGroupNote(item.ID, "我的旧库个人备注")

	// 1. 内存中立即生效且原帖正文与引用零丢失
	gAfter, _ := ctrl.store.GroupForItem(item.ID)
	postAfter := model.ParseGroupPost(gAfter)
	if postAfter.Text != "这是旧库里唯一一份原帖正文" {
		t.Fatalf("旧库写备注后原帖正文丢失: got %q", postAfter.Text)
	}
	if postAfter.QuotedText != "旧库引用原话" {
		t.Fatalf("旧库写备注后引用正文丢失: got %q", postAfter.QuotedText)
	}
	if got := model.ExtractGroupUserNote(gAfter); got != "我的旧库个人备注" {
		t.Fatalf("应返回用户个人备注: got %q", got)
	}
	if title := model.DisplayTitleForGroup(gAfter); strings.Contains(title, "我的旧库个人备注") {
		t.Fatalf("旧库写备注不应污染摘要标题: got %q", title)
	}

	// 2. 重启重开同一个库，原帖正文、引用与个人备注全部持久化健在
	ctrl.store.Close()
	reopened := core.NewLibraryStore()
	if !reopened.SelectDirectory(libDir, false) {
		t.Fatalf("重启打开旧库失败: %s", reopened.OnboardingErrorMessage)
	}
	defer reopened.Close()
	gReopen, ok := reopened.GroupForItem(item.ID)
	if !ok {
		t.Fatal("重启后找不到旧库条目")
	}
	postReopen := model.ParseGroupPost(gReopen)
	if postReopen.Text != "这是旧库里唯一一份原帖正文" || postReopen.QuotedText != "旧库引用原话" {
		t.Fatalf("重启后旧库原帖正文/引用未持久化: %+v", postReopen)
	}
	if got := model.ExtractGroupUserNote(gReopen); got != "我的旧库个人备注" {
		t.Fatalf("重启后个人备注未持久化: got %q", got)
	}
}
