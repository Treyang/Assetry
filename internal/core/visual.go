package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"assetry/internal/core/model"
	"assetry/internal/core/schema"
)

// 018 M2 纯 Go 视觉派生：4×3 BlurHash 编码（标准 Base83 格式）+ 4096 桶主色板提取。
// 只用 Go 标准库解码 JPEG/PNG/GIF 缩略图，采样至 32×32 后计算；结果写入 item_visual 派生表，
// 开库时随条目载入内存（AssetItem.BlurHash / DominantColors），供按色筛选零回表使用。
// 本文件计算函数无 DB 访问（可在 worker goroutine 调用）；写库入口仅限主线程调用。

const (
	visualSampleMax     = 32 // 采样上限（32×32）
	blurHashComponentsX = 4
	blurHashComponentsY = 3
	dominantColorTopN   = 5
	colorBucketCount    = 4096 // RGB 各取高 4 位：16×16×16
)

// VisualInfo 单条素材的视觉派生结果（与 item_visual 行一一对应）。
type VisualInfo struct {
	BlurHash       string
	DominantColors []string
	ColorBuckets   []int
	SrcMtime       int64
}

// samplePixel 采样网格中的一个 sRGB 像素。
type samplePixel struct{ r, g, b uint8 }

// ComputeVisualFromImage 对已解码图片计算 BlurHash 与主色板（同步纯计算，worker 安全）。
func ComputeVisualFromImage(img image.Image) VisualInfo {
	pixels, w, h := samplePixels(img)
	colors, buckets := dominantColorsAndBuckets(pixels)
	return VisualInfo{
		BlurHash:       encodeBlurHash(pixels, w, h),
		DominantColors: colors,
		ColorBuckets:   buckets,
	}
}

// ComputeVisualFromBytes 解码图片字节（JPEG/PNG/GIF）并计算视觉派生。
func ComputeVisualFromBytes(data []byte) (VisualInfo, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return VisualInfo{}, fmt.Errorf("解码图片失败: %w", err)
	}
	return ComputeVisualFromImage(img), nil
}

// ComputeVisualFromFile 读取图片文件并计算视觉派生，SrcMtime 取文件修改时间（毫秒）。
func ComputeVisualFromFile(path string) (VisualInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return VisualInfo{}, fmt.Errorf("读取缩略图文件失败: %w", err)
	}
	info, err := ComputeVisualFromBytes(data)
	if err != nil {
		return VisualInfo{}, err
	}
	if st, statErr := os.Stat(path); statErr == nil {
		info.SrcMtime = st.ModTime().UnixMilli()
	}
	return info, nil
}

// samplePixels 把图片采样为至多 32×32 网格（大图做盒式平均，小图原样），返回行主序像素与宽高。
func samplePixels(img image.Image) ([]samplePixel, int, int) {
	bounds := img.Bounds()
	sw, sh := bounds.Dx(), bounds.Dy()
	if sw <= 0 || sh <= 0 {
		return []samplePixel{{255, 255, 255}}, 1, 1
	}
	outW, outH := sw, sh
	if outW > visualSampleMax {
		outW = visualSampleMax
	}
	if outH > visualSampleMax {
		outH = visualSampleMax
	}
	pixels := make([]samplePixel, 0, outW*outH)
	for oy := 0; oy < outH; oy++ {
		y0 := oy * sh / outH
		y1 := max(y0+1, (oy+1)*sh/outH)
		for ox := 0; ox < outW; ox++ {
			x0 := ox * sw / outW
			x1 := max(x0+1, (ox+1)*sw/outW)
			var sr, sg, sb, n uint64
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					r, g, b, _ := img.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
					sr += uint64(r >> 8)
					sg += uint64(g >> 8)
					sb += uint64(b >> 8)
					n++
				}
			}
			if n == 0 {
				n = 1
			}
			pixels = append(pixels, samplePixel{uint8(sr / n), uint8(sg / n), uint8(sb / n)})
		}
	}
	return pixels, outW, outH
}

// ---- BlurHash 编码（标准格式：尺寸旗 + 最大 AC 量化值 + DC + AC，Base83） ----

const blurHashAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz#$%*+,-.:;=?@[]^_{|}~"

func encodeBase83(value, length int) string {
	chars := make([]byte, length)
	for i := length - 1; i >= 0; i-- {
		chars[i] = blurHashAlphabet[value%83]
		value /= 83
	}
	return string(chars)
}

// srgbToLinear 把 sRGB 字节分量（0..255）换算到线性光空间（标准 sRGB EOTF）。
func srgbToLinear(v uint8) float64 {
	f := float64(v) / 255.0
	if f <= 0.04045 {
		return f / 12.92
	}
	return math.Pow((f+0.055)/1.055, 2.4)
}

