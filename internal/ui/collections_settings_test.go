package appui

import (
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"assetry/internal/core"
	"github.com/egoist/mygo/ui"
)

// TestCollectionsMaterialsIsolationDynamicPlatformsAndCrossSearch 验证：
//  1. 素材库与收藏夹严格隔离、默认落「素材库」、动态平台子项仅展示有数据平台；
//  2. 「类型」只统计素材库，删空单平台收藏后平台子项自动消失并退回「收藏夹」；
//  3. 跨区搜索引导按钮在素材库与收藏夹间双向跳转；
//  4. ShouldRenderFeed 在收藏夹与纯收藏夹标签下走帖子流，混合/素材库走画廊。
func TestCollectionsMaterialsIsolationDynamicPlatformsAndCrossSearch(t *testing.T) {
	ctrl, libDir := newUITestController(t)

	// 1. 写入素材库：1 张本地图片 + 1 条本地笔记
	matImg := writeSolidPNG(t, libDir, "mat-sample.png", color.RGBA{R: 198, G: 97, B: 66, A: 255})
	createdImg := ctrl.store.IngestFiles([]string{matImg}, false)
	if len(createdImg) != 1 {
		t.Fatalf("素材库图片入库失败: %+v", createdImg)
	}
	matNote := ctrl.store.IngestTextOrURL("素材库独有关键词：桌面端视觉规范记录", false)
	if matNote == nil {
		t.Fatal("素材库笔记入库失败")
	}

	// 2. 写入收藏夹：1 组 2 图 X 推文 + 1 条知乎外部剪藏链接
	pngBytes, err := os.ReadFile(matImg)
	if err != nil {
		t.Fatal(err)
	}
	idx0, idx1 := 0, 1
	syncRes, err := ctrl.store.SyncExternalXBookmarks(core.ExternalSyncBatch{
		Source: core.ExternalSourceXBookmark,
		Tags:   []string{"x-only-tag"},
		Items: []core.ExternalSyncItem{
			{
				ExternalID:   "7001#0",
				TweetID:      "7001",
				Kind:         "image",
				Name:         "X-demo-7001",
				Text:         "收藏夹独有关键词：极简工作流拆解",
				Note:         "收藏夹独有关键词：极简工作流拆解",
				URL:          "https://x.com/demo/status/7001",
				AuthorName:   "Demo",
				AuthorHandle: "demo",
				MediaIndex:   &idx0,
				MediaTotal:   2,
				Image: &core.ExternalImageInput{
					URL:      "https://pbs.twimg.com/media/7001-0.png",
					FileName: "7001-0.png",
					Bytes:    pngBytes,
				},
			},
			{
				ExternalID:   "7001#1",
				TweetID:      "7001",
				Kind:         "image",
				Name:         "X-demo-7001",
				Text:         "收藏夹独有关键词：极简工作流拆解",
				Note:         "收藏夹独有关键词：极简工作流拆解",
				URL:          "https://x.com/demo/status/7001",
				AuthorName:   "Demo",
				AuthorHandle: "demo",
				MediaIndex:   &idx1,
				MediaTotal:   2,
				Image: &core.ExternalImageInput{
					URL:      "https://pbs.twimg.com/media/7001-1.png",
					FileName: "7001-1.png",
					Bytes:    pngBytes,
				},
			},
		},
	})
	if err != nil || syncRes.Inserted != 2 {
		t.Fatalf("同步 X 2 图推文失败: res=%+v err=%v", syncRes, err)
	}

	zhihuItem, err := ctrl.store.IngestExternalClip(core.ExternalClipInput{
		Kind:      "link",
		URL:       "https://zhuanlan.zhihu.com/p/123456",
		SourceURL: "https://zhuanlan.zhihu.com/p/123456",
		Title:     "知乎深度长文：本地知识库存储设计",
		Note:      "关于单文件夹与 SQLite FTS5 的讨论",
	})
	if err != nil {
		t.Fatalf("导入知乎收藏失败: %v", err)
	}

	// 验证初始状态与计数口径
	if ctrl.view.SidebarFilter.Kind != core.FilterMaterials {
		t.Fatalf("默认筛选应为 FilterMaterials: got=%+v", ctrl.view.SidebarFilter)
	}
	if got := ctrl.view.MaterialsCount(ctrl.store); got != 2 {
		t.Fatalf("MaterialsCount 应为 2: got=%d", got)
	}
	if got := ctrl.view.CollectionsCount(ctrl.store); got != 2 {
		t.Fatalf("CollectionsCount 应为 2: got=%d", got)
	}
	if got := ctrl.view.CountForKind(ctrl.store, core.AssetKindImage); got != 1 {
		t.Fatalf("图片类型计数应只计素材库 1 张，不计 X 推文: got=%d", got)
	}

	platforms := ctrl.view.CollectionPlatformCounts(ctrl.store)
	if len(platforms) != 2 || platforms[0].Platform != core.PlatformX || platforms[1].Platform != core.PlatformZhihu {
		t.Fatalf("平台子项应只包含有数据的 X 与知乎: got=%+v", platforms)
	}

	// 渲染主窗口验证侧栏动态平台展示：有数据的 X、知乎出现，0 条的抖音/B站/YouTube 绝不出现
	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()
	if _, ok := tester.Find("素材库"); !ok {
		t.Fatal("侧栏应显示「素材库」")
	}
	if _, ok := tester.Find("收藏夹"); !ok {
		t.Fatal("侧栏应显示「收藏夹」")
	}
	if _, ok := tester.Find("X"); !ok {
		t.Fatal("侧栏收藏夹下方应动态显示有数据的平台「X」")
	}
	if _, ok := tester.Find("知乎"); !ok {
		t.Fatal("侧栏收藏夹下方应动态显示有数据的平台「知乎」")
	}
	for _, emptyPlatform := range []string{"抖音", "B站", "YouTube"} {
		if _, ok := tester.Find(emptyPlatform); ok {
			t.Fatalf("0 条数据的平台「%s」不应出现在侧栏", emptyPlatform)
		}
	}

	// ShouldRenderFeed 路由校验
	if ctrl.view.ShouldRenderFeed(ctrl.store) {
		t.Fatal("素材库不应走帖子流")
	}
	ctrl.view.SidebarFilter = core.SidebarFilter{Kind: core.FilterCollections}
	if !ctrl.view.ShouldRenderFeed(ctrl.store) {
		t.Fatal("收藏夹应恒定走帖子流")
	}
	ctrl.view.SidebarFilter = core.SidebarFilter{Kind: core.FilterByTag, Tag: "x-only-tag"}
	if !ctrl.view.ShouldRenderFeed(ctrl.store) {
		t.Fatal("仅命中收藏夹帖子的标签筛选应走帖子流")
	}
	// 给素材库笔记加上同名标签变成混合命中：应退回瀑布流画廊
	ctrl.store.AddTag(matNote.ID, "x-only-tag")
	if ctrl.view.ShouldRenderFeed(ctrl.store) {
		t.Fatal("同时命中素材库与收藏夹的混合标签不应走帖子流")
	}

	// 3. 跨区搜索引导：在素材库搜收藏夹关键词 -> 点击引导切到收藏夹并命中
	ctrl.view.SidebarFilter = core.SidebarFilter{Kind: core.FilterMaterials}
	ctrl.view.SearchQuery = "收藏夹独有关键词"
	tester.Frame()
	crossToCol := "在「收藏夹」找到 1 条结果 · 去查看"
	if _, ok := tester.Find(crossToCol); !ok {
		t.Fatalf("素材库搜无结果但收藏夹命中时，应展示跨区引导按钮 %q", crossToCol)
	}
	if err := tester.Click(crossToCol); err != nil {
		t.Fatalf("点击跨区跳转收藏夹按钮失败: %v", err)
	}
	tester.Frame()
	if ctrl.view.SidebarFilter.Kind != core.FilterCollections {
		t.Fatalf("点击跨区引导后应切到 FilterCollections: got=%+v", ctrl.view.SidebarFilter)
	}
	if len(ctrl.view.FilteredGroups(ctrl.store)) != 1 {
		t.Fatalf("切到收藏夹后应保留搜索词并命中 1 组: got=%d", len(ctrl.view.FilteredGroups(ctrl.store)))
	}

	// 反向：在收藏夹（含单平台）搜素材库关键词 -> 点击引导切回素材库
	ctrl.view.SidebarFilter = core.SidebarFilter{Kind: core.FilterCollections, Platform: core.PlatformX}
	ctrl.view.SearchQuery = "素材库独有关键词"
	tester.Frame()
	crossToMat := "在「素材库」找到 1 条结果 · 去查看"
	if _, ok := tester.Find(crossToMat); !ok {
		t.Fatalf("收藏夹搜无结果但素材库命中时，应展示跨区引导按钮 %q", crossToMat)
	}
	if err := tester.Click(crossToMat); err != nil {
		t.Fatalf("点击跨区跳转素材库按钮失败: %v", err)
	}
	tester.Frame()
	if ctrl.view.SidebarFilter.Kind != core.FilterMaterials {
		t.Fatalf("点击跨区引导后应切回 FilterMaterials: got=%+v", ctrl.view.SidebarFilter)
	}
	ctrl.view.SearchQuery = ""

	// 4. 单平台删空后自动消失并退回 FilterCollections{}
	ctrl.view.SidebarFilter = core.SidebarFilter{Kind: core.FilterCollections, Platform: core.PlatformZhihu}
	tester.Frame()
	if got := ctrl.currentViewTitle(); got != "收藏夹 · 知乎" {
		t.Fatalf("单平台视图标题应为「收藏夹 · 知乎」: got=%q", got)
	}
	idx := indexOfGroup(ctrl.store, zhihuItem.ID)
	if outcome := ctrl.store.DeleteItemGroup(zhihuItem.ID); outcome != core.DeletePerformed {
		t.Fatalf("删除知乎收藏失败: %v", outcome)
	}
	ctrl.view.AfterGroupRemoved(ctrl.store, []string{zhihuItem.ID}, idx)
	if ctrl.view.SidebarFilter != (core.SidebarFilter{Kind: core.FilterCollections}) {
		t.Fatalf("知乎平台删空后应自动退回全部收藏夹: got=%+v", ctrl.view.SidebarFilter)
	}
	tester.Frame()
	if _, ok := tester.Find("知乎"); ok {
		t.Fatal("知乎删空后侧栏不应再显示「知乎」平台子项")
	}
}

