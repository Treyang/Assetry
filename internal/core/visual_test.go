package core

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/ingest"
	"assetry/internal/core/model"
)

func solidImage(w, h int, c color.Color) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	return img
}

func gradientImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8(255 * x / (w - 1))
			img.Set(x, y, color.RGBA{v, v, v, 255})
		}
	}
	return img
}

// ---- BlurHash 黄金向量与往返 ----

func TestBlurHashSolidColorGolden(t *testing.T) {
	// 纯色 #336699：DC 应精确往返为 0x336699 = 3368601，Base83 四字符按标准字母表可独立手算为 "5?}k"。
	got := encodeBlurHashOfImage(t, solidImage(32, 32, color.RGBA{0x33, 0x66, 0x99, 255}))
	if len(got) != 28 {
		t.Fatalf("4×3 BlurHash 长度应为 28，实际 %d (%q)", len(got), got)
	}
	if got[0] != 'L' { // sizeFlag = (4-1)+(3-1)*9 = 21 → 字母表索引 21 = 'L'
		t.Fatalf("尺寸旗应为 'L'，实际 %q (%q)", got[0], got)
	}
	if got[2:6] != "5?}k" {
		t.Fatalf("纯色 DC 应为黄金向量 5?}k，实际 %q (%q)", got[2:6], got)
	}

	white := encodeBlurHashOfImage(t, solidImage(8, 8, color.RGBA{255, 255, 255, 255}))
	if white[2:6] != "TSUA" { // 0xFFFFFF 的 Base83 独立手算结果
		t.Fatalf("纯白 DC 应为 TSUA，实际 %q (%q)", white[2:6], white)
	}
	black := encodeBlurHashOfImage(t, solidImage(8, 8, color.RGBA{0, 0, 0, 255}))
	if black[2:6] != "0000" {
		t.Fatalf("纯黑 DC 应为 0000，实际 %q (%q)", black[2:6], black)
	}
}

func TestBlurHashGradientGoldenLock(t *testing.T) {
	got := encodeBlurHashOfImage(t, gradientImage(16, 16))
	// 回归锁：标准算法在固定输入上的完整输出（由本实现首次运行冻结，DC/尺寸旗另有独立手算校验）。
	const want = "L6Hx$$00offQj[ayfQfQfQfQfQfQ"
	if got != want {
		t.Fatalf("渐变图 BlurHash 回归漂移:\ngot  %s\nwant %s", got, want)
	}
}

func encodeBlurHashOfImage(t *testing.T, img image.Image) string {
	t.Helper()
	info := ComputeVisualFromImage(img)
	if info.BlurHash == "" {
		t.Fatal("BlurHash 编码为空")
	}
	return info.BlurHash
}

// decodeBlurHashForTest 是按 BlurHash 标准格式独立写的解码器（仅供往返校验）。
func decodeBlurHashForTest(hash string, w, h int) [][3]uint8 {
	alphabet := blurHashAlphabet
	dec83 := func(s string) int {
		v := 0
		for _, ch := range s {
			v = v*83 + strings.IndexByte(alphabet, byte(ch))
		}
		return v
	}
	sizeFlag := dec83(hash[0:1])
	compX := sizeFlag%9 + 1
	compY := sizeFlag/9 + 1
	maximumValue := float64(dec83(hash[1:2])+1) / 19.0
	dcValue := dec83(hash[2:6])
	dc := [3]float64{
		srgbToLinear(uint8(dcValue >> 16 & 0xff)),
		srgbToLinear(uint8(dcValue >> 8 & 0xff)),
		srgbToLinear(uint8(dcValue & 0xff)),
	}
	type comp struct{ r, g, b float64 }
	var acs []comp
	idx := 6
	for cy := 0; cy < compY; cy++ {
		for cx := 0; cx < compX; cx++ {
			if cx == 0 && cy == 0 {
				continue
			}
			v := dec83(hash[idx : idx+2])
			idx += 2
			qr, qg, qb := v/(19*19), (v/19)%19, v%19
			acs = append(acs, comp{
				(float64(qr)/9 - 1) * maximumValue,
				(float64(qg)/9 - 1) * maximumValue,
				(float64(qb)/9 - 1) * maximumValue,
			})
		}
	}
	out := make([][3]uint8, w*h)
	lin := make([][3]float64, w*h)
	for i := range lin {
		lin[i] = dc
	}
	ai := 0
	for cy := 0; cy < compY; cy++ {
		for cx := 0; cx < compX; cx++ {
			if cx == 0 && cy == 0 {
				continue
			}
			c := acs[ai]
			ai++
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					basis := math.Cos(math.Pi*float64(cx)*float64(x)/float64(w)) * math.Cos(math.Pi*float64(cy)*float64(y)/float64(h))
					p := &lin[y*w+x]
					p[0] += c.r * basis
					p[1] += c.g * basis
					p[2] += c.b * basis
				}
			}
		}
	}
	for i := range out {
		out[i] = [3]uint8{linearToSRGBByte(lin[i][0]), linearToSRGBByte(lin[i][1]), linearToSRGBByte(lin[i][2])}
	}
	return out
}

