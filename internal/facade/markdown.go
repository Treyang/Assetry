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

const (
	maxRenderMarkdownBytes = 8 * 1024 * 1024
	maxMarkdownDepth       = 64
)

var mdSchemePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.\-]*:`)

func (s *Service) RenderMarkdown(ctx context.Context, req RenderMarkdownRequest) (MarkdownASTDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (MarkdownASTDTO, error) {
		itemID := strings.TrimSpace(req.ItemID)
		var current *model.AssetItem
		if itemID != "" {
			if item, ok := findItem(st, itemID); ok {
				copied := item
				current, itemID = &copied, item.ID
			}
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
	if depth > maxMarkdownDepth {
		return MarkdownNodeDTO{Type: "paragraph", Children: []MarkdownNodeDTO{{Type: "text", Text: strings.TrimSuffix(doc.Lines(idx), "\n")}}}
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
		return MarkdownNodeDTO{Type: "heading", Level: block.Level, Children: r.convertInlineRange(doc.Inlines(idx), 0, len(doc.Inlines(idx)), depth)}
	case parser.ThematicBreak:
		return MarkdownNodeDTO{Type: "thematic_break"}
	case parser.CodeBlock:
		return MarkdownNodeDTO{Type: "code_block", Language: block.Language(), Text: strings.TrimSuffix(doc.Lines(idx), "\n")}
	case parser.HTMLBlock:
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
		if block.Task == parser.Checked {
			node.Task = "checked"
		} else if block.Task == parser.Unchecked {
			node.Task = "unchecked"
		}
		return node
	case parser.Table:
		node := MarkdownNodeDTO{Type: "table", Children: childBlocks()}
		for _, a := range block.Align {
			s := "none"
			if a == parser.AlignLeft {
				s = "left"
			} else if a == parser.AlignCenter {
				s = "center"
			} else if a == parser.AlignRight {
				s = "right"
			}
			node.Align = append(node.Align, s)
		}
		return node
	case parser.TableRow:
		return MarkdownNodeDTO{Type: "table_row", Header: block.Header, Children: childBlocks()}
	case parser.TableCell:
		return MarkdownNodeDTO{Type: "table_cell", Header: parentHeader, Children: r.convertInlineRange(doc.Inlines(idx), 0, len(doc.Inlines(idx)), depth)}
	case parser.FootnoteDefinition:
		return MarkdownNodeDTO{Type: "blockquote", Label: block.Label(), Children: childBlocks()}
	case parser.MathBlock:
		return MarkdownNodeDTO{Type: "code_block", Language: "math", Text: strings.TrimSuffix(doc.Lines(idx), "\n")}
	default:
		in := doc.Inlines(idx)
		return MarkdownNodeDTO{Type: "paragraph", Children: r.convertInlineRange(in, 0, len(in), depth)}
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
		case parser.Text, parser.HTML:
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
		case parser.Link:
			out = append(out, r.convertLink(in, children()))
		case parser.Image:
			out = append(out, r.convertImage(in, children()))
		default:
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
	lower := strings.ToLower(strings.Map(func(r rune) rune {
		if r <= ' ' {
			return -1
		}
		return r
	}, strings.TrimSpace(dest)))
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
	case "":
		return MarkdownNodeDTO{Type: "link", Dest: dest, Title: in.Title, Children: children, TargetItemID: r.resolveMarkdownTarget(dest)}
	case "http", "https", "mailto":
		return MarkdownNodeDTO{Type: "link", Dest: dest, Title: in.Title, Children: children}
	default:
		return MarkdownNodeDTO{Type: "text", Text: plainTextOf(children)}
	}
}

func (r *markdownRefResolver) convertImage(in parser.Inline, children []MarkdownNodeDTO) MarkdownNodeDTO {
	dest, node := strings.TrimSpace(in.Dest), MarkdownNodeDTO{Type: "image", Title: in.Title, Children: children}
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

func (r *markdownRefResolver) resolveRelativeItem(dest string) (model.AssetItem, bool) {
	if r.current == nil {
		return model.AssetItem{}, false
	}
	clean := dest
	if idx := strings.IndexAny(clean, "#?"); idx >= 0 {
		clean = clean[:idx]
	}
	if clean = strings.TrimSpace(clean); clean == "" || strings.HasPrefix(clean, "/") {
		return model.AssetItem{}, false
	}
	baseDir := path.Dir(strings.Trim(strings.TrimSpace(r.current.RelativePath), "/"))
	joined := path.Clean(clean)
	if baseDir != "." && baseDir != "" {
		joined = path.Join(baseDir, clean)
	}
	if joined == ".." || strings.HasPrefix(joined, "../") {
		return model.AssetItem{}, false
	}
	if !r.indexBuilt {
		r.indexBuilt, r.byRelPath = true, make(map[string]model.AssetItem)
		for _, item := range r.st.ReadItemsView() {
			if item.MountUID == r.current.MountUID && item.RelativePath != "" {
				r.byRelPath[strings.Trim(path.Clean("/"+strings.Trim(strings.ReplaceAll(item.RelativePath, "\\", "/"), "/")), "/")] = item
			}
		}
	}
	item, ok := r.byRelPath[joined]
	return item, ok
}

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
