package core

import (
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// SampleItems 生成 10 条覆盖不同宽高比、类型、OCR 文案与未打标状态的原型灵感素材。
func SampleItems(ref time.Time) []model.AssetItem {
	if ref.IsZero() {
		ref = time.Now()
	}
	return []model.AssetItem{
		{
			ID:          "A1000001-0001",
			Title:       "macOS 刘海悬停动效尺寸测量",
			Kind:        model.AssetKindImage,
			Note:        "顶部耳翼外扩 6pt，底部 26pt 圆角，悬停 200ms 展开避免鼠标路过误触发。",
			Tags:        []string{"交互细节", "macOS", "刘海"},
			SourceURL:   "https://developer.apple.com/design/human-interface-guidelines/",
			OCR:         model.OCRStatus{Kind: model.OCRStatusReady, Text: "680 × 252 pt · 顶部耳翼 692 pt · 悬停延时 200 ms · 药丸 60×5 pt"},
			AspectRatio: 1.48,
			SizeBytes:   428 * 1024,
			PixelWidth:  1360,
			PixelHeight: 918,
			Ext:         ".png",
			CreatedAt:   ref.Add(-2 * time.Minute),
			UpdatedAt:   ref.Add(-2 * time.Minute),
		},
		{
			ID:          "A1000001-0002",
			Title:       "高可用任务队列架构白板图",
			Kind:        model.AssetKindImage,
			Note:        "分布式锁与幂等重试状态机参考图，下次写后端设计方案直接拖进文档。",
			Tags:        []string{"架构图", "后端"},
			OCR:         model.OCRStatus{Kind: model.OCRStatusReady, Text: "分布式锁 / 幂等重试 / 死信队列 / Worker 心跳续约 15s / SQLite WAL"},
			AspectRatio: 0.78,
			SizeBytes:   612 * 1024,
			PixelWidth:  1080,
			PixelHeight: 1384,
			Ext:         ".png",
			CreatedAt:   ref.Add(-15 * time.Minute),
			UpdatedAt:   ref.Add(-15 * time.Minute),
		},
		{
			ID:          "A1000001-0003",
			Title:       "论文消融实验对比图（F1=92.4%）",
			Kind:        model.AssetKindImage,
			Note:        "组会汇报可借鉴这种浅底细线柱状配色，图例直接贴在柱顶不绕眼。",
			Tags:        []string{"科研", "图表"},
			SourceURL:   "https://arxiv.org/abs/2501.00001",
			OCR:         model.OCRStatus{Kind: model.OCRStatusReady, Text: "Ablation Study F1=92.4% (+3.8%) · Baseline 88.6% · Latency 14.2ms"},
			AspectRatio: 1.32,
			SizeBytes:   319 * 1024,
			PixelWidth:  1584,
			PixelHeight: 1200,
			Ext:         ".png",
			CreatedAt:   ref.Add(-43 * time.Minute),
			UpdatedAt:   ref.Add(-43 * time.Minute),
		},
		{
			ID:          "A1000001-0004",
			Title:       "晨光木桌极简静物摄影",
			Kind:        model.AssetKindImage,
			Note:        "干净的自然侧逆光与大面积留白，适合做演示封面底图。",
			Tags:        nil,
			OCR:         model.OCRStatus{Kind: model.OCRStatusNoText},
			AspectRatio: 0.72,
			SizeBytes:   1433600,
			PixelWidth:  1200,
			PixelHeight: 1666,
			Ext:         ".jpg",
			CreatedAt:   ref.Add(-70 * time.Minute),
			UpdatedAt:   ref.Add(-70 * time.Minute),
		},
		{
			ID:            "A1000001-0005",
			Title:         "Prompt：学术综述精炼提纯模板",
			Kind:          model.AssetKindText,
			Note:          "请把下面三段实验观察整理为对比结构：先给结论一句，再用「方法假设 / 核心改动 / 误差来源 / 可复现边界」四栏对齐，禁用空泛形容词，所有数值保留原文小数位。",
			Tags:          []string{"Prompt", "科研"},
			OCR:           model.OCRStatus{Kind: model.OCRStatusNotApplicable},
			AspectRatio:   1.15,
			BodyRuneCount: 118,
			BodyBytes:     1200,
			Ext:           ".txt",
			CreatedAt:     ref.Add(-2 * time.Hour),
			UpdatedAt:     ref.Add(-2 * time.Hour),
		},
		{
			ID:          "A1000001-0006",
			Title:       "Swiss Editorial 海报排版栅格",
			Kind:        model.AssetKindImage,
			Note:        "主标题粗黑无衬线配左下角极细等宽参数块，留白占比接近 45%。",
			Tags:        []string{"排版", "设计灵感"},
			SourceURL:   "https://typographicposters.com",
			OCR:         model.OCRStatus{Kind: model.OCRStatusReady, Text: "GRID 12 COL · MARGIN 24PT · NEUE HAAS GROTESK · ISSUE 09"},
			AspectRatio: 0.74,
			SizeBytes:   540 * 1024,
			PixelWidth:  1000,
			PixelHeight: 1350,
			Ext:         ".png",
			CreatedAt:   ref.Add(-4 * time.Hour),
			UpdatedAt:   ref.Add(-4 * time.Hour),
		},
		{
			ID:          "A1000001-0007",
			Title:       "SQLite FTS5 中文二元组分词笔记",
			Kind:        model.AssetKindImage,
			Note:        "截图里包含关键 SQL 建表与 unicode61 bigram 切分要点。",
			Tags:        []string{"后端", "SQLite"},
			OCR:         model.OCRStatus{Kind: model.OCRStatusProcessing},
			AspectRatio: 1.54,
			SizeBytes:   276 * 1024,
			PixelWidth:  1848,
			PixelHeight: 1200,
			Ext:         ".png",
			CreatedAt:   ref.Add(-6 * time.Hour),
			UpdatedAt:   ref.Add(-6 * time.Hour),
		},
		{
			ID:          "A1000001-0008",
			Title:       "Apple Vision VNRecognizeTextRequest 官方文档",
			Kind:        model.AssetKindLink,
			Note:        "macOS 15 本地 OCR 可由小型 Swift Helper 调 accurate 模式并指定 zh-Hans 与 en-US 自动混排识别。",
			Tags:        []string{"macOS", "文档"},
			SourceURL:   "https://developer.apple.com/documentation/vision/vnrecognizetextrequest",
			OCR:         model.OCRStatus{Kind: model.OCRStatusNotApplicable},
			AspectRatio: 1.42,
			CreatedAt:   ref.Add(-10 * time.Hour),
			UpdatedAt:   ref.Add(-10 * time.Hour),
		},
		{
			ID:            "A1000001-0009",
			Title:         "Prompt：产品界面去冗余检查清单",
			Kind:          model.AssetKindText,
			Note:          "审查这个桌面窗口：1. 找出首屏超过 3 层嵌套边框的地方；2. 标记不常用却常驻占宽度的按钮；3. 把纯装饰图标替换为直接可点击的状态提示。",
			Tags:          nil,
			OCR:           model.OCRStatus{Kind: model.OCRStatusNotApplicable},
			AspectRatio:   1.22,
			BodyRuneCount: 92,
			BodyBytes:     940,
			Ext:           ".txt",
			CreatedAt:     ref.Add(-15 * time.Hour),
			UpdatedAt:     ref.Add(-15 * time.Hour),
		},
		{
			ID:          "A1000001-0010",
			Title:       "Local-First Software 离线优先设计原则",
			Kind:        model.AssetKindLink,
			Note:        "单文件夹自包含与本地真相源（JSON Sidecar + 可再生索引）的设计背书来源。",
			Tags:        []string{"架构图", "文档"},
			SourceURL:   "https://www.inkandswitch.com/local-first/",
			OCR:         model.OCRStatus{Kind: model.OCRStatusNotApplicable},
			AspectRatio: 1.38,
			CreatedAt:   ref.Add(-24 * time.Hour),
			UpdatedAt:   ref.Add(-24 * time.Hour),
		},
	}
}

// recordNotifier 记录 core 发出的全部通知，并按界面语义维护当前提示文案，供测试逐字断言。
type recordNotifier struct {
	mu         sync.Mutex
	notices    []model.Notice
	mainBanner string
	undoToast  string
	notchHint  string
}

// newRecordNotifier 创建记录型通知接收者。
func newRecordNotifier() *recordNotifier { return &recordNotifier{} }

// Notice 记录通知并更新模拟的界面提示状态。
func (r *recordNotifier) Notice(n model.Notice) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notices = append(r.notices, n)
	switch n.Channel {
	case model.NoticeChannelMain:
		switch n.Kind {
		case model.NoticeInfo, model.NoticeInfoClearingUndo, model.NoticeError, model.NoticeErrorClearingUndo,
			model.NoticeDeleteSucceeded, model.NoticeUndoFailed, model.NoticeUndoDone:
			r.mainBanner = n.Text
		case model.NoticeInfoIfEmpty:
			if r.mainBanner == "" {
				r.mainBanner = n.Text
			}
		case model.NoticeClear:
			r.mainBanner = ""
		}
		switch n.Kind {
		case model.NoticeInfoClearingUndo, model.NoticeErrorClearingUndo, model.NoticeUndoDone, model.NoticeClearUndoBinding:
			r.undoToast = ""
		case model.NoticeDeleteSucceeded, model.NoticeUndoFailed:
			r.undoToast = n.Text
		}
	case model.NoticeChannelNotch:
		switch n.Kind {
		case model.NoticeClear:
			r.notchHint = ""
		case model.NoticeInfoIfEmpty:
			if r.notchHint == "" {
				r.notchHint = n.Text
			}
		default:
			r.notchHint = n.Text
		}
	}
}

