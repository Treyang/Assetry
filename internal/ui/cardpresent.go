package appui

import (
	"fmt"
	"strings"

	"assetry/internal/core"
)

// MockVisualStyle 定义 UI 先行阶段 8 种参考视觉卡样式。
type MockVisualStyle string

const (
	StyleDarkNotchMock       MockVisualStyle = "darkNotchMock"
	StyleArchitectureDiagram MockVisualStyle = "architectureDiagram"
	StyleDataChart           MockVisualStyle = "dataChart"
	StyleWarmPhotography     MockVisualStyle = "warmPhotography"
	StyleTypographicQuote    MockVisualStyle = "typographicQuote"
	StyleEditorialPoster     MockVisualStyle = "editorialPoster"
	StyleCodeSnippetShot     MockVisualStyle = "codeSnippetShot"
	StyleUIWireframe         MockVisualStyle = "uiWireframe"
)

// styleForKind 按类型挑选视觉样式。
func styleForKind(kind core.AssetKind) MockVisualStyle {
	switch kind {
	case core.AssetKindImage:
		return StyleWarmPhotography
	case core.AssetKindText, core.AssetKindNote:
		return StyleTypographicQuote
	case core.AssetKindLink, core.AssetKindWeb:
		return StyleUIWireframe
	default:
		return StyleCodeSnippetShot
	}
}

// cardStyle 返回条目卡片应使用的视觉样式。
func cardStyle(item core.AssetItem) MockVisualStyle {
	return styleForKind(item.Kind)
}

// accentForKind 按类型挑选低饱和暖色调卡片强调色（对齐暖纸配色体系）。
func accentForKind(kind core.AssetKind) string {
	switch kind {
	case core.AssetKindImage:
		return "#C66142"
	case core.AssetKindVideo:
		return "#7D638C"
	case core.AssetKindAudio:
		return "#A95B6E"
	case core.AssetKindPDF:
		return "#A64538"
	case core.AssetKindDoc:
		return "#4E6E8E"
	case core.AssetKindCode:
		return "#648269"
	case core.AssetKindWeb:
		return "#5C7C8A"
	case core.AssetKindArchive:
		return "#B27D3B"
	default:
		return "#716E65"
	}
}

// cardAccent 返回卡片强调色：普通条目按低饱和暖色调分色，外部 X 书签保留品牌蓝。
func cardAccent(item core.AssetItem) string {
	switch item.Kind {
	case core.AssetKindLink:
		if item.ExternalSource == core.ExternalSourceXBookmark {
			return "#1D9BF0"
		}
		return "#5C7C8A"
	case core.AssetKindNote:
		if item.ExternalSource == core.ExternalSourceXBookmark {
			return "#1D9BF0"
		}
		return "#C66142"
	default:
		return accentForKind(item.Kind)
	}
}

// cardDimensionsText 计算卡片规格文案：图片像素、笔记字数、外部书签来源或文件扩展名。
func cardDimensionsText(item core.AssetItem) string {
	switch item.Kind {
	case core.AssetKindLink:
		if item.ExternalSource == core.ExternalSourceXBookmark {
			return "X 书签"
		}
		return "网页书签"
	case core.AssetKindNote:
		return fmt.Sprintf("%d 字", item.BodyRuneCount)
	case core.AssetKindImage:
		if item.PixelWidth > 0 && item.PixelHeight > 0 {
			return fmt.Sprintf("%d × %d", item.PixelWidth, item.PixelHeight)
		}
		// 缺像素尺寸（原图缺失或无法解码）时沿用旧版的扩展名回退，无扩展名才显示「本地图片」。
		if label := strings.ToUpper(strings.TrimPrefix(item.Ext, ".")); label != "" {
			return label
		}
		return "本地图片"
	default:
		if label := strings.ToUpper(strings.TrimPrefix(item.Ext, ".")); label != "" {
			return label
		}
		return "本地文件"
	}
}

// cardFileSizeText 计算卡片大小文案：链接无文件大小，笔记按正文字节数，文件按落库字节数。
func cardFileSizeText(item core.AssetItem) string {
	switch item.Kind {
	case core.AssetKindLink:
		return "—"
	case core.AssetKindNote:
		return fmt.Sprintf("%d KB", max(1, item.BodyBytes/1024))
	default:
		return formatByteCount(item.SizeBytes)
	}
}

// formatByteCount 把字节数格式化为界面展示的 B / KB / MB 文案。
func formatByteCount(b int64) string {
	if b < 1024 {
		return fmt.Sprintf("%d B", b)
	}
	kb := float64(b) / 1024.0
	if kb < 1024 {
		return fmt.Sprintf("%.0f KB", kb)
	}
	return fmt.Sprintf("%.1f MB", kb/1024.0)
}
