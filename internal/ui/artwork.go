package appui

import (
	"container/list"
	"net/url"
	"os"
	"reflect"
	"sync"

	"assetry/internal/core"
	"github.com/egoist/mygo/ui"
)

const maxBitmapCacheEntries = 200

type bitmapCacheEntry struct {
	key string
	bmp *ui.Bitmap
}

// bitmapCache 缓存已解码的本地位图，按 LRU 上限淘汰最久未访问项并释放像素内存，避免 Metal 每帧重复解码。
type bitmapCache struct {
	mu       sync.Mutex
	maxItems int
	entries  map[string]*list.Element
	order    *list.List // Front 为最近访问，Back 为最久未访问
	decodeFn func(path string) *ui.Bitmap
	onEvict  func(key string, bmp *ui.Bitmap)
}

func newBitmapCache() *bitmapCache {
	return newBitmapCacheWithLimit(maxBitmapCacheEntries)
}

func newBitmapCacheWithLimit(limit int) *bitmapCache {
	if limit <= 0 {
		limit = maxBitmapCacheEntries
	}
	return &bitmapCache{
		maxItems: limit,
		entries:  make(map[string]*list.Element),
		order:    list.New(),
		decodeFn: decodeScaledBitmapFromDisk,
	}
}

func decodeScaledBitmapFromDisk(path string) *ui.Bitmap {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	bmp, err := ui.DecodeBitmapScaled(raw, 960)
	if err != nil {
		return nil
	}
	return bmp
}

func (b *bitmapCache) get(path string) *ui.Bitmap {
	if path == "" {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if elem, ok := b.entries[path]; ok {
		b.order.MoveToFront(elem)
		return elem.Value.(*bitmapCacheEntry).bmp
	}
	decode := b.decodeFn
	if decode == nil {
		decode = decodeScaledBitmapFromDisk
	}
	bmp := decode(path)
	elem := b.order.PushFront(&bitmapCacheEntry{key: path, bmp: bmp})
	b.entries[path] = elem
	for b.order.Len() > b.maxItems {
		oldest := b.order.Back()
		if oldest == nil {
			break
		}
		b.removeElementLocked(oldest)
	}
	return bmp
}

func (b *bitmapCache) evict(path string) {
	if path == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if elem, ok := b.entries[path]; ok {
		b.removeElementLocked(elem)
	}
}

func (b *bitmapCache) clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for b.order.Len() > 0 {
		oldest := b.order.Back()
		if oldest == nil {
			break
		}
		b.removeElementLocked(oldest)
	}
}

func (b *bitmapCache) len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.order.Len()
}

func (b *bitmapCache) removeElementLocked(elem *list.Element) {
	entry := elem.Value.(*bitmapCacheEntry)
	b.order.Remove(elem)
	delete(b.entries, entry.key)
	if entry.bmp != nil {
		entry.bmp.ReleasePixels()
	}
	if b.onEvict != nil {
		b.onEvict(entry.key, entry.bmp)
	}
}

var (
	assetThumbStatusFieldIdx = -1
	assetThumbPathFieldIdx   = -1
	// itemThumbResolver 读取条目的缩略图状态与路径；默认兼容 E 槽合流前后的 AssetItem 结构，测试可替换。
	itemThumbResolver = resolveItemThumbFields
)

func init() {
	t := reflect.TypeOf(core.AssetItem{})
	if f, ok := t.FieldByName("ThumbStatus"); ok && f.Type.Kind() == reflect.String {
		assetThumbStatusFieldIdx = f.Index[0]
	}
	if f, ok := t.FieldByName("ThumbPath"); ok && f.Type.Kind() == reflect.String {
		assetThumbPathFieldIdx = f.Index[0]
	}
}

func resolveItemThumbFields(item core.AssetItem) (core.OCRStatusKind, string) {
	if assetThumbStatusFieldIdx < 0 || assetThumbPathFieldIdx < 0 {
		return "", ""
	}
	v := reflect.ValueOf(item)
	status := core.OCRStatusKind(v.Field(assetThumbStatusFieldIdx).String())
	path := v.Field(assetThumbPathFieldIdx).String()
	return status, path
}