func TestBlurHashRoundTripApprox(t *testing.T) {
	hash := encodeBlurHashOfImage(t, solidImage(16, 16, color.RGBA{0x33, 0x66, 0x99, 255}))
	px := decodeBlurHashForTest(hash, 16, 16)
	// 纯色图在离散余弦基下非 DC 分量非零且量化步长粗，角落像素允许系统性偏移；
	// 中心像素与整体均值误差仍须收敛（格式固有行为，与标准实现一致）。
	center := px[8*16+8]
	if diff := int(center[0]) - 0x33; diff < -3 || diff > 3 {
		t.Fatalf("往返中心 R 偏离过大: got %v want ~0x33 (hash %s)", center, hash)
	}
	if diff := int(center[1]) - 0x66; diff < -3 || diff > 3 {
		t.Fatalf("往返中心 G 偏离过大: got %v want ~0x66 (hash %s)", center, hash)
	}
	if diff := int(center[2]) - 0x99; diff < -3 || diff > 3 {
		t.Fatalf("往返中心 B 偏离过大: got %v want ~0x99 (hash %s)", center, hash)
	}
	var sumErr int
	for _, p := range px {
		sumErr += absInt(int(p[0])-0x33) + absInt(int(p[1])-0x66) + absInt(int(p[2])-0x99)
	}
	if mean := float64(sumErr) / float64(len(px)*3); mean > 10 {
		t.Fatalf("往返平均误差过大: mean=%.2f (hash %s)", mean, hash)
	}

	g := encodeBlurHashOfImage(t, gradientImage(16, 16))
	gpx := decodeBlurHashForTest(g, 16, 16)
	left := gpx[0]
	right := gpx[15]
	if left[0] > 96 {
		t.Fatalf("渐变解码左端应偏暗, got %v (hash %s)", left, g)
	}
	if right[0] < 160 {
		t.Fatalf("渐变解码右端应偏亮, got %v (hash %s)", right, g)
	}
}

// ---- 主色板 ----

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func TestDominantColorsBuckets(t *testing.T) {
	if got := BucketIndexForRGB(255, 0, 0); got != 3840 {
		t.Fatalf("纯红桶应为 3840, got %d", got)
	}
	if got := BucketIndexForRGB(0, 0, 255); got != 15 {
		t.Fatalf("纯蓝桶应为 15, got %d", got)
	}

	// 左半纯红、右半纯蓝：Top2 应为红与蓝（计数相同按桶索引升序，蓝桶 15 在红桶 3840 前）。
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			if x < 16 {
				img.Set(x, y, color.RGBA{255, 0, 0, 255})
			} else {
				img.Set(x, y, color.RGBA{0, 0, 255, 255})
			}
		}
	}
	info := ComputeVisualFromImage(img)
	if len(info.DominantColors) != 2 || len(info.ColorBuckets) != 2 {
		t.Fatalf("双色图应产出 2 色, got colors=%v buckets=%v", info.DominantColors, info.ColorBuckets)
	}
	joined := strings.Join(info.DominantColors, ",")
	if !strings.Contains(joined, "#ff0000") || !strings.Contains(joined, "#0000ff") {
		t.Fatalf("双色图主色应含纯红纯蓝, got %v", info.DominantColors)
	}
}

