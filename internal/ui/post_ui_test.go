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
	res, err := ctrl.store.SyncExternalXBookmarks(core.ExternalSyncBatch{
		Source: core.ExternalSourceXBookmark,
		Tags:   []string{"x-bookmark"},
		Items: []core.ExternalSyncItem{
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
				QuotedTweet: &core.ExternalQuotedTweet{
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