// resolveArtworkBitmap 按「缩略图 ready → 原图解码（仅图片）→ 返回 nil 走类型图标/占位」优先级获取可绘制位图。
func resolveArtworkBitmap(cache *bitmapCache, item core.AssetItem) *ui.Bitmap {
	if item.FileHealth.Missing || cache == nil {
		return nil
	}
	thumbStatus, thumbPath := itemThumbResolver(item)
	if thumbStatus == core.OCRStatusReady && thumbPath != "" {
		if bmp := cache.get(thumbPath); bmp != nil {
			return bmp
		}
	}
	// 次优先：仅图片条目在缩略图尚未就绪时回退解码原图；非图片绝不读原文件解码，避免大文件内存尖峰。
	if (item.Kind == core.AssetKindImage || item.Kind == "") && item.LocalFilePath != "" {
		if bmp := cache.get(item.LocalFilePath); bmp != nil {
			return bmp
		}
	}
	return nil
}

// drawAssetArtwork 绘制统一的缩略图/视觉参考卡：优先渲染就绪缩略图，其次图片原图，缺失态给红底容灾占位，否则绘类型图标/参考样式。
func drawAssetArtwork(c *ui.Context, cache *bitmapCache, item core.AssetItem, width, height float32, compact bool) ui.Element {
	box := ui.Box(c).Size(width, height).Clip()
	if bmp := resolveArtworkBitmap(cache, item); bmp != nil {
		box.Children(func() {
			ui.Image(c, bmp).Size(width, height)
		})
		if item.OCR.Kind == core.OCRStatusProcessing && !compact {
			box.DrawOver(func(p *ui.Painter, r ui.Rect) {
				drawOCRBadge(p, r)
			})
		}
		return box
	}

	box.Draw(func(p *ui.Painter, r ui.Rect) {
		p.Clip(r, 0, func() {
			if item.FileHealth.Missing {
				drawMissingPlaceholder(p, r, compact)
				return
			}
			switch item.MockVisualStyle {
			case core.StyleDarkNotchMock:
				drawDarkNotchArtwork(p, r, compact)
			case core.StyleArchitectureDiagram:
				drawArchitectureArtwork(p, r, compact)
			case core.StyleDataChart:
				drawDataChartArtwork(p, r, compact)
			case core.StyleWarmPhotography:
				drawWarmPhotoArtwork(p, r, compact)
			case core.StyleTypographicQuote:
				drawTypographicQuoteArtwork(p, r, item, compact)
			case core.StyleEditorialPoster:
				drawEditorialPosterArtwork(p, r, compact)
			case core.StyleCodeSnippetShot:
				drawCodeSnippetArtwork(p, r, compact)
			default:
				drawLinkPreviewArtwork(p, r, item, compact)
			}
			if item.OCR.Kind == core.OCRStatusProcessing && !compact {
				drawOCRBadge(p, r)
			}
		})
	})
	return box
}

func drawOCRBadge(p *ui.Painter, r ui.Rect) {
	bw, bh := float32(78), float32(20)
	badge := ui.Rect{X: r.X + r.W - bw - 8, Y: r.Y + 8, W: bw, H: bh}
	p.Fill(badge, ui.RGBA(0, 0, 0, 0.72), 10)
	p.Fill(ui.Rect{X: badge.X + 7, Y: badge.Y + 7, W: 6, H: 6}, ColorNotchTeal, 3)
	p.Text(badge.X+17, badge.Y+4, "OCR 识字中", 10, ColorNotchWhite)
}

func drawMissingPlaceholder(p *ui.Painter, r ui.Rect, compact bool) {
	p.Fill(r, ColorDangerBg, 0)
	p.Stroke(ui.Rect{X: r.X + 6, Y: r.Y + 6, W: r.W - 12, H: r.H - 12}, ColorDangerBorder, 8, 1)
	if compact {
		p.Text(r.X+12, r.Y+r.H/2-6, "原图缺失", 10, ColorDangerAccent)
		return
	}
	p.Text(r.X+16, r.Y+r.H/2-18, "原文件缺失", 13, ColorDangerText)
	p.Text(r.X+16, r.Y+r.H/2+4, "已保留备注与 OCR 文字，点右侧重连", 10.5, ColorDangerAccent)
}

