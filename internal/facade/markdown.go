package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/model"
	"context"
	"fmt"
	"github.com/egoist/mygo/ui/markdown/parser"
	"io"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
)

type (
	MarkdownASTDTO struct {
		ItemID string          `json:"itemId"`
		Root   MarkdownNodeDTO `json:"root"`
	}
	MarkdownNodeDTO struct {
		Type            string            `json:"type"`
		Children        []MarkdownNodeDTO `json:"children,omitempty"`
		Text            string            `json:"text,omitempty"`
		Level           int               `json:"level,omitempty"`
		Language        string            `json:"language,omitempty"`
		Ordered         bool              `json:"ordered,omitempty"`
		Start           int               `json:"start,omitempty"`
		Task            string            `json:"task,omitempty"`
		Header          bool              `json:"header,omitempty"`
		Alert           string            `json:"alert,omitempty"`
		Align           []string          `json:"align,omitempty"`
		Label           string            `json:"label,omitempty"`
		Dest            string            `json:"dest,omitempty"`
		Title           string            `json:"title,omitempty"`
		BlockedExternal bool              `json:"blockedExternal,omitempty"`
		Unresolved      bool              `json:"unresolved,omitempty"`
		TargetItemID    string            `json:"targetItemId,omitempty"`
	}
	RenderMarkdownRequest struct {
		ItemID  string  `json:"itemId"`
		Content *string `json:"content,omitempty"`
	}
	markdownRefResolver struct {
		st         *core.LibraryStore
		current    *model.AssetItem
		byRelPath  map[string]model.AssetItem
		indexBuilt bool
	}
)

const maxRenderMarkdownBytes, maxMarkdownDepth = 8 * 1024 * 1024, 64

