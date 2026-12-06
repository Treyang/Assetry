package libfs

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// PromptMetadata 描述从生图文件里读出的 Prompt 事实（纯只读读取，不缓存、不写盘）。
// Source 标明来源："png_meta"（PNG 文本块）｜"sibling_md"（同名 Markdown）｜""（什么都没读到）。
type PromptMetadata struct {
	Prompt         string
	NegativePrompt string
	Parameters     string
	Source         string
}

const (
	// promptPNGMaxTextChunkBytes 是单个 PNG 文本块原始字节上限（超过按损坏处理，防超大块占内存）。
	promptPNGMaxTextChunkBytes = 1 << 20
	// promptPNGMaxTotalTextBytes 是整张图累计读取的文本块字节上限。
	promptPNGMaxTotalTextBytes = 4 << 20
	// promptPNGMaxInflateBytes 是 zTXt / 压缩 iTXt 单块解压上限（防 zip bomb 把内存打满）。
	promptPNGMaxInflateBytes = 256 << 10
	// promptSiblingMaxBytes 是同名 .md 的读取上限。
	promptSiblingMaxBytes = 64 << 10
	// promptMaxPromptBytes 是返回给界面的 Prompt / 反向 Prompt / 参数行字节上限。
	promptMaxPromptBytes = 16 << 10
	// promptMaxTextNodesInJSON 是 ComfyUI 工作流里最多还原的文本节点数。
	promptMaxTextNodesInJSON = 8
)

// promptPNGSignature 是 PNG 文件头固定 8 字节。
var promptPNGSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// imageExtsWithSiblingPrompt 是允许探测同名 .md Prompt 的图片扩展名（仅 PNG 解析文本块）。
var imageExtsWithSiblingPrompt = map[string]bool{
	".png":  true,
	".jpg":  true,
	".jpeg": true,
	".webp": true,
	".heic": true,
	".heif": true,
	".tiff": true,
	".tif":  true,
	".gif":  true,
	".bmp":  true,
}

// ReadImagePromptMetadata 只读读取图片的 Prompt 事实：
//   - PNG：流式解析 tEXt / zTXt / iTXt 文本块（跳过 IDAT 像素数据），识别 A1111 parameters 与常见生图工具字段；
//   - 其余图片格式，或 PNG 未读到正向 Prompt 时：再探测同名 <名字>.md / <整个文件名>.md（上限 64KB）。
//
// 文件不存在、损坏或不是图片时静默返回零值，绝不 panic，也绝不修改磁盘。
func ReadImagePromptMetadata(imageAbsPath string) PromptMetadata {
	trimmed := strings.TrimSpace(imageAbsPath)
	if trimmed == "" {
		return PromptMetadata{}
	}
	ext := strings.ToLower(filepath.Ext(trimmed))
	if !imageExtsWithSiblingPrompt[ext] {
		return PromptMetadata{}
	}
	meta := PromptMetadata{}
	if ext == ".png" {
		meta = readPNGPromptMetadata(trimmed)
	}
	if strings.TrimSpace(meta.Prompt) == "" {
		if sibling := readSiblingPromptMarkdown(trimmed); sibling != "" {
			meta.Prompt = sibling
			meta.Source = "sibling_md"
		}
	}
	return meta
}

// readPNGPromptMetadata 流式读取 PNG 文本块并还原 Prompt 事实；任何损坏都按「没读到」处理。
func readPNGPromptMetadata(path string) PromptMetadata {
	file, err := os.Open(path)
	if err != nil {
		return PromptMetadata{}
	}
	defer file.Close()

	header := make([]byte, len(promptPNGSignature))
	if _, err := io.ReadFull(file, header); err != nil {
		return PromptMetadata{}
	}
	if !bytes.Equal(header, promptPNGSignature) {
		return PromptMetadata{}
	}

	reader := bufio.NewReaderSize(file, 64<<10)
	texts := make(map[string]string, 8)
	var total int64
	for {
		var head [8]byte
		if _, err := io.ReadFull(reader, head[:]); err != nil {
			break
		}
		// PNG chunk 长度是 uint32，天然非负；按 int64 处理便于与上限比较
		length := int64(binary.BigEndian.Uint32(head[:4]))
		chunkType := string(head[4:8])
		switch chunkType {
		case "IEND":
			return promptMetadataFromTextBlocks(texts)
		case "tEXt", "zTXt", "iTXt":
			if length > promptPNGMaxTextChunkBytes || total+length > promptPNGMaxTotalTextBytes {
				// 文本块异常或总量超限：停止继续读取，用已读到的部分给出结论
				return promptMetadataFromTextBlocks(texts)
			}
			data := make([]byte, length)
			if _, err := io.ReadFull(reader, data); err != nil {
				return promptMetadataFromTextBlocks(texts)
			}
			total += length
			if key, value, ok := parsePNGTextChunk(chunkType, data); ok {
				normKey := strings.ToLower(strings.TrimSpace(key))
				if normKey != "" {
					if _, exists := texts[normKey]; !exists {
						texts[normKey] = value
					}
				}
			}
		default:
			// IDAT 等非文本块：只跳过 body，绝不把整张图读进内存
			if _, err := io.CopyN(io.Discard, reader, length); err != nil {
				return promptMetadataFromTextBlocks(texts)
			}
		}
		// 跳过 4 字节 CRC
		if _, err := io.CopyN(io.Discard, reader, 4); err != nil {
			return promptMetadataFromTextBlocks(texts)
		}
	}
	return promptMetadataFromTextBlocks(texts)
}

