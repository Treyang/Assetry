package facade

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// MarkdownASTDTO 是安全 Markdown 渲染的白名单 AST 根（017 M1-B2）：
// 前端以 Vue h() 逐节点渲染，原始 HTML 一律降级纯文本，危险协议与远程图片默认不加载。
type MarkdownASTDTO struct {
	ItemID string          `json:"itemId"`
	Root   MarkdownNodeDTO `json:"root"`
}

// MarkdownNodeDTO 的统一节点：块级与行内共用同一结构，未用字段 omitempty 省略。
// 块级 type：root/heading/paragraph/list/list_item/blockquote/alert/code_block/table/table_row/table_cell/thematic_break；
// 行内 type：text/code/em/strong/del/link/image/soft_break/hard_break。
type MarkdownNodeDTO struct {
	Type            string            `json:"type"`
	Children        []MarkdownNodeDTO `json:"children,omitempty"`
	Text            string            `json:"text,omitempty"`
	Level           int               `json:"level,omitempty"`
	Language        string            `json:"language,omitempty"`
	Ordered         bool              `json:"ordered,omitempty"`
	Start           int               `json:"start,omitempty"`
	Task            string            `json:"task,omitempty"` // checked / unchecked，仅列表项
	Header          bool              `json:"header,omitempty"`
	Alert           string            `json:"alert,omitempty"` // note/tip/important/warning/caution
	Align           []string          `json:"align,omitempty"`
	Label           string            `json:"label,omitempty"`
	Dest            string            `json:"dest,omitempty"`
	Title           string            `json:"title,omitempty"`
	BlockedExternal bool              `json:"blockedExternal,omitempty"` // 远程/危险图片未默认加载
	Unresolved      bool              `json:"unresolved,omitempty"`      // 库内相对图片未找到映射条目
	TargetItemID    string            `json:"targetItemId,omitempty"`    // 相对 .md 链接定位到的同挂载条目
}

// RenderMarkdownRequest 渲染请求：Content 非 nil 时直接渲染给定正文（分屏实时预览），
// 为空时按 ItemID 读取条目磁盘正文。ItemID 同时决定相对图片/.md 链接的解析基准挂载。
type RenderMarkdownRequest struct {
	ItemID  string  `json:"itemId"`
	Content *string `json:"content,omitempty"`
}

const maxRenderMarkdownBytes = 8 * 1024 * 1024

// maxMarkdownDepth 是 AST 转换递归深度上限：超深嵌套（恶意引用链/强调链）截断为纯文本，防爆栈。
const maxMarkdownDepth = 64

var mdSchemePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.\-]*:`)

// RenderMarkdown 把 Markdown 解析为白名单结构化 AST（原始 HTML 降级、危险协议拒绝、远程图片拦截）。
func (s *Service) RenderMarkdown(ctx context.Context, req RenderMarkdownRequest) (MarkdownASTDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (MarkdownASTDTO, error) {
		itemID := strings.TrimSpace(req.ItemID)
		var current *model.AssetItem
		if itemID != "" {
			if item, ok := findItem(st, itemID); ok {
				copied := item
				current = &copied
				itemID = item.ID
			}
		}
		content := ""
		if req.Content != nil {
			content = *req.Content
		} else {
			if current == nil {
				return MarkdownASTDTO{}, fmt.Errorf("渲染请求缺少条目 ID 与正文内容：请先打开文档或提供 content")
			}
			absPath := itemAbsPath(st, *current)
			if absPath == "" {
				return MarkdownASTDTO{}, fmt.Errorf("该条目没有本地文件，无法渲染 Markdown 预览")
			}
			// 先 Stat 拒读超限文件，再 LimitReader 兜底：大文件绝不整读进内存卡住主线程。
			info, err := os.Stat(absPath)
			if err != nil {
				return MarkdownASTDTO{}, fmt.Errorf("读取文档正文失败：%w", err)
			}
			if info.Size() > maxRenderMarkdownBytes {
				return MarkdownASTDTO{}, fmt.Errorf("文档超过 %d 字节上限，无法渲染预览", maxRenderMarkdownBytes)
			}
			file, err := os.Open(absPath)
			if err != nil {
				return MarkdownASTDTO{}, fmt.Errorf("读取文档正文失败：%w", err)
			}
			defer file.Close()
			data, err := io.ReadAll(io.LimitReader(file, maxRenderMarkdownBytes+1))
			if err != nil {
				return MarkdownASTDTO{}, fmt.Errorf("读取文档正文失败：%w", err)
			}
			content = string(data)
		}
		if len(content) > maxRenderMarkdownBytes {
			return MarkdownASTDTO{}, fmt.Errorf("文档超过 %d 字节上限，无法渲染预览", maxRenderMarkdownBytes)
		}

		doc := parser.New(parser.ExtTables | parser.ExtTaskLists | parser.ExtStrikethrough | parser.ExtAutolinks | parser.ExtAlerts)
		doc.Set(content)
		resolver := &markdownRefResolver{st: st, current: current}
		root := MarkdownNodeDTO{Type: "root", Children: []MarkdownNodeDTO{}}
		for childIdx := range doc.Children(0) {
			root.Children = append(root.Children, resolver.convertBlock(doc, childIdx, false, 0))
		}
		return MarkdownASTDTO{ItemID: itemID, Root: root}, nil
	})
}

type markdownRefResolver struct {
	st         *core.LibraryStore
	current    *model.AssetItem
	byRelPath  map[string]model.AssetItem
	indexBuilt bool
}

func (r *markdownRefResolver) convertBlock(doc *parser.Document, idx int, parentHeader bool, depth int) MarkdownNodeDTO {
	block := doc.Block(idx)
	if block == nil {
		return MarkdownNodeDTO{Type: "paragraph"}
	}
	if depth > maxMarkdownDepth {
		// 超深嵌套截断为纯文本段落，绝不继续递归。
		text := strings.TrimSuffix(doc.Lines(idx), "\n")
		return MarkdownNodeDTO{Type: "paragraph", Children: []MarkdownNodeDTO{{Type: "text", Text: text}}}
	}
	childBlocks := func() []MarkdownNodeDTO {
		out := []MarkdownNodeDTO{}
		for childIdx := range doc.Children(idx) {
			out = append(out, r.convertBlock(doc, childIdx, block.Header && block.Kind == parser.TableRow, depth+1))
		}
		return out
	}

	switch block.Kind {
	case parser.Heading:
		return MarkdownNodeDTO{Type: "heading", Level: block.Level, Children: r.convertInlines(doc.Inlines(idx), depth)}
	case parser.ThematicBreak:
		return MarkdownNodeDTO{Type: "thematic_break"}
	case parser.CodeBlock:
		return MarkdownNodeDTO{Type: "code_block", Language: block.Language(), Text: strings.TrimSuffix(doc.Lines(idx), "\n")}
	case parser.HTMLBlock:
		// 原始 HTML 块一律降级为纯文本段落，绝不透传标签/属性给前端渲染层。
		return MarkdownNodeDTO{Type: "paragraph", Children: []MarkdownNodeDTO{{Type: "text", Text: strings.TrimSuffix(doc.Lines(idx), "\n")}}}
	case parser.Quote:
		if block.Alert != parser.NoAlert {
			return MarkdownNodeDTO{Type: "alert", Alert: strings.ToLower(block.Alert.String()), Children: childBlocks()}
		}
		return MarkdownNodeDTO{Type: "blockquote", Children: childBlocks()}
	case parser.List:
		return MarkdownNodeDTO{Type: "list", Ordered: block.Ordered, Start: block.Number, Children: childBlocks()}
	case parser.Item:
		node := MarkdownNodeDTO{Type: "list_item", Children: childBlocks()}
		switch block.Task {
		case parser.Checked:
			node.Task = "checked"
		case parser.Unchecked:
			node.Task = "unchecked"
		}
		return node
	case parser.Table:
		node := MarkdownNodeDTO{Type: "table", Children: childBlocks()}
		for _, align := range block.Align {
			switch align {
			case parser.AlignLeft:
				node.Align = append(node.Align, "left")
			case parser.AlignCenter:
				node.Align = append(node.Align, "center")
			case parser.AlignRight:
				node.Align = append(node.Align, "right")
			default:
				node.Align = append(node.Align, "none")
			}
		}
		return node
	case parser.TableRow:
		return MarkdownNodeDTO{Type: "table_row", Header: block.Header, Children: childBlocks()}
	case parser.TableCell:
		return MarkdownNodeDTO{Type: "table_cell", Header: parentHeader, Children: r.convertInlines(doc.Inlines(idx), depth)}
	case parser.FootnoteDefinition:
		return MarkdownNodeDTO{Type: "blockquote", Label: block.Label(), Children: childBlocks()}
	case parser.MathBlock:
		return MarkdownNodeDTO{Type: "code_block", Language: "math", Text: strings.TrimSuffix(doc.Lines(idx), "\n")}
	default: // Paragraph 及兜底Kind
		return MarkdownNodeDTO{Type: "paragraph", Children: r.convertInlines(doc.Inlines(idx), depth)}
	}
}

func (r *markdownRefResolver) convertInlines(inlines []parser.Inline, depth int) []MarkdownNodeDTO {
	return r.convertInlineRange(inlines, 0, len(inlines), depth)
}

func (r *markdownRefResolver) convertInlineRange(inlines []parser.Inline, start, end int, depth int) []MarkdownNodeDTO {
	if depth > maxMarkdownDepth {
		// 超深行内嵌套压平为纯文本，绝不继续递归。
		var flat strings.Builder
		for i := start; i < end; i++ {
			flat.WriteString(inlines[i].Text)
		}
		return []MarkdownNodeDTO{{Type: "text", Text: flat.String()}}
	}
	out := []MarkdownNodeDTO{}
	for i := start; i < end; {
		in := inlines[i]
		childEnd := in.Next
		if childEnd <= i || childEnd > end {
			childEnd = i + 1
		}
		children := func() []MarkdownNodeDTO {
			if i+1 >= childEnd {
				return []MarkdownNodeDTO{}
			}
			return r.convertInlineRange(inlines, i+1, childEnd, depth+1)
		}
		switch in.Kind {
		case parser.Text:
			out = append(out, MarkdownNodeDTO{Type: "text", Text: in.Text})
		case parser.SoftBreak:
			out = append(out, MarkdownNodeDTO{Type: "soft_break"})
		case parser.LineBreak:
			out = append(out, MarkdownNodeDTO{Type: "hard_break"})
		case parser.Code:
			out = append(out, MarkdownNodeDTO{Type: "code", Text: in.Text})
		case parser.Emphasis:
			out = append(out, MarkdownNodeDTO{Type: "em", Children: children()})
		case parser.Strong:
			out = append(out, MarkdownNodeDTO{Type: "strong", Children: children()})
		case parser.Strikethrough:
			out = append(out, MarkdownNodeDTO{Type: "del", Children: children()})
		case parser.HTML:
			// 行内原始 HTML 降级纯文本：Text 原样交给前端以文本节点呈现（h() 文本子节点自动转义）。
			out = append(out, MarkdownNodeDTO{Type: "text", Text: in.Text})
		case parser.Link:
			out = append(out, r.convertLink(in, children()))
		case parser.Image:
			out = append(out, r.convertImage(in, children()))
		default: // Math / FootnoteRef / Mention / Reference 等一律降级纯文本
			text := in.Text
			if in.Kind == parser.FootnoteRef && text != "" {
				text = "[" + text + "]"
			}
			out = append(out, MarkdownNodeDTO{Type: "text", Text: text})
		}
		i = childEnd
	}
	return out
}

func schemeOf(dest string) string {
	trimmed := strings.TrimSpace(dest)
	// 协议嗅探前剔除控制字符，防止 javascript&#x... 或空白混淆绕过。
	compact := strings.Map(func(r rune) rune {
		if r <= ' ' {
			return -1
		}
		return r
	}, trimmed)
	lower := strings.ToLower(compact)
	if loc := mdSchemePattern.FindStringIndex(lower); loc != nil {
		return lower[:loc[1]-1]
	}
	return ""
}

func (r *markdownRefResolver) convertLink(in parser.Inline, children []MarkdownNodeDTO) MarkdownNodeDTO {
	dest := strings.TrimSpace(in.Dest)
	if dest == "" {
		return MarkdownNodeDTO{Type: "text", Text: plainTextOf(children)}
	}
	if strings.HasPrefix(dest, "#") {
		return MarkdownNodeDTO{Type: "link", Dest: dest, Title: in.Title, Children: children}
	}
	if strings.HasPrefix(dest, "//") {
		return MarkdownNodeDTO{Type: "text", Text: plainTextOf(children)}
	}
	switch schemeOf(dest) {
	case "":
		node := MarkdownNodeDTO{Type: "link", Dest: dest, Title: in.Title, Children: children}
		if targetID := r.resolveMarkdownTarget(dest); targetID != "" {
			node.TargetItemID = targetID
		}
		return node
	case "http", "https", "mailto":
		return MarkdownNodeDTO{Type: "link", Dest: dest, Title: in.Title, Children: children}
	default:
		// javascript:/data:/vbscript:/file: 等危险或越权协议：降级纯文本，不生成可点链接。
		return MarkdownNodeDTO{Type: "text", Text: plainTextOf(children)}
	}
}

func (r *markdownRefResolver) convertImage(in parser.Inline, children []MarkdownNodeDTO) MarkdownNodeDTO {
	dest := strings.TrimSpace(in.Dest)
	node := MarkdownNodeDTO{Type: "image", Title: in.Title, Children: children}
	if dest == "" {
		node.Unresolved = true
		return node
	}
	if strings.HasPrefix(dest, "//") {
		node.Dest, node.BlockedExternal = dest, true
		return node
	}
	switch schemeOf(dest) {
	case "":
		if item, ok := r.resolveRelativeItem(dest); ok {
			node.Dest = mediaScheme + "://item/" + item.UID + "?v=" + strconv.FormatInt(r.st.ItemMediaVersion(item), 10)
			return node
		}
		node.Unresolved = true
		return node
	case "http", "https":
		// 远程图片不默认加载：Dest 保留原址供前端提示，BlockedExternal 要求其默认不请求。
		node.Dest, node.BlockedExternal = dest, true
		return node
	default:
		node.BlockedExternal = true
		return node
	}
}

// resolveRelativeItem 把库内相对路径解析为同挂载条目（去除锚点/查询，防 ../ 越出挂载）。
func (r *markdownRefResolver) resolveRelativeItem(dest string) (model.AssetItem, bool) {
	if r.current == nil {
		return model.AssetItem{}, false
	}
	clean := dest
	if idx := strings.IndexAny(clean, "#?"); idx >= 0 {
		clean = clean[:idx]
	}
	clean = strings.TrimSpace(clean)
	if clean == "" || strings.HasPrefix(clean, "/") {
		return model.AssetItem{}, false
	}
	baseDir := path.Dir(strings.Trim(strings.TrimSpace(r.current.RelativePath), "/"))
	if baseDir == "." {
		baseDir = ""
	}
	joined := clean
	if baseDir != "" {
		joined = path.Join(baseDir, clean)
	} else {
		joined = path.Clean(clean)
	}
	if joined == ".." || strings.HasPrefix(joined, "../") {
		return model.AssetItem{}, false
	}
	r.ensureRelIndex()
	item, ok := r.byRelPath[joined]
	return item, ok
}

func (r *markdownRefResolver) ensureRelIndex() {
	if r.indexBuilt || r.current == nil {
		return
	}
	r.indexBuilt = true
	r.byRelPath = make(map[string]model.AssetItem)
	for _, item := range r.st.ReadItemsView() {
		if item.MountUID != r.current.MountUID || item.RelativePath == "" {
			continue
		}
		rel := strings.Trim(path.Clean("/"+strings.Trim(filepathToSlash(item.RelativePath), "/")), "/")
		r.byRelPath[rel] = item
	}
}

func filepathToSlash(p string) string {
	return strings.ReplaceAll(p, "\\", "/")
}

// resolveMarkdownTarget 仅对相对 .md/.markdown 链接附带同挂载目标条目 ID。
func (r *markdownRefResolver) resolveMarkdownTarget(dest string) string {
	clean := dest
	if idx := strings.IndexAny(clean, "#?"); idx >= 0 {
		clean = clean[:idx]
	}
	lower := strings.ToLower(clean)
	if !strings.HasSuffix(lower, ".md") && !strings.HasSuffix(lower, ".markdown") {
		return ""
	}
	if item, ok := r.resolveRelativeItem(dest); ok {
		return item.ID
	}
	return ""
}

func plainTextOf(nodes []MarkdownNodeDTO) string {
	var builder strings.Builder
	var walk func(ns []MarkdownNodeDTO)
	walk = func(ns []MarkdownNodeDTO) {
		for _, n := range ns {
			builder.WriteString(n.Text)
			walk(n.Children)
		}
	}
	walk(nodes)
	return builder.String()
}