// linearToSRGBByte 把线性光分量换回 sRGB 字节（与 srgbToLinear 互逆）。
func linearToSRGBByte(f float64) uint8 {
	var v float64
	if f <= 0.0031308 {
		v = 12.92 * f
	} else {
		v = 1.055*math.Pow(f, 1.0/2.4) - 0.055
	}
	clamped := math.Max(0, math.Min(255, math.Round(v*255)))
	return uint8(clamped)
}

type blurComponent struct{ r, g, b float64 }

// encodeBlurHash 按 BlurHash 标准算法编码 4×3 分量：
// DC 以 sRGB 字节打包，AC 以最大分量归一后逐分量量化到 0..18（每分量 2 字符）。
func encodeBlurHash(pixels []samplePixel, w, h int) string {
	if w <= 0 || h <= 0 || len(pixels) == 0 {
		return ""
	}
	lin := make([][3]float64, len(pixels))
	for i, p := range pixels {
		lin[i] = [3]float64{srgbToLinear(p.r), srgbToLinear(p.g), srgbToLinear(p.b)}
	}

	components := make([]blurComponent, blurHashComponentsX*blurHashComponentsY)
	for cy := 0; cy < blurHashComponentsY; cy++ {
		for cx := 0; cx < blurHashComponentsX; cx++ {
			var factor blurComponent
			for y := 0; y < h; y++ {
				cosY := math.Cos(math.Pi * float64(cy) * float64(y) / float64(h))
				for x := 0; x < w; x++ {
					basis := math.Cos(math.Pi*float64(cx)*float64(x)/float64(w)) * cosY
					px := lin[y*w+x]
					factor.r += px[0] * basis
					factor.g += px[1] * basis
					factor.b += px[2] * basis
				}
			}
			norm := 2.0 / float64(w*h)
			if cx == 0 && cy == 0 {
				norm = 1.0 / float64(w*h)
			}
			factor.r *= norm
			factor.g *= norm
			factor.b *= norm
			components[cy*blurHashComponentsX+cx] = factor
		}
	}

	dc := components[0]
	dcValue := int(linearToSRGBByte(dc.r))<<16 | int(linearToSRGBByte(dc.g))<<8 | int(linearToSRGBByte(dc.b))

	actualMax := 0.0
	for i, c := range components {
		if i == 0 {
			continue
		}
		actualMax = math.Max(actualMax, math.Max(math.Abs(c.r), math.Max(math.Abs(c.g), math.Abs(c.b))))
	}
	quantisedMax := clampInt(int(math.Floor(actualMax*18)), 0, 18)
	decodedMax := float64(quantisedMax+1) / 19.0

	var sb strings.Builder
	sizeFlag := (blurHashComponentsX - 1) + (blurHashComponentsY-1)*9
	sb.WriteString(encodeBase83(sizeFlag, 1))
	sb.WriteString(encodeBase83(quantisedMax, 1))
	sb.WriteString(encodeBase83(dcValue, 4))
	for i, c := range components {
		if i == 0 {
			continue
		}
		quant := func(v float64) int {
			return clampInt(int(math.Floor((v/decodedMax)*9+9.5)), 0, 18)
		}
		acValue := quant(c.r)*19*19 + quant(c.g)*19 + quant(c.b)
		sb.WriteString(encodeBase83(acValue, 2))
	}
	return sb.String()
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ---- 4096 桶主色板 ----

// BucketIndexForRGB 返回 RGB 各取高 4 位的桶索引（0..4095）。
func BucketIndexForRGB(r, g, b uint8) int {
	return int(r>>4)<<8 | int(g>>4)<<4 | int(b>>4)
}

type bucketStat struct {
	index int
	count int
	sumR  int
	sumG  int
	sumB  int
}

// ColorNearThresholdSq 是主色去近色合并与按色筛选共用的欧氏距离²阈值（RGB 空间）。
const ColorNearThresholdSq = 96 * 96

// dominantColorsAndBuckets 按桶计数降序取主色，剔除与已选代表色近似者，输出 Top5
// 十六进制色（#rrggbb，桶内像素平均色）与对应桶索引（顺序一致）。
func dominantColorsAndBuckets(pixels []samplePixel) ([]string, []int) {
	stats := make(map[int]*bucketStat)
	for _, p := range pixels {
		idx := BucketIndexForRGB(p.r, p.g, p.b)
		st := stats[idx]
		if st == nil {
			st = &bucketStat{index: idx}
			stats[idx] = st
		}
		st.count++
		st.sumR += int(p.r)
		st.sumG += int(p.g)
		st.sumB += int(p.b)
	}
	sorted := make([]*bucketStat, 0, len(stats))
	for _, st := range stats {
		sorted = append(sorted, st)
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].count != sorted[j].count {
			return sorted[i].count > sorted[j].count
		}
		return sorted[i].index < sorted[j].index
	})

	type rgb struct{ r, g, b int }
	var picked []rgb
	colors := make([]string, 0, dominantColorTopN)
	buckets := make([]int, 0, dominantColorTopN)
	for _, st := range sorted {
		if len(colors) >= dominantColorTopN {
			break
		}
		rep := rgb{st.sumR / st.count, st.sumG / st.count, st.sumB / st.count}
		near := false
		for _, kept := range picked {
			if colorDistanceSqRGB(kept.r, kept.g, kept.b, rep.r, rep.g, rep.b) <= ColorNearThresholdSq {
				near = true
				break
			}
		}
		if near {
			continue
		}
		picked = append(picked, rep)
		colors = append(colors, fmt.Sprintf("#%02x%02x%02x", rep.r, rep.g, rep.b))
		buckets = append(buckets, st.index)
	}
	return colors, buckets
}

