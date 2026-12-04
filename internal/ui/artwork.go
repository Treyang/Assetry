package appui

import (
	"container/list"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"

	"assetry/internal/core/model"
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
	t := reflect.TypeOf(model.AssetItem{})
	if f, ok := t.FieldByName("ThumbStatus"); ok && f.Type.Kind() == reflect.String {
		assetThumbStatusFieldIdx = f.Index[0]
	}
	if f, ok := t.FieldByName("ThumbPath"); ok && f.Type.Kind() == reflect.String {
		assetThumbPathFieldIdx = f.Index[0]
	}
}

func resolveItemThumbFields(item model.AssetItem) (model.OCRStatusKind, string) {
	if assetThumbStatusFieldIdx < 0 || assetThumbPathFieldIdx < 0 {
		return "", ""
	}
	v := reflect.ValueOf(item)
	status := model.OCRStatusKind(v.Field(assetThumbStatusFieldIdx).String())
	path := v.Field(assetThumbPathFieldIdx).String()
	return status, path
}

// resolveArtworkBitmap 按「缩略图 ready → 原图解码（仅图片）→ 返回 nil 走类型图标/占位」优先级获取可绘制位图。
func resolveArtworkBitmap(cache *bitmapCache, item model.AssetItem) *ui.Bitmap {
	if item.FileHealth.Missing || cache == nil {
		return nil
	}
	thumbStatus, thumbPath := itemThumbResolver(item)
	if thumbStatus == model.OCRStatusReady && thumbPath != "" {
		if bmp := cache.get(thumbPath); bmp != nil {
			return bmp
		}
	}
	// 次优先：仅图片条目在缩略图尚未就绪时回退解码原图；非图片绝不读原文件解码，避免大文件内存尖峰。
	if (item.Kind == model.AssetKindImage || item.Kind == "") && item.LocalFilePath != "" {
		if bmp := cache.get(item.LocalFilePath); bmp != nil {
			return bmp
		}
	}
	return nil
}

// drawAssetArtwork 绘制统一的缩略图/视觉参考卡：优先渲染就绪缩略图，其次图片原图，缺失态给红底容灾占位，否则绘类型图标/参考样式。
// 等价于 drawAssetArtworkFitted(..., cover=false)：默认 Contain 完整无裁切，向后兼容既有调用方。
func drawAssetArtwork(c *ui.Context, cache *bitmapCache, item model.AssetItem, width, height float32, compact bool) ui.Element {
	return drawAssetArtworkFitted(c, cache, item, width, height, compact, false)
}

// drawAssetArtworkFitted 在 drawAssetArtwork 基础上支持两种铺放策略：
//   - cover=true（画廊卡片 & 缩略图小块）：Cover 满幅铺满裁切；竖长图（宽高比 < 0.72，如长截图）
//     智能锚定顶部偏上，优先露出标题头部，其余居中；
//   - cover=false（详情页大图 & Quick Look）：Contain 完整无裁切。
func drawAssetArtworkFitted(c *ui.Context, cache *bitmapCache, item model.AssetItem, width, height float32, compact, cover bool) ui.Element {
	box := ui.Box(c).Size(width, height).Clip()
	if bmp := resolveArtworkBitmap(cache, item); bmp != nil {
		box.Children(func() {
			if cover {
				posY := float32(0.5)
				if bw, bh := bmp.Size(); bh > 0 && float32(bw)/float32(bh) < 0.72 {
					posY = 0.08
				}
				ui.Image(c, bmp).Size(width, height).Fit(ui.Cover).ObjectPosition(0.5, posY)
			} else {
				ui.Image(c, bmp).Size(width, height).Fit(ui.Contain)
			}
		})
		if item.OCR.Kind == model.OCRStatusProcessing && !compact {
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
			switch cardStyle(item) {
			case StyleDarkNotchMock:
				drawDarkNotchArtwork(p, r, compact)
			case StyleArchitectureDiagram:
				drawArchitectureArtwork(p, r, compact)
			case StyleDataChart:
				drawDataChartArtwork(p, r, compact)
			case StyleWarmPhotography:
				drawWarmPhotoArtwork(p, r, compact)
			case StyleTypographicQuote:
				drawTypographicQuoteArtwork(p, r, item, compact)
			case StyleEditorialPoster:
				drawEditorialPosterArtwork(p, r, compact)
			case StyleCodeSnippetShot:
				drawCodeSnippetArtwork(p, r, compact)
			default:
				drawLinkPreviewArtwork(p, r, item, compact)
			}
			if item.OCR.Kind == model.OCRStatusProcessing && !compact {
				drawOCRBadge(p, r)
			}
		})
	})
	return box
}

