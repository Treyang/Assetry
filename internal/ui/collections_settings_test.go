package appui

import (
	"assetry/internal/core/ocrhelper"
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
	"assetry/internal/core/model"
	"github.com/egoist/mygo/transfer"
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
	syncRes, err := ctrl.store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Tags:   []string{"x-only-tag"},
		Items: []model.ExternalSyncItem{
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
				Image: &model.ExternalImageInput{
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
				Image: &model.ExternalImageInput{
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

	zhihuItem, err := ctrl.store.IngestExternalClip(model.ExternalClipInput{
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
	if ctrl.view.SidebarFilter.Kind != model.FilterMaterials {
		t.Fatalf("默认筛选应为 FilterMaterials: got=%+v", ctrl.view.SidebarFilter)
	}
	if got := ctrl.view.MaterialsCount(ctrl.store); got != 2 {
		t.Fatalf("MaterialsCount 应为 2: got=%d", got)
	}
	if got := ctrl.view.CollectionsCount(ctrl.store); got != 2 {
		t.Fatalf("CollectionsCount 应为 2: got=%d", got)
	}
	if got := ctrl.view.CountForKind(ctrl.store, model.AssetKindImage); got != 1 {
		t.Fatalf("图片类型计数应只计素材库 1 张，不计 X 推文: got=%d", got)
	}

	platforms := ctrl.view.CollectionPlatformCounts(ctrl.store)
	if len(platforms) != 2 || platforms[0].Platform != model.PlatformX || platforms[1].Platform != model.PlatformZhihu {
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
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterCollections}
	if !ctrl.view.ShouldRenderFeed(ctrl.store) {
		t.Fatal("收藏夹应恒定走帖子流")
	}
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterByTag, Tag: "x-only-tag"}
	if !ctrl.view.ShouldRenderFeed(ctrl.store) {
		t.Fatal("仅命中收藏夹帖子的标签筛选应走帖子流")
	}
	// 给素材库笔记加上同名标签变成混合命中：应退回瀑布流画廊
	ctrl.store.AddTag(matNote.ID, "x-only-tag")
	if ctrl.view.ShouldRenderFeed(ctrl.store) {
		t.Fatal("同时命中素材库与收藏夹的混合标签不应走帖子流")
	}

	// 3. 跨区搜索引导：在素材库搜收藏夹关键词 -> 点击引导切到收藏夹并命中
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterMaterials}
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
	if ctrl.view.SidebarFilter.Kind != model.FilterCollections {
		t.Fatalf("点击跨区引导后应切到 FilterCollections: got=%+v", ctrl.view.SidebarFilter)
	}
	if len(ctrl.view.FilteredGroups(ctrl.store)) != 1 {
		t.Fatalf("切到收藏夹后应保留搜索词并命中 1 组: got=%d", len(ctrl.view.FilteredGroups(ctrl.store)))
	}

	// 反向：在收藏夹（含单平台）搜素材库关键词 -> 点击引导切回素材库
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterCollections, Platform: model.PlatformX}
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
	if ctrl.view.SidebarFilter.Kind != model.FilterMaterials {
		t.Fatalf("点击跨区引导后应切回 FilterMaterials: got=%+v", ctrl.view.SidebarFilter)
	}
	ctrl.view.SearchQuery = ""

	// 4. 单平台删空后自动消失并退回 FilterCollections{}
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterCollections, Platform: model.PlatformZhihu}
	tester.Frame()
	if got := ctrl.currentViewTitle(); got != "收藏夹 · 知乎" {
		t.Fatalf("单平台视图标题应为「收藏夹 · 知乎」: got=%q", got)
	}
	idx := indexOfGroup(ctrl.store, zhihuItem.ID)
	if outcome := ctrl.store.DeleteItemGroup(zhihuItem.ID); outcome != core.DeletePerformed {
		t.Fatalf("删除知乎收藏失败: %v", outcome)
	}
	ctrl.view.AfterGroupRemoved(ctrl.store, []string{zhihuItem.ID}, idx)
	if ctrl.view.SidebarFilter != (model.SidebarFilter{Kind: model.FilterCollections}) {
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
	res, err := ctrl.store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Tags:   []string{"feed-test"},
		Items: []model.ExternalSyncItem{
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
				Image: &model.ExternalImageInput{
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
				Image: &model.ExternalImageInput{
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
				QuotedTweet: &model.ExternalQuotedTweet{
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
			_ = ctrl.store.CompleteThumb(job, ocrhelper.OCRHelperResult{Status: "error", Error: "test-skip"}, nil)
			continue
		}
		ctx, cancel := ctrl.store.ThumbContext()
		r, runErr := ctrl.store.RunThumbJob(ctx, job)
		cancel()
		if err := ctrl.store.CompleteThumb(job, r, runErr); err != nil {
			t.Fatalf("CompleteThumb 失败: %v", err)
		}
	}

	var vidOKItem, textOnlyItem model.AssetItem
	for _, it := range ctrl.store.Items() {
		switch it.ExternalID {
		case "8102":
			vidOKItem = it
		case "8104":
			textOnlyItem = it
		}
	}
	if vidOKItem.ThumbStatus != model.OCRStatusReady || vidOKItem.ThumbPath == "" {
		t.Fatalf("视频帖 8102 封面缩略图应就绪: status=%s path=%q", vidOKItem.ThumbStatus, vidOKItem.ThumbPath)
	}
	if !strings.HasPrefix(vidOKItem.ThumbPath, filepath.Join(libDir, ".assetry", "thumbs")) {
		t.Fatalf("视频封面必须落在 .assetry/thumbs/ 而非 files/: path=%q", vidOKItem.ThumbPath)
	}
	if resolveArtworkBitmap(ctrl.bitmaps, vidOKItem) == nil {
		t.Fatal("已落盘的视频封面缩略图应能成功解码为位图")
	}

	// 切到收藏夹并渲染帖子流
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterCollections}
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

	// 验证 AfterIngest 路由：按条目归属自动切到收藏夹或素材库
	ctrl.view.AfterIngest(textOnlyItem, false)
	if ctrl.view.SidebarFilter.Kind != model.FilterCollections {
		t.Fatalf("收藏夹条目入库后应切到收藏夹: filter=%+v", ctrl.view.SidebarFilter)
	}
	ctrl.view.AfterIngest(model.AssetItem{ID: "local-1", Kind: model.AssetKindNote}, false)
	if ctrl.view.SidebarFilter.Kind != model.FilterMaterials {
		t.Fatalf("素材库条目入库后应切到素材库: filter=%+v", ctrl.view.SidebarFilter)
	}
}

// TestSettingsViewSectionsMaskingSaveTestAndBackfill 验证独立设置窗全链路：
//  1. 从主窗侧栏底部账户卡片上弹菜单打开独立设置窗，4 个分区（通用/外观/快捷栏/模型设置）切换；
//  2. 「通用」展示实时桥接监听端口、资产库路径与操作按钮；
//  3. 「模型设置」新增提供方、API Key 默认掩码不泄密、明文切换与隐藏；
//  4. 显式保存 0600 v2 配置、真实本地 httptest 测试连接；
//  5. 批量补生成实时进度、手改锁定不覆盖与「停止」按钮。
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
	ctrl.ensurePrefs()
	ctrl.prefs.Account.DisplayName = "测试用户"
	aiConfigPath := filepath.Join(t.TempDir(), "assetry", "ai-config.json")
	ctrl.store.SetAIConfigPath(aiConfigPath)

	// 启动动态端口本地桥接服务以验证「通用」分区中桥接卡片实时状态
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
	syncRes, err := ctrl.store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{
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

	// 1. 从主窗侧栏底部账户卡片打开上弹菜单，点击「设置」拉起独立设置窗
	mainTester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	mainTester.Frame()
	if err := mainTester.Click("测试用户"); err != nil {
		t.Fatalf("点击侧栏底部账户卡片失败: %v", err)
	}
	mainTester.Frame()
	if err := mainTester.Click("设置"); err != nil {
		t.Fatalf("点击账户上弹菜单「设置」失败: %v", err)
	}
	mainTester.Frame()
	if !ctrl.isSettingsWinOpen {
		t.Fatal("点击菜单「设置」后独立设置窗标志 isSettingsWinOpen 应为 true")
	}

	// 2. 在独立设置窗默认「通用」分区验证桥接实时状态与资产库信息
	tester := ui.NewTester(ctrl.renderSettingsWindowView, SettingsWindowWidth, SettingsWindowHeight)
	tester.Frame()
	// 向下滚动「通用」详情，确认桥接卡与资产库卡全部完整渲染
	tester.Scroll(480, 320, 0, 420)
	tester.Frame()
	for _, want := range []string{"运行中", bridgeAddr, "0 个", "断开全部扩展连接", ctrl.store.LibraryDisplayName(), libDir, "正常", "在访达中打开", "切换或新建库"} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("独立设置窗「通用」分区缺少 %q", want)
		}
	}

	// 3. 依次切换「外观」「快捷栏」「模型设置」分区
	if err := tester.Click("外观"); err != nil {
		t.Fatalf("切到「外观」分区失败: %v", err)
	}
	tester.Frame()
	if ctrl.view.SettingsSection != SettingsSectionAppearance {
		t.Fatalf("应切到外观分区: got=%s", ctrl.view.SettingsSection)
	}

	if err := tester.Click("快捷栏"); err != nil {
		t.Fatalf("切到「快捷栏」分区失败: %v", err)
	}
	tester.Frame()
	if ctrl.view.SettingsSection != SettingsSectionNotch {
		t.Fatalf("应切到快捷栏分区: got=%s", ctrl.view.SettingsSection)
	}

	if err := tester.Click("模型设置"); err != nil {
		t.Fatalf("切到「模型设置」分区失败: %v", err)
	}
	tester.Frame()
	if ctrl.view.SettingsSection != SettingsSectionModels {
		t.Fatalf("应切到模型设置分区: got=%s", ctrl.view.SettingsSection)
	}

	// 4. 新增提供方、填写配置、保存 0600 v2 文件、检查掩码安全
	if err := tester.Click("+ 新增提供方"); err != nil {
		t.Fatalf("点击「+ 新增提供方」失败: %v", err)
	}
	tester.Frame()
	if len(ctrl.settingsModelDraft.Providers) != 1 {
		t.Fatalf("应新增 1 个提供方: got=%d", len(ctrl.settingsModelDraft.Providers))
	}
	ctrl.settingsModelDraft.Providers[0].BaseURL = aiSrv.URL + "/v1"
	ctrl.settingsModelDraft.Providers[0].APIKey = rawSecretKey
	ctrl.settingsModelDraft.Providers[0].TimeoutSec = 15
	ctrl.settingsProviderTimeoutTxt = "15"
	ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary] = core.AIFeatureBinding{
		Enabled:    true,
		ProviderID: ctrl.settingsModelDraft.Providers[0].ID,
		Model:      "test-model",
	}
	ctrl.settingsModelDirty = true
	tester.Frame()

	if err := tester.Click("保存模型设置"); err != nil {
		t.Fatalf("点击「保存模型设置」失败: %v", err)
	}
	tester.Frame()

	info, err := os.Stat(aiConfigPath)
	if err != nil {
		t.Fatalf("AI 配置文件未落盘: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("AI 配置文件权限应为 0600: got=%o", perm)
	}
	rawSaved, err := os.ReadFile(aiConfigPath)
	if err != nil {
		t.Fatalf("读取 ai-config.json 失败: %v", err)
	}
	var savedV2 core.AISettings
	if err := json.Unmarshal(rawSaved, &savedV2); err != nil {
		t.Fatalf("解析 v2 ai-config.json 失败: %v", err)
	}
	if savedV2.Version != core.AISettingsVersion || len(savedV2.Providers) != 1 || savedV2.Providers[0].APIKey != rawSecretKey {
		t.Fatalf("保存的 v2 AI 配置不符合预期: %+v", savedV2)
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

	// Day 0 骨架中 StartAISummaryBackfill 仍从 AIConfig() 读取 v1 字段；若此时 AIConfig().Enabled 为 false，
	// 仅在测试里同步启用 v1 读路径以便完整验证批量补生成与停止交互（后端合流后将直接走 v2）。
	if !ctrl.store.AIConfig().Enabled {
		if err := ctrl.store.UpdateAIConfig(core.AIConfig{
			Enabled:    true,
			BaseURL:    aiSrv.URL + "/v1",
			Model:      "test-model",
			APIKey:     rawSecretKey,
			TimeoutSec: 15,
		}); err != nil {
			t.Fatalf("兼容同步补生成配置失败: %v", err)
		}
	}

	// 6. 一键批量补生成：1 条未锁定帖子入队，手改锁定帖子跳过
	tester.Scroll(480, 320, 0, 520)
	tester.Frame()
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
	if !ok || !strings.Contains(model.DisplayTitleForGroup(gUnlocked), "本地模型提炼的干货标题") {
		t.Fatalf("未锁定帖子应被 AI 更新为干货标题: got=%q", model.DisplayTitleForGroup(gUnlocked))
	}
	gLocked, ok := ctrl.store.GroupForItem(lockedID)
	if !ok || model.DisplayTitleForGroup(gLocked) != "我亲手改的标题绝不覆盖" {
		t.Fatalf("手改锁定标题绝不能被 AI 覆盖: got=%q", model.DisplayTitleForGroup(gLocked))
	}

	// 7. 验证「停止」按钮：新增一条待补生成帖子并阻塞服务端，点「停止」后立即停摆且递增代号
	_, err = ctrl.store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{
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
	items := make([]model.ExternalSyncItem, 0, 3)
	for i := 1; i <= 3; i++ {
		tid := fmt.Sprintf("950%d", i)
		items = append(items, model.ExternalSyncItem{
			ExternalID:   tid,
			TweetID:      tid,
			Kind:         "note",
			Name:         "X-u-" + tid,
			Text:         fmt.Sprintf("并发调度测试帖子正文-%d", i),
			URL:          "https://x.com/u/status/" + tid,
			AuthorHandle: "u",
		})
	}
	if _, err := ctrl.store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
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
	_, err := ctrl.store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{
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
	if g4, ok := ctrl.store.GroupForItem(fourthID); ok && strings.Contains(model.DisplayTitleForGroup(g4), "过期代号的污染标题") {
		t.Fatal("切库后过期任务结果不应写回库中")
	}

	// quitting 防护：退出中不再领取新任务
	ctrl.quitting = true
	ctrl.pumpAISummary()
	if ctrl.aiSummaryInFlight != 0 {
		t.Fatalf("quitting 时不应再领取新任务: inFlight=%d", ctrl.aiSummaryInFlight)
	}
}

type stubFailCompleteAIQueue struct {
	mu            sync.Mutex
	jobs          []core.AISummaryJob
	nextCalls     int
	completeCalls int
	completeErr   error
	releaseCh     chan struct{}
}

func (q *stubFailCompleteAIQueue) NextAISummaryJob() (core.AISummaryJob, bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.nextCalls++
	if len(q.jobs) == 0 {
		return core.AISummaryJob{}, false, nil
	}
	job := q.jobs[0]
	q.jobs = q.jobs[1:]
	return job, true, nil
}

func (q *stubFailCompleteAIQueue) RunAISummaryJob(ctx context.Context, job core.AISummaryJob) (string, error) {
	if q.releaseCh != nil {
		<-q.releaseCh
	}
	return "新标题-" + job.GroupKey, nil
}

func (q *stubFailCompleteAIQueue) CompleteAISummary(job core.AISummaryJob, title string, runErr error) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.completeCalls++
	return q.completeErr
}

func (q *stubFailCompleteAIQueue) AISummaryContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Second)
}

// TestPumpAISummaryStopsOnUnrecoverableCompleteError 验证 B5：
// CompleteAISummary 返回不可恢复错误时，记录脱敏日志并失效刷新后直接 return，不再继续调用 pumpAISummary 空转。
func TestPumpAISummaryStopsOnUnrecoverableCompleteError(t *testing.T) {
	ctrl, _ := newUITestController(t)
	releaseCh := make(chan struct{})
	stub := &stubFailCompleteAIQueue{
		jobs: []core.AISummaryJob{
			{GroupKey: "grp-1", ItemID: "item-1"},
			{GroupKey: "grp-2", ItemID: "item-2"},
			{GroupKey: "grp-3", ItemID: "item-3"},
		},
		completeErr: fmt.Errorf("database is read-only: secret sk-must-be-masked-123456"),
		releaseCh:   releaseCh,
	}
	ctrl.aiSummaryQueueOverride = stub
	ctrl.settingsModelDraft = core.AISettings{
		Version: core.AISettingsVersion,
		Providers: []core.AIProvider{
			{ID: "p_mask", Name: "Mask", APIKey: "sk-must-be-masked-123456"},
		},
	}

	mainCh := make(chan func(), 16)
	ctrl.aiSummaryDispatch = func(fn func()) { mainCh <- fn }

	// 首次 pump 最多按并发上限 2 领取前 2 条，剩余 grp-3 留在队列中
	ctrl.pumpAISummary()
	if ctrl.aiSummaryInFlight != maxAISummaryConcurrency {
		t.Fatalf("首次 pump 应启动 %d 条在途任务: got=%d", maxAISummaryConcurrency, ctrl.aiSummaryInFlight)
	}
	stub.mu.Lock()
	initialNextCalls := stub.nextCalls
	stub.mu.Unlock()
	if initialNextCalls != 2 {
		t.Fatalf("首次 pump 应仅调用 2 次 NextAISummaryJob: got=%d", initialNextCalls)
	}

	// 放行在途的 2 条任务，两者的 CompleteAISummary 均返回错误 -> 均直接 return，绝不再续拉 grp-3
	close(releaseCh)
	for i := 0; i < 2; i++ {
		select {
		case fn := <-mainCh:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatalf("等待第 %d 条任务回调超时", i+1)
		}
	}

	if ctrl.aiSummaryInFlight != 0 {
		t.Fatalf("两条失败任务完成后 aiSummaryInFlight 应归零: got=%d", ctrl.aiSummaryInFlight)
	}
	stub.mu.Lock()
	afterNextCalls := stub.nextCalls
	completeCalls := stub.completeCalls
	remaining := len(stub.jobs)
	stub.mu.Unlock()
	if completeCalls != 2 {
		t.Fatalf("应收到 2 次 CompleteAISummary 调用: got=%d", completeCalls)
	}
	if afterNextCalls != initialNextCalls || remaining != 1 {
		t.Fatalf("CompleteAISummary 返回错误后绝不应继续调用 pumpAISummary 续拉第 3 条: nextCalls=%d remaining=%d", afterNextCalls, remaining)
	}
}

// TestSettingsAIDraftDirtyAndExternalConfigSync 验证 A1（v2 + AISettingsRevision）：
//  1. 未修改草稿且未编辑 Key 时，openSettingsWindow 与切回 SettingsSectionModels 自动同步外部更新后的最新配置；
//  2. 修改任意字段（输入框真实键入 / 开关点击）后 settingsModelDirty=true，外部修改配置时不静默覆盖草稿，并在顶部给出温和提示与「重新加载已保存配置」按钮；
//  3. 点击「重新加载已保存配置」或保存成功后重置 settingsModelDirty=false。
func TestSettingsAIDraftDirtyAndExternalConfigSync(t *testing.T) {
	ctrl, _ := newUITestController(t)
	aiConfigPath := filepath.Join(t.TempDir(), "assetry", "ai-config.json")
	ctrl.store.SetAIConfigPath(aiConfigPath)

	if err := ctrl.store.UpdateAIConfig(core.AIConfig{
		Enabled:    false,
		BaseURL:    "http://127.0.0.1:11434/v1",
		Model:      "model-v1",
		TimeoutSec: 20,
	}); err != nil {
		t.Fatalf("写入初始 AI 配置失败: %v", err)
	}

	tester := ui.NewTester(ctrl.renderSettingsWindowView, SettingsWindowWidth, SettingsWindowHeight)

	// 1. 首次打开模型设置分区加载 model-v1，且处于干净态
	ctrl.openSettingsWindow(SettingsSectionModels)
	tester.Frame()
	if ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model != "model-v1" || ctrl.settingsModelDirty {
		t.Fatalf("首次打开设置窗应加载 model-v1 且 dirty=false: model=%q dirty=%v",
			ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model, ctrl.settingsModelDirty)
	}

	// 外部更新配置为 model-v2，重新打开设置窗应自动同步
	if err := ctrl.store.UpdateAIConfig(core.AIConfig{
		Enabled:    false,
		BaseURL:    "http://127.0.0.1:11434/v1",
		Model:      "model-v2",
		TimeoutSec: 30,
	}); err != nil {
		t.Fatalf("外部更新 AI 配置为 model-v2 失败: %v", err)
	}
	ctrl.openSettingsWindow(SettingsSectionModels)
	tester.Frame()
	if ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model != "model-v2" || ctrl.settingsProviderTimeoutTxt != "30" || ctrl.settingsModelDirty {
		t.Fatalf("干净态重新打开设置窗应自动同步最新配置: model=%q timeout=%q dirty=%v",
			ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model, ctrl.settingsProviderTimeoutTxt, ctrl.settingsModelDirty)
	}

	// 切到其他分区期间外部更新为 model-v3，切回模型设置应自动同步
	if err := tester.Click("通用"); err != nil {
		t.Fatalf("切到「通用」失败: %v", err)
	}
	tester.Frame()
	if err := ctrl.store.UpdateAIConfig(core.AIConfig{
		Enabled:    false,
		BaseURL:    "http://127.0.0.1:11434/v1",
		Model:      "model-v3",
		TimeoutSec: 25,
	}); err != nil {
		t.Fatalf("外部更新 AI 配置为 model-v3 失败: %v", err)
	}
	if err := tester.Click("模型设置"); err != nil {
		t.Fatalf("切回「模型设置」失败: %v", err)
	}
	tester.Frame()
	if ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model != "model-v3" || ctrl.settingsProviderTimeoutTxt != "25" || ctrl.settingsModelDirty {
		t.Fatalf("干净态切回模型设置分区应自动同步最新配置: model=%q timeout=%q dirty=%v",
			ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model, ctrl.settingsProviderTimeoutTxt, ctrl.settingsModelDirty)
	}

	// 2. 正在编辑 Key 时（未改动文字）不静默覆盖也不退出编辑态
	if err := tester.Click("修改"); err != nil {
		t.Fatalf("点击「修改」进入 Key 编辑态失败: %v", err)
	}
	tester.Frame()
	if !ctrl.settingsAIEditingKey {
		t.Fatal("点击「修改」后 settingsAIEditingKey 应为 true")
	}
	if err := tester.Click("通用"); err != nil {
		t.Fatalf("切到「通用」失败: %v", err)
	}
	tester.Frame()
	if err := ctrl.store.UpdateAIConfig(core.AIConfig{
		Enabled:    false,
		BaseURL:    "http://127.0.0.1:11434/v1",
		Model:      "model-v4",
		TimeoutSec: 25,
	}); err != nil {
		t.Fatalf("外部更新 AI 配置为 model-v4 失败: %v", err)
	}
	if err := tester.Click("模型设置"); err != nil {
		t.Fatalf("切回「模型设置」失败: %v", err)
	}
	tester.Frame()
	if ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model != "model-v3" || !ctrl.settingsAIEditingKey {
		t.Fatalf("正在编辑 Key 时不应静默覆盖草稿或关闭编辑态: model=%q editingKey=%v",
			ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model, ctrl.settingsAIEditingKey)
	}
	if err := tester.Click("重新加载已保存配置"); err != nil {
		t.Fatalf("点击「重新加载已保存配置」失败: %v", err)
	}
	tester.Frame()
	if ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model != "model-v4" || ctrl.settingsAIEditingKey || ctrl.settingsModelDirty {
		t.Fatalf("重新加载后应同步 model-v4 并退出编辑态: model=%q editingKey=%v dirty=%v",
			ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model, ctrl.settingsAIEditingKey, ctrl.settingsModelDirty)
	}

	// 3. 真实在 Model 输入框键入修改 -> 置脏 -> 外部改配置 -> 保留草稿并展示温和提示 + 重新加载按钮
	tester.Scroll(480, 320, 0, 380)
	tester.Frame()
	modelInput, ok := findInputByPlaceholder(tester, "deepseek-chat / qwen2.5:7b")
	if !ok {
		t.Fatal("未找到标题总结 Model 输入框")
	}
	tester.ClickAt(modelInput.Bounds.X+modelInput.Bounds.W/2, modelInput.Bounds.Y+modelInput.Bounds.H/2)
	tester.Frame()
	tester.Type("-draft")
	tester.Frame()
	if !ctrl.settingsModelDirty || ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model != "model-v4-draft" {
		t.Fatalf("真实修改 Model 输入框应置 settingsModelDirty=true: model=%q dirty=%v",
			ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model, ctrl.settingsModelDirty)
	}

	if err := ctrl.store.UpdateAIConfig(core.AIConfig{
		Enabled:    false,
		BaseURL:    "http://127.0.0.1:11434/v1",
		Model:      "model-v5-external",
		TimeoutSec: 40,
	}); err != nil {
		t.Fatalf("外部更新 AI 配置为 model-v5-external 失败: %v", err)
	}
	if err := tester.Click("外观"); err != nil {
		t.Fatalf("切到外观分区失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click("模型设置"); err != nil {
		t.Fatalf("切回模型设置分区失败: %v", err)
	}
	tester.Frame()
	// 滚回顶部查看外部变更提示条
	tester.Scroll(480, 320, 0, -500)
	tester.Frame()
	if ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model != "model-v4-draft" || !ctrl.settingsModelDirty {
		t.Fatalf("脏草稿绝不能被外部变更静默覆盖: model=%q dirty=%v",
			ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model, ctrl.settingsModelDirty)
	}
	if _, ok := tester.Find("检测到已保存的 AI 配置在外部发生变更，当前保留你的未保存编辑。"); !ok {
		t.Fatal("脏草稿态遇到外部配置变更时，页面顶部应展示温和提示文案")
	}
	if _, ok := tester.Find("重新加载已保存配置"); !ok {
		t.Fatal("脏草稿态遇到外部配置变更时，应提供「重新加载已保存配置」按钮")
	}

	if err := tester.Click("重新加载已保存配置"); err != nil {
		t.Fatalf("点击「重新加载已保存配置」失败: %v", err)
	}
	tester.Frame()
	if ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model != "model-v5-external" || ctrl.settingsProviderTimeoutTxt != "40" || ctrl.settingsModelDirty {
		t.Fatalf("重新加载后应同步最新已保存配置并清脏: model=%q timeout=%q dirty=%v",
			ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model, ctrl.settingsProviderTimeoutTxt, ctrl.settingsModelDirty)
	}
	if _, ok := tester.Find("重新加载已保存配置"); ok {
		t.Fatal("重新加载同步完成后不应继续展示外部变更提示条")
	}

	// 4. 校验剩余字段（BaseURL / Timeout / 启用开关）真实交互均置 settingsModelDirty=true，保存成功后重置为 false
	baseInput, ok := findInputByPlaceholder(tester, "https://api.deepseek.com/v1 或 http://127.0.0.1:11434/v1")
	if !ok {
		t.Fatal("未找到 BaseURL 输入框")
	}
	tester.ClickAt(baseInput.Bounds.X+baseInput.Bounds.W/2, baseInput.Bounds.Y+baseInput.Bounds.H/2)
	tester.Frame()
	tester.Type("/extra")
	tester.Frame()
	if !ctrl.settingsModelDirty {
		t.Fatal("真实修改 BaseURL 输入框后应置 settingsModelDirty=true")
	}
	ctrl.syncSettingsModelDrafts(true)
	tester.Frame()

	timeoutInput, ok := findInputByPlaceholder(tester, "20")
	if !ok {
		t.Fatal("未找到 Timeout 输入框")
	}
	tester.ClickAt(timeoutInput.Bounds.X+timeoutInput.Bounds.W/2, timeoutInput.Bounds.Y+timeoutInput.Bounds.H/2)
	tester.Frame()
	tester.Type("5")
	tester.Frame()
	if !ctrl.settingsModelDirty {
		t.Fatal("真实修改 Timeout 输入框后应置 settingsModelDirty=true")
	}
	ctrl.syncSettingsModelDrafts(true)
	tester.Frame()

	tester.Scroll(480, 320, 0, 360)
	tester.Frame()
	if err := tester.Click("已关闭"); err != nil {
		t.Fatalf("点击标题总结启用开关失败: %v", err)
	}
	tester.Frame()
	if !ctrl.settingsModelDirty || !ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Enabled {
		t.Fatalf("点击启用开关后应置脏并开启: enabled=%v dirty=%v",
			ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Enabled, ctrl.settingsModelDirty)
	}
	tester.Scroll(480, 320, 0, -360)
	tester.Frame()
	if err := tester.Click("保存模型设置"); err != nil {
		t.Fatalf("点击「保存模型设置」失败: %v", err)
	}
	tester.Frame()
	if ctrl.settingsModelDirty {
		t.Fatal("saveSettingsModels 成功后必须重置 settingsModelDirty=false")
	}
}

// TestSettingsAPIKeyEditPasswordModeAccessibilityZeroLeak 验证 B7：
// 在独立设置窗「模型设置」真实点击 API Key 旁「修改」按钮进入编辑态，验证 TextInput 处于 Password 模式，
// 真实通过键盘输入 API Key 后无障碍树 Name/Value 与渲染文本绝不含明文，保存后落盘 0600 且包含真实输入的 Key。
func TestSettingsAPIKeyEditPasswordModeAccessibilityZeroLeak(t *testing.T) {
	const typedSecret = "sk-typed-via-password-input-9081726354"
	const secretFragment = "typed-via-password-input"

	ctrl, _ := newUITestController(t)
	aiConfigPath := filepath.Join(t.TempDir(), "assetry", "ai-config.json")
	ctrl.store.SetAIConfigPath(aiConfigPath)

	ctrl.openSettingsWindow(SettingsSectionModels)
	tester := ui.NewTester(ctrl.renderSettingsWindowView, SettingsWindowWidth, SettingsWindowHeight)
	tester.Frame()

	// 1. 新增一个提供方（不直接赋值 APIKey）
	if err := tester.Click("+ 新增提供方"); err != nil {
		t.Fatalf("点击「+ 新增提供方」失败: %v", err)
	}
	tester.Frame()

	// 2. 真实点击 API Key 旁的「修改」按钮进入 Password 编辑态
	if err := tester.Click("修改"); err != nil {
		t.Fatalf("点击 API Key 旁「修改」按钮失败: %v", err)
	}
	tester.Frame()

	apiKeyInput, ok := findInputByPlaceholder(tester, "sk-...（本地模型可留空）")
	if !ok {
		t.Fatal("点击「修改」后未找到 API Key 对应的 TextInput")
	}
	if !apiKeyInput.Password {
		t.Fatalf("点击「修改」进入的 API Key 输入框必须处于 Password 模式: info=%+v", apiKeyInput)
	}

	// 3. 真实聚焦输入框并键入 API Key（完全走 TextInput 真实路径）
	tester.ClickAt(apiKeyInput.Bounds.X+apiKeyInput.Bounds.W/2, apiKeyInput.Bounds.Y+apiKeyInput.Bounds.H/2)
	tester.Frame()
	tester.Type(typedSecret)
	tester.Frame()

	if !ctrl.settingsModelDirty {
		t.Fatal("通过 API Key 输入框真实键入后应置 settingsModelDirty=true")
	}

	assertZeroLeak := func(stage string) {
		t.Helper()
		for _, node := range tester.AccessAll() {
			if strings.Contains(node.Name, typedSecret) || strings.Contains(node.Value, typedSecret) || strings.Contains(node.Description, typedSecret) ||
				strings.Contains(node.Name, secretFragment) || strings.Contains(node.Value, secretFragment) {
				t.Fatalf("[%s] 无障碍树泄露了明文 API Key: node=%+v", stage, node)
			}
		}
		for _, txt := range tester.Texts() {
			if strings.Contains(txt, typedSecret) || strings.Contains(txt, secretFragment) {
				t.Fatalf("[%s] 渲染文本泄露了明文 API Key: text=%q", stage, txt)
			}
		}
	}

	apiKeyInputAfterType, ok := findInputByPlaceholder(tester, "sk-...（本地模型可留空）")
	if !ok || !apiKeyInputAfterType.Password {
		t.Fatalf("输入后 API Key 输入框仍须保持 Password=true: ok=%v info=%+v", ok, apiKeyInputAfterType)
	}
	assertZeroLeak("Password 输入框键入后")

	// 4. 真实点击「保存模型设置」，校验落盘文件权限为 0600 且包含真实键入的 Key
	if err := tester.Click("保存模型设置"); err != nil {
		t.Fatalf("点击「保存模型设置」失败: %v", err)
	}
	tester.Frame()

	info, err := os.Stat(aiConfigPath)
	if err != nil {
		t.Fatalf("保存后未找到 ai-config.json: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("ai-config.json 文件权限应为 0600: got=%o", perm)
	}
	rawBytes, err := os.ReadFile(aiConfigPath)
	if err != nil {
		t.Fatalf("读取 ai-config.json 失败: %v", err)
	}
	var saved core.AISettings
	if err := json.Unmarshal(rawBytes, &saved); err != nil {
		t.Fatalf("解析 v2 ai-config.json 失败: %v", err)
	}
	if len(saved.Providers) != 1 || saved.Providers[0].APIKey != typedSecret {
		t.Fatalf("落盘 v2 ai-config.json 应包含真实键入的 API Key: got=%+v want=%q", saved.Providers, typedSecret)
	}
	if ctrl.settingsModelDirty {
		t.Fatal("保存成功后应重置 settingsModelDirty=false")
	}

	// 保存后回到掩码展示态：无障碍树绝不泄密且展示掩码
	assertZeroLeak("保存后默认掩码态")
	if _, ok := tester.Find(core.MaskAPIKey(typedSecret)); !ok {
		t.Fatalf("保存后应展示掩码 %q", core.MaskAPIKey(typedSecret))
	}

	// 5. 已有 Key 时再次点「修改」进入 Password 态：同样必须 Password=true 且无障碍零泄密
	if err := tester.Click("修改"); err != nil {
		t.Fatalf("已有 Key 时再次点击「修改」失败: %v", err)
	}
	tester.Frame()
	reeditInput, ok := findInputByPlaceholder(tester, "sk-...（本地模型可留空）")
	if !ok || !reeditInput.Password {
		t.Fatalf("已有 Key 时进入修改态必须保持 Password=true: ok=%v info=%+v", ok, reeditInput)
	}
	assertZeroLeak("已有 Key 再次进入 Password 修改态")
}

func rectsOverlap(a, b ui.Rect) bool {
	const eps float32 = 0.5
	return a.X+eps < b.X+b.W && b.X+eps < a.X+a.W && a.Y+eps < b.Y+b.H && b.Y+eps < a.Y+a.H
}

func assertRectInRange(t *testing.T, label string, r ui.Rect, minX, maxX, minY, maxY float32) {
	t.Helper()
	if r.W <= 0 || r.H <= 0 {
		t.Errorf("%s 出现非法非正宽高: rect=%+v", label, r)
	}
	if r.X < minX-0.5 || r.X+r.W > maxX+0.5 {
		t.Errorf("%s 横向越界 [%.1f, %.1f]: rect=%+v", label, minX, maxX, r)
	}
	if r.Y < minY-0.5 || r.Y+r.H > maxY+0.5 {
		t.Errorf("%s 纵向越界 [%.1f, %.1f]: rect=%+v", label, minY, maxY, r)
	}
}

func assertNoPairOverlap(t *testing.T, groupName string, items []struct {
	name string
	rect ui.Rect
}) {
	t.Helper()
	for i := 0; i < len(items); i++ {
		for j := i + 1; j < len(items); j++ {
			if rectsOverlap(items[i].rect, items[j].rect) {
				t.Errorf("[%s] %q 与 %q 发生重叠: a=%+v b=%+v", groupName, items[i].name, items[j].name, items[i].rect, items[j].rect)
			}
		}
	}
}

// TestMinWindow860x560SettingsAndFeedLayoutBounds 验证 A4（最小窗口布局边界）：
//  1. 860×560 下设置页 3 个分区的关键文字、输入框与按钮均在可见范围内、无负数宽高、无横向越界或按钮重叠；
//  2. 860×560 下帖子流视图（有图 / 视频 / 纯文字三卡 + 选中检查器）无越界或重叠。
func TestMinWindow860x560SettingsAndFeedLayoutBounds(t *testing.T) {
	ctrl, libDir := newUITestController(t)
	ctrl.store.SetAIConfigPath(filepath.Join(t.TempDir(), "assetry", "ai-config.json"))

	// 启动测试桥接服务，保证「浏览器扩展桥接」分区展示真实端口
	ctrl.bridge.pairingPath = filepath.Join(t.TempDir(), "bridge-pairing.json")
	ctrl.bridge.runtimePortPath = filepath.Join(t.TempDir(), "bridge-runtime.json")
	ctrl.bridge.port = -1
	ctrl.startBridgeServer()
	defer ctrl.stopBridgeServer()
	if ctrl.bridge.server == nil {
		t.Fatalf("测试桥接服务启动失败")
	}
	bridgeAddr := ctrl.bridge.server.Addr()

	// 准备三态帖子流样本：有图 2 图帖、视频帖、纯文字引用帖
	samplePNG := writeSolidPNG(t, t.TempDir(), "minwin-feed.png", color.RGBA{R: 198, G: 97, B: 66, A: 255})
	pngBytes, err := os.ReadFile(samplePNG)
	if err != nil {
		t.Fatal(err)
	}
	idx0, idx1 := 0, 1
	syncRes, err := ctrl.store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Tags:   []string{"最小窗测试"},
		Items: []model.ExternalSyncItem{
			{
				ExternalID:   "8601#0",
				TweetID:      "8601",
				Kind:         "image",
				Name:         "X-minimg-8601",
				Text:         "最小窗口有图帖子正文，检验窄屏下作者、角标与右侧缩略图不越界重叠",
				URL:          "https://x.com/minimgauthor/status/8601",
				AuthorName:   "窄屏有图测试作者名很长",
				AuthorHandle: "minimgauthor_longhandle",
				CreatedAt:    "2026-12-01",
				MediaIndex:   &idx0,
				MediaTotal:   2,
				Image: &model.ExternalImageInput{
					URL:      "https://pbs.twimg.com/media/8601-0.png",
					FileName: "8601-0.png",
					Bytes:    pngBytes,
				},
			},
			{
				ExternalID:   "8601#1",
				TweetID:      "8601",
				Kind:         "image",
				Name:         "X-minimg-8601",
				Text:         "最小窗口有图帖子正文，检验窄屏下作者、角标与右侧缩略图不越界重叠",
				URL:          "https://x.com/minimgauthor/status/8601",
				AuthorName:   "窄屏有图测试作者名很长",
				AuthorHandle: "minimgauthor_longhandle",
				CreatedAt:    "2026-12-01",
				MediaIndex:   &idx1,
				MediaTotal:   2,
				Image: &model.ExternalImageInput{
					URL:      "https://pbs.twimg.com/media/8601-1.png",
					FileName: "8601-1.png",
					Bytes:    pngBytes,
				},
			},
			{
				ExternalID:   "8602",
				TweetID:      "8602",
				Kind:         "link",
				Name:         "X-minvid-8602",
				Text:         "最小窗口视频帖正文：验证视频徽标与播放方卡在 860x560 下排版安全",
				URL:          "https://x.com/minvid/status/8602",
				AuthorName:   "视频作者",
				AuthorHandle: "minvid",
				MediaType:    "video",
			},
			{
				ExternalID:   "8603",
				TweetID:      "8603",
				Kind:         "note",
				Name:         "X-mintxt-8603",
				Text:         "最小窗口纯文字帖正文：右侧无缩略图，文字自然铺满中栏不越界",
				URL:          "https://x.com/mintxt/status/8603",
				AuthorName:   "纯文字作者",
				AuthorHandle: "mintxt",
				QuotedTweet: &model.ExternalQuotedTweet{
					AuthorHandle: "quoter",
					Text:         "窄屏下引用预告行应单行省略不压右侧边界",
					URL:          "https://x.com/quoter/status/1",
				},
			},
		},
	})
	if err != nil || syncRes.Inserted != 4 {
		t.Fatalf("同步 860x560 帖子流样本失败: res=%+v err=%v", syncRes, err)
	}

	// --- 一、独立设置窗口在最小尺寸 760×500 下 4 个分区的边界与无重叠验证 ---
	ctrl.openSettingsWindow(SettingsSectionGeneral)
	setTester := ui.NewTester(ctrl.renderSettingsWindowView, SettingsWindowMinW, SettingsWindowMinH)
	setTester.Frame()

	setW := float32(SettingsWindowMinW)
	setH := float32(SettingsWindowMinH)
	settingsContentLeft := float32(196 + 1)

	mustFindInSetContent := func(section, text string) ui.Rect {
		t.Helper()
		r, ok := findRectByTextInXRange(setTester, text, settingsContentLeft, setW)
		if !ok {
			if rAny, okAny := setTester.Find(text); okAny {
				t.Fatalf("[%s] 节点 %q 超出设置内容区 [%.1f, %.1f]: rect=%+v", section, text, settingsContentLeft, setW, rAny)
			}
			t.Fatalf("[%s] 未找到关键节点 %q", section, text)
		}
		assertRectInRange(t, section+":"+text, r, settingsContentLeft, setW, 0, setH)
		return r
	}

	_ = mustFindInSetContent("通用分区", "本地账户档案")
	setTester.Scroll(settingsContentLeft+120, setH/2, 0, 520)
	setTester.Frame()
	_ = mustFindInSetContent("通用分区-桥接", "运行中")
	_ = mustFindInSetContent("通用分区-桥接", bridgeAddr)
	_ = mustFindInSetContent("通用分区-桥接", "断开全部扩展连接")
	setTester.Scroll(settingsContentLeft+120, setH/2, 0, 420)
	setTester.Frame()
	_ = mustFindInSetContent("通用分区-资产库", libDir)
	finderBtnRect := mustFindInSetContent("通用分区-资产库", "在访达中打开")
	switchBtnRect := mustFindInSetContent("通用分区-资产库", "切换或新建库")
	rescanBtnRect := mustFindInSetContent("通用分区-资产库", "重新扫描")
	assertNoPairOverlap(t, "通用分区资产库按钮", []struct {
		name string
		rect ui.Rect
	}{
		{"在访达中打开", finderBtnRect},
		{"切换或新建库", switchBtnRect},
		{"重新扫描", rescanBtnRect},
	})

	// 切到模型设置分区验证按钮不重叠与输入框不越界
	if err := setTester.Click("模型设置"); err != nil {
		t.Fatalf("切到「模型设置」失败: %v", err)
	}
	setTester.Frame()
	if err := setTester.Click("+ 新增提供方"); err != nil {
		t.Fatalf("点击「+ 新增提供方」失败: %v", err)
	}
	setTester.Frame()
	setTester.Scroll(settingsContentLeft+120, setH/2, 0, -500)
	setTester.Frame()
	editKeyRect := mustFindInSetContent("模型分区", "修改")
	showKeyRect := mustFindInSetContent("模型分区", "显示明文")
	if editKeyRect.X+editKeyRect.W > showKeyRect.X {
		t.Errorf("[模型分区] 「修改」与「显示明文」按钮横向重叠: edit=%+v show=%+v", editKeyRect, showKeyRect)
	}
	setTester.Scroll(settingsContentLeft+120, setH/2, 0, 260)
	setTester.Frame()
	fetchRect := mustFindInSetContent("模型分区", "拉取模型")
	testRect := mustFindInSetContent("模型分区", "测试连接")
	if fetchRect.X+fetchRect.W > testRect.X {
		t.Errorf("[模型分区] 「拉取模型」与「测试连接」按钮横向重叠: fetch=%+v test=%+v", fetchRect, testRect)
	}

	// --- 二、帖子流视图（有图 / 视频 / 纯文字三卡 + 选中检查器）在 860×560 下的边界与无重叠验证 ---
	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowMinW, MainWindowMinH)
	winW := float32(MainWindowMinW)
	winH := float32(MainWindowMinH)
	var textOnlyID string
	for _, it := range ctrl.store.Items() {
		if it.ExternalID == "8603" {
			textOnlyID = it.ID
			break
		}
	}
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterCollections}
	ctrl.view.IsInspectorVisible = true
	ctrl.view.SelectedItemID = textOnlyID
	tester.Frame()

	canvasLeft := SidebarWidth + 1
	canvasRight := winW - (InspectorWidth + 10)
	inspLeft := canvasRight
	inspRight := winW - 10

	// 校验帖子流中三张卡片的关键元素均在中栏范围内、无负数宽高，且无横向越界
	feedMarkers := []string{
		"窄屏有图测试作者名很长",
		"@minimgauthor_longhandle",
		"· 2026-12-01",
		"1/2",
		"视频作者",
		"视频",
		"纯文字作者",
		"引用 quoter：窄屏下引用预告行应单行省略不压右侧边界",
	}
	for _, text := range feedMarkers {
		r, ok := findRectByTextInXRange(tester, text, canvasLeft, canvasRight)
		if !ok {
			if rAny, okAny := tester.Find(text); okAny {
				t.Fatalf("[860x560帖子流] 元素 %q 横向越出中栏 [%.1f, %.1f]: rect=%+v", text, canvasLeft, canvasRight, rAny)
			}
			t.Fatalf("[860x560帖子流] 未找到元素 %q", text)
		}
		if r.W <= 0 || r.H <= 0 {
			t.Errorf("[860x560帖子流] 元素 %q 尺寸非法: rect=%+v", text, r)
		}
	}

	// 检查窗口内所有非 Offscreen 节点均无负数宽高且不越过窗口左右边界
	for _, node := range tester.AccessAll() {
		if node.Offscreen {
			continue
		}
		if node.Bounds.W < 0 || node.Bounds.H < 0 {
			t.Errorf("[860x560帖子流] 节点出现负数宽高: node=%+v", node)
		}
		if node.Bounds.X < -0.5 || node.Bounds.X+node.Bounds.W > winW+0.5 {
			t.Errorf("[860x560帖子流] 节点横向越出窗口 [0, %.1f]: node=%+v", winW, node)
		}
	}

	// 检查有图卡顶行徽标、作者名、@handle、发布时间、1/2 角标彼此零重叠且均不越过右侧缩略图边界
	cardInnerRight := canvasRight - 20 - 16
	thumbLeft := cardInnerRight - feedThumbW
	imgAuthorRect, ok := findRectByTextInXRange(tester, "窄屏有图测试作者名很长", canvasLeft, canvasRight)
	if !ok {
		t.Fatal("[860x560帖子流] 未找到有图卡作者名")
	}
	imgHandleRect, ok := findRectByTextInXRange(tester, "@minimgauthor_longhandle", canvasLeft, canvasRight)
	if !ok {
		t.Fatal("[860x560帖子流] 未找到有图卡 @handle")
	}
	imgDateRect, ok := findRectByTextInXRange(tester, "· 2026-12-01", canvasLeft, canvasRight)
	if !ok {
		t.Fatal("[860x560帖子流] 未找到有图卡发布时间")
	}
	imgBadgeRect, ok := findRectByTextInXRange(tester, "1/2", canvasLeft, canvasRight)
	if !ok {
		t.Fatal("[860x560帖子流] 未找到有图卡 1/2 角标")
	}
	for _, chk := range []struct {
		name string
		rect ui.Rect
	}{
		{"作者名", imgAuthorRect},
		{"@handle", imgHandleRect},
		{"发布时间", imgDateRect},
	} {
		if chk.rect.X+chk.rect.W > thumbLeft+1 {
			t.Errorf("[860x560帖子流] 有图卡顶行 %s 溢出压住右侧缩略图: rect=%+v thumbLeft=%.1f", chk.name, chk.rect, thumbLeft)
		}
	}
	assertNoPairOverlap(t, "860x560有图卡顶行", []struct {
		name string
		rect ui.Rect
	}{
		{"作者名", imgAuthorRect},
		{"@handle", imgHandleRect},
		{"发布时间", imgDateRect},
		{"1/2角标", imgBadgeRect},
	})

	// 检查右侧检查器在 860×560 下展示选中帖子内容、关键按钮不越界不重叠
	postSectionRect, ok := findRectByTextInXRange(tester, "帖子内容", inspLeft, inspRight)
	if !ok {
		t.Fatal("[860x560检查器] 未找到「帖子内容」区块")
	}
	assertRectInRange(t, "860x560检查器:帖子内容", postSectionRect, inspLeft, inspRight, 0, winH)

	delRect, ok := findRectByTextInXRange(tester, "删除", inspLeft, inspRight)
	if !ok {
		t.Fatal("[860x560检查器] 未找到「删除」按钮")
	}
	assertRectInRange(t, "860x560检查器:删除按钮", delRect, inspLeft, inspRight, 0, winH)
}