func colorDistanceSqRGB(r1, g1, b1, r2, g2, b2 int) int {
	dr, dg, db := r1-r2, g1-g2, b1-b2
	return dr*dr + dg*dg + db*db
}

// ParseHexColor 解析 #rrggbb（井号可选、大小写不敏感）为 RGB 分量；非法格式返回 ok=false。
func ParseHexColor(s string) (r, g, b int, ok bool) {
	t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "#"))
	if len(t) != 6 {
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(t, 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return int(v >> 16 & 0xff), int(v >> 8 & 0xff), int(v & 0xff), true
}

// ColorMatches 报告条目主色板是否与任一目标色近邻（欧氏距离² ≤ 阈值）。
// 目标色全部非法时视为未筛选（返回 true）；目标色为空同理。
func ColorMatches(dominantColors, targets []string) bool {
	if len(targets) == 0 {
		return true
	}
	type rgb struct{ r, g, b int }
	var valid []rgb
	for _, t := range targets {
		if r, g, b, ok := ParseHexColor(t); ok {
			valid = append(valid, rgb{r, g, b})
		}
	}
	if len(valid) == 0 {
		return true
	}
	for _, dc := range dominantColors {
		r, g, b, ok := ParseHexColor(dc)
		if !ok {
			continue
		}
		for _, target := range valid {
			if colorDistanceSqRGB(r, g, b, target.r, target.g, target.b) <= ColorNearThresholdSq {
				return true
			}
		}
	}
	return false
}

// EncodeVisual 编码item_visual行三段（供写入与测试复用）。
func encodeVisualFields(info VisualInfo) (colorsJSON, bucketsJSON string) {
	colors := info.DominantColors
	if colors == nil {
		colors = []string{}
	}
	buckets := info.ColorBuckets
	if buckets == nil {
		buckets = []int{}
	}
	cb, _ := json.Marshal(colors)
	kb, _ := json.Marshal(buckets)
	return string(cb), string(kb)
}

func decodeDominantColors(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return nil
	}
	var colors []string
	if err := json.Unmarshal([]byte(raw), &colors); err != nil {
		return nil
	}
	return colors
}

// ---- LibraryStore 视觉读写（主线程调用，SQLite 写入只在本文件入口发生） ----

// attachVisualFacts 把 item_visual 并入已加载条目（查表存在性：旧 V5 只读库无表时直接跳过，绝不报错空列表）。
func (d *dbStore) attachVisualFacts(ctx context.Context, items []model.AssetItem) error {
	if len(items) == 0 {
		return nil
	}
	rows, err := d.db.Query(ctx, `SELECT item_id, blurhash, dominant_colors FROM item_visual`)
	if err != nil {
		if cols, cerr := schema.TableColumns(ctx, d.db, "item_visual"); cerr != nil || len(cols) == 0 {
			return nil
		}
		return fmt.Errorf("读取视觉派生数据失败: %w", err)
	}
	if len(rows.Values) == 0 {
		return nil
	}
	index := make(map[int64]int, len(items))
	for i := range items {
		if id := itemDBID(items[i]); id > 0 {
			index[id] = i
		}
	}
	for _, row := range rows.Values {
		if len(row) < 3 {
			continue
		}
		dbID, ok := row[0].(int64)
		target, exists := index[dbID]
		if !ok || !exists {
			continue
		}
		items[target].BlurHash = rowStr(row, 1)
		items[target].DominantColors = decodeDominantColors(rowStr(row, 2))
	}
	return nil
}

// SetItemVisual 在主线程写入单条 item_visual 并同步内存索引、推进库修订号。
func (s *LibraryStore) SetItemVisual(id string, info VisualInfo) error {
	if err := s.checkThumbQueueWritable("写入视觉派生数据"); err != nil {
		return err
	}
	return s.writeItemVisual(id, info)
}