func drawDarkNotchArtwork(p *ui.Painter, r ui.Rect, compact bool) {
	p.FillGradient(r, ui.LinearGradient{
		Angle: 180,
		Stops: []ui.GradientStop{
			{At: 0, Color: ui.Hex("#0F172A")},
			{At: 1, Color: ui.Hex("#1E293B")},
		},
	}, 0)

	nw := r.W * 0.72
	nh := r.H * 0.48
	if compact {
		nw = r.W * 0.70
		nh = r.H * 0.56
	}
	nx := r.X + (r.W-nw)/2
	ny := r.Y + 8
	p.Shadow(ui.Rect{X: nx, Y: ny, W: nw, H: nh}, 10, 0, 4, 12, 0, ColorNotchTeal.Alpha(0.28))
	p.Fill(ui.Rect{X: nx, Y: ny, W: nw, H: nh}, ColorNotchBlack, 10)
	p.Fill(ui.Rect{X: nx + 8, Y: ny + 7, W: 5, H: 5}, ColorNotchTeal, 2.5)
	p.Fill(ui.Rect{X: nx + 18, Y: ny + 8, W: nw * 0.35, H: 3}, ColorNotchWhite.Alpha(0.35), 1.5)

	gap := float32(4)
	cardW := (nw - 16 - gap*2) / 3
	cardH := nh * 0.42
	for i := 0; i < 3; i++ {
		cx := nx + 8 + float32(i)*(cardW+gap)
		p.Fill(ui.Rect{X: cx, Y: ny + nh - cardH - 8, W: cardW, H: cardH}, ui.Hex("#1A1A1A"), 4)
	}
	if !compact {
		p.Text(r.X+12, r.Y+r.H-20, "680 × 252 pt · 200 ms", 10, ColorNotchWhite.Alpha(0.76))
	}
}

func drawArchitectureArtwork(p *ui.Painter, r ui.Rect, compact bool) {
	p.Fill(r, ui.Hex("#F8FAFC"), 0)
	pad := float32(12)
	if compact {
		pad = 6
	}
	topH := float32(26)
	if compact {
		topH = 14
	}
	topRect := ui.Rect{X: r.X + pad, Y: r.Y + pad, W: r.W - pad*2, H: topH}
	p.Fill(topRect, ui.Hex("#E2E8F0"), 6)
	if !compact {
		p.Text(topRect.X+12, topRect.Y+6, "Task Scheduler", 10.5, ui.Hex("#0F172A"))
	} else {
		p.Text(topRect.X+8, topRect.Y+2, "API", 8.5, ui.Hex("#0F172A"))
	}

	midY := topRect.Y + topRect.H + 14
	if compact {
		midY = topRect.Y + topRect.H + 7
	}
	p.Line(r.X+r.W/2, topRect.Y+topRect.H+2, r.X+r.W/2, midY-2, 1.4, ColorTeal)

	labels := []string{"Lock", "Retry", "WAL"}
	gap := float32(6)
	if compact {
		gap = 4
	}
	bw := (r.W - pad*2 - gap*2) / 3
	bh := float32(42)
	if compact {
		bh = 22
	}
	for i, lbl := range labels {
		bx := r.X + pad + float32(i)*(bw+gap)
		br := ui.Rect{X: bx, Y: midY, W: bw, H: bh}
		p.Fill(br, ColorWhite, 6)
		p.Stroke(br, ColorTeal.Alpha(0.5), 6, 1)
		if compact {
			p.Text(br.X+5, br.Y+6, lbl, 8, ui.Hex("#0F172A"))
		} else {
			p.Text(br.X+10, br.Y+14, lbl, 10, ui.Hex("#0F172A"))
		}
	}

	if !compact && midY+bh+36 < r.Y+r.H {
		botRect := ui.Rect{X: r.X + pad, Y: midY + bh + 12, W: r.W - pad*2, H: 26}
		p.Fill(botRect, ColorTeal.Alpha(0.12), 6)
		p.Text(botRect.X+12, botRect.Y+7, "assetry.sqlite · FTS5", 10, ColorTeal)
	}
}