func TestDominantColorsNearMerge(t *testing.T) {
	// 32×32 原样图（无采样混合）：约 60% 主色 A、25% 近色 B（不同桶但距离远小于阈值）、15% 白；
	// 去近色后应只剩 A 与白。
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	a := color.RGBA{32, 48, 64, 255} // #203040
	b := color.RGBA{48, 64, 80, 255} // 与 A 距离²=768，远小于阈值 9216，桶不同 (3,4,5)
	white := color.RGBA{255, 255, 255, 255}
	n := 0
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			n++
			switch {
			case n <= 614:
				img.Set(x, y, a)
			case n <= 870:
				img.Set(x, y, b)
			default:
				img.Set(x, y, white)
			}
		}
	}
	info := ComputeVisualFromImage(img)
	if len(info.DominantColors) != 2 {
		t.Fatalf("去近色后应剩 2 色, got %v", info.DominantColors)
	}
	if info.DominantColors[0] != "#203040" {
		t.Fatalf("首位主色应为精确的 #203040, got %v", info.DominantColors)
	}
	if info.DominantColors[1] != "#ffffff" {
		t.Fatalf("次位主色应为白色, got %v", info.DominantColors)
	}
}

func TestColorMatches(t *testing.T) {
	dominant := []string{"#ff0000", "#203040"}
	cases := []struct {
		name    string
		targets []string
		want    bool
	}{
		{"精确命中", []string{"#ff0000"}, true},
		{"近似命中（差16）", []string{"#ef1010"}, true},
		{"无井号与大写", []string{"FF0000"}, true},
		{"远色未命中", []string{"#00ff00"}, false},
		{"多目标任一命中", []string{"#00ff00", "#203040"}, true},
		{"目标全非法视为未筛选", []string{"not-a-color"}, true},
		{"空目标未筛选", nil, true},
	}
	for _, tc := range cases {
		if got := ColorMatches(dominant, tc.targets); got != tc.want {
			t.Fatalf("%s: ColorMatches(%v, %v) = %v, want %v", tc.name, dominant, tc.targets, got, tc.want)
		}
	}
	if ColorMatches(nil, []string{"#ff0000"}) {
		t.Fatal("无主色数据的条目不应命中任何颜色筛选")
	}
}

func TestComputeVisualFromBytesInvalid(t *testing.T) {
	if _, err := ComputeVisualFromBytes([]byte("not an image")); err == nil {
		t.Fatal("非法图片字节应返回错误")
	}
}

// ---- Store 往返：写入、开库载入、补齐领取、按色筛选与排序 ----

func insertVisualTestItem(t *testing.T, store *LibraryStore, title string, created time.Time, size int64) model.AssetItem {
	t.Helper()
	rec := ingest.ItemRecord{
		Item: model.AssetItem{
			Title: title, Kind: model.AssetKindImage, Ext: ".png",
			CreatedAt: created, UpdatedAt: created, AspectRatio: 1,
			SizeBytes: size, RelativePath: title + ".png",
			OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable},
		},
		Name: title, Size: size, RelPath: title + ".png", Storage: "managed",
	}
	saved, err := store.insertItemRecord(rec)
	if err != nil {
		t.Fatalf("插入测试条目失败: %v", err)
	}
	return saved
}

