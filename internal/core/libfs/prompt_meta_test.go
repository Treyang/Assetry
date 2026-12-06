package libfs

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pngTestChunk 描述测试里手工拼装的一个 PNG chunk。
type pngTestChunk struct {
	chunkType string
	data      []byte
}

// buildTestPNG 拼出带正确 CRCs 的最小 PNG（IHDR + 给定 chunk + IEND）。
func buildTestPNG(t *testing.T, chunks ...pngTestChunk) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.Write(promptPNGSignature)
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], 1) // width
	binary.BigEndian.PutUint32(ihdr[4:8], 1) // height
	ihdr[8] = 8                              // bit depth
	ihdr[9] = 6                              // RGBA
	writeTestPNGChunk(&buf, "IHDR", ihdr)
	for _, chunk := range chunks {
		writeTestPNGChunk(&buf, chunk.chunkType, chunk.data)
	}
	writeTestPNGChunk(&buf, "IEND", nil)
	return buf.Bytes()
}

func writeTestPNGChunk(buf *bytes.Buffer, chunkType string, data []byte) {
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(data)))
	buf.Write(length[:])
	payload := append([]byte(chunkType), data...)
	buf.Write(payload)
	var crc [4]byte
	binary.BigEndian.PutUint32(crc[:], crc32.ChecksumIEEE(payload))
	buf.Write(crc[:])
}

func testTextChunk(key, value string) pngTestChunk {
	return pngTestChunk{chunkType: "tEXt", data: append([]byte(key), append([]byte{0}, []byte(value)...)...)}
}