// banner 返回当前主窗提示条文案（空串表示没有提示）。
func (r *recordNotifier) banner() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.mainBanner
}

// setBanner 模拟界面用一条普通提示覆盖主窗提示条。
func (r *recordNotifier) setBanner(text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mainBanner = text
}

// notchHintText 返回当前顶部面板提示文案。
func (r *recordNotifier) notchHintText() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.notchHint
}

// all 返回到目前为止收到的全部通知副本。
func (r *recordNotifier) all() []model.Notice {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]model.Notice(nil), r.notices...)
}

// reset 清空记录与模拟提示状态。
func (r *recordNotifier) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notices = nil
	r.mainBanner = ""
	r.undoToast = ""
	r.notchHint = ""
}

// recorderOf 取回测试库注入的记录型通知接收者。
func recorderOf(t testing.TB, store *LibraryStore) *recordNotifier {
	t.Helper()
	rec, ok := store.notifier.(*recordNotifier)
	if !ok {
		t.Fatalf("测试库未注入记录型通知接收者: %T", store.notifier)
	}
	return rec
}

// banner 返回测试库当前主窗提示条文案。
func banner(t testing.TB, store *LibraryStore) string {
	t.Helper()
	return recorderOf(t, store).banner()
}

// notchHint 返回测试库当前顶部面板提示文案。
func notchHint(t testing.TB, store *LibraryStore) string {
	t.Helper()
	return recorderOf(t, store).notchHintText()
}

