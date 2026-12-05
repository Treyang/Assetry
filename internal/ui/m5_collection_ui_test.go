package appui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo/ui"
)

func TestM5CollectionNoteSaveToAssetNotchTargetAndExports(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}

	// 建一个目标可写资产文件夹
	assetDir := filepath.Join(t.TempDir(), "my-assets")
	if err := os.MkdirAll(assetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	assetMount, err := ctrl.store.AddMount(assetDir, core.AddMountOptions{
		DisplayName: "我的资产",
		DefaultTier: model.MountDefaultTierAsset,
		Template:    model.MountTemplateDocs,
		Capability:  model.MountCapabilityReadWrite,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 收藏夹「＋ 记一条」：落 space='collection'，绝不污染资产页
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterCollections}
	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()
	if err := tester.Click("＋ 记一条"); err != nil {
		t.Fatalf("点击收藏夹「＋ 记一条」失败: %v", err)
	}
	ctrl.collNoteTitleDraft = "灵感摘录"
	ctrl.collNoteBodyDraft = "关于双层解耦的深度思考正文"
	ctrl.collNoteURLDraft = "https://example.com/idea"
	ctrl.collNoteTagsDraft = "架构, 思考"
	ctrl.confirmCreateCollectionNote()
	if ctrl.isCollNoteModalOpen {
		t.Fatalf("存入收藏夹失败: %s", ctrl.collNoteErrText)
	}
	if ctrl.view.AssetsCount(ctrl.store) != 0 || ctrl.view.CollectionsCount(ctrl.store) != 1 {
		t.Fatalf("收藏夹快记不应污染资产页: assets=%d coll=%d",
			ctrl.view.AssetsCount(ctrl.store), ctrl.view.CollectionsCount(ctrl.store))
	}

	// 2. 检查器点击「转存为资产」→ 选目标文件夹确认 → 落真实 .md 文件并写 saved_from 血缘，原收藏标「已转存」
	tester.Frame()
	if err := tester.Click("转存为资产"); err != nil {
		t.Fatalf("点击检查器「转存为资产」失败: %v", err)
	}
	tester.Frame()
	ctrl.saveToAssetMountUID = assetMount.UID
	if err := tester.Click("确认转存"); err != nil {
		t.Fatalf("点击「确认转存」失败: %v", err)
	}
	tester.Frame()

	if ctrl.view.AssetsCount(ctrl.store) != 1 {
		t.Fatalf("转存后资产页应新增 1 条正式资产: got=%d", ctrl.view.AssetsCount(ctrl.store))
	}
	if _, ok := tester.Find("已转存"); !ok {
		t.Fatal("转存后收藏夹卡片应展示「已转存」标识")
	}

	// 验证磁盘真实落盘 .md 文件与双向血缘
	var collItem, savedAsset model.AssetItem
	for _, it := range ctrl.store.Items() {
		if it.Space == model.ItemSpaceCollection {
			collItem = it
		} else if it.MountUID == assetMount.UID {
			savedAsset = it
		}
	}
	if collItem.UID == "" || savedAsset.UID == "" {
		t.Fatalf("未找到收藏原条目或转存资产: coll=%+v asset=%+v", collItem, savedAsset)
	}
	if abs := ctrl.store.ItemAbsPath(savedAsset); abs == "" {
		t.Fatal("转存资产应有真实本地文件路径")
	} else if data, rErr := os.ReadFile(abs); rErr != nil || !strings.Contains(string(data), "关于双层解耦的深度思考正文") {
		t.Fatalf("转存资产文件内容不符: err=%v content=%q", rErr, string(data))
	}
	srcs, _, err := ctrl.store.RelationsForUID(savedAsset.UID)
	if err != nil || len(srcs) != 1 || srcs[0].ToUID != collItem.UID || srcs[0].Kind != model.RelationSavedFrom {
		t.Fatalf("转存后未正确记录 saved_from 双向血缘: srcs=%+v err=%v", srcs, err)
	}

	// 3. 刘海默认拖入落点切换到自定义可写文件夹，通过设置页渲染与 beginFileIngest 路由验证
	ctrl.prefs.Notch.DefaultDropMountUID = assetMount.UID
	notchTester := ui.NewTester(ctrl.renderSettingsWindowView, SettingsWindowWidth, SettingsWindowHeight)
	ctrl.view.SettingsSection = SettingsSectionNotch
	notchTester.Frame()
	if _, ok := notchTester.Find("拖入文件默认落点"); !ok {
		t.Fatal("快捷栏设置页应展示「拖入文件默认落点」选择卡")
	}
	dropSrc := filepath.Join(t.TempDir(), "notch-drop.txt")
	_ = os.WriteFile(dropSrc, []byte("来自刘海拖入"), 0o644)
	_, jobs, err := ctrl.beginFileIngest([]string{dropSrc}, true)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("刘海异步收容取票失败: err=%v len=%d", err, len(jobs))
	}
	if jobs[0].Ticket.MountUID != assetMount.UID {
		t.Fatalf("刘海拖入落点应切换到用户配置的自定义文件夹: got=%q want=%q", jobs[0].Ticket.MountUID, assetMount.UID)
	}

	// 4. 导出收藏夹 Markdown 与元数据 JSON
	outDir := t.TempDir()
	mdPath := filepath.Join(outDir, "collections.md")
	jsonPath := filepath.Join(outDir, "metadata.json")
	mdRes, err := ctrl.store.ExportCollectionsMarkdown(mdPath)
	if err != nil || mdRes.GroupCount != 1 {
		t.Fatalf("导出收藏夹 Markdown 失败: res=%+v err=%v", mdRes, err)
	}
	jsonRes, err := ctrl.store.ExportLibraryMetadataJSON(jsonPath)
	if err != nil || jsonRes.RelationCount < 1 {
		t.Fatalf("导出元数据 JSON 失败: res=%+v err=%v", jsonRes, err)
	}
}