// TestFeedViewThreeCardStatesAndInspectorLinkage 验证帖子流三态统一渲染（有图、有视频封面位图/回退播放卡、纯文字铺满）
// 以及单击选中联动右侧详情页、AfterIngest 分区路由。
func TestFeedViewThreeCardStatesAndInspectorLinkage(t *testing.T) {
	ctrl, libDir := newUITestController(t)

	// 准备一张有效 PNG 用于有图帖和视频帖 poster_url 下载结果
	samplePNG := writeSolidPNG(t, t.TempDir(), "poster.png", color.RGBA{R: 119, G: 144, B: 121, A: 255})
	pngBytes, err := os.ReadFile(samplePNG)
	if err != nil {
		t.Fatal(err)
	}
	// 注入视频封面下载器：只放行 ready-poster.jpg，fail-poster.jpg 返回错误以验证回退播放方卡
	ctrl.store.SetPosterFetcher(func(ctx context.Context, posterURL, referer string) ([]byte, error) {
		if strings.Contains(posterURL, "ready-poster.jpg") {
			return pngBytes, nil
		}
		return nil, fmt.Errorf("模拟拉取封面失败")
	})

	idx0, idx1 := 0, 1
	res, err := ctrl.store.SyncExternalXBookmarks(core.ExternalSyncBatch{
		Source: core.ExternalSourceXBookmark,
		Tags:   []string{"feed-test"},
		Items: []core.ExternalSyncItem{
			// 1. 有图 2 图帖
			{
				ExternalID:   "8101#0",
				TweetID:      "8101",
				Kind:         "image",
				Name:         "X-imgauthor-8101",
				Text:         "有图帖子正文：展示多图圆角缩略图与角标",
				URL:          "https://x.com/imgauthor/status/8101",
				AuthorName:   "有图作者",
				AuthorHandle: "imgauthor",
				MediaIndex:   &idx0,
				MediaTotal:   2,
				Image: &core.ExternalImageInput{
					URL:      "https://pbs.twimg.com/media/8101-0.png",
					FileName: "8101-0.png",
					Bytes:    pngBytes,
				},
			},
			{
				ExternalID:   "8101#1",
				TweetID:      "8101",
				Kind:         "image",
				Name:         "X-imgauthor-8101",
				Text:         "有图帖子正文：展示多图圆角缩略图与角标",
				URL:          "https://x.com/imgauthor/status/8101",
				AuthorName:   "有图作者",
				AuthorHandle: "imgauthor",
				MediaIndex:   &idx1,
				MediaTotal:   2,
				Image: &core.ExternalImageInput{
					URL:      "https://pbs.twimg.com/media/8101-1.png",
					FileName: "8101-1.png",
					Bytes:    pngBytes,
				},
			},
			// 2a. 视频帖（封面拉取成功，写入 .assetry/thumbs/）
			{
				ExternalID:   "8102",
				TweetID:      "8102",
				Kind:         "link",
				Name:         "X-vidok-8102",
				Text:         "视频帖子成功拉封面：展示真画面缩略图与播放标",
				URL:          "https://x.com/vidok/status/8102",
				AuthorName:   "视频封面作者",
				AuthorHandle: "vidok",
				MediaType:    "video",
				PosterURL:    "https://pbs.twimg.com/ext_tw_video_thumb/ready-poster.jpg",
			},
			// 2b. 视频帖（封面拉取失败，回退深炭暖灰小播放方卡）
			{
				ExternalID:   "8103",
				TweetID:      "8103",
				Kind:         "link",
				Name:         "X-vidfail-8103",
				Text:         "视频帖子无封面：优雅回退深炭播放方卡",
				URL:          "https://x.com/vidfail/status/8103",
				AuthorName:   "视频回退作者",
				AuthorHandle: "vidfail",
				MediaType:    "video",
				PosterURL:    "https://pbs.twimg.com/ext_tw_video_thumb/fail-poster.jpg",
			},
			// 3. 无图无视频纯文字帖（带引用）
			{
				ExternalID:   "8104",
				TweetID:      "8104",
				Kind:         "note",
				Name:         "X-textonly-8104",
				Text:         "纯文字帖子主干观点：右侧不占位，文字铺满整行更易阅读 https://example.com/clean-me",
				URL:          "https://x.com/textonly/status/8104",
				AuthorName:   "纯文作者",
				AuthorHandle: "textonly",
				QuotedTweet: &core.ExternalQuotedTweet{
					AuthorHandle: "quoteduser",
					Text:         "被引用的核心金句",
					URL:          "https://x.com/quoteduser/status/99",
				},
			},
		},
	})
	if err != nil || res.Inserted != 5 {
		t.Fatalf("同步三态测试帖子失败: res=%+v err=%v", res, err)
	}

	// 跑完缩略图队列让视频帖 8102 的 poster_url 落盘到 .assetry/thumbs/（不污染 files/）
	for i := 0; i < 10; i++ {
		job, ok, err := ctrl.store.NextThumbJob()
		if err != nil {
			t.Fatalf("NextThumbJob 失败: %v", err)
		}
		if !ok {
			break
		}
		if job.PosterURL == "" {
			// 普通图片缩略图测试环境无 Swift Helper，跳过即可（resolveArtworkBitmap 会直接解码原图）
			_ = ctrl.store.CompleteThumb(job, core.OCRHelperResult{Status: "error", Error: "test-skip"}, nil)
			continue
		}
		ctx, cancel := ctrl.store.ThumbContext()
		r, runErr := ctrl.store.RunThumbJob(ctx, job)
		cancel()
		if err := ctrl.store.CompleteThumb(job, r, runErr); err != nil {
			t.Fatalf("CompleteThumb 失败: %v", err)
		}
	}

	var vidOKItem, textOnlyItem core.AssetItem
	for _, it := range ctrl.store.Items() {
		switch it.ExternalID {
		case "8102":
			vidOKItem = it
		case "8104":
			textOnlyItem = it
		}
	}
	if vidOKItem.ThumbStatus != core.OCRStatusReady || vidOKItem.ThumbPath == "" {
		t.Fatalf("视频帖 8102 封面缩略图应就绪: status=%s path=%q", vidOKItem.ThumbStatus, vidOKItem.ThumbPath)
	}
	if !strings.HasPrefix(vidOKItem.ThumbPath, filepath.Join(libDir, ".assetry", "thumbs")) {
		t.Fatalf("视频封面必须落在 .assetry/thumbs/ 而非 files/: path=%q", vidOKItem.ThumbPath)
	}
	if resolveArtworkBitmap(ctrl.bitmaps, vidOKItem) == nil {
		t.Fatal("已落盘的视频封面缩略图应能成功解码为位图")
	}

	// 切到收藏夹并渲染帖子流
	ctrl.view.SidebarFilter = core.SidebarFilter{Kind: core.FilterCollections}
	ctrl.view.IsInspectorVisible = true
	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()

	for _, want := range []string{"有图作者", "视频封面作者", "视频回退作者", "纯文作者", "1/2", "视频", "引用 quoteduser：被引用的核心金句"} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("帖子流未找到预期元素 %q", want)
		}
	}
	// 裸链接应已被清洗，不出现在正文摘录中
	if _, ok := tester.Find("https://example.com/clean-me"); ok {
		t.Fatal("帖子流正文摘录应清洗掉裸 URL")
	}

	// 单击纯文字帖，验证 SelectedItemID 切换且右侧检查器同步展示该帖详情
	if err := tester.Click("纯文作者"); err != nil {
		t.Fatalf("点击纯文字帖卡片失败: %v", err)
	}
	tester.Frame()
	if ctrl.view.SelectedItemID != textOnlyItem.ID {
		t.Fatalf("点击卡片后应选中纯文字帖 %s: got=%s", textOnlyItem.ID, ctrl.view.SelectedItemID)
	}
	if _, ok := tester.Find("帖子内容"); !ok {
		t.Fatal("选中收藏夹帖子后右侧检查器应联动展示「帖子内容」")
	}
	if _, ok := tester.Find("被引用的核心金句"); !ok {
		t.Fatal("右侧检查器应展示选中帖子的引用正文")
	}

	// 验证 AfterIngest 路由：设置页打开时入库自动关闭设置页，并按归属切分区
	ctrl.view.IsSettingsOpen = true
	ctrl.view.AfterIngest(textOnlyItem, false)
	if ctrl.view.IsSettingsOpen || ctrl.view.SidebarFilter.Kind != core.FilterCollections {
		t.Fatalf("收藏夹条目入库后应关闭设置页并切到收藏夹: settings=%v filter=%+v", ctrl.view.IsSettingsOpen, ctrl.view.SidebarFilter)
	}
	ctrl.view.IsSettingsOpen = true
	ctrl.view.AfterIngest(core.AssetItem{ID: "local-1", Kind: core.AssetKindNote}, false)
	if ctrl.view.IsSettingsOpen || ctrl.view.SidebarFilter.Kind != core.FilterMaterials {
		t.Fatalf("素材库条目入库后应关闭设置页并切到素材库: settings=%v filter=%+v", ctrl.view.IsSettingsOpen, ctrl.view.SidebarFilter)
	}
}