// parsePNGTextChunk 解析单个 PNG 文本块，返回 (关键字, 文本, 是否有效)。
func parsePNGTextChunk(chunkType string, data []byte) (string, string, bool) {
	switch chunkType {
	case "tEXt":
		sep := bytes.IndexByte(data, 0)
		if sep <= 0 {
			return "", "", false
		}
		return string(data[:sep]), string(data[sep+1:]), true
	case "zTXt":
		sep := bytes.IndexByte(data, 0)
		if sep <= 0 || sep+2 > len(data) {
			return "", "", false
		}
		if data[sep+1] != 0 { // 只支持压缩方式 0（zlib）
			return "", "", false
		}
		text, err := inflatePNGText(data[sep+2:])
		if err != nil {
			return "", "", false
		}
		return string(data[:sep]), text, true
	case "iTXt":
		// 结构：关键字\0 压缩标志(1) 压缩方式(1) 语言标签\0 翻译关键字\0 文本
		sep := bytes.IndexByte(data, 0)
		if sep <= 0 || sep+3 > len(data) {
			return "", "", false
		}
		key := string(data[:sep])
		compressed := data[sep+1]
		rest := data[sep+3:]
		for i := 0; i < 2; i++ {
			next := bytes.IndexByte(rest, 0)
			if next < 0 {
				return "", "", false
			}
			rest = rest[next+1:]
		}
		switch compressed {
		case 0:
			return key, string(rest), true
		case 1:
			text, err := inflatePNGText(rest)
			if err != nil {
				return "", "", false
			}
			return key, text, true
		default:
			return "", "", false
		}
	}
	return "", "", false
}

// inflatePNGText 解压 zlib 文本并限制解压上限；超限或数据损坏都返回错误。
func inflatePNGText(compressed []byte) (string, error) {
	if len(compressed) == 0 {
		return "", nil
	}
	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return "", err
	}
	defer zr.Close()
	var out bytes.Buffer
	n, err := io.Copy(&out, io.LimitReader(zr, promptPNGMaxInflateBytes+1))
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if n > promptPNGMaxInflateBytes {
		return "", errors.New("压缩文本块超过解压上限")
	}
	return out.String(), nil
}

// promptMetadataFromTextBlocks 把已读到的文本块字段还原成 PromptMetadata。
// 键名统一小写；parameters（A1111）优先，其次 prompt / description / comment。
func promptMetadataFromTextBlocks(fields map[string]string) PromptMetadata {
	meta := PromptMetadata{}
	if raw := strings.TrimSpace(fields["parameters"]); raw != "" {
		meta.Prompt, meta.NegativePrompt, meta.Parameters = parseA1111Parameters(raw)
	}
	if strings.TrimSpace(meta.NegativePrompt) == "" {
		for _, key := range []string{"negative_prompt", "negative prompt"} {
			if v := strings.TrimSpace(fields[key]); v != "" {
				meta.NegativePrompt = v
				break
			}
		}
	}
	if strings.TrimSpace(meta.Prompt) == "" {
		for _, key := range []string{"prompt", "description", "comment"} {
			if v := strings.TrimSpace(fields[key]); v != "" {
				meta.Prompt = comfyPromptText(v)
				break
			}
		}
	}
	meta.Prompt = truncatePromptText(meta.Prompt, promptMaxPromptBytes)
	meta.NegativePrompt = truncatePromptText(meta.NegativePrompt, promptMaxPromptBytes)
	meta.Parameters = truncatePromptText(meta.Parameters, promptMaxPromptBytes)
	if meta.Prompt != "" || meta.NegativePrompt != "" || meta.Parameters != "" {
		meta.Source = "png_meta"
	}
	return meta
}

// parseA1111Parameters 拆解 A1111 / Forge 的 parameters 文本：
// 正向 Prompt（Negative prompt: 之前）、反向 Prompt 段与 `Steps:` 起的尾部参数行。
func parseA1111Parameters(raw string) (positive, negative, parameters string) {
	text := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if text == "" {
		return "", "", ""
	}
	rest := text
	const stepsPrefix = "\nSteps:"
	if idx := strings.Index(rest, stepsPrefix); idx >= 0 {
		parameters = strings.TrimSpace(rest[idx+1:])
		rest = rest[:idx]
	} else if strings.HasPrefix(rest, "Steps:") {
		return "", "", strings.TrimSpace(rest)
	}
	const negativePrefix = "\nNegative prompt:"
	if idx := strings.Index(rest, negativePrefix); idx >= 0 {
		positive = strings.TrimSpace(rest[:idx])
		negative = strings.TrimSpace(rest[idx+len(negativePrefix):])
		return positive, negative, parameters
	}
	const negativeHead = "Negative prompt:"
	if strings.HasPrefix(rest, negativeHead) {
		return "", strings.TrimSpace(strings.TrimPrefix(rest, negativeHead)), parameters
	}
	return strings.TrimSpace(rest), "", parameters
}

