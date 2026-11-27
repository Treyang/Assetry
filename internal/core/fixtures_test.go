package core

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// SampleItems 生成 10 条覆盖不同宽高比、类型、OCR 文案与未打标状态的原型灵感素材。
func SampleItems(ref time.Time) []AssetItem {
	if ref.IsZero() {
		ref = time.Now()
	}
	return []AssetItem{
		{
			ID:              "A1000001-0001",
			Title:           "macOS 刘海悬停动效尺寸测量",
			Kind:            AssetKindImage,
			Note:            "顶部耳翼外扩 6pt，底部 26pt 圆角，悬停 200ms 展开避免鼠标路过误触发。",
			Tags:            []string{"交互细节", "macOS", "刘海"},
			SourceURL:       "https://developer.apple.com/design/human-interface-guidelines/",
			OCR:             OCRStatus{Kind: OCRStatusReady, Text: "680 × 252 pt · 顶部耳翼 692 pt · 悬停延时 200 ms · 药丸 60×5 pt"},
			AspectRatio:     1.48,
			DimensionsText:  "1360 × 918",
			FileSizeText:    "428 KB",
			MockVisualStyle: StyleDarkNotchMock,
			AccentHex:       "#2BB3A3",
			CreatedAt:       ref.Add(-2 * time.Minute),
			UpdatedAt:       ref.Add(-2 * time.Minute),
		},
		{
			ID:              "A1000001-0002",
			Title:           "高可用任务队列架构白板图",
			Kind:            AssetKindImage,
			Note:            "分布式锁与幂等重试状态机参考图，下次写后端设计方案直接拖进文档。",
			Tags:            []string{"架构图", "后端"},
			OCR:             OCRStatus{Kind: OCRStatusReady, Text: "分布式锁 / 幂等重试 / 死信队列 / Worker 心跳续约 15s / SQLite WAL"},
			AspectRatio:     0.78,
			DimensionsText:  "1080 × 1384",
			FileSizeText:    "612 KB",
			MockVisualStyle: StyleArchitectureDiagram,
			AccentHex:       "#0D9384",
			CreatedAt:       ref.Add(-15 * time.Minute),
			UpdatedAt:       ref.Add(-15 * time.Minute),
		},
		{
			ID:              "A1000001-0003",
			Title:           "论文消融实验对比图（F1=92.4%）",
			Kind:            AssetKindImage,
			Note:            "组会汇报可借鉴这种浅底细线柱状配色，图例直接贴在柱顶不绕眼。",
			Tags:            []string{"科研", "图表"},
			SourceURL:       "https://arxiv.org/abs/2501.00001",
			OCR:             OCRStatus{Kind: OCRStatusReady, Text: "Ablation Study F1=92.4% (+3.8%) · Baseline 88.6% · Latency 14.2ms"},
			AspectRatio:     1.32,
			DimensionsText:  "1584 × 1200",
			FileSizeText:    "319 KB",
			MockVisualStyle: StyleDataChart,
			AccentHex:       "#2563EB",
			CreatedAt:       ref.Add(-43 * time.Minute),
			UpdatedAt:       ref.Add(-43 * time.Minute),
		},
		{
			ID:              "A1000001-0004",
			Title:           "晨光木桌极简静物摄影",
			Kind:            AssetKindImage,
			Note:            "干净的自然侧逆光与大面积留白，适合做演示封面底图。",
			Tags:            nil,
			OCR:             OCRStatus{Kind: OCRStatusNoText},
			AspectRatio:     0.72,
			DimensionsText:  "1200 × 1666",
			FileSizeText:    "1.4 MB",
			MockVisualStyle: StyleWarmPhotography,
			AccentHex:       "#B45309",
			CreatedAt:       ref.Add(-70 * time.Minute),
			UpdatedAt:       ref.Add(-70 * time.Minute),
		},
		{
			ID:              "A1000001-0005",
			Title:           "Prompt：学术综述精炼提纯模板",
			Kind:            AssetKindText,
			Note:            "请把下面三段实验观察整理为对比结构：先给结论一句，再用「方法假设 / 核心改动 / 误差来源 / 可复现边界」四栏对齐，禁用空泛形容词，所有数值保留原文小数位。",
			Tags:            []string{"Prompt", "科研"},
			OCR:             OCRStatus{Kind: OCRStatusNotApplicable},
			AspectRatio:     1.15,
			DimensionsText:  "118 字",
			FileSizeText:    "1 KB",
			MockVisualStyle: StyleTypographicQuote,
			AccentHex:       "#0D9384",
			CreatedAt:       ref.Add(-2 * time.Hour),
			UpdatedAt:       ref.Add(-2 * time.Hour),
		},
		{
			ID:              "A1000001-0006",
			Title:           "Swiss Editorial 海报排版栅格",
			Kind:            AssetKindImage,
			Note:            "主标题粗黑无衬线配左下角极细等宽参数块，留白占比接近 45%。",
			Tags:            []string{"排版", "设计灵感"},
			SourceURL:       "https://typographicposters.com",
			OCR:             OCRStatus{Kind: OCRStatusReady, Text: "GRID 12 COL · MARGIN 24PT · NEUE HAAS GROTESK · ISSUE 09"},
			AspectRatio:     0.74,
			DimensionsText:  "1000 × 1350",
			FileSizeText:    "540 KB",
			MockVisualStyle: StyleEditorialPoster,
			AccentHex:       "#DC2626",
			CreatedAt:       ref.Add(-4 * time.Hour),
			UpdatedAt:       ref.Add(-4 * time.Hour),
		},
		{
			ID:              "A1000001-0007",
			Title:           "SQLite FTS5 中文二元组分词笔记",
			Kind:            AssetKindImage,
			Note:            "截图里包含关键 SQL 建表与 unicode61 bigram 切分要点。",
			Tags:            []string{"后端", "SQLite"},
			OCR:             OCRStatus{Kind: OCRStatusProcessing},
			AspectRatio:     1.54,
			DimensionsText:  "1848 × 1200",
			FileSizeText:    "276 KB",
			MockVisualStyle: StyleCodeSnippetShot,
			AccentHex:       "#059669",
			CreatedAt:       ref.Add(-6 * time.Hour),
			UpdatedAt:       ref.Add(-6 * time.Hour),
		},
		{
			ID:              "A1000001-0008",
			Title:           "Apple Vision VNRecognizeTextRequest 官方文档",
			Kind:            AssetKindLink,
			Note:            "macOS 15 本地 OCR 可由小型 Swift Helper 调 accurate 模式并指定 zh-Hans 与 en-US 自动混排识别。",
			Tags:            []string{"macOS", "文档"},
			SourceURL:       "https://developer.apple.com/documentation/vision/vnrecognizetextrequest",
			OCR:             OCRStatus{Kind: OCRStatusNotApplicable},
			AspectRatio:     1.42,
			DimensionsText:  "网页书签",
			FileSizeText:    "—",
			MockVisualStyle: StyleUIWireframe,
			AccentHex:       "#0284C7",
			CreatedAt:       ref.Add(-10 * time.Hour),
			UpdatedAt:       ref.Add(-10 * time.Hour),
		},
		{
			ID:              "A1000001-0009",
			Title:           "Prompt：产品界面去冗余检查清单",
			Kind:            AssetKindText,
			Note:            "审查这个桌面窗口：1. 找出首屏超过 3 层嵌套边框的地方；2. 标记不常用却常驻占宽度的按钮；3. 把纯装饰图标替换为直接可点击的状态提示。",
			Tags:            nil,
			OCR:             OCRStatus{Kind: OCRStatusNotApplicable},
			AspectRatio:     1.22,
			DimensionsText:  "92 字",
			FileSizeText:    "1 KB",
			MockVisualStyle: StyleTypographicQuote,
			AccentHex:       "#4F46E5",
			CreatedAt:       ref.Add(-15 * time.Hour),
			UpdatedAt:       ref.Add(-15 * time.Hour),
		},
		{
			ID:              "A1000001-0010",
			Title:           "Local-First Software 离线优先设计原则",
			Kind:            AssetKindLink,
			Note:            "单文件夹自包含与本地真相源（JSON Sidecar + 可再生索引）的设计背书来源。",
			Tags:            []string{"架构图", "文档"},
			SourceURL:       "https://www.inkandswitch.com/local-first/",
			OCR:             OCRStatus{Kind: OCRStatusNotApplicable},
			AspectRatio:     1.38,
			DimensionsText:  "网页书签",
			FileSizeText:    "—",
			MockVisualStyle: StyleUIWireframe,
			AccentHex:       "#7C3AED",
			CreatedAt:       ref.Add(-24 * time.Hour),
			UpdatedAt:       ref.Add(-24 * time.Hour),
		},
	}
}