// drawXPostCoverArtwork 渲染画廊 X 帖子组卡封面（已拍板 U1/C1 风格）：
// 有位图时走 Cover 满幅铺满；无位图时按视频帖 / 纯文字帖分别绘制统一暖色封面，不叠加角标。
func drawXPostCoverArtwork(c *ui.Context, cache *bitmapCache, group model.ItemGroup, width, height float32, compact bool) ui.Element {
	item := group.Cover
	if resolveArtworkBitmap(cache, item) != nil {
		return drawAssetArtworkFitted(c, cache, item, width, height, compact, true)
	}

	box := ui.Box(c).Size(width, height).Clip()
	post := model.ParseGroupPost(group)
	handleLabel := "x.com"
	if handle := strings.TrimSpace(post.AuthorHandle); handle != "" {
		handleLabel = "@" + handle
	}
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		p.Clip(r, 0, func() {
			if group.HasVideo {
				drawXPostVideoCover(p, r, handleLabel, compact)
			} else {
				drawXPostTextCover(p, r, handleLabel, post, group, compact)
			}
		})
	})
	return box
}

// drawXPostHandleBadge 绘制封面左上角统一的 X 蓝点 + @handle 轻量标识（按底面明暗传入文字色）。
func drawXPostHandleBadge(p *ui.Painter, r ui.Rect, handleLabel string, textColor ui.Color, compact bool) {
	pad, dot, fontSize := float32(10), float32(7), float32(10.5)
	if compact {
		pad, dot, fontSize = 6, 5, 8.5
	}
	cx, cy := r.X+pad+dot/2, r.Y+pad+dot/2
	p.Fill(ui.Rect{X: cx - dot/2, Y: cy - dot/2, W: dot, H: dot}, ui.Hex("#1D9BF0"), dot/2)
	p.Text(cx+dot/2+5, r.Y+pad-1, handleLabel, fontSize, textColor)
}

// drawXPostVideoCover 绘制无封面图的视频帖封面：暖炭黑渐变底 + handle 标识 + 居中播放徽标。
func drawXPostVideoCover(p *ui.Painter, r ui.Rect, handleLabel string, compact bool) {
	p.FillGradient(r, ui.LinearGradient{
		Angle: 180,
		Stops: []ui.GradientStop{
			{At: 0, Color: ColorNotchInputBg},
			{At: 1, Color: ColorNotchCard},
		},
	}, 0)
	drawXPostHandleBadge(p, r, handleLabel, ColorNotchWhite.Alpha(0.88), compact)

	badge := float32(44)
	if compact {
		badge = 30
	}
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	p.Fill(ui.Rect{X: cx - badge/2, Y: cy - badge/2, W: badge, H: badge}, ColorNotchBlack.Alpha(0.5), badge/2)
	s := badge * 0.32
	tri := &ui.Path{}
	tri.MoveTo(cx-s*0.45, cy-s*0.58)
	tri.LineTo(cx-s*0.45, cy+s*0.58)
	tri.LineTo(cx+s*0.62, cy)
	tri.Close()
	p.FillPath(tri, ColorNotchWhite)
}