// TestFeedViewGroupDragTransferAndCmdZUndoCycle 验证 A4（帖子流整组拖出数据源 + Cmd+Z 整组删除再撤回闭环）：
//  1. makeTransferDataForGroup 对多图帖子流组卡导出全部本地图片路径，对外部链接导出 SourceURL，对纯文字导出正文；
//  2. 在帖子流视图删除 X 2 图组卡后：组卡消失、收藏夹计数与平台计数更新、空平台子项自动消失；
//  3. 按 Cmd+Z 后：整组 2 图与标签完整恢复，平台子项与组卡重新出现在帖子流中。
func TestFeedViewGroupDragTransferAndCmdZUndoCycle(t *testing.T) {
	ctrl, libDir := newUITestController(t)

	samplePNG := writeSolidPNG(t, libDir, "feed-drag-seed.png", color.RGBA{R: 119, G: 144, B: 121, A: 255})
	pngBytes, err := os.ReadFile(samplePNG)
	if err != nil {
		t.Fatal(err)
	}

	idx0, idx1 := 0, 1
	syncRes, err := ctrl.store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Tags:   []string{"设计系统", "排版"},
		Items: []model.ExternalSyncItem{
			{
				ExternalID:   "9801#0",
				TweetID:      "9801",
				Kind:         "image",
				Name:         "X-drag-9801",
				Text:         "多图帖子流拖出与撤回回归测试正文",
				URL:          "https://x.com/draguser/status/9801",
				AuthorName:   "拖出测试作者",
				AuthorHandle: "draguser",
				MediaIndex:   &idx0,
				MediaTotal:   2,
				Image: &model.ExternalImageInput{
					URL:      "https://pbs.twimg.com/media/9801-0.png",
					FileName: "9801-0.png",
					Bytes:    pngBytes,
				},
			},
			{
				ExternalID:   "9801#1",
				TweetID:      "9801",
				Kind:         "image",
				Name:         "X-drag-9801",
				Text:         "多图帖子流拖出与撤回回归测试正文",
				URL:          "https://x.com/draguser/status/9801",
				AuthorName:   "拖出测试作者",
				AuthorHandle: "draguser",
				MediaIndex:   &idx1,
				MediaTotal:   2,
				Image: &model.ExternalImageInput{
					URL:      "https://pbs.twimg.com/media/9801-1.png",
					FileName: "9801-1.png",
					Bytes:    pngBytes,
				},
			},
			{
				ExternalID:   "9802",
				TweetID:      "9802",
				Kind:         "note",
				Name:         "X-text-9802",
				Text:         "纯文字拖出回退文本",
				Note:         "纯文字拖出回退文本",
				URL:          "https://x.com/textuser/status/9802",
				AuthorName:   "纯文字拖出作者",
				AuthorHandle: "textuser",
			},
		},
	})
	if err != nil || syncRes.Inserted != 3 {
		t.Fatalf("同步 X 拖出测试帖子失败: res=%+v err=%v", syncRes, err)
	}

	zhihuItem, err := ctrl.store.IngestExternalClip(model.ExternalClipInput{
		Kind:      "link",
		URL:       "https://zhuanlan.zhihu.com/p/9803",
		SourceURL: "https://zhuanlan.zhihu.com/p/9803",
		Title:     "知乎链接拖出对照帖",
		Note:      "用于验证多平台计数与链接拖出",
	})
	if err != nil {
		t.Fatalf("导入知乎链接收藏失败: %v", err)
	}

	var imgCoverID, textItemID string
	for _, it := range ctrl.store.Items() {
		switch it.ExternalID {
		case "9801#0":
			imgCoverID = it.ID
		case "9802":
			textItemID = it.ID
		}
	}
	if imgCoverID == "" || textItemID == "" {
		t.Fatalf("未找到测试条目 ID: img=%q text=%q", imgCoverID, textItemID)
	}

	// 1. 验证 makeTransferDataForGroup 整组拖出数据源
	imgGroup, ok := ctrl.store.GroupForItem(imgCoverID)
	if !ok || len(imgGroup.Members) != 2 {
		t.Fatalf("应找到 2 图组卡: ok=%v len=%d", ok, len(imgGroup.Members))
	}
	dragFiles, err := makeTransferDataForGroup(imgGroup).Files()
	if err != nil {
		t.Fatalf("2 图组卡拖出数据源应包含本地文件路径: %v", err)
	}
	if len(dragFiles) != 2 {
		t.Fatalf("2 图组卡整组拖出应返回 2 个文件路径: got=%v", dragFiles)
	}
	for i, p := range dragFiles {
		if p != imgGroup.Members[i].LocalFilePath {
			t.Errorf("拖出文件路径[%d]不匹配: got=%q want=%q", i, p, imgGroup.Members[i].LocalFilePath)
		}
		if _, statErr := os.Stat(p); statErr != nil {
			t.Errorf("拖出文件[%d]不存在: path=%q err=%v", i, p, statErr)
		}
	}

	zhihuGroup, ok := ctrl.store.GroupForItem(zhihuItem.ID)
	if !ok {
		t.Fatal("应找到知乎链接组卡")
	}
	dragURLs, err := makeTransferDataForGroup(zhihuGroup).URLs()
	if err != nil || len(dragURLs) != 1 || dragURLs[0] != "https://zhuanlan.zhihu.com/p/9803" {
		t.Fatalf("外部链接组卡拖出应导出 SourceURL: urls=%v err=%v", dragURLs, err)
	}

	textGroup, ok := ctrl.store.GroupForItem(textItemID)
	if !ok {
		t.Fatal("应找到纯文字组卡")
	}
	dragTextBytes, err := makeTransferDataForGroup(textGroup).Read(transfer.Text)
	if err != nil || !strings.Contains(string(dragTextBytes), "纯文字拖出回退文本") {
		t.Fatalf("纯文字组卡拖出应导出正文文本: text=%q err=%v", string(dragTextBytes), err)
	}

	// 先删掉纯文字 X 帖，让 X 平台只剩 9801 这 1 组 2 图卡，便于精确验证“删除后 X 平台子项消失，Cmd+Z 后 X 平台子项与 2 图组卡+标签一并恢复”
	if outcome := ctrl.store.DeleteItemGroup(textItemID); outcome != core.DeletePerformed {
		t.Fatalf("清理辅助纯文字 X 帖失败: %v", outcome)
	}

	// 2. 在帖子流视图选中 2 图 X 组卡，执行整组删除 -> Cmd+Z 撤回完整闭环
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterCollections}
	ctrl.view.IsInspectorVisible = true
	ctrl.view.SelectedItemID = imgCoverID

	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()

	if got := ctrl.view.CollectionsCount(ctrl.store); got != 2 {
		t.Fatalf("删除前收藏夹组数应为 2: got=%d", got)
	}
	for _, want := range []string{"拖出测试作者", "1/2", "#设计系统", "#排版", "X", "知乎"} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("删除前帖子流或侧栏应展示 %q", want)
		}
	}

	// 点击检查器「删除」执行整组删除
	if err := tester.Click("删除"); err != nil {
		t.Fatalf("点击检查器「删除」失败: %v", err)
	}
	tester.Frame()

	if got := ctrl.view.CollectionsCount(ctrl.store); got != 1 {
		t.Fatalf("整组删除后收藏夹组数应降为 1: got=%d", got)
	}
	platformsAfterDelete := ctrl.view.CollectionPlatformCounts(ctrl.store)
	if len(platformsAfterDelete) != 1 || platformsAfterDelete[0].Platform != model.PlatformZhihu {
		t.Fatalf("删空 X 平台后平台统计应只剩知乎: got=%+v", platformsAfterDelete)
	}
	if _, ok := tester.Find("拖出测试作者"); ok {
		t.Fatal("整组删除后原组卡不应继续出现在帖子流中")
	}
	if _, ok := tester.Find("1/2"); ok {
		t.Fatal("整组删除后 1/2 角标不应继续出现在帖子流中")
	}
	if _, ok := tester.Find("X"); ok {
		t.Fatal("删空 X 平台后侧栏不应再显示「X」平台子项")
	}
	if !ctrl.store.HasUndoableDelete() {
		t.Fatal("整组删除后应存在可撤回记录")
	}

	// 按下 Cmd+Z 触发整组撤回
	tester.Key(ui.Cmd, ui.KeyZ)
	tester.Frame()

	if got := ctrl.view.CollectionsCount(ctrl.store); got != 2 {
		t.Fatalf("Cmd+Z 撤回后收藏夹组数应恢复为 2: got=%d", got)
	}
	restoredGroup, ok := ctrl.store.GroupForItem(imgCoverID)
	if !ok || len(restoredGroup.Members) != 2 {
		t.Fatalf("Cmd+Z 撤回后应恢复完整 2 图组卡: ok=%v len=%d", ok, len(restoredGroup.Members))
	}
	restoredTags := groupTags(restoredGroup)
	if len(restoredTags) != 2 {
		t.Fatalf("Cmd+Z 撤回后组卡标签应完整恢复: got=%v", restoredTags)
	}
	platformsAfterUndo := ctrl.view.CollectionPlatformCounts(ctrl.store)
	if len(platformsAfterUndo) != 2 || platformsAfterUndo[0].Platform != model.PlatformX {
		t.Fatalf("Cmd+Z 撤回后平台统计应恢复 X 与知乎: got=%+v", platformsAfterUndo)
	}
	for _, want := range []string{"拖出测试作者", "1/2", "#设计系统", "#排版", "X"} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("Cmd+Z 撤回后帖子流与侧栏应重新展示 %q", want)
		}
	}
}