// comfyPromptText 把 ComfyUI 工作流 JSON 里的提示词编码节点（如 CLIPTextEncode）还原成可读 Prompt；
// 过滤掉 SaveImage、Note、文件名等无关节点的 text 字段；不是工作流或无匹配节点时原样返回。
func comfyPromptText(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return trimmed
	}
	var decoded any
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return trimmed
	}
	if rootMap, ok := decoded.(map[string]any); ok {
		if texts, isWorkflow := extractComfyWorkflowPrompts(rootMap); isWorkflow {
			if len(texts) == 0 {
				return trimmed
			}
			return strings.Join(texts, "\n\n")
		}
	}
	texts := make([]string, 0, 4)
	collectJSONTexts(decoded, &texts)
	if len(texts) == 0 {
		return trimmed
	}
	return strings.Join(texts, "\n\n")
}

func isComfyPromptClassType(classType string) bool {
	ct := strings.ToLower(strings.TrimSpace(classType))
	if ct == "" {
		return false
	}
	// 明确排除非提示词节点（保存图片、注释、预览、文件名）
	if strings.Contains(ct, "save") || strings.Contains(ct, "note") ||
		strings.Contains(ct, "preview") || strings.Contains(ct, "filename") {
		return false
	}
	return strings.Contains(ct, "cliptextencode") ||
		strings.Contains(ct, "textencode") ||
		strings.Contains(ct, "prompt")
}

func extractComfyWorkflowPrompts(root map[string]any) ([]string, bool) {
	keys := make([]string, 0, len(root))
	for k := range root {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	isWorkflow := false
	out := make([]string, 0, 4)
	for _, k := range keys {
		nodeObj, ok := root[k].(map[string]any)
		if !ok {
			continue
		}
		classType, hasClass := nodeObj["class_type"].(string)
		if !hasClass {
			continue
		}
		isWorkflow = true
		if !isComfyPromptClassType(classType) {
			continue
		}
		inputs, ok := nodeObj["inputs"].(map[string]any)
		if !ok {
			continue
		}
		for _, field := range []string{"text", "text_g", "text_l", "prompt", "positive", "negative"} {
			if val, ok := inputs[field].(string); ok {
				if clean := strings.TrimSpace(val); clean != "" {
					out = append(out, clean)
					if len(out) >= promptMaxTextNodesInJSON {
						return out, true
					}
				}
			}
		}
	}
	return out, isWorkflow
}

// collectJSONTexts 按固定顺序收集 JSON 里键名为 text 的非空字符串值（最多 promptMaxTextNodesInJSON 条）。
func collectJSONTexts(node any, out *[]string) {
	if len(*out) >= promptMaxTextNodesInJSON {
		return
	}
	switch typed := node.(type) {
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			child := typed[key]
			if str, ok := child.(string); ok {
				if strings.EqualFold(key, "text") && strings.TrimSpace(str) != "" {
					*out = append(*out, strings.TrimSpace(str))
					if len(*out) >= promptMaxTextNodesInJSON {
						return
					}
				}
				continue
			}
			collectJSONTexts(child, out)
		}
	case []any:
		for _, child := range typed {
			collectJSONTexts(child, out)
			if len(*out) >= promptMaxTextNodesInJSON {
				return
			}
		}
	}
}

// readSiblingPromptMarkdown 读取与图片同名的 Markdown（foo.png -> foo.md，其次 foo.png.md）作为 Prompt。
func readSiblingPromptMarkdown(imageAbsPath string) string {
	dir := filepath.Dir(imageAbsPath)
	base := filepath.Base(imageAbsPath)
	ext := filepath.Ext(base)
	candidates := make([]string, 0, 2)
	if stem := strings.TrimSuffix(base, ext); stem != "" {
		candidates = append(candidates, filepath.Join(dir, stem+".md"))
	}
	if ext != "" {
		candidates = append(candidates, filepath.Join(dir, base+".md"))
	}
	for _, candidate := range candidates {
		if text := strings.TrimSpace(readTextFileLimited(candidate, promptSiblingMaxBytes)); text != "" {
			return text
		}
	}
	return ""
}

// readTextFileLimited 只读读取普通文本文件的前 limit 字节；符号链接、非普通文件与读失败都返回空串。
func readTextFileLimited(path string, limit int64) string {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return ""
	}
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	buf := make([]byte, limit)
	n, err := io.ReadFull(file, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return ""
	}
	text := strings.ToValidUTF8(string(buf[:n]), "")
	text = strings.TrimPrefix(text, "\ufeff")
	return text
}

// truncatePromptText 把文本截到 limit 字节并去掉截断点上的半个多字节字符。
func truncatePromptText(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	cut := text[:limit]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}