// drawXPostTextCover 绘制无封面图的纯文字帖封面：暖纸渐变底 + handle 标识 + 居中短横线装饰 + 精炼微摘录。
func drawXPostTextCover(p *ui.Painter, r ui.Rect, handleLabel string, post model.ExternalPostContent, group model.ItemGroup, compact bool) {
	p.FillGradient(r, ui.LinearGradient{
		Angle: 180,
		Stops: []ui.GradientStop{
			{At: 0, Color: ColorPaper},
			{At: 1, Color: ColorSurface},
		},
	}, 0)
	drawXPostHandleBadge(p, r, handleLabel, ColorTextMuted, compact)

	pad, dashW, fontSize := float32(16), float32(28), float32(12.5)
	if compact {
		pad, dashW, fontSize = 8, 16, 9.5
	}
	cx := r.X + r.W/2
	dashY := r.Y + r.H*0.38
	p.Fill(ui.Rect{X: cx - dashW/2, Y: dashY, W: dashW, H: 2}, ColorAccent.Alpha(0.45), 1)

	excerpt := xPostCoverExcerpt(post, group)
	p.RichText(r.X+pad, dashY+10, r.W-pad*2, ui.Span{
		Text:  excerpt,
		Size:  fontSize,
		Color: ColorTextSecondary,
	})
}

// xPostCoverExcerpt 从清洗后的正文（去链接、折叠空白）取前约 32 rune 的 1 句精炼微摘录（稳保 ≤ 2 行），
// 绝不塞 @handle 头行或整屏长文；正文为空或清洗后为空时回退到组卡展示标题。
func xPostCoverExcerpt(post model.ExternalPostContent, group model.ItemGroup) string {
	fields := strings.Fields(strings.TrimSpace(post.Text))
	cleaned := make([]string, 0, len(fields))
	for _, f := range fields {
		if strings.HasPrefix(f, "http://") || strings.HasPrefix(f, "https://") {
			continue
		}
		cleaned = append(cleaned, f)
	}
	text := strings.TrimSpace(strings.Join(cleaned, " "))
	if text == "" {
		return model.DisplayTitleForGroup(group)
	}
	runes := []rune(text)
	if len(runes) <= 32 {
		return text
	}
	return strings.TrimSpace(string(runes[:31])) + "…"
}

func drawOCRBadge(p *ui.Painter, r ui.Rect) {
	bw, bh := float32(56), float32(20)
	badge := ui.Rect{X: r.X + r.W - bw - 8, Y: r.Y + 8, W: bw, H: bh}
	p.Fill(badge, ColorNotchBlack.Alpha(0.84), 10)
	p.Fill(ui.Rect{X: badge.X + 7, Y: badge.Y + 7, W: 6, H: 6}, ColorNotchAccent, 3)
	p.Text(badge.X+17, badge.Y+4, "识字中", 10, ColorNotchWhite)
}

func drawMissingPlaceholder(p *ui.Painter, r ui.Rect, compact bool) {
	p.Fill(r, ColorDangerBg, 0)
	p.Stroke(ui.Rect{X: r.X + 6, Y: r.Y + 6, W: r.W - 12, H: r.H - 12}, ColorDangerBorder, 8, 1)
	if compact {
		p.Text(r.X+12, r.Y+r.H/2-6, "文件缺失", 10, ColorDangerAccent)
		return
	}
	p.Text(r.X+16, r.Y+r.H/2-18, "原文件已找不到", 13, ColorDangerText)
	p.Text(r.X+16, r.Y+r.H/2+4, "可在右侧重新定位", 10.5, ColorDangerAccent)
}