func testZtxtChunk(t *testing.T, key, value string) pngTestChunk {
	t.Helper()
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	if _, err := zw.Write([]byte(value)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	data := append([]byte(key), 0, 0)
	data = append(data, compressed.Bytes()...)
	return pngTestChunk{chunkType: "zTXt", data: data}
}

func testItxtChunk(t *testing.T, key, value string, compress bool) pngTestChunk {
	t.Helper()
	data := append([]byte(key), 0)
	if compress {
		var compressed bytes.Buffer
		zw := zlib.NewWriter(&compressed)
		if _, err := zw.Write([]byte(value)); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		data = append(data, 1, 0)
		data = append(data, 0) // 语言标签结束
		data = append(data, 0) // 翻译关键字结束
		data = append(data, compressed.Bytes()...)
	} else {
		data = append(data, 0, 0)
		data = append(data, 0)
		data = append(data, 0)
		data = append(data, []byte(value)...)
	}
	return pngTestChunk{chunkType: "iTXt", data: data}
}

func testIDATChunk(size int) pngTestChunk {
	return pngTestChunk{chunkType: "IDAT", data: bytes.Repeat([]byte{0x42}, size)}
}

// writeTempImage 把字节写入临时目录并返回绝对路径。
func writeTempImage(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestReadImagePromptMetadataA1111Text 验证 A1111 parameters 的正向/反向 Prompt 与参数行拆解。
func TestReadImagePromptMetadataA1111Text(t *testing.T) {
	parameters := "masterpiece, 1girl, 清晨的窗边\nNegative prompt: lowres, bad anatomy\nSteps: 28, Sampler: DPM++ 2M, CFG scale: 7, Seed: 1234"
	path := writeTempImage(t, "a1111.png", buildTestPNG(t,
		testTextChunk("parameters", parameters),
		testIDATChunk(1024),
	))
	meta := ReadImagePromptMetadata(path)
	if meta.Source != "png_meta" {
		t.Fatalf("来源应为 png_meta: %+v", meta)
	}
	if meta.Prompt != "masterpiece, 1girl, 清晨的窗边" {
		t.Fatalf("正向 Prompt 解析错误: %q", meta.Prompt)
	}
	if meta.NegativePrompt != "lowres, bad anatomy" {
		t.Fatalf("反向 Prompt 解析错误: %q", meta.NegativePrompt)
	}
	if !strings.HasPrefix(meta.Parameters, "Steps: 28, Sampler: DPM++ 2M") {
		t.Fatalf("参数行解析错误: %q", meta.Parameters)
	}
}

// TestReadImagePromptMetadataPNGCompressedChunks 验证 zTXt 与 iTXt（未压缩 / zlib 压缩）都能读出 Prompt。
func TestReadImagePromptMetadataPNGCompressedChunks(t *testing.T) {
	longPrompt := strings.Repeat("赛博朋克城市夜景，长焦压缩透视。", 200)
	cases := []struct {
		name   string
		chunks []pngTestChunk
	}{
		{"zTXt", []pngTestChunk{testZtxtChunk(t, "prompt", longPrompt), testIDATChunk(64)}},
		{"iTXt-未压缩", []pngTestChunk{testItxtChunk(t, "prompt", "扁平插画，霓虹蓝紫配色", false), testIDATChunk(64)}},
		{"iTXt-zlib", []pngTestChunk{testItxtChunk(t, "prompt", longPrompt, true), testIDATChunk(64)}},
	}
	for _, tc := range cases {
		path := writeTempImage(t, "chunk.png", buildTestPNG(t, tc.chunks...))
		meta := ReadImagePromptMetadata(path)
		if meta.Source != "png_meta" || meta.Prompt == "" {
			t.Fatalf("%s: 未读出 Prompt: %+v", tc.name, meta)
		}
		if len(meta.Prompt) > promptMaxPromptBytes {
			t.Fatalf("%s: Prompt 超出字节上限: %d", tc.name, len(meta.Prompt))
		}
		if tc.name != "iTXt-未压缩" && !strings.HasPrefix(meta.Prompt, "赛博朋克城市夜景") {
			t.Fatalf("%s: Prompt 内容错误: %q", tc.name, meta.Prompt)
		}
	}
}

// TestReadImagePromptMetadataComfyUIJSON 验证 ComfyUI 工作流 JSON 只还原文本节点，不把整段 JSON 当 Prompt。
func TestReadImagePromptMetadataComfyUIJSON(t *testing.T) {
	workflow := `{"3":{"class_type":"CLIPTextEncode","inputs":{"text":"a cat sitting on a windowsill, soft light"}},` +
		`"6":{"class_type":"CLIPTextEncode","inputs":{"text":"负面：模糊"}}}`
	path := writeTempImage(t, "comfy.png", buildTestPNG(t, testTextChunk("prompt", workflow)))
	meta := ReadImagePromptMetadata(path)
	want := "a cat sitting on a windowsill, soft light\n\n负面：模糊"
	if meta.Prompt != want {
		t.Fatalf("ComfyUI 文本节点还原错误: got %q want %q", meta.Prompt, want)
	}
	if strings.Contains(meta.Prompt, "class_type") {
		t.Fatalf("不应把原始 JSON 当成 Prompt: %q", meta.Prompt)
	}
}

// TestReadImagePromptMetadataNegativeAndComment 验证 negative_prompt 与 Description / Comment 兜底字段。
func TestReadImagePromptMetadataNegativeAndComment(t *testing.T) {
	path := writeTempImage(t, "fields.png", buildTestPNG(t,
		testTextChunk("negative_prompt", "watermark, text"),
		testTextChunk("Comment", "极简线稿角色设定"),
	))
	meta := ReadImagePromptMetadata(path)
	if meta.Prompt != "极简线稿角色设定" || meta.NegativePrompt != "watermark, text" {
		t.Fatalf("字段兜底解析错误: %+v", meta)
	}
	if meta.Source != "png_meta" {
		t.Fatalf("来源错误: %+v", meta)
	}
}

// TestReadImagePromptMetadataSiblingMarkdown 验证同名 .md 回退（非 PNG 图片与无 Prompt 的 PNG）。
func TestReadImagePromptMetadataSiblingMarkdown(t *testing.T) {
	dir := t.TempDir()
	mdPath := filepath.Join(dir, "shot.md")
	if err := os.WriteFile(mdPath, []byte("\ufeff  一张黄昏海边长曝光照片的提示词  \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	jpgPath := filepath.Join(dir, "shot.jpg")
	if err := os.WriteFile(jpgPath, []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10}, 0o644); err != nil {
		t.Fatal(err)
	}
	meta := ReadImagePromptMetadata(jpgPath)
	if meta.Source != "sibling_md" || meta.Prompt != "一张黄昏海边长曝光照片的提示词" {
		t.Fatalf("同名 .md 回退失败: %+v", meta)
	}

	// foo.png.md 作为第二候选
	dir2 := t.TempDir()
	pngPath := filepath.Join(dir2, "chart.png")
	if err := os.WriteFile(pngPath, buildTestPNG(t, testIDATChunk(16)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pngPath+".md", []byte("图表提示词：蓝白配色柱状图"), 0o644); err != nil {
		t.Fatal(err)
	}
	if meta := ReadImagePromptMetadata(pngPath); meta.Source != "sibling_md" || meta.Prompt != "图表提示词：蓝白配色柱状图" {
		t.Fatalf("foo.png.md 回退失败: %+v", meta)
	}

	// PNG 自带 Prompt 时优先用 PNG 元数据，同名 .md 不覆盖
	dir3 := t.TempDir()
	withMeta := filepath.Join(dir3, "both.png")
	if err := os.WriteFile(withMeta, buildTestPNG(t, testTextChunk("prompt", "PNG 内的提示词")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir3, "both.md"), []byte("Markdown 里的提示词"), 0o644); err != nil {
		t.Fatal(err)
	}
	if meta := ReadImagePromptMetadata(withMeta); meta.Source != "png_meta" || meta.Prompt != "PNG 内的提示词" {
		t.Fatalf("PNG 元数据应优先: %+v", meta)
	}
}

// TestReadImagePromptMetadataSilentlyZero 验证不存在 / 损坏 / 非图片文件都静默返回零值且不 panic。
func TestReadImagePromptMetadataSilentlyZero(t *testing.T) {
	dir := t.TempDir()
	corrupt := filepath.Join(dir, "broken.png")
	if err := os.WriteFile(corrupt, []byte("not a png at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	truncated := filepath.Join(dir, "truncated.png")
	valid := buildTestPNG(t, testTextChunk("parameters", "abc\nNegative prompt: def\nSteps: 1"), testIDATChunk(64))
	// 在文本块 body 中间截断：解析必须停下并按「没读到」返回，绝不 panic
	cutAt := len(promptPNGSignature) + 25 + 8 + 5
	if err := os.WriteFile(truncated, valid[:cutAt], 0o644); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(plain, []byte("普通文本"), 0o644); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.png")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		corrupt, truncated, plain, empty,
		filepath.Join(dir, "missing.png"),
		"",
	} {
		if meta := ReadImagePromptMetadata(path); meta != (PromptMetadata{}) {
			t.Fatalf("该文件应返回零值 (%q): %+v", path, meta)
		}
	}
}

// TestReadImagePromptMetadataRejectsZipBomb 验证单个压缩块解压超限时不再解析，避免内存被打满。
func TestReadImagePromptMetadataRejectsZipBomb(t *testing.T) {
	bomb := strings.Repeat("A", promptPNGMaxInflateBytes*2)
	path := writeTempImage(t, "bomb.png", buildTestPNG(t, testZtxtChunk(t, "prompt", bomb)))
	if meta := ReadImagePromptMetadata(path); meta.Prompt != "" || meta.Source != "" {
		t.Fatalf("超过解压上限的文本块应被忽略: %+v", meta)
	}
}

// TestReadImagePromptMetadataSkipsIDATBody 验证解析会跳过 IDAT 像素数据，只读文本块。
func TestReadImagePromptMetadataSkipsIDATBody(t *testing.T) {
	path := writeTempImage(t, "big.png", buildTestPNG(t,
		testIDATChunk(8*promptPNGMaxTextChunkBytes),
		testTextChunk("prompt", "IDAT 后的文本块也必须读到"),
	))
	meta := ReadImagePromptMetadata(path)
	if meta.Prompt != "IDAT 后的文本块也必须读到" || meta.Source != "png_meta" {
		t.Fatalf("IDAT 之后的文本块解析失败: %+v", meta)
	}
}

// TestParseA1111Parameters 覆盖 A1111 参数行的几种真实排布。
func TestParseA1111Parameters(t *testing.T) {
	cases := []struct {
		name                       string
		raw                        string
		positive, negative, params string
	}{
		{"完整", "正面\nNegative prompt: 负面\nSteps: 20, Sampler: Euler", "正面", "负面", "Steps: 20, Sampler: Euler"},
		{"无反向", "正面\r\nSteps: 20, Sampler: Euler", "正面", "", "Steps: 20, Sampler: Euler"},
		{"只有反向", "Negative prompt: 负面\nSteps: 20", "", "负面", "Steps: 20"},
		{"纯正面", "只有正面提示词", "只有正面提示词", "", ""},
		{"只有参数", "Steps: 30", "", "", "Steps: 30"},
	}
	for _, tc := range cases {
		p, n, params := parseA1111Parameters(tc.raw)
		if p != tc.positive || n != tc.negative || params != tc.params {
			t.Fatalf("%s: got (%q, %q, %q) want (%q, %q, %q)", tc.name, p, n, params, tc.positive, tc.negative, tc.params)
		}
	}
}

// TestReadImagePromptMetadataComfyUIFiltersNonPromptNodes 回归 A2：
// ComfyUI 工作流只提取提示词编码节点（如 CLIPTextEncode），忽略 Note/SaveImage 等无关节点的 text 字段。
func TestReadImagePromptMetadataComfyUIFiltersNonPromptNodes(t *testing.T) {
	workflow := `{"1":{"class_type":"Note","inputs":{"text":"工作流作者注释，不应混入提示词"}},` +
		`"2":{"class_type":"SaveImage","inputs":{"text":"output_prefix_001"}},` +
		`"3":{"class_type":"CLIPTextEncode","inputs":{"text":"cinematic tea house at dusk"}}}`
	path := writeTempImage(t, "comfy_filter.png", buildTestPNG(t, testTextChunk("prompt", workflow)))
	meta := ReadImagePromptMetadata(path)
	if meta.Prompt != "cinematic tea house at dusk" {
		t.Fatalf("应仅提取 CLIPTextEncode 提示词并忽略 Note/SaveImage: got %q", meta.Prompt)
	}
	if strings.Contains(meta.Prompt, "工作流作者注释") || strings.Contains(meta.Prompt, "output_prefix_001") {
		t.Fatalf("不应混入无关节点文本: %q", meta.Prompt)
	}

	// 若工作流中没有任何可识别的提示词节点，保留原始 JSON 不混拼无关注释
	onlyNote := `{"1":{"class_type":"Note","inputs":{"text":"仅注释"}}}`
	path2 := writeTempImage(t, "comfy_note_only.png", buildTestPNG(t, testTextChunk("prompt", onlyNote)))
	meta2 := ReadImagePromptMetadata(path2)
	if meta2.Prompt != onlyNote {
		t.Fatalf("无提示词节点时应保留原始 JSON: got %q", meta2.Prompt)
	}
}
