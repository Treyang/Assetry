package appui

import (
	"testing"

	"assetry/internal/core/model"
)

// TestCardPresentationMatchesPreMoveOutput 用搬迁前的展示输出作期望值，逐类型核对卡片规格、大小与配色。
func TestCardPresentationMatchesPreMoveOutput(t *testing.T) {
	cases := []struct {
		name       string
		item       model.AssetItem
		wantDims   string
		wantSize   string
		wantAccent string
		wantStyle  MockVisualStyle
	}{
		{
			name:       "图片按像素尺寸与字节数",
			item:       model.AssetItem{Kind: model.AssetKindImage, PixelWidth: 1360, PixelHeight: 918, SizeBytes: 428 * 1024, Ext: ".png"},
			wantDims:   "1360 × 918",
			wantSize:   "428 KB",
			wantAccent: "#C66142",
			wantStyle:  StyleWarmPhotography,
		},
		{
			name:       "图片缺像素时回退扩展名",
			item:       model.AssetItem{Kind: model.AssetKindImage, SizeBytes: 512, Ext: ".png"},
			wantDims:   "PNG",
			wantSize:   "512 B",
			wantAccent: "#C66142",
			wantStyle:  StyleWarmPhotography,
		},
		{
			name:       "图片缺像素且无扩展名时回退本地图片",
			item:       model.AssetItem{Kind: model.AssetKindImage, SizeBytes: 512},
			wantDims:   "本地图片",
			wantSize:   "512 B",
			wantAccent: "#C66142",
			wantStyle:  StyleWarmPhotography,
		},
		{
			name:       "普通文件按大写扩展名与字节数",
			item:       model.AssetItem{Kind: model.AssetKindText, Ext: ".txt", SizeBytes: 1200},
			wantDims:   "TXT",
			wantSize:   "1 KB",
			wantAccent: "#716E65",
			wantStyle:  StyleTypographicQuote,
		},
		{
			name:       "缺扩展名文件回退本地文件",
			item:       model.AssetItem{Kind: model.AssetKindOther, SizeBytes: 2 * 1024 * 1024},
			wantDims:   "本地文件",
			wantSize:   "2.0 MB",
			wantAccent: "#716E65",
			wantStyle:  StyleCodeSnippetShot,
		},
		{
			name:       "代码文件配色与样式",
			item:       model.AssetItem{Kind: model.AssetKindCode, Ext: ".go", SizeBytes: 900},
			wantDims:   "GO",
			wantSize:   "900 B",
			wantAccent: "#648269",
			wantStyle:  StyleCodeSnippetShot,
		},
		{
			name:       "视频配色",
			item:       model.AssetItem{Kind: model.AssetKindVideo, Ext: ".mp4", SizeBytes: 3 * 1024 * 1024},
			wantDims:   "MP4",
			wantSize:   "3.0 MB",
			wantAccent: "#7D638C",
			wantStyle:  StyleCodeSnippetShot,
		},
		{
			name:       "本地链接为网页书签且无大小",
			item:       model.AssetItem{Kind: model.AssetKindLink, SourceURL: "https://go.dev/doc"},
			wantDims:   "网页书签",
			wantSize:   "—",
			wantAccent: "#5C7C8A",
			wantStyle:  StyleUIWireframe,
		},
		{
			name:       "浏览器剪藏链接保持网页书签配色",
			item:       model.AssetItem{Kind: model.AssetKindLink, ExternalSource: model.ExternalSourceBrowserClip},
			wantDims:   "网页书签",
			wantSize:   "—",
			wantAccent: "#5C7C8A",
			wantStyle:  StyleUIWireframe,
		},
		{
			name:       "X 书签链接使用 X 蓝",
			item:       model.AssetItem{Kind: model.AssetKindLink, ExternalSource: model.ExternalSourceXBookmark},
			wantDims:   "X 书签",
			wantSize:   "—",
			wantAccent: "#1D9BF0",
			wantStyle:  StyleUIWireframe,
		},
		{
			name:       "本地笔记按字数与 KB",
			item:       model.AssetItem{Kind: model.AssetKindNote, BodyRuneCount: 118, BodyBytes: 1200},
			wantDims:   "118 字",
			wantSize:   "1 KB",
			wantAccent: "#C66142",
			wantStyle:  StyleTypographicQuote,
		},
		{
			name:       "空笔记至少 1 KB",
			item:       model.AssetItem{Kind: model.AssetKindNote, BodyRuneCount: 0, BodyBytes: 0},
			wantDims:   "0 字",
			wantSize:   "1 KB",
			wantAccent: "#C66142",
			wantStyle:  StyleTypographicQuote,
		},
		{
			name:       "浏览器剪藏笔记配色",
			item:       model.AssetItem{Kind: model.AssetKindNote, ExternalSource: model.ExternalSourceBrowserClip, BodyRuneCount: 92, BodyBytes: 940},
			wantDims:   "92 字",
			wantSize:   "1 KB",
			wantAccent: "#C66142",
			wantStyle:  StyleTypographicQuote,
		},
		{
			name:       "X 书签笔记使用 X 蓝",
			item:       model.AssetItem{Kind: model.AssetKindNote, ExternalSource: model.ExternalSourceXBookmark, BodyRuneCount: 92, BodyBytes: 940},
			wantDims:   "92 字",
			wantSize:   "1 KB",
			wantAccent: "#1D9BF0",
			wantStyle:  StyleTypographicQuote,
		},
		{
			name:       "网页类型走线框样式",
			item:       model.AssetItem{Kind: model.AssetKindWeb, Ext: ".html", SizeBytes: 2048},
			wantDims:   "HTML",
			wantSize:   "2 KB",
			wantAccent: "#5C7C8A",
			wantStyle:  StyleUIWireframe,
		},
		{
			name:       "PDF 配色",
			item:       model.AssetItem{Kind: model.AssetKindPDF, Ext: ".pdf", SizeBytes: 1024},
			wantDims:   "PDF",
			wantSize:   "1 KB",
			wantAccent: "#A64538",
			wantStyle:  StyleCodeSnippetShot,
		},
		{
			name:       "音频配色",
			item:       model.AssetItem{Kind: model.AssetKindAudio, Ext: ".mp3", SizeBytes: 1024},
			wantDims:   "MP3",
			wantSize:   "1 KB",
			wantAccent: "#A95B6E",
			wantStyle:  StyleCodeSnippetShot,
		},
		{
			name:       "文档配色",
			item:       model.AssetItem{Kind: model.AssetKindDoc, Ext: ".docx", SizeBytes: 1024},
			wantDims:   "DOCX",
			wantSize:   "1 KB",
			wantAccent: "#4E6E8E",
			wantStyle:  StyleCodeSnippetShot,
		},
		{
			name:       "压缩包配色",
			item:       model.AssetItem{Kind: model.AssetKindArchive, Ext: ".zip", SizeBytes: 1024},
			wantDims:   "ZIP",
			wantSize:   "1 KB",
			wantAccent: "#B27D3B",
			wantStyle:  StyleCodeSnippetShot,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cardDimensionsText(tc.item); got != tc.wantDims {
				t.Fatalf("规格文案不符: got %q want %q", got, tc.wantDims)
			}
			if got := cardFileSizeText(tc.item); got != tc.wantSize {
				t.Fatalf("大小文案不符: got %q want %q", got, tc.wantSize)
			}
			if got := cardAccent(tc.item); got != tc.wantAccent {
				t.Fatalf("强调色不符: got %q want %q", got, tc.wantAccent)
			}
			if got := cardStyle(tc.item); got != tc.wantStyle {
				t.Fatalf("视觉样式不符: got %q want %q", got, tc.wantStyle)
			}
		})
	}
}

// TestFormatByteCount 固定字节数格式化边界。
func TestFormatByteCount(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{0, "0 B"},
		{1023, "1023 B"},
		{1024, "1 KB"},
		{1536, "2 KB"},
		{1024 * 1024, "1.0 MB"},
		{3*1024*1024 + 512*1024, "3.5 MB"},
	}
	for _, tc := range cases {
		if got := formatByteCount(tc.in); got != tc.want {
			t.Fatalf("formatByteCount(%d) = %q want %q", tc.in, got, tc.want)
		}
	}
}