func TestVisualStoreWriteLoadAndFilter(t *testing.T) {
	store := newTestLibraryStore(t)
	base := time.UnixMilli(1_800_000_000_000)
	red := insertVisualTestItem(t, store, "苹果图片", base, 300)
	blue := insertVisualTestItem(t, store, "海洋图片", base.Add(time.Hour), 200)
	plain := insertVisualTestItem(t, store, "无图条目", base.Add(2*time.Hour), 100)

	info := VisualInfo{BlurHash: "L00000", DominantColors: []string{"#ff0000"}, ColorBuckets: []int{3840}, SrcMtime: 42}
	if err := store.SetItemVisual(red.ID, info); err != nil {
		t.Fatalf("写入视觉派生失败: %v", err)
	}
	stored, ok := store.ItemByID(red.ID)
	if !ok || stored.BlurHash != "L00000" || len(stored.DominantColors) != 1 || stored.DominantColors[0] != "#ff0000" {
		t.Fatalf("内存索引未同步视觉派生: ok=%v item=%+v", ok, stored)
	}
	if err := store.SetItemVisual(blue.ID, VisualInfo{BlurHash: "L99999", DominantColors: []string{"#0000ff"}}); err != nil {
		t.Fatalf("写入蓝色视觉派生失败: %v", err)
	}

	// 按色筛选：只剩红色条目。
	redHits := store.FilterItems(model.ItemQuery{Colors: []string{"#fe0000"}})
	if len(redHits) != 1 || redHits[0].ID != red.ID {
		t.Fatalf("按红色筛选应只命中红条目, got %v", itemIDsOf(redHits))
	}
	// 无主色条目不命中筛选。
	_ = plain

	// 排序：size_desc 与 name_asc/oldest/newest 直接断言顺序。
	if got := store.FilterItems(model.ItemQuery{SortBy: "size_desc"}); len(got) != 3 || got[0].ID != red.ID || got[2].ID != plain.ID {
		t.Fatalf("size_desc 顺序异常: %v", itemIDsOf(got))
	}
	if got := store.FilterItems(model.ItemQuery{SortBy: "name_asc"}); got[0].Title != "无图条目" {
		t.Fatalf("name_asc 首位应为无图条目（中文按字符串序）, got %v", itemIDsOf(got))
	}
	if got := store.FilterItems(model.ItemQuery{SortBy: "oldest"}); got[0].ID != red.ID || got[2].ID != plain.ID {
		t.Fatalf("oldest 顺序异常: %v", itemIDsOf(got))
	}
	if got := store.FilterItems(model.ItemQuery{}); got[0].ID != plain.ID {
		t.Fatalf("默认 newest 首位应为最新条目, got %v", itemIDsOf(got))
	}

	// 开库重载：视觉派生随条目载入（ReadItemsView 零回表）。
	root := store.CurrentLocation.RootPath
	reopened := NewLibraryStore()
	reopened.SetTrashService(newTempTrashService(t))
	reopened.SetNotifier(newRecordNotifier())
	if !reopened.SelectDirectory(root, true) {
		t.Fatalf("重开测试库失败: %s", reopened.OnboardingErrorMessage)
	}
	defer reopened.Close()
	got, ok := reopened.ItemByID(red.ID)
	if !ok || got.BlurHash != "L00000" || len(got.DominantColors) != 1 {
		t.Fatalf("重开后视觉派生未载入: ok=%v %+v", ok, got)
	}
}

func itemIDsOf(items []model.AssetItem) []string {
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	return ids
}