// newTestLibraryStore 在 t.TempDir() 上创建真实 SQLite 库并返回绑定好的 store（测试结束自动 Close）。
// 删除走注入的临时废纸篓实现，普通单测绝不触碰用户真实系统废纸篓。
func newTestLibraryStore(t testing.TB) *LibraryStore {
	t.Helper()
	root := t.TempDir()
	store := NewLibraryStore()
	store.SetClock(func() time.Time { return time.Now() })
	store.SetTrashService(newTempTrashService(t))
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
	dst, err := resolveAvailablePath(s.root, filepath.Base(path))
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
	if err := placeFileNoReplace(trashPath, dst); err != nil {
		return err
	}
	if s.afterPutBack != nil {
		s.afterPutBack()
	}
	return nil
}

// writeSampleItemsIntoLibrary 把示例夹具真实写入测试库（生产二进制零示例数据，夹具只在 _test.go 存在）。
func writeSampleItemsIntoLibrary(t testing.TB, store *LibraryStore, ref time.Time) []AssetItem {
	t.Helper()
	for _, sample := range SampleItems(ref) {
		var rec itemRecord
		rec.item = sample
		rec.item.Tags = sample.Tags
		rec.name = sample.Title
		rec.body = sample.Note
		rec.relPath = ""
		switch sample.Kind {
		case AssetKindLink:
			rec.url = sample.SourceURL
		case AssetKindText, AssetKindNote:
			rec.url = ""
		}
		rec.ocrText = sample.OCR.Text
		saved, err := store.insertItemRecord(rec)
		if err != nil {
			t.Fatalf("写入示例条目失败: %v", err)
		}
		if sample.OCR.Kind != OCRStatusReady && sample.OCR.Kind != OCRStatusPending {
			if err := store.SetItemOCR(saved.ID, sample.OCR); err != nil {
				t.Fatalf("写入示例 OCR 状态失败: %v", err)
			}
		}
	}
	return store.Items()
}