func drawDarkNotchArtwork(p *ui.Painter, r ui.Rect, compact bool) {
	p.FillGradient(r, ui.LinearGradient{
		Angle: 180,
		Stops: []ui.GradientStop{
			{At: 0, Color: ColorNotchInputBg},
			{At: 1, Color: ColorNotchCard},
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
	p.Shadow(ui.Rect{X: nx, Y: ny, W: nw, H: nh}, 10, 0, 4, 12, 0, ColorNotchAccent.Alpha(0.28))
	p.Fill(ui.Rect{X: nx, Y: ny, W: nw, H: nh}, ColorNotchBlack, 10)
	p.Fill(ui.Rect{X: nx + 8, Y: ny + 7, W: 5, H: 5}, ColorNotchAccent, 2.5)
	p.Fill(ui.Rect{X: nx + 18, Y: ny + 8, W: nw * 0.35, H: 3}, ColorNotchWhite.Alpha(0.35), 1.5)

	gap := float32(4)
	cardW := (nw - 16 - gap*2) / 3
	cardH := nh * 0.42
	for i := 0; i < 3; i++ {
		cx := nx + 8 + float32(i)*(cardW+gap)
		p.Fill(ui.Rect{X: cx, Y: ny + nh - cardH - 8, W: cardW, H: cardH}, ColorNotchCard, 4)
	}
	if !compact {
		p.Text(r.X+12, r.Y+r.H-20, "680 × 252 pt · 200 ms", 10, ColorNotchMuted)
	}
}

func drawArchitectureArtwork(p *ui.Painter, r ui.Rect, compact bool) {
	p.Fill(r, ColorPaper, 0)
	pad := float32(12)
	if compact {
		pad = 6
	}
	topH := float32(26)
	if compact {
		topH = 14
	}
	topRect := ui.Rect{X: r.X + pad, Y: r.Y + pad, W: r.W - pad*2, H: topH}
	p.Fill(topRect, ColorSoft, 6)
	if !compact {
		p.Text(topRect.X+12, topRect.Y+6, "Task Scheduler", 10.5, ColorInk)
	} else {
		p.Text(topRect.X+8, topRect.Y+2, "API", 8.5, ColorInk)
	}

	midY := topRect.Y + topRect.H + 14
	if compact {
		midY = topRect.Y + topRect.H + 7
	}
	p.Line(r.X+r.W/2, topRect.Y+topRect.H+2, r.X+r.W/2, midY-2, 1.4, ColorAccent)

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
		p.Fill(br, ColorSurface, 6)
		p.Stroke(br, ColorAccent.Alpha(0.45), 6, 1)
		if compact {
			p.Text(br.X+5, br.Y+6, lbl, 8, ColorInk)
		} else {
			p.Text(br.X+10, br.Y+14, lbl, 10, ColorInk)
		}
	}

	if !compact && midY+bh+36 < r.Y+r.H {
		botRect := ui.Rect{X: r.X + pad, Y: midY + bh + 12, W: r.W - pad*2, H: 26}
		p.Fill(botRect, ColorAccentSoft, 6)
		p.Text(botRect.X+12, botRect.Y+7, "assetry.sqlite · FTS5", 10, ColorAccent)
	}
}

func drawDataChartArtwork(p *ui.Painter, r ui.Rect, compact bool) {
	p.Fill(r, ColorPaper, 0)
	pad := float32(12)
	if compact {
		pad = 6
	}
	topOffset := pad
	if !compact {
		p.Text(r.X+pad, r.Y+pad, "Ablation Study · F1 (%)", 11, ColorInk)
		topOffset += 22
	}

	bars := []struct {
		ratio float32
		label string
		color ui.Color
	}{
		{0.56, "Base", ColorLine},
		{0.72, "+OCR", ColorOnline.Alpha(0.75)},
		{0.84, "+FTS", ColorNotchAccent},
		{0.96, "Ours", ColorAccent},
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
			p.Text(bx+2, r.Y+r.H-17, bar.label, 9.5, ColorMuted)
		}
	}
}

func drawWarmPhotoArtwork(p *ui.Painter, r ui.Rect, compact bool) {
	p.FillGradient(r, ui.LinearGradient{
		Angle: 135,
		Stops: []ui.GradientStop{
			{At: 0, Color: ColorWarnBg},
			{At: 0.52, Color: ColorNotchAccent},
			{At: 1, Color: ColorAccent},
		},
	}, 0)
	sun := r.W * 0.42
	p.Fill(ui.Rect{X: r.X + r.W*0.14, Y: r.Y + r.H*0.12, W: sun, H: sun}, ColorNotchWhite.Alpha(0.32), sun/2)
	bandH := r.H * 0.24
	p.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - bandH, W: r.W, H: bandH}, ColorInk.Alpha(0.45), 0)
	if !compact {
		p.Text(r.X+12, r.Y+r.H-bandH+12, "RAW · 35mm f/2.0", 10, ColorNotchWhite.Alpha(0.92))
	}
}