// setBanner 模拟界面用一条普通提示覆盖主窗提示条。
func setBanner(t testing.TB, store *LibraryStore, text string) {
	t.Helper()
	recorderOf(t, store).setBanner(text)
}

// undoToastText 返回界面侧记录的「删除成功提示」绑定文案；未绑定为空串。
func undoToastText(store *LibraryStore) string {
	rec, ok := store.notifier.(*recordNotifier)
	if !ok {
		return ""
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return rec.undoToast
}

// canUndoFromBanner 复刻界面的撤回按钮显示条件：
// 有可撤回删除、未处于 in_place 待确认、提示条非空且正是删除/撤回流程写入的文案。
func canUndoFromBanner(t testing.TB, store *LibraryStore) bool {
	t.Helper()
	return store.HasUndoableDelete() &&
		store.PendingInPlaceDelete == nil &&
		banner(t, store) != "" &&
		banner(t, store) == undoToastText(store)
}

// resetNotices 清空通知记录与模拟提示状态。
func resetNotices(t testing.TB, store *LibraryStore) {
	t.Helper()
	recorderOf(t, store).reset()
}

// noticesOf 返回测试库收到的全部通知。
func noticesOf(t testing.TB, store *LibraryStore) []model.Notice {
	t.Helper()
	return recorderOf(t, store).all()
}

// testQuery 保存单个测试用例的显式查询参数（搜索词、筛选与未打标开关）。
type testQuery struct {
	text          string
	filter        model.SidebarFilter
	untagged      bool
	notchText     string
	notchUntagged bool
}

// newTestQuery 返回默认「全部」筛选的查询参数。
func newTestQuery() *testQuery {
	return &testQuery{filter: model.SidebarFilter{Kind: model.FilterAll}}
}

// items 用当前参数查询主窗条目。
func (q *testQuery) items(store *LibraryStore) []model.AssetItem {
	return store.FilterItems(model.ItemQuery{Text: q.text, Filter: q.filter, UntaggedOnly: q.untagged})
}

// notchItems 用当前刘海参数查询条目。
func (q *testQuery) notchItems(store *LibraryStore) []model.AssetItem {
	return store.FilterItems(model.ItemQuery{
		Text:         q.notchText,
		Filter:       model.SidebarFilter{Kind: model.FilterAll},
		UntaggedOnly: q.notchUntagged,
	})
}

// newTestLibraryStore 在 t.TempDir() 上创建真实 SQLite 库并返回绑定好的 store（测试结束自动 Close）。
// 删除走注入的临时废纸篓实现，普通单测绝不触碰用户真实系统废纸篓；通知接收者为记录型。
func newTestLibraryStore(t testing.TB) *LibraryStore {
	t.Helper()
	root := t.TempDir()
	store := NewLibraryStore()
	store.SetClock(func() time.Time { return time.Now() })
	store.SetTrashService(newTempTrashService(t))
	store.SetNotifier(newRecordNotifier())
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载测试库失败: %s", store.OnboardingErrorMessage)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

// tempTrashService 是测试用的废纸篓替身：把文件移入临时目录并如实返回目标路径，
// 边界处替换系统废纸篓，保证普通单测不往用户真实废纸篓写任何东西。
type tempTrashService struct {
	root string
	// afterPutBack 在文件成功移出废纸篓后调用；单测用来模拟「文件离开废纸篓期间同名位置被占用」。
	afterPutBack func()
	// failNextPutBack 为 true 时下一次 PutBack 返回错误（用后即清）。
	failNextPutBack bool
	// failMoveCount 大于 0 时，接下来指定次数的 MoveToTrash 直接返回错误（不移动文件）。
	failMoveCount int
}

// newTempTrashService 在 t.TempDir() 下创建一次性废纸篓目录。
func newTempTrashService(t testing.TB) *tempTrashService {
	t.Helper()
	return &tempTrashService{root: t.TempDir()}
}

// MoveToTrash 把文件移入临时废纸篓目录，同名冲突时按「名 (2).ext」规则避让。
func (s *tempTrashService) MoveToTrash(path string) (string, error) {
	if s.failMoveCount > 0 {
		s.failMoveCount--
		return "", fmt.Errorf("模拟：废纸篓移动失败")
	}
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return "", err
	}
	dst, err := libfs.ResolveAvailablePath(s.root, filepath.Base(path))
	if err != nil {
		return "", err
	}
	if err := os.Rename(path, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// PutBack 把临时废纸篓里的文件放回目标路径；目标已存在时返回 errPathExists 而不是覆盖。
func (s *tempTrashService) PutBack(trashPath, dst string) error {
	if s.failNextPutBack {
		s.failNextPutBack = false
		return fmt.Errorf("模拟：废纸篓放回失败")
	}
	if err := libfs.PlaceFileNoReplace(trashPath, dst); err != nil {
		return err
	}
	if s.afterPutBack != nil {
		s.afterPutBack()
	}
	return nil
}

// writeSampleItemsIntoLibrary 把示例夹具真实写入测试库（生产二进制零示例数据，夹具只在 _test.go 存在）。
func writeSampleItemsIntoLibrary(t testing.TB, store *LibraryStore, ref time.Time) []model.AssetItem {
	t.Helper()
	for _, sample := range SampleItems(ref) {
		var rec ingest.ItemRecord
		rec.Item = sample
		rec.Item.Tags = sample.Tags
		rec.Name = sample.Title
		rec.Body = sample.Note
		rec.RelPath = ""
		switch sample.Kind {
		case model.AssetKindLink:
			rec.URL = sample.SourceURL
		case model.AssetKindText, model.AssetKindNote:
			rec.URL = ""
		}
		rec.OCRText = sample.OCR.Text
		saved, err := store.insertItemRecord(rec)
		if err != nil {
			t.Fatalf("写入示例条目失败: %v", err)
		}
		if sample.OCR.Kind != model.OCRStatusReady && sample.OCR.Kind != model.OCRStatusPending {
			if err := store.SetItemOCR(saved.ID, sample.OCR); err != nil {
				t.Fatalf("写入示例 OCR 状态失败: %v", err)
			}
		}
	}
	return store.Items()
}