func (s *LibraryStore) writeItemVisual(id string, info VisualInfo) error {
	idx := s.findItemIndex(id)
	if idx < 0 {
		return fmt.Errorf("找不到条目: %s", id)
	}
	dbID := parseDBID(id)
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法写入视觉派生数据: %s", id)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cols, err := schema.TableColumns(ctx, s.db, "item_visual")
	if err != nil || len(cols) == 0 {
		return fmt.Errorf("当前库缺少 item_visual 派生表（需 V6 库结构），视觉数据未写入")
	}
	colorsJSON, bucketsJSON := encodeVisualFields(info)
	nowMs := s.nowFn().UnixMilli()
	if _, err := s.db.Execute(ctx, `INSERT INTO item_visual(item_id, blurhash, dominant_colors, color_buckets, src_mtime, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(item_id) DO UPDATE SET blurhash = excluded.blurhash, dominant_colors = excluded.dominant_colors,
color_buckets = excluded.color_buckets, src_mtime = excluded.src_mtime, updated_at = excluded.updated_at`,
		dbID, info.BlurHash, colorsJSON, bucketsJSON, info.SrcMtime, nowMs); err != nil {
		return fmt.Errorf("写入视觉派生数据失败: %w", err)
	}
	s.baseItems[idx].BlurHash = info.BlurHash
	s.baseItems[idx].DominantColors = append([]string(nil), info.DominantColors...)
	s.invalidateSearchCache()
	return nil
}

// VisualJob 描述一次历史视觉补齐任务（已有缩略图但缺 item_visual）。
type VisualJob struct {
	ItemID    string
	Revision  int64
	ThumbPath string
}

// NextVisualBackfillJob 领取下一条待补齐视觉派生的条目并标记在途（同条目防重复领取）。
func (s *LibraryStore) NextVisualBackfillJob() (VisualJob, bool, error) {
	if err := s.checkThumbQueueWritable("领取视觉补齐任务"); err != nil {
		return VisualJob{}, false, err
	}
	if s.db == nil {
		return VisualJob{}, false, fmt.Errorf("数据库连接未建立，无法领取视觉补齐任务")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cols, err := schema.TableColumns(ctx, s.db, "item_visual")
	if err != nil || len(cols) == 0 {
		return VisualJob{}, false, nil
	}
	rows, err := s.db.Query(ctx, `SELECT i.id FROM items i LEFT JOIN item_visual v ON v.item_id = i.id
WHERE i.deleted_at IS NULL AND i.thumb_status = ? AND v.item_id IS NULL
ORDER BY i.created_at ASC, i.id ASC LIMIT 64`, string(model.OCRStatusReady))
	if err != nil {
		return VisualJob{}, false, fmt.Errorf("查询待补齐视觉派生的条目失败: %w", err)
	}
	if s.visualInflight == nil {
		s.visualInflight = make(map[string]bool)
	}
	for _, row := range rows.Values {
		dbID := rowInt(row, 0)
		if dbID <= 0 {
			continue
		}
		id := dbItemID(dbID)
		if s.visualInflight[id] {
			continue
		}
		idx := s.findItemIndex(id)
		if idx < 0 {
			continue
		}
		item := s.baseItems[idx]
		thumbPath := strings.TrimSpace(item.ThumbPath)
		if thumbPath == "" && s.CurrentLocation != nil {
			thumbPath = thumbDisplayPath(s.CurrentLocation, item, model.OCRStatusReady)
		}
		if thumbPath == "" {
			continue
		}
		s.visualInflight[id] = true
		return VisualJob{ItemID: id, Revision: s.itemRevision(id), ThumbPath: thumbPath}, true, nil
	}
	return VisualJob{}, false, nil
}

// RunVisualJob 在 worker goroutine 中由缩略图计算视觉派生（不碰数据库）。
func (s *LibraryStore) RunVisualJob(ctx context.Context, job VisualJob) (VisualInfo, error) {
	if strings.TrimSpace(job.ThumbPath) == "" {
		return VisualInfo{}, fmt.Errorf("视觉补齐任务缺少缩略图路径（条目 %s）", job.ItemID)
	}
	if ctx != nil && ctx.Err() != nil {
		return VisualInfo{}, ctx.Err()
	}
	return ComputeVisualFromFile(job.ThumbPath)
}

// CompleteVisual 把 worker 结果写库（主线程）；失败时释放领取标记等待下次泵再领取。
func (s *LibraryStore) CompleteVisual(job VisualJob, info VisualInfo, runErr error) error {
	delete(s.visualInflight, job.ItemID)
	if runErr != nil {
		return nil
	}
	if s.findItemIndex(job.ItemID) < 0 {
		return nil
	}
	if err := s.writeItemVisual(job.ItemID, info); err != nil {
		if s.IsLibraryReadOnly || s.IsLibraryDisconnected || s.db == nil {
			return nil
		}
		return err
	}
	return nil
}