// TestSettingsViewSectionsMaskingSaveTestAndBackfill 验证设置页全链路：
//  1. 3 个分区切换、打开设置隐藏检查器、点「返回」恢复浏览；
//  2. API Key 默认掩码不泄密、明文切换与隐藏；
//  3. 保存 0600 配置、真实本地 httptest 测试连接；
//  4. 批量补生成实时进度、手改锁定不覆盖与「停止」按钮。
func TestSettingsViewSectionsMaskingSaveTestAndBackfill(t *testing.T) {
	const rawSecretKey = "sk-secret-9876543210-must-never-leak"

	var serverCalls atomic.Int32
	blockCh := make(chan struct{})
	var shouldBlock atomic.Bool

	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if gotAuth := r.Header.Get("Authorization"); gotAuth != "Bearer "+rawSecretKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if shouldBlock.Load() {
			select {
			case <-blockCh:
			case <-r.Context().Done():
				return
			}
		}
		n := serverCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": fmt.Sprintf("本地模型提炼的干货标题%d", n)}},
			},
		})
	}))
	defer aiSrv.Close()

	ctrl, libDir := newUITestController(t)
	aiConfigPath := filepath.Join(t.TempDir(), "assetry", "ai-config.json")
	ctrl.store.SetAIConfigPath(aiConfigPath)

	// 启动动态端口本地桥接服务以验证「浏览器扩展桥接」分区实时状态
	ctrl.bridge.pairingPath = filepath.Join(t.TempDir(), "bridge-pairing.json")
	ctrl.bridge.runtimePortPath = filepath.Join(t.TempDir(), "bridge-runtime.json")
	ctrl.bridge.port = -1 // 测试用系统随机端口
	ctrl.startBridgeServer()
	defer ctrl.stopBridgeServer()
	if ctrl.bridge.server == nil {
		t.Fatalf("测试桥接服务启动失败: toast=%q", ctrl.view.MainBannerToast)
	}
	bridgeAddr := ctrl.bridge.server.Addr()

	// 同步 2 条 X 帖子：1 条普通、1 条手动锁标题
	syncRes, err := ctrl.store.SyncExternalXBookmarks(core.ExternalSyncBatch{
		Source: core.ExternalSourceXBookmark,
		Items: []core.ExternalSyncItem{
			{
				ExternalID:   "9101",
				TweetID:      "9101",
				Kind:         "note",
				Name:         "X-alice-9101",
				Text:         "一篇关于 SQLite WAL 与全文索引调优的完整经验总结",
				URL:          "https://x.com/alice/status/9101",
				AuthorName:   "Alice",
				AuthorHandle: "alice",
			},
			{
				ExternalID:   "9102",
				TweetID:      "9102",
				Kind:         "note",
				Name:         "X-bob-9102",
				Text:         "另一条帖子正文",
				URL:          "https://x.com/bob/status/9102",
				AuthorName:   "Bob",
				AuthorHandle: "bob",
			},
		},
	})
	if err != nil || syncRes.Inserted != 2 {
		t.Fatalf("同步测试 X 帖子失败: res=%+v err=%v", syncRes, err)
	}
	var unlockedID, lockedID string
	for _, it := range ctrl.store.Items() {
		if it.ExternalID == "9101" {
			unlockedID = it.ID
		} else if it.ExternalID == "9102" {
			lockedID = it.ID
		}
	}
	ctrl.store.UpdateGroupTitle(lockedID, "我亲手改的标题绝不覆盖")

	mainCh := make(chan func(), 16)
	ctrl.aiSummaryDispatch = func(fn func()) { mainCh <- fn }

	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()

	// 1. 点击侧栏底部「设置」按钮进入设置页
	if err := tester.Click("设置"); err != nil {
		t.Fatalf("点击侧栏「设置」失败: %v", err)
	}
	tester.Frame()
	if !ctrl.view.IsSettingsOpen {
		t.Fatal("点击「设置」后 IsSettingsOpen 应为 true")
	}
	if _, ok := tester.Find("返回"); !ok {
		t.Fatal("设置页工具栏应展示「返回」按钮")
	}
	// 设置页打开时不渲染右侧检查器
	if _, ok := tester.Find("未选中内容"); ok {
		t.Fatal("设置页打开时不应渲染右侧检查器")
	}

	// 2. 切换分区 2「浏览器扩展桥接」验证实时地址与配对数
	if err := tester.Click("浏览器扩展桥接"); err != nil {
		t.Fatalf("切换到「浏览器扩展桥接」分区失败: %v", err)
	}
	tester.Frame()
	for _, want := range []string{"运行中", bridgeAddr, "0 个", "断开全部扩展连接"} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("桥接设置分区缺少 %q", want)
		}
	}

	// 3. 切换分区 3「资产库与数据」验证库名、目录路径与挂载状态
	if err := tester.Click("资产库与数据"); err != nil {
		t.Fatalf("切换到「资产库与数据」分区失败: %v", err)
	}
	tester.Frame()
	for _, want := range []string{ctrl.store.LibraryDisplayName(), libDir, "正常", "在访达中打开", "切换或新建库"} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("资产库设置分区缺少 %q", want)
		}
	}

	// 4. 切回分区 1「AI 标题摘要」：填写配置、保存 0600、检查掩码安全
	if err := tester.Click("AI 标题摘要"); err != nil {
		t.Fatalf("切回「AI 标题摘要」分区失败: %v", err)
	}
	tester.Frame()

	// 点启用开关
	if err := tester.Click("已关闭"); err != nil {
		t.Fatalf("点击 AI 启用开关失败: %v", err)
	}
	ctrl.settingsAIBaseURL = aiSrv.URL + "/v1"
	ctrl.settingsAIModel = "test-model"
	ctrl.settingsAIAPIKey = rawSecretKey
	ctrl.settingsAITimeoutText = "15"
	tester.Frame()

	if err := tester.Click("保存配置"); err != nil {
		t.Fatalf("点击「保存配置」失败: %v", err)
	}
	tester.Frame()

	info, err := os.Stat(aiConfigPath)
	if err != nil {
		t.Fatalf("AI 配置文件未落盘: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("AI 配置文件权限应为 0600: got=%o", perm)
	}

	// 验证默认掩码安全：界面树绝不能出现明文 Key，必须展示掩码前 4 位 + ***
	assertNoPlainKeyInUI := func(stage string) {
		t.Helper()
		for _, node := range tester.AccessAll() {
			if strings.Contains(node.Name, rawSecretKey) || strings.Contains(node.Value, rawSecretKey) {
				t.Fatalf("[%s] 界面树泄露了明文 API Key: node=%+v", stage, node)
			}
		}
	}
	assertNoPlainKeyInUI("保存后默认掩码态")
	if _, ok := tester.Find(core.MaskAPIKey(rawSecretKey)); !ok {
		t.Fatalf("默认掩码态应展示 %q", core.MaskAPIKey(rawSecretKey))
	}

	// 点「显示明文」→ 出现明文，再点「隐藏」→ 再次彻底消失
	if err := tester.Click("显示明文"); err != nil {
		t.Fatalf("点击「显示明文」失败: %v", err)
	}
	tester.Frame()
	if !ctrl.settingsAIShowKey {
		t.Fatal("点击「显示明文」后 settingsAIShowKey 应为 true")
	}
	if err := tester.Click("隐藏"); err != nil {
		t.Fatalf("点击「隐藏」失败: %v", err)
	}
	tester.Frame()
	assertNoPlainKeyInUI("隐藏后回到掩码态")

	// 5. 测试连接（异步调真实本地 httptest）
	if err := tester.Click("测试连接"); err != nil {
		t.Fatalf("点击「测试连接」失败: %v", err)
	}
	select {
	case fn := <-mainCh:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("等待测试连接异步回调超时")
	}
	tester.Frame()
	if !strings.Contains(ctrl.settingsAITestText, "连接成功") || ctrl.settingsAITestIsErr {
		t.Fatalf("测试连接应成功: text=%q isErr=%v", ctrl.settingsAITestText, ctrl.settingsAITestIsErr)
	}
	assertNoPlainKeyInUI("测试连接后")

	// 6. 一键批量补生成：1 条未锁定帖子入队，手改锁定帖子跳过
	if err := tester.Click("为已有帖子补生成摘要"); err != nil {
		t.Fatalf("点击「为已有帖子补生成摘要」失败: %v", err)
	}
	tester.Frame()
	if _, ok := tester.Find("停止"); !ok {
		t.Fatal("补生成进行中应显示「停止」按钮")
	}
	if _, ok := tester.Find("已完成 0 / 总计 1"); !ok {
		t.Fatal("补生成进行中应显示「已完成 0 / 总计 1」进度")
	}
	// 消费 AI 摘要完成回调
	select {
	case fn := <-mainCh:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("等待批量补生成完成回调超时")
	}
	tester.Frame()

	gUnlocked, ok := ctrl.store.GroupForItem(unlockedID)
	if !ok || !strings.Contains(core.DisplayTitleForGroup(gUnlocked), "本地模型提炼的干货标题") {
		t.Fatalf("未锁定帖子应被 AI 更新为干货标题: got=%q", core.DisplayTitleForGroup(gUnlocked))
	}
	gLocked, ok := ctrl.store.GroupForItem(lockedID)
	if !ok || core.DisplayTitleForGroup(gLocked) != "我亲手改的标题绝不覆盖" {
		t.Fatalf("手改锁定标题绝不能被 AI 覆盖: got=%q", core.DisplayTitleForGroup(gLocked))
	}

	// 7. 验证「停止」按钮：新增一条待补生成帖子并阻塞服务端，点「停止」后立即停摆且递增代号
	_, err = ctrl.store.SyncExternalXBookmarks(core.ExternalSyncBatch{
		Source: core.ExternalSourceXBookmark,
		Items: []core.ExternalSyncItem{
			{
				ExternalID:   "9103",
				TweetID:      "9103",
				Kind:         "note",
				Name:         "X-carol-9103",
				Text:         "用于验证停止按钮的帖子",
				URL:          "https://x.com/carol/status/9103",
				AuthorHandle: "carol",
			},
		},
	})
	if err != nil {
		t.Fatalf("新增第 3 条测试帖子失败: %v", err)
	}
	shouldBlock.Store(true)
	if err := tester.Click("为已有帖子补生成摘要"); err != nil {
		t.Fatalf("二次点击补生成失败: %v", err)
	}
	tester.Frame()
	genBeforeStop := ctrl.aiSummaryGeneration
	if err := tester.Click("停止"); err != nil {
		t.Fatalf("点击「停止」按钮失败: %v", err)
	}
	tester.Frame()
	if ctrl.store.AISummaryProgress().Running {
		t.Fatal("点击「停止」后补生成进度不应仍为 Running")
	}
	if ctrl.aiSummaryGeneration <= genBeforeStop {
		t.Fatalf("点击「停止」后应递增 aiSummaryGeneration: before=%d after=%d", genBeforeStop, ctrl.aiSummaryGeneration)
	}
	close(blockCh)
	// 排空延迟返回的在飞回调，验证过期结果被安全丢弃
	select {
	case fn := <-mainCh:
		fn()
	case <-time.After(2 * time.Second):
	}

	// 8. 点击「返回」收起设置页回到浏览态
	if err := tester.Click("返回"); err != nil {
		t.Fatalf("点击设置页「返回」按钮失败: %v", err)
	}
	tester.Frame()
	if ctrl.view.IsSettingsOpen {
		t.Fatal("点击「返回」后应关闭设置页")
	}
}