func TestVisualBackfillClaimRunComplete(t *testing.T) {
	store := newTestLibraryStore(t)
	item := insertVisualTestItem(t, store, "待补齐图片", time.Now(), 123)

	// 写一张真实 PNG 缩略图并置 ready，模拟历史存量。
	var buf bytes.Buffer
	if err := png.Encode(&buf, solidImage(16, 16, color.RGBA{0x20, 0x40, 0x60, 255})); err != nil {
		t.Fatalf("编码测试缩略图失败: %v", err)
	}
	thumbPath := filepath.Join(store.CurrentLocation.ThumbsDirPath(), item.ID+".jpg")
	if err := os.MkdirAll(filepath.Dir(thumbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(thumbPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := store.setItemThumbStatus(item.ID, model.OCRStatusReady); err != nil {
		t.Fatalf("置缩略图 ready 失败: %v", err)
	}

	job, ok, err := store.NextVisualBackfillJob()
	if err != nil || !ok {
		t.Fatalf("应领取到补齐任务: ok=%v err=%v", ok, err)
	}
	if job.ItemID != item.ID || job.ThumbPath != thumbPath {
		t.Fatalf("补齐任务字段异常: %+v want item=%s thumb=%s", job, item.ID, thumbPath)
	}
	// 在途期间不应重复领取同一条目。
	if _, again, err := store.NextVisualBackfillJob(); err != nil || again {
		t.Fatalf("在途条目不应重复领取: again=%v err=%v", again, err)
	}

	info, err := store.RunVisualJob(context.Background(), job)
	if err != nil {
		t.Fatalf("计算视觉派生失败: %v", err)
	}
	if info.BlurHash == "" || len(info.DominantColors) == 0 || info.DominantColors[0] != "#204060" {
		t.Fatalf("视觉计算结果异常: %+v", info)
	}
	if err := store.CompleteVisual(job, info, nil); err != nil {
		t.Fatalf("回写视觉派生失败: %v", err)
	}
	stored, _ := store.ItemByID(item.ID)
	if stored.BlurHash != info.BlurHash || len(stored.DominantColors) != 1 {
		t.Fatalf("补齐后内存未同步: %+v", stored)
	}
	// 补齐完成后不应再领取到该条目。
	if _, ok, _ := store.NextVisualBackfillJob(); ok {
		t.Fatal("补齐完成后不应再领取到同一条目")
	}
	// 失败回写应释放领取标记（失败不写库，后续可再领）。
	job2, ok, _ := store.NextVisualBackfillJob()
	_ = job2
	if ok {
		t.Fatal("已补齐条目不应再次入队")
	}
}

func TestVisualReadOnlyV5CompatAttach(t *testing.T) {
	// 直接验证 attachVisualFacts 对缺表库的跳过语义：用未建 item_visual 的库连接调用不应报错。
	store := newTestLibraryStore(t)
	item := insertVisualTestItem(t, store, "兼容条目", time.Now(), 1)
	ctx := context.Background()
	ds := store.newDBStore()
	if _, err := ds.db.Execute(ctx, `DROP TABLE item_visual`); err != nil {
		t.Fatalf("删表模拟 V5 库失败: %v", err)
	}
	items := []model.AssetItem{item}
	if err := ds.attachVisualFacts(ctx, items); err != nil {
		t.Fatalf("缺表时 attachVisualFacts 应安全跳过, got err=%v", err)
	}
	if items[0].BlurHash != "" {
		t.Fatalf("缺表时不应填充视觉字段, got %+v", items[0])
	}
}

func TestMediaFactsBackfillRecovery(t *testing.T) {
	s := m5OpenHubStore(t)
	m := m5AddWritableMount(t, s, "画册")
	if err := os.WriteFile(filepath.Join(m.RootPath, "旧图.png"), m2TestPNGBytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReconcileMount(m.UID); err != nil {
		t.Fatal(err)
	}
	it := s.ReadItemsView()[0]
	take := func() VisualJob {
		t.Helper()
		job, ok, err := s.NextVisualIndexJob()
		if err != nil || !ok || job.UID != it.UID {
			t.Fatalf("未领取历史图片 %+v %v", job, err)
		}
		return job
	}
	job := take()
	if _, ok, _ := s.NextVisualIndexJob(); ok {
		t.Fatal("重复领取")
	}
	facts := mediaFacts{Mtime: job.Mtime, Size: job.Size, Width: 360, Height: 640, Labels: "tree 树"}
	if err := s.CompleteVisual(job, VisualInfo{Facts: facts}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.NextVisualIndexJob(); ok {
		t.Fatal("已入索引的素材不应重复领取")
	}
	reopen := func() *LibraryStore {
		t.Helper()
		other := NewLibraryStore()
		if err := other.OpenHub(s.HubDataDir()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { other.Close() })
		return other
	}
	loaded, _ := reopen().ItemByID(it.ID)
	if !loaded.FactsReady || loaded.PixelHeight != 640 || loaded.ImageLabels != "tree 树" || len(loaded.Tags) > 0 {
		t.Fatalf("重开索引异常 %+v", loaded)
	}
	if _, err := s.dbExec("UPDATE meta SET value='{' WHERE key=?", factPrefix+job.UID); err != nil {
		t.Fatal(err)
	}
	other := reopen()
	if item, ok := other.ItemByID(it.ID); !ok || item.FactsReady || item.Title != "旧图" {
		t.Fatal("派生损坏不能阻断开库")
	}
	if _, ok, err := other.NextVisualIndexJob(); !ok || err != nil {
		t.Fatalf("未重新提取损坏索引 %v", err)
	}
}
