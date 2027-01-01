package core

import (
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"assetry/internal/core/schema"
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
)

const (
	visualSampleMax, blurHashComponentsX, blurHashComponentsY, dominantColorTopN, colorBucketCount = 32, 4, 3, 5, 4096
	blurHashAlphabet                                                                               = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz#$%*+,-.:;=?@[]^_{|}~"
	ColorNearThresholdSq                                                                           = 96 * 96
)

type (
	VisualInfo struct {
		Facts          mediaFacts
		BlurHash       string
		DominantColors []string
		ColorBuckets   []int
		SrcMtime       int64
	}
	VisualJob struct {
		UID, Path, Mode string
		Mtime, Size     int64
		Client          ocrhelper.OCRClient
		ItemID          string
		Revision        int64
		ThumbPath       string
	}
	samplePixel   struct{ r, g, b uint8 }
	blurComponent struct{ r, g, b float64 }
	bucketStat    struct{ index, count, sumR, sumG, sumB int }
)

var srgbToLinearLUT = func() [256]float64 {
	var t [256]float64
	for i := range t {
		if f := float64(i) / 255.0; f <= 0.04045 {
			t[i] = f / 12.92
		} else {
			t[i] = math.Pow((f+0.055)/1.055, 2.4)
		}
	}
	return t
}()