// TestEmptyFilterClearsSelectionAndBackfillFailedTotal 覆盖 A1 与 A2：
//  1. A1：筛选/搜索结果为空时，SyncSelectionAfterReload 必须清空 SelectedItemID，右侧检查器展示「未选中内容」（不能保留不可见旧条目或兜底选中全局条目）；
//  2. A2：补生成存在失败条目并结束后，设置页应展示「已完成 <Done+Failed> / 总计 <Total>（失败 <Failed>）」。
func TestEmptyFilterClearsSelectionAndBackfillFailedTotal(t *testing.T) {
	ctrl, _ := newUITestController(t)
	ctrl.store.SetAIConfigPath(filepath.Join(t.TempDir(), "assetry", "ai-config.json"))
	if err := ctrl.store.UpdateAIConfig(core.AIConfig{
		Enabled:    false,
		BaseURL:    "http://127.0.0.1:11434/v1",
		Model:      "test-model",
		TimeoutSec: 5,
	}); err != nil {
		t.Fatalf("写入 AI 测试配置失败: %v", err)
	}

	// 准备一条本地素材和两条收藏夹 X 帖子
	mat := ctrl.store.IngestTextOrURL("仅在素材库可见的本地摘录", false)
	if mat == nil {
		t.Fatal("入库本地素材失败")
	}
	if _, err := ctrl.store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{
			{
				ExternalID:   "9901",
				TweetID:      "9901",
				Kind:         "note",
				Name:         "X-fail-9901",
				Text:         "首条会成功生成的帖子",
				URL:          "https://x.com/u/status/9901",
				AuthorHandle: "u",
			},
			{
				ExternalID:   "9902",
				TweetID:      "9902",
				Kind:         "note",
				Name:         "X-fail-9902",
				Text:         "第二条会触发失败的帖子",
				URL:          "https://x.com/u/status/9902",
				AuthorHandle: "u",
			},
		},
	}); err != nil {
		t.Fatalf("同步 X 测试帖子失败: %v", err)
	}

	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()

	// 在搜索框输入不存在的关键词，使当前「素材库」列表为空
	searchInput, ok := findInputByPlaceholder(tester, "搜索标题、标签或图中文字")
	if !ok {
		t.Fatal("未找到顶部搜索框")
	}
	tester.ClickAt(searchInput.Bounds.X+searchInput.Bounds.W/2, searchInput.Bounds.Y+searchInput.Bounds.H/2)
	tester.Frame()
	tester.Type("绝对不存在的关键词-xyz-999")
	tester.Frame()

	if got := len(ctrl.view.FilteredGroups(ctrl.store)); got != 0 {
		t.Fatalf("空筛选条件应得到 0 个组卡: got=%d", got)
	}
	if ctrl.view.SelectedItemID != "" {
		t.Fatalf("列表为空时 SelectedItemID 必须清空，不能残留旧条目或偷选全局条目: got=%q", ctrl.view.SelectedItemID)
	}
	if _, ok := tester.Find("未选中内容"); !ok {
		t.Fatal("列表为空且清空选中后，右侧检查器应展示「未选中内容」")
	}

	// 切换到「设置 -> AI 标题摘要」，启用 AI 并跑一次 1 成功 + 1 失败的补生成并核对完成文案
	if err := ctrl.store.UpdateAIConfig(core.AIConfig{
		Enabled:    true,
		BaseURL:    "http://127.0.0.1:11434/v1",
		Model:      "test-model",
		TimeoutSec: 5,
	}); err != nil {
		t.Fatalf("启用 AI 测试配置失败: %v", err)
	}
	ctrl.store.SetAIClient(&uiTestAIClient{
		summarizeFn: func(ctx context.Context, cfg core.AIConfig, input core.AISummaryInput) (string, error) {
			if strings.Contains(input.Text, "触发失败") {
				return "", fmt.Errorf("上游测试报错")
			}
			return "成功标题", nil
		},
	})
	mainCh := make(chan func(), 8)
	ctrl.aiSummaryDispatch = func(fn func()) { mainCh <- fn }

	ctrl.openSettingsWindow(SettingsSectionModels)
	setTester := ui.NewTester(ctrl.renderSettingsWindowView, SettingsWindowWidth, SettingsWindowHeight)
	setTester.Frame()
	setTester.Scroll(480, 320, 0, 560)
	setTester.Frame()
	if err := setTester.Click("为已有帖子补生成摘要"); err != nil {
		t.Fatalf("点击「为已有帖子补生成摘要」失败: %v", err)
	}
	setTester.Frame()

	for i := 0; i < 2; i++ {
		select {
		case fn := <-mainCh:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatalf("等待第 %d 次补生成回调超时", i+1)
		}
	}
	setTester.Frame()

	prog := ctrl.store.AISummaryProgress()
	if prog.Running || prog.Total != 2 || prog.Done != 1 || prog.Failed != 1 {
		t.Fatalf("补生成结束后统计应为 Done=1, Failed=1, Total=2: %+v", prog)
	}
	wantSummary := "已完成 2 / 总计 2（失败 1）"
	if _, ok := setTester.Find(wantSummary); !ok {
		t.Fatalf("补生成结束后设置窗应展示 %q", wantSummary)
	}
}