type uiTestAIClient struct {
	summarizeFn func(ctx context.Context, cfg core.AIConfig, input core.AISummaryInput) (string, error)
}

func (c *uiTestAIClient) SummarizeTitle(ctx context.Context, cfg core.AIConfig, input core.AISummaryInput) (string, error) {
	return c.summarizeFn(ctx, cfg, input)
}

func (c *uiTestAIClient) TestConnection(ctx context.Context, cfg core.AIConfig) (string, error) {
	return "ok", nil
}

// TestAppControllerPumpAISummaryConcurrencyAndGenerationGuard 验证：
//  1. pumpAISummary 固定并发上限为 2，前 2 条完成后自动续拉第 3 条；
//  2. AI 标题写回成功后，选中组未锁且标题框未聚焦时同步更新 inspTitleDraft；若标题框正聚焦则不打断编辑；
//  3. 切库代际防护（aiSummaryGeneration++）丢弃过期回调，quitting 时不再领取新任务。
func TestAppControllerPumpAISummaryConcurrencyAndGenerationGuard(t *testing.T) {
	ctrl, _ := newUITestController(t)
	ctrl.store.SetAIConfigPath(filepath.Join(t.TempDir(), "ai-config.json"))
	if err := ctrl.store.UpdateAIConfig(core.AIConfig{
		Enabled:    true,
		BaseURL:    "http://127.0.0.1:11434/v1",
		Model:      "qwen2.5:7b",
		TimeoutSec: 10,
	}); err != nil {
		t.Fatalf("写入测试 AI 配置失败: %v", err)
	}

	// 同步 3 条 X 帖子（同步开启 AI 时会自动入队 pending）
	items := make([]core.ExternalSyncItem, 0, 3)
	for i := 1; i <= 3; i++ {
		tid := fmt.Sprintf("950%d", i)
		items = append(items, core.ExternalSyncItem{
			ExternalID:   tid,
			TweetID:      tid,
			Kind:         "note",
			Name:         "X-u-" + tid,
			Text:         fmt.Sprintf("并发调度测试帖子正文-%d", i),
			URL:          "https://x.com/u/status/" + tid,
			AuthorHandle: "u",
		})
	}
	if _, err := ctrl.store.SyncExternalXBookmarks(core.ExternalSyncBatch{
		Source: core.ExternalSourceXBookmark,
		Items:  items,
	}); err != nil {
		t.Fatalf("同步 3 条 X 帖子失败: %v", err)
	}

	var active, maxActive atomic.Int32
	startedCh := make(chan string, 3)
	releaseCh := make(chan struct{})
	var releaseOnce sync.Once

	ctrl.store.SetAIClient(&uiTestAIClient{
		summarizeFn: func(ctx context.Context, cfg core.AIConfig, input core.AISummaryInput) (string, error) {
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			startedCh <- input.Text
			<-releaseCh
			active.Add(-1)
			return "摘要-" + input.Text, nil
		},
	})

	// 选中第 1 条帖子，保持标题输入框未聚焦
	firstItem := ctrl.store.Items()[0]
	ctrl.view.SelectedItemID = firstItem.ID
	if g, ok := ctrl.store.GroupForItem(firstItem.ID); ok {
		ctrl.syncInspectorGroupDrafts(&g)
	}
	ctrl.inspTitleFocused = false

	mainCh := make(chan func(), 16)
	ctrl.aiSummaryDispatch = func(fn func()) { mainCh <- fn }

	ctrl.pumpAISummary()
	if ctrl.aiSummaryInFlight != maxAISummaryConcurrency {
		t.Fatalf("并发数应严格为 %d: got=%d", maxAISummaryConcurrency, ctrl.aiSummaryInFlight)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-startedCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("等待第 %d 个 AI worker 启动超时", i+1)
		}
	}
	select {
	case extra := <-startedCh:
		t.Fatalf("超过并发上限 2，不应提前启动第 3 个 worker: %s", extra)
	case <-time.After(60 * time.Millisecond):
	}

	// 放行并完成全部 3 条
	releaseOnce.Do(func() { close(releaseCh) })
	for done := 0; done < 3; done++ {
		select {
		case fn := <-mainCh:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatalf("等待第 %d 次 AI 主线程回调超时", done+1)
		}
	}
	if maxActive.Load() != 2 {
		t.Fatalf("最大并发应为 2: got=%d", maxActive.Load())
	}
	if ctrl.aiSummaryInFlight != 0 {
		t.Fatalf("完成后 aiSummaryInFlight 应归零: got=%d", ctrl.aiSummaryInFlight)
	}
	if !strings.HasPrefix(ctrl.inspTitleDraft, "摘要-") {
		t.Fatalf("AI 写回新标题且标题框未聚焦时，应自动刷新 inspTitleDraft: got=%q", ctrl.inspTitleDraft)
	}

	// 验证标题输入框正聚焦时绝不覆盖用户正在输入的草稿
	ctrl.inspTitleDraft = "我正在打字一半"
	ctrl.inspTitleFocused = true
	if g, ok := ctrl.store.GroupForItem(firstItem.ID); ok {
		ctrl.refreshInspectorTitleAfterAISummary(core.AISummaryJob{GroupKey: g.Key, ItemID: firstItem.ID})
	}
	if ctrl.inspTitleDraft != "我正在打字一半" {
		t.Fatalf("标题框聚焦时绝不能覆盖用户输入草稿: got=%q", ctrl.inspTitleDraft)
	}

	// 切库代际防护：在途任务返回前递增 aiSummaryGeneration，过期结果不写回
	blockStale := make(chan struct{})
	ctrl.store.SetAIClient(&uiTestAIClient{
		summarizeFn: func(ctx context.Context, cfg core.AIConfig, input core.AISummaryInput) (string, error) {
			<-blockStale
			return "过期代号的污染标题", nil
		},
	})
	_, err := ctrl.store.SyncExternalXBookmarks(core.ExternalSyncBatch{
		Source: core.ExternalSourceXBookmark,
		Items: []core.ExternalSyncItem{
			{
				ExternalID:   "9504",
				TweetID:      "9504",
				Kind:         "note",
				Name:         "X-u-9504",
				Text:         "过期代号测试帖子",
				URL:          "https://x.com/u/status/9504",
				AuthorHandle: "u",
			},
		},
	})
	if err != nil {
		t.Fatalf("同步第 4 条帖子失败: %v", err)
	}
	var fourthID string
	for _, it := range ctrl.store.Items() {
		if it.ExternalID == "9504" {
			fourthID = it.ID
		}
	}
	ctrl.pumpAISummary()
	if ctrl.aiSummaryInFlight != 1 {
		t.Fatalf("应启动 1 个在途任务: got=%d", ctrl.aiSummaryInFlight)
	}
	ctrl.aiSummaryGeneration++ // 模拟切库
	close(blockStale)
	select {
	case fn := <-mainCh:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("等待过期任务回传超时")
	}
	if g4, ok := ctrl.store.GroupForItem(fourthID); ok && strings.Contains(core.DisplayTitleForGroup(g4), "过期代号的污染标题") {
		t.Fatal("切库后过期任务结果不应写回库中")
	}

	// quitting 防护：退出中不再领取新任务
	ctrl.quitting = true
	ctrl.pumpAISummary()
	if ctrl.aiSummaryInFlight != 0 {
		t.Fatalf("quitting 时不应再领取新任务: inFlight=%d", ctrl.aiSummaryInFlight)
	}
}