func srgbToLinear(v uint8) float64 { return srgbToLinearLUT[v] }
func ComputeVisualFromImage(img image.Image) VisualInfo {
	pixels, w, h := samplePixels(img)
	colors, buckets := dominantColorsAndBuckets(pixels)
	return VisualInfo{BlurHash: encodeBlurHash(pixels, w, h), DominantColors: colors, ColorBuckets: buckets}
}
func ComputeVisualFromBytes(data []byte) (VisualInfo, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return VisualInfo{}, fmt.Errorf("解码图片失败: %w", err)
	}
	return ComputeVisualFromImage(img), nil
}
func ComputeVisualFromFile(path string) (VisualInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return VisualInfo{}, fmt.Errorf("读取缩略图文件失败: %w", err)
	}
	info, err := ComputeVisualFromBytes(data)
	if err == nil {
		if st, statErr := os.Stat(path); statErr == nil {
			info.SrcMtime = st.ModTime().UnixMilli()
		}
	}
	return info, err
}
func samplePixels(img image.Image) ([]samplePixel, int, int) {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return []samplePixel{{255, 255, 255}}, 1, 1
	}
	outW, outH := min(sw, visualSampleMax), min(sh, visualSampleMax)
	pixels := make([]samplePixel, 0, outW*outH)
	for oy := 0; oy < outH; oy++ {
		y0, y1 := oy*sh/outH, max(oy*sh/outH+1, (oy+1)*sh/outH)
		for ox := 0; ox < outW; ox++ {
			x0, x1 := ox*sw/outW, max(ox*sw/outW+1, (ox+1)*sw/outW)
			var sr, sg, sb, n uint64
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
					sr, sg, sb, n = sr+uint64(r>>8), sg+uint64(g>>8), sb+uint64(bl>>8), n+1
				}
			}
			n = max(1, n)
			pixels = append(pixels, samplePixel{uint8(sr / n), uint8(sg / n), uint8(sb / n)})
		}
	}
	return pixels, outW, outH
}
func encodeBase83(value, length int) string {
	chars := make([]byte, length)
	for i := length - 1; i >= 0; i-- {
		chars[i], value = blurHashAlphabet[value%83], value/83
	}
	return string(chars)
}
func linearToSRGBByte(f float64) uint8 {
	v := 12.92 * f
	if f > 0.0031308 {
		v = 1.055*math.Pow(f, 1.0/2.4) - 0.055
	}
	return uint8(math.Max(0, math.Min(255, math.Round(v*255))))
}
func encodeBlurHash(pixels []samplePixel, w, h int) string {
	if w <= 0 || h <= 0 || len(pixels) == 0 {
		return ""
	}
	cosX := make([]float64, blurHashComponentsX*w)
	for cx := 0; cx < blurHashComponentsX; cx++ {
		for x := 0; x < w; x++ {
			cosX[cx*w+x] = math.Cos(math.Pi * float64(cx) * float64(x) / float64(w))
		}
	}
	rowAcc := make([]blurComponent, h*blurHashComponentsX)
	for y := 0; y < h; y++ {
		row := pixels[y*w : (y+1)*w]
		for cx := 0; cx < blurHashComponentsX; cx++ {
			var acc blurComponent
			cxOff := cx * w
			for x, p := range row {
				c := cosX[cxOff+x]
				acc.r += srgbToLinearLUT[p.r] * c
				acc.g += srgbToLinearLUT[p.g] * c
				acc.b += srgbToLinearLUT[p.b] * c
			}
			rowAcc[y*blurHashComponentsX+cx] = acc
		}
	}
	var components [blurHashComponentsX * blurHashComponentsY]blurComponent
	invWH := 1.0 / float64(w*h)
	for cy := 0; cy < blurHashComponentsY; cy++ {
		for y := 0; y < h; y++ {
			cosY := math.Cos(math.Pi * float64(cy) * float64(y) / float64(h))
			for cx := 0; cx < blurHashComponentsX; cx++ {
				ra := rowAcc[y*blurHashComponentsX+cx]
				dst := &components[cy*blurHashComponentsX+cx]
				dst.r, dst.g, dst.b = dst.r+ra.r*cosY, dst.g+ra.g*cosY, dst.b+ra.b*cosY
			}
		}
		for cx := 0; cx < blurHashComponentsX; cx++ {
			norm := 2.0 * invWH
			if cx == 0 && cy == 0 {
				norm = invWH
			}
			dst := &components[cy*blurHashComponentsX+cx]
			dst.r, dst.g, dst.b = dst.r*norm, dst.g*norm, dst.b*norm
		}
	}
	dc := components[0]
	dcValue := int(linearToSRGBByte(dc.r))<<16 | int(linearToSRGBByte(dc.g))<<8 | int(linearToSRGBByte(dc.b))
	actualMax := 0.0
	for _, c := range components[1:] {
		actualMax = max(actualMax, max(math.Abs(c.r), max(math.Abs(c.g), math.Abs(c.b))))
	}
	quantisedMax := max(0, min(18, int(math.Floor(actualMax*18))))
	decodedMax := float64(quantisedMax+1) / 19.0
	var sb strings.Builder
	sb.WriteString(encodeBase83((blurHashComponentsX-1)+(blurHashComponentsY-1)*9, 1))
	sb.WriteString(encodeBase83(quantisedMax, 1))
	sb.WriteString(encodeBase83(dcValue, 4))
	quant := func(v float64) int { return max(0, min(18, int(math.Floor((v/decodedMax)*9+9.5)))) }
	for _, c := range components[1:] {
		sb.WriteString(encodeBase83(quant(c.r)*19*19+quant(c.g)*19+quant(c.b), 2))
	}
	return sb.String()
}
func BucketIndexForRGB(r, g, b uint8) int { return int(r>>4)<<8 | int(g>>4)<<4 | int(b>>4) }
func dominantColorsAndBuckets(pixels []samplePixel) ([]string, []int) {
	stats := map[int]*bucketStat{}
	for _, p := range pixels {
		idx := BucketIndexForRGB(p.r, p.g, p.b)
		st := stats[idx]
		if st == nil {
			st = &bucketStat{index: idx}
			stats[idx] = st
		}
		st.count, st.sumR, st.sumG, st.sumB = st.count+1, st.sumR+int(p.r), st.sumG+int(p.g), st.sumB+int(p.b)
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
	colors, buckets := make([]string, 0, dominantColorTopN), make([]int, 0, dominantColorTopN)
	for _, st := range sorted {
		if len(colors) >= dominantColorTopN {
			break
		}
		rep, near := rgb{st.sumR / st.count, st.sumG / st.count, st.sumB / st.count}, false
		for _, k := range picked {
			if colorDistanceSqRGB(k.r, k.g, k.b, rep.r, rep.g, rep.b) <= ColorNearThresholdSq {
				near = true
				break
			}
		}
		if !near {
			picked, colors, buckets = append(picked, rep), append(colors, fmt.Sprintf("#%02x%02x%02x", rep.r, rep.g, rep.b)), append(buckets, st.index)
		}
	}
	return colors, buckets
}
func colorDistanceSqRGB(r1, g1, b1, r2, g2, b2 int) int {
	dr, dg, db := r1-r2, g1-g2, b1-b2
	return dr*dr + dg*dg + db*db
}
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
		if r, g, b, ok := ParseHexColor(dc); ok {
			for _, t := range valid {
				if colorDistanceSqRGB(r, g, b, t.r, t.g, t.b) <= ColorNearThresholdSq {
					return true
				}
			}
		}
	}
	return false
}
func encodeVisualFields(info VisualInfo) (string, string) {
	colors, buckets := info.DominantColors, info.ColorBuckets
	if colors == nil {
		colors = []string{}
	}
	if buckets == nil {
		buckets = []int{}
	}
	cb, _ := json.Marshal(colors)
	kb, _ := json.Marshal(buckets)
	return string(cb), string(kb)
}
func decodeDominantColors(raw string) []string {
	if raw = strings.TrimSpace(raw); raw == "" || raw == "[]" {
		return nil
	}
	var colors []string
	if json.Unmarshal([]byte(raw), &colors) != nil {
		return nil
	}
	return colors
}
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
		if len(row) >= 3 {
			if dbID, ok := row[0].(int64); ok {
				if target, exists := index[dbID]; exists {
					items[target].BlurHash, items[target].DominantColors = rowStr(row, 1), decodeDominantColors(rowStr(row, 2))
				}
			}
		}
	}
	return nil
}
func (s *LibraryStore) SetItemVisual(id string, info VisualInfo) error {
	if err := s.checkThumbQueueWritable("写入视觉派生数据"); err != nil {
		return err
	}
	return s.writeItemVisual(id, info)
}
func (s *LibraryStore) hasItemVisualTable(ctx context.Context) bool {
	if s == nil || s.db == nil {
		return false
	}
	if s.visualTableDB == s.db {
		return s.visualTableExists
	}
	cols, err := schema.TableColumns(ctx, s.db, "item_visual")
	s.visualTableDB = s.db
	s.visualTableExists = err == nil && len(cols) > 0
	return s.visualTableExists
}
func (s *LibraryStore) writeItemVisual(id string, info VisualInfo) error {
	idx, dbID := s.findItemIndex(id), parseDBID(id)
	if idx < 0 || dbID <= 0 {
		return fmt.Errorf("找不到或尚未落库条目: %s", id)
	}
	ctx, cancel := dbCtx()
	defer cancel()
	if !s.hasItemVisualTable(ctx) {
		return fmt.Errorf("当前库缺少 item_visual 派生表（需 V6 库结构），视觉数据未写入")
	}
	colorsJSON, bucketsJSON := encodeVisualFields(info)
	if _, err := s.db.Execute(ctx, `INSERT INTO item_visual(item_id, blurhash, dominant_colors, color_buckets, src_mtime, updated_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(item_id) DO UPDATE SET blurhash = excluded.blurhash, dominant_colors = excluded.dominant_colors, color_buckets = excluded.color_buckets, src_mtime = excluded.src_mtime, updated_at = excluded.updated_at`, dbID, info.BlurHash, colorsJSON, bucketsJSON, info.SrcMtime, s.nowFn().UnixMilli()); err != nil {
		return fmt.Errorf("写入视觉派生数据失败: %w", err)
	}
	s.baseItems[idx].BlurHash, s.baseItems[idx].DominantColors = info.BlurHash, append([]string(nil), info.DominantColors...)
	s.syncGroupedCacheItem(idx)
	return nil
}
func (s *LibraryStore) NextVisualBackfillJob() (VisualJob, bool, error) {
	if err := s.checkThumbQueueWritable("领取视觉补齐任务"); err != nil {
		return VisualJob{}, false, err
	}
	if s.db == nil {
		return VisualJob{}, false, fmt.Errorf("数据库连接未建立，无法领取视觉补齐任务")
	}
	ctx, cancel := dbCtx()
	defer cancel()
	if !s.hasItemVisualTable(ctx) {
		return VisualJob{}, false, nil
	}
	rows, err := s.db.Query(ctx, `SELECT i.id FROM items i LEFT JOIN item_visual v ON v.item_id = i.id WHERE i.deleted_at IS NULL AND i.thumb_status = ? AND v.item_id IS NULL ORDER BY i.created_at ASC, i.id ASC LIMIT 64`, string(model.OCRStatusReady))
	if err != nil {
		return VisualJob{}, false, fmt.Errorf("查询待补齐视觉派生的条目失败: %w", err)
	}
	if s.visualInflight == nil {
		s.visualInflight = map[string]bool{}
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
func (s *LibraryStore) RunVisualJob(ctx context.Context, job VisualJob) (VisualInfo, error) {
	if job.UID != "" {
		return s.runMediaFacts(ctx, job)
	}
	if strings.TrimSpace(job.ThumbPath) == "" {
		return VisualInfo{}, fmt.Errorf("视觉补齐任务缺少缩略图路径（条目 %s）", job.ItemID)
	}
	if ctx != nil && ctx.Err() != nil {
		return VisualInfo{}, ctx.Err()
	}
	return ComputeVisualFromFile(job.ThumbPath)
}
func (s *LibraryStore) CompleteVisual(job VisualJob, info VisualInfo, runErr error) error {
	delete(s.visualInflight, job.ItemID)
	if job.UID != "" {
		return s.completeMediaFacts(job, info.Facts, runErr)
	}
	if runErr != nil || s.findItemIndex(job.ItemID) < 0 {
		return nil
	}
	if err := s.writeItemVisual(job.ItemID, info); err != nil && !s.IsLibraryReadOnly && !s.IsLibraryDisconnected && s.db != nil {
		return err
	}
	return nil
}