func drawDataChartArtwork(p *ui.Painter, r ui.Rect, compact bool) {
	p.Fill(r, ui.Hex("#F8FAFC"), 0)
	pad := float32(12)
	if compact {
		pad = 6
	}
	topOffset := pad
	if !compact {
		p.Text(r.X+pad, r.Y+pad, "Ablation Study · F1 (%)", 11, ui.Hex("#1E293B"))
		topOffset += 22
	}

	bars := []struct {
		ratio float32
		label string
		color ui.Color
	}{
		{0.56, "Base", ui.Hex("#CBD5E1")},
		{0.72, "+OCR", ui.Hex("#93C5FD")},
		{0.84, "+FTS", ui.Hex("#3B82F6")},
		{0.96, "Ours", ColorTeal},
	}

	bottomPad := float32(22)
	if compact {
		bottomPad = 6
	}
	availH := r.H - topOffset - bottomPad
	if availH < 12 {
		availH = 12
	}
	gap := float32(8)
	if compact {
		gap = 4
	}
	bw := (r.W - pad*2 - gap*3) / 4
	for i, bar := range bars {
		bh := availH * bar.ratio
		bx := r.X + pad + float32(i)*(bw+gap)
		by := r.Y + topOffset + (availH - bh)
		p.Fill(ui.Rect{X: bx, Y: by, W: bw, H: bh}, bar.color, 4)
		if !compact {
			p.Text(bx+2, r.Y+r.H-17, bar.label, 9.5, ui.Hex("#64748B"))
		}
	}
}

func drawWarmPhotoArtwork(p *ui.Painter, r ui.Rect, compact bool) {
	p.FillGradient(r, ui.LinearGradient{
		Angle: 135,
		Stops: []ui.GradientStop{
			{At: 0, Color: ui.Hex("#FDE68A")},
			{At: 0.52, Color: ui.Hex("#F59E0B")},
			{At: 1, Color: ui.Hex("#92400E")},
		},
	}, 0)
	sun := r.W * 0.42
	p.Fill(ui.Rect{X: r.X + r.W*0.14, Y: r.Y + r.H*0.12, W: sun, H: sun}, ColorNotchWhite.Alpha(0.28), sun/2)
	bandH := r.H * 0.24
	p.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - bandH, W: r.W, H: bandH}, ui.Hex("#78350F").Alpha(0.55), 0)
	if !compact {
		p.Text(r.X+12, r.Y+r.H-bandH+12, "RAW · 35mm f/2.0", 10, ColorNotchWhite.Alpha(0.88))
	}
}

func drawTypographicQuoteArtwork(p *ui.Painter, r ui.Rect, item core.AssetItem, compact bool) {
	p.Fill(r, ui.Hex("#FAFAF9"), 0)
	accent := ui.Hex(item.AccentHex)
	pad := float32(12)
	if compact {
		pad = 6
	}
	p.Fill(ui.Rect{X: r.X + pad, Y: r.Y + pad, W: 14, H: 3}, accent, 1.5)
	if !compact {
		badge := ui.Rect{X: r.X + r.W - 60, Y: r.Y + pad - 2, W: 48, H: 16}
		p.Fill(badge, accent.Alpha(0.12), 8)
		p.Text(badge.X+7, badge.Y+3, "PROMPT", 9, accent)
	}
	body := item.Note
	if body == "" {
		body = item.Title
	}
	fontSize := float32(11.2)
	textY := r.Y + pad + 18
	if compact {
		fontSize = 8.5
		textY = r.Y + pad + 8
	}
	p.RichText(r.X+pad, textY, r.W-pad*2, ui.Span{
		Text:  body,
		Size:  fontSize,
		Color: ui.Hex("#1F2937"),
	})
}