var (
	mdSchemePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.\-]*:`)
	mdAlignNames    = map[parser.Align]string{parser.AlignLeft: "left", parser.AlignCenter: "center", parser.AlignRight: "right"}
	mdInlineSimple  = map[parser.InlineKind]string{parser.SoftBreak: "soft_break", parser.LineBreak: "hard_break", parser.Emphasis: "em", parser.Strong: "strong", parser.Strikethrough: "del"}
)

func (s *Service) RenderMarkdown(ctx context.Context, req RenderMarkdownRequest) (MarkdownASTDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (MarkdownASTDTO, error) {
		itemID := strings.TrimSpace(req.ItemID)
		var current *model.AssetItem
		if item, ok := findItem(st, itemID); ok {
			current, itemID = &item, item.ID
		}
		var content string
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
			file, err := os.Open(absPath)
			if err != nil {
				return MarkdownASTDTO{}, fmt.Errorf("读取文档正文失败：%w", err)
			}
			defer file.Close()
			if info, err := file.Stat(); err != nil {
				return MarkdownASTDTO{}, fmt.Errorf("读取文档正文失败：%w", err)
			} else if info.Size() > maxRenderMarkdownBytes {
				return MarkdownASTDTO{}, fmt.Errorf("文档超过 %d 字节上限，无法渲染预览", maxRenderMarkdownBytes)
			}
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
		resolver, root := &markdownRefResolver{st: st, current: current}, MarkdownNodeDTO{Type: "root", Children: []MarkdownNodeDTO{}}
		for childIdx := range doc.Children(0) {
			root.Children = append(root.Children, resolver.convertBlock(doc, childIdx, false, 0))
		}
		return MarkdownASTDTO{ItemID: itemID, Root: root}, nil
	})
}
func (r *markdownRefResolver) convertBlock(doc *parser.Document, idx int, parentHeader bool, depth int) MarkdownNodeDTO {
	block := doc.Block(idx)
	if block == nil {
		return MarkdownNodeDTO{Type: "paragraph"}
	}
	rawText := func() string { return strings.TrimSuffix(doc.Lines(idx), "\n") }
	if depth > maxMarkdownDepth {
		return MarkdownNodeDTO{Type: "paragraph", Children: []MarkdownNodeDTO{{Type: "text", Text: rawText()}}}
	}
	inlines := func() []MarkdownNodeDTO { in := doc.Inlines(idx); return r.convertInlineRange(in, 0, len(in), depth) }
	childBlocks := func() []MarkdownNodeDTO {
		out := []MarkdownNodeDTO{}
		for childIdx := range doc.Children(idx) {
			out = append(out, r.convertBlock(doc, childIdx, block.Header && block.Kind == parser.TableRow, depth+1))
		}
		return out
	}
	switch block.Kind {
	case parser.Heading:
		return MarkdownNodeDTO{Type: "heading", Level: block.Level, Children: inlines()}
	case parser.ThematicBreak:
		return MarkdownNodeDTO{Type: "thematic_break"}
	case parser.CodeBlock, parser.MathBlock:
		return MarkdownNodeDTO{Type: "code_block", Language: pick(block.Kind == parser.MathBlock, "math", block.Language()), Text: rawText()}
	case parser.HTMLBlock:
		return MarkdownNodeDTO{Type: "paragraph", Children: []MarkdownNodeDTO{{Type: "text", Text: rawText()}}}
	case parser.Quote:
		if block.Alert != parser.NoAlert {
			return MarkdownNodeDTO{Type: "alert", Alert: strings.ToLower(block.Alert.String()), Children: childBlocks()}
		}
		return MarkdownNodeDTO{Type: "blockquote", Children: childBlocks()}
	case parser.List:
		return MarkdownNodeDTO{Type: "list", Ordered: block.Ordered, Start: block.Number, Children: childBlocks()}
	case parser.Item:
		return MarkdownNodeDTO{Type: "list_item", Task: pick(block.Task == parser.Checked, "checked", pick(block.Task == parser.Unchecked, "unchecked", "")), Children: childBlocks()}
	case parser.Table:
		return MarkdownNodeDTO{Type: "table", Align: mapSlice(block.Align, func(a parser.Align) string { return nonEmpty(mdAlignNames[a], "none") }), Children: childBlocks()}
	case parser.TableRow:
		return MarkdownNodeDTO{Type: "table_row", Header: block.Header, Children: childBlocks()}
	case parser.TableCell:
		return MarkdownNodeDTO{Type: "table_cell", Header: parentHeader, Children: inlines()}
	case parser.FootnoteDefinition:
		return MarkdownNodeDTO{Type: "blockquote", Label: block.Label(), Children: childBlocks()}
	default:
		return MarkdownNodeDTO{Type: "paragraph", Children: inlines()}
	}
}
func (r *markdownRefResolver) convertInlineRange(inlines []parser.Inline, start, end, depth int) []MarkdownNodeDTO {
	if depth > maxMarkdownDepth {
		var flat strings.Builder
		for i := start; i < end; i++ {
			flat.WriteString(inlines[i].Text)
		}
		return []MarkdownNodeDTO{{Type: "text", Text: flat.String()}}
	}
	out := []MarkdownNodeDTO{}
	for i := start; i < end; {
		in, childEnd := inlines[i], inlines[i].Next
		when(childEnd <= i || childEnd > end, func() { childEnd = i + 1 })
		children := func() []MarkdownNodeDTO {
			if i+1 >= childEnd {
				return []MarkdownNodeDTO{}
			}
			return r.convertInlineRange(inlines, i+1, childEnd, depth+1)
		}
		switch in.Kind {
		case parser.Text, parser.HTML, parser.Code:
			out = append(out, MarkdownNodeDTO{Type: pick(in.Kind == parser.Code, "code", "text"), Text: in.Text})
		case parser.SoftBreak, parser.LineBreak:
			out = append(out, MarkdownNodeDTO{Type: mdInlineSimple[in.Kind]})
		case parser.Emphasis, parser.Strong, parser.Strikethrough:
			out = append(out, MarkdownNodeDTO{Type: mdInlineSimple[in.Kind], Children: children()})
		case parser.Link:
			out = append(out, r.convertLink(in, children()))
		case parser.Image:
			out = append(out, r.convertImage(in, children()))
		default:
			out = append(out, MarkdownNodeDTO{Type: "text", Text: pick(in.Kind == parser.FootnoteRef && in.Text != "", "["+in.Text+"]", in.Text)})
		}
		i = childEnd
	}
	return out
}
func schemeOf(dest string) string {
	lower := strings.ToLower(strings.Map(func(r rune) rune { return pick(r <= ' ', rune(-1), r) }, strings.TrimSpace(dest)))
	if loc := mdSchemePattern.FindStringIndex(lower); loc != nil {
		return lower[:loc[1]-1]
	}
	return ""
}
func (r *markdownRefResolver) convertLink(in parser.Inline, children []MarkdownNodeDTO) MarkdownNodeDTO {
	dest := strings.TrimSpace(in.Dest)
	if dest == "" || strings.HasPrefix(dest, "//") {
		return MarkdownNodeDTO{Type: "text", Text: plainTextOf(children)}
	}
	if strings.HasPrefix(dest, "#") {
		return MarkdownNodeDTO{Type: "link", Dest: dest, Title: in.Title, Children: children}
	}
	switch schemeOf(dest) {
	case "http", "https", "mailto":
		return MarkdownNodeDTO{Type: "link", Dest: dest, Title: in.Title, Children: children}
	case "":
		return MarkdownNodeDTO{Type: "link", Dest: dest, Title: in.Title, TargetItemID: r.resolveMarkdownTarget(dest), Children: children}
	default:
		return MarkdownNodeDTO{Type: "text", Text: plainTextOf(children)}
	}
}
func (r *markdownRefResolver) convertImage(in parser.Inline, children []MarkdownNodeDTO) MarkdownNodeDTO {
	dest, node := strings.TrimSpace(in.Dest), MarkdownNodeDTO{Type: "image", Text: plainTextOf(children), Title: in.Title}
	if dest == "" || strings.HasPrefix(dest, "//") {
		node.Unresolved = true
		return node
	}
	switch schemeOf(dest) {
	case "":
		if item, ok := r.resolveRelativeItem(dest); ok && item.UID != "" {
			node.Dest = mediaScheme + "://item/" + item.UID + "?v=" + strconv.FormatInt(r.st.ItemMediaVersion(item), 10)
		} else {
			node.Unresolved = true
		}
	case "http", "https":
		node.Dest, node.BlockedExternal = dest, true
	default:
		node.BlockedExternal = true
	}
	return node
}
func stripFragQuery(dest string) string {
	if idx := strings.IndexAny(dest, "#?"); idx >= 0 {
		return dest[:idx]
	}
	return dest
}
func (r *markdownRefResolver) resolveRelativeItem(dest string) (model.AssetItem, bool) {
	if r.current == nil {
		return model.AssetItem{}, false
	}
	clean := strings.TrimSpace(stripFragQuery(dest))
	if clean == "" || strings.HasPrefix(clean, "/") {
		return model.AssetItem{}, false
	}
	baseDir, joined := path.Dir(strings.Trim(strings.TrimSpace(r.current.RelativePath), "/")), path.Clean(clean)
	when(baseDir != "." && baseDir != "", func() { joined = path.Join(baseDir, clean) })
	if joined == ".." || strings.HasPrefix(joined, "../") {
		return model.AssetItem{}, false
	}
	if !r.indexBuilt {
		r.indexBuilt, r.byRelPath = true, make(map[string]model.AssetItem)
		for _, item := range r.st.ReadItemsView() {
			when(item.MountUID == r.current.MountUID && item.RelativePath != "", func() {
				r.byRelPath[strings.Trim(path.Clean("/"+strings.Trim(strings.ReplaceAll(item.RelativePath, "\\", "/"), "/")), "/")] = item
			})
		}
	}
	item, ok := r.byRelPath[joined]
	return item, ok
}
func (r *markdownRefResolver) resolveMarkdownTarget(dest string) string {
	if lower := strings.ToLower(stripFragQuery(dest)); strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown") {
		if item, ok := r.resolveRelativeItem(dest); ok {
			return item.ID
		}
	}
	return ""
}
func plainTextOf(nodes []MarkdownNodeDTO) string {
	var b strings.Builder
	var walk func([]MarkdownNodeDTO)
	walk = func(ns []MarkdownNodeDTO) {
		for _, n := range ns {
			b.WriteString(n.Text)
			walk(n.Children)
		}
	}
	walk(nodes)
	return b.String()
}