func drawTypographicQuoteArtwork(p *ui.Painter, r ui.Rect, item model.AssetItem, compact bool) {
	p.Fill(r, ColorPaper, 0)
	accent := ui.Hex(cardAccent(item))
	pad := float32(12)
	if compact {
		pad = 6
	}
	p.Fill(ui.Rect{X: r.X + pad, Y: r.Y + pad, W: 14, H: 3}, accent, 1.5)
	body := item.Note
	if body == "" {
		body = item.Title
	}
	fontSize := float32(11.2)
	textY := r.Y + pad + 14
	if compact {
		fontSize = 8.5
		textY = r.Y + pad + 8
	}
	p.RichText(r.X+pad, textY, r.W-pad*2, ui.Span{
		Text:  body,
		Size:  fontSize,
		Color: ColorTextSecondary,
	})
}

func drawEditorialPosterArtwork(p *ui.Painter, r ui.Rect, compact bool) {
	p.Fill(r, ColorNotchBlack, 0)
	pad := float32(14)
	dot := float32(26)
	if compact {
		pad = 6
		dot = 12
	}
	p.Fill(ui.Rect{X: r.X + pad, Y: r.Y + pad, W: dot, H: dot}, ColorAccent, dot/2)
	if !compact {
		p.Text(r.X+r.W-pad-18, r.Y+pad+4, "09", 12, ColorNotchMuted)
		p.Text(r.X+pad, r.Y+r.H-88, "SWISS", 22, ColorNotchWhite)
		p.Text(r.X+pad, r.Y+r.H-62, "GRID", 22, ColorNotchWhite)
		p.Fill(ui.Rect{X: r.X + pad, Y: r.Y + r.H - 32, W: r.W - pad*2, H: 1}, ColorNotchWhite.Alpha(0.28), 0)
		p.Text(r.X+pad, r.Y+r.H-22, "MARGIN 24PT · 12 COL", 9, ColorNotchMuted)
	} else {
		p.Text(r.X+pad, r.Y+r.H-22, "SWISS", 11, ColorNotchWhite)
	}
}

func drawCodeSnippetArtwork(p *ui.Painter, r ui.Rect, compact bool) {
	p.Fill(r, ColorNotchBlack, 0)
	pad := float32(12)
	if compact {
		pad = 6
	}
	p.Fill(ui.Rect{X: r.X + pad, Y: r.Y + pad, W: 5, H: 5}, ColorDanger, 2.5)
	p.Fill(ui.Rect{X: r.X + pad + 9, Y: r.Y + pad, W: 5, H: 5}, ColorNotchAmber, 2.5)
	p.Fill(ui.Rect{X: r.X + pad + 18, Y: r.Y + pad, W: 5, H: 5}, ColorOnline, 2.5)

	code := "CREATE VIRTUAL TABLE items_fts\nUSING fts5(title, note, ocr,\n  tokenize='unicode61');"
	fontSize := float32(10)
	if compact {
		fontSize = 7.5
	}
	p.RichText(r.X+pad, r.Y+pad+14, r.W-pad*2, ui.Span{
		Text:  code,
		Size:  fontSize,
		Color: ColorNotchAccent,
	})
}

func drawLinkPreviewArtwork(p *ui.Painter, r ui.Rect, item model.AssetItem, compact bool) {
	p.FillGradient(r, ui.LinearGradient{
		Angle: 145,
		Stops: []ui.GradientStop{
			{At: 0, Color: ColorPaper},
			{At: 1, Color: ColorSurface},
		},
	}, 0)
	accent := ui.Hex(cardAccent(item))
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
	p.Text(r.X+pad+13, r.Y+pad, host, 9.5, ColorMuted)

	// 避免与卡片底栏标题重复：有备注/正文时预览区直接展示正文，无正文时才展示标题。
	previewText := item.Note
	textColor := ColorTextSecondary
	textWeight := 400
	textSize := float32(11)
	if previewText == "" {
		previewText = item.Title
		textColor = ColorInk
		textWeight = 600
		textSize = 11.5
	}
	if compact {
		textSize = 9
	}
	p.RichText(r.X+pad, r.Y+pad+18, r.W-pad*2, ui.Span{
		Text:   previewText,
		Size:   textSize,
		Weight: textWeight,
		Color:  textColor,
	})
}