func drawEditorialPosterArtwork(p *ui.Painter, r ui.Rect, compact bool) {
	p.Fill(r, ui.Hex("#18181B"), 0)
	pad := float32(14)
	dot := float32(26)
	if compact {
		pad = 6
		dot = 12
	}
	p.Fill(ui.Rect{X: r.X + pad, Y: r.Y + pad, W: dot, H: dot}, ui.Hex("#DC2626"), dot/2)
	if !compact {
		p.Text(r.X+r.W-pad-18, r.Y+pad+4, "09", 12, ColorNotchWhite.Alpha(0.65))
		p.Text(r.X+pad, r.Y+r.H-88, "SWISS", 22, ColorNotchWhite)
		p.Text(r.X+pad, r.Y+r.H-62, "GRID", 22, ColorNotchWhite)
		p.Fill(ui.Rect{X: r.X + pad, Y: r.Y + r.H - 32, W: r.W - pad*2, H: 1}, ColorNotchWhite.Alpha(0.28), 0)
		p.Text(r.X+pad, r.Y+r.H-22, "MARGIN 24PT · 12 COL", 9, ColorNotchWhite.Alpha(0.65))
	} else {
		p.Text(r.X+pad, r.Y+r.H-22, "SWISS", 11, ColorNotchWhite)
	}
}

func drawCodeSnippetArtwork(p *ui.Painter, r ui.Rect, compact bool) {
	p.Fill(r, ui.Hex("#0F172A"), 0)
	pad := float32(12)
	if compact {
		pad = 6
	}
	p.Fill(ui.Rect{X: r.X + pad, Y: r.Y + pad, W: 5, H: 5}, ui.Hex("#EF4444"), 2.5)
	p.Fill(ui.Rect{X: r.X + pad + 9, Y: r.Y + pad, W: 5, H: 5}, ui.Hex("#F59E0B"), 2.5)
	p.Fill(ui.Rect{X: r.X + pad + 18, Y: r.Y + pad, W: 5, H: 5}, ui.Hex("#10B981"), 2.5)

	code := "CREATE VIRTUAL TABLE items_fts\nUSING fts5(title, note, ocr,\n  tokenize='unicode61');"
	fontSize := float32(10)
	if compact {
		fontSize = 7.5
	}
	p.RichText(r.X+pad, r.Y+pad+14, r.W-pad*2, ui.Span{
		Text:  code,
		Size:  fontSize,
		Color: ui.Hex("#A7F3D0"),
	})
}

func drawLinkPreviewArtwork(p *ui.Painter, r ui.Rect, item core.AssetItem, compact bool) {
	p.FillGradient(r, ui.LinearGradient{
		Angle: 145,
		Stops: []ui.GradientStop{
			{At: 0, Color: ui.Hex("#EFF6FF")},
			{At: 1, Color: ColorWhite},
		},
	}, 0)
	accent := ui.Hex(item.AccentHex)
	pad := float32(12)
	if compact {
		pad = 6
	}
	host := "本地记录"
	if item.SourceURL != "" {
		if u, err := url.Parse(item.SourceURL); err == nil && u.Host != "" {
			host = u.Host
		}
	}
	p.Fill(ui.Rect{X: r.X + pad, Y: r.Y + pad + 2, W: 8, H: 8}, accent, 4)
	p.Text(r.X+pad+13, r.Y+pad, host, 9.5, ui.Hex("#475569"))

	titleSize := float32(12)
	if compact {
		titleSize = 9
	}
	titleSpan := ui.Span{
		Text:   item.Title,
		Size:   titleSize,
		Weight: 600,
		Color:  ui.Hex("#0F172A"),
	}
	_, titleH := p.RichText(r.X+pad, r.Y+pad+18, r.W-pad*2, titleSpan)
	noteY := r.Y + pad + 18 + titleH + 6
	if !compact && item.Note != "" && noteY+16 < r.Y+r.H {
		p.RichText(r.X+pad, noteY, r.W-pad*2, ui.Span{
			Text:  item.Note,
			Size:  10.5,
			Color: ui.Hex("#64748B"),
		})
	}
}
