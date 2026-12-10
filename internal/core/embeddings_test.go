package core

import (
	"context"
	"errors"
	"math"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"

	"assetry/internal/core/ai"
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
)

// ---- 量化与点积 ----

func TestQuantizeInt8RoundTripAndDot(t *testing.T) {
	vec := []float32{0, 1, -1, 0.5, -0.25}
	scale, raw := QuantizeInt8(vec)
	if len(raw) != len(vec) {
		t.Fatalf("量化长度应为 %d，实际 %d", len(vec), len(raw))
	}
	if math.Abs(float64(scale)-1.0/127.0) > 1e-9 {
		t.Fatalf("scale 应为 maxAbs/127=%v，实际 %v", 1.0/127.0, scale)
	}
	for i, v := range vec {
		deq := float32(int8(raw[i])) * scale
		if math.Abs(float64(deq-v)) > float64(scale)/2+1e-6 {
			t.Fatalf("分量 %d 反量化误差过大: vec=%v deq=%v", i, v, deq)
		}
	}
	// float query 对 int8 库向量点积应近似自点积 1+1+0.25+0.0625=2.3125。
	got := DotFloat32Int8(vec, scale, int8sFromBytes(raw))
	if math.Abs(float64(got-2.3125)) > 0.01 {
		t.Fatalf("DotFloat32Int8 应近似 2.3125，实际 %v", got)
	}
	// int8 对 int8 点积（同 scale）：两边都经量化，与 float query 路仅差查询侧量化误差，应在小容差内一致。
	q := int8sFromBytes(raw)
	if d := DotInt8(scale, q, scale, q); math.Abs(float64(d-got)) > 0.01 {
		t.Fatalf("DotInt8=%v 与 DotFloat32Int8=%v 超出双边量化容差", d, got)
	}
	// 零向量：scale=1、全零字节，不除零。
	zScale, zRaw := QuantizeInt8([]float32{0, 0, 0})
	if zScale != 1 || len(zRaw) != 3 || zRaw[0] != 0 || zRaw[2] != 0 {
		t.Fatalf("零向量量化异常: scale=%v raw=%v", zScale, zRaw)
	}
	// 每 1024 维仅约 1KB。
	if _, raw1024 := QuantizeInt8(make([]float32, 1024)); len(raw1024) != 1024 {
		t.Fatalf("1024 维量化应为 1024 字节，实际 %d", len(raw1024))
	}
	if n := NormalizeL2([]float32{3, 4}); n == nil || math.Abs(float64(n[0]-0.6)) > 1e-6 || math.Abs(float64(n[1]-0.8)) > 1e-6 {
		t.Fatalf("NormalizeL2([3,4]) 应为 [0.6 0.8]，实际 %v", n)
	}
	if n := NormalizeL2([]float32{0, 0}); n != nil {
		t.Fatalf("NormalizeL2 零向量应为 nil，实际 %v", n)
	}
}

// ---- RRF 黄金向量 ----

func TestFuseRRFGoldenK60(t *testing.T) {
	// keyword=[1,2,3], vector=[3,4,1], k=60:
	// 1: 1/61+1/63；3: 1/63+1/61（同分，关键词名次 1 胜 3）；2: 1/62；4: 1/62（同分，关键词有者胜）。
	got := FuseRRF([]int64{1, 2, 3}, []int64{3, 4, 1}, 60)
	want := []int64{1, 3, 2, 4}
	if len(got) != len(want) {
		t.Fatalf("FuseRRF 长度应为 %d，实际 %v", len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("FuseRRF 第 %d 位应为 %d，实际序列 %v", i, want[i], got)
		}
	}
	// k<=0 回落 60，单路输入保持原序，重复 id 只计首次名次。
	if got := FuseRRF([]int64{7, 7, 9}, nil, 0); len(got) != 2 || got[0] != 7 || got[1] != 9 {
		t.Fatalf("FuseRRF 去重/默认 k 异常: %v", got)
	}
	if got := FuseRRF(nil, []int64{5, 6}, -1); len(got) != 2 || got[0] != 5 || got[1] != 6 {
		t.Fatalf("FuseRRF 纯向量路异常: %v", got)
	}
	if got := FuseRRF(nil, nil, 60); len(got) != 0 {
		t.Fatalf("FuseRRF 空输入应为空，实际 %v", got)
	}
}

// ---- 快照 TopK ----

func testMatrix(space, modelKey string, rows map[int64][]float32) *embeddingMatrix {
	m := &embeddingMatrix{space: space, modelKey: modelKey, indexByID: make(map[int64]int)}
	ids := make([]int64, 0, len(rows))
	for id := range rows {
		ids = append(ids, id)
	}
	// 确定性升序建矩阵（与发布路径一致）。
	for i := 0; i < len(ids); i++ {
		for j := i + 1; j < len(ids); j++ {
			if ids[j] < ids[i] {
				ids[i], ids[j] = ids[j], ids[i]
			}
		}
	}
	for _, id := range ids {
		vec := rows[id]
		scale, raw := QuantizeInt8(vec)
		m.dbIDs = append(m.dbIDs, id)
		m.scales = append(m.scales, scale)
		m.rows = append(m.rows, int8sFromBytes(raw))
		if m.dim == 0 {
			m.dim = len(vec)
		}
		m.indexByID[id] = len(m.dbIDs) - 1
	}
	return m
}

func TestEmbeddingSnapshotSearchSimilar(t *testing.T) {
	m := testMatrix(EmbeddingSpaceText, "m1", map[int64][]float32{
		1: {1, 0, 0},
		2: {0.9, 0.1, 0},
		3: {0, 0, 1},
	})
	m2 := testMatrix(EmbeddingSpaceText, "m2", map[int64][]float32{
		1: {0, 0, 1},
		2: {0, 1, 0},
		3: {1, 0, 0},
	})
	snap := &EmbeddingIndexSnapshot{
		matrices: map[embeddingMatrixKey]*embeddingMatrix{
			{space: EmbeddingSpaceText, modelKey: "m1"}: m,
			{space: EmbeddingSpaceText, modelKey: "m2"}: m2,
		},
		textKey: "m1", total: 6,
	}
	hits := snap.SearchSimilar(EmbeddingSpaceText, "m1", []float32{1, 0, 0}, 10, 0)
	if len(hits) != 3 || hits[0].ItemID != 1 || hits[1].ItemID != 2 || hits[2].ItemID != 3 {
		t.Fatalf("m1 TopK 顺序异常: %+v", hits)
	}
	if hits[0].ID != "a-1" {
		t.Fatalf("ScoredItem.ID 应为 a-1，实际 %q", hits[0].ID)
	}
	// 排除自身。
	hits = snap.SearchSimilar(EmbeddingSpaceText, "", []float32{1, 0, 0}, 10, 1)
	if len(hits) != 2 || hits[0].ItemID != 2 {
		t.Fatalf("排除自身后应首位为 2，实际 %+v", hits)
	}
	// 模型隔离：同 query 在 m2 下首位应为 3。
	hits = snap.SearchSimilar(EmbeddingSpaceText, "m2", []float32{1, 0, 0}, 10, 0)
	if len(hits) == 0 || hits[0].ItemID != 3 {
		t.Fatalf("m2 隔离检索首位应为 3，实际 %+v", hits)
	}
	// 维度不符 / 无模型 / 空快照均返回 nil（上层回落关键词）。
	if got := snap.SearchSimilar(EmbeddingSpaceText, "m1", []float32{1, 0}, 10, 0); got != nil {
		t.Fatalf("维度不符应返回 nil，实际 %+v", got)
	}
	if got := snap.SearchSimilar(EmbeddingSpaceText, "missing", []float32{1, 0, 0}, 10, 0); got != nil {
		t.Fatalf("无模型应返回 nil，实际 %+v", got)
	}
	var nilSnap *EmbeddingIndexSnapshot
	if got := nilSnap.SearchSimilar(EmbeddingSpaceText, "", []float32{1, 0, 0}, 10, 0); got != nil {
		t.Fatalf("nil 快照应返回 nil，实际 %+v", got)
	}
	// VectorFor 反量化往返。
	vec, ok := snap.VectorFor(EmbeddingSpaceText, "m1", 2)
	if !ok || len(vec) != 3 || math.Abs(float64(vec[0]-0.9)) > 0.01 {
		t.Fatalf("VectorFor 往返异常: %v ok=%v", vec, ok)
	}
}

// ---- 嵌入队列（真实 Hub 库 + 假 Swift 客户端） ----

type fakeEmbedOCRClient struct{ failText bool }

func (c *fakeEmbedOCRClient) Run(_ context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
	if req.Op != ocrhelper.OCROpEmbed {
		return ocrhelper.OCRHelperResult{Status: "error", Code: ocrhelper.OCRCodeUnsupported, Error: "fake client 只支持 embed"}, nil
	}
	switch req.Mode {
	case ocrhelper.EmbedModeText:
		if c.failText {
			return ocrhelper.OCRHelperResult{Status: "error", Code: ocrhelper.OCRCodeIO, Error: "fake embed 失败"}, nil
		}
		switch {
		case strings.Contains(req.Text, "猫"):
			return ocrhelper.OCRHelperResult{Status: "ready", Vector: []float32{1, 0, 0}, Dim: 3, ModelKey: SwiftTextEmbeddingModelKey}, nil
		case strings.Contains(req.Text, "狗"):
			return ocrhelper.OCRHelperResult{Status: "ready", Vector: []float32{0, 1, 0}, Dim: 3, ModelKey: SwiftTextEmbeddingModelKey}, nil
		default:
			return ocrhelper.OCRHelperResult{Status: "ready", Vector: []float32{0.6, 0.8, 0}, Dim: 3, ModelKey: SwiftTextEmbeddingModelKey}, nil
		}
	case ocrhelper.EmbedModeImage:
		return ocrhelper.OCRHelperResult{Status: "ready", Vector: []float32{0, 0, 1}, Dim: 3, ModelKey: SwiftImageEmbeddingModelKey}, nil
	default:
		return ocrhelper.OCRHelperResult{Status: "error", Code: ocrhelper.OCRCodeUnsupported, Error: "fake embed 未知 mode"}, nil
	}
}

func newEmbedQueueStore(t *testing.T, client *fakeEmbedOCRClient) (*LibraryStore, []model.AssetItem) {
	t.Helper()
	store := m5OpenHubStore(t)
	store.SetOCRClient(client)
	var items []model.AssetItem
	for _, tc := range []struct{ title, body string }{
		{"花园里的猫", "一只橘猫在花园里晒太阳，猫咪很悠闲"},
		{"河边的狗", "金毛犬在河边散步，狗在追逐飞盘"},
		{"窗台的鸟", "麻雀停在窗台上啄食小米"},
	} {
		item, err := store.CreateCollectionNote(tc.title, tc.body, "", nil)
		if err != nil {
			t.Fatalf("建测试条目失败: %v", err)
		}
		items = append(items, item)
	}
	return store, items
}

// drainEmbeddingQueue 同步跑完当前可领取的嵌入任务（模拟泵的一轮循环）。
func drainEmbeddingQueue(t *testing.T, store *LibraryStore) int {
	t.Helper()
	count := 0
	for {
		job, ok, err := store.NextEmbeddingJob()
		if err != nil {
			t.Fatalf("领取嵌入任务失败: %v", err)
		}
		if !ok {
			return count
		}
		ctx, cancel := store.EmbeddingContext()
		vec, actualKey, runErr := store.RunEmbeddingJob(ctx, job)
		cancel()
		if err := store.CompleteEmbedding(job, vec, actualKey, runErr); err != nil {
			t.Fatalf("回写嵌入失败: %v", err)
		}
		count++
		if count > 100 {
			t.Fatal("嵌入队列疑似忙循环（计数超 100）")
		}
	}
}

func TestEmbeddingQueueTextLifecycle(t *testing.T) {
	store, items := newEmbedQueueStore(t, &fakeEmbedOCRClient{})
	status := store.EmbeddingStatus()
	if status.Indexed != 0 || status.Total != 3 || status.TextModel != SwiftTextEmbeddingModelKey || status.ImageModel != SwiftImageEmbeddingModelKey {
		t.Fatalf("初始嵌入状态异常: %+v", status)
	}
	if n := drainEmbeddingQueue(t, store); n != 3 {
		t.Fatalf("首轮应生成 3 条文本嵌入，实际 %d", n)
	}
	status = store.EmbeddingStatus()
	if status.Indexed != 3 || status.Running || status.LastError != "" {
		t.Fatalf("生成后嵌入状态异常: %+v", status)
	}
	// src_hash 去重：第二轮无任务可领。
	if n := drainEmbeddingQueue(t, store); n != 0 {
		t.Fatalf("去重后第二轮应为 0 个任务，实际 %d", n)
	}
	// 语义检索：[1,0,0] query 首位应为猫条目。
	hits := store.SearchSimilar(EmbeddingSpaceText, "", []float32{1, 0, 0}, 10, 0)
	if len(hits) != 3 || hits[0].ID != items[0].ID {
		t.Fatalf("语义检索首位应为猫条目 %s，实际 %+v", items[0].ID, hits)
	}
	// 相似素材：以猫条目自身向量（text 空间）查相似，排除自身、狗条目应靠前。
	similar := store.SimilarItems(items[0].ID, "text", 10)
	if len(similar) == 0 {
		t.Fatal("SimilarItems 不应为空")
	}
	for _, h := range similar {
		if h.ID == items[0].ID {
			t.Fatalf("SimilarItems 不应包含自身: %+v", similar)
		}
	}
	// Rebuild 清空后可重新排队。
	if err := store.RebuildEmbeddings(); err != nil {
		t.Fatalf("RebuildEmbeddings 失败: %v", err)
	}
	if got := store.EmbeddingStatus().Indexed; got != 0 {
		t.Fatalf("Rebuild 后 Indexed 应为 0，实际 %d", got)
	}
	if n := drainEmbeddingQueue(t, store); n != 3 {
		t.Fatalf("Rebuild 后应重新生成 3 条，实际 %d", n)
	}
}

func TestEmbeddingQueueGenerationInvalidatesStale(t *testing.T) {
	store, _ := newEmbedQueueStore(t, &fakeEmbedOCRClient{})
	job, ok, err := store.NextEmbeddingJob()
	if err != nil || !ok {
		t.Fatalf("领取任务失败: ok=%v err=%v", ok, err)
	}
	ctx, cancel := store.EmbeddingContext()
	vec, actualKey, runErr := store.RunEmbeddingJob(ctx, job)
	cancel()
	if runErr != nil {
		t.Fatalf("运行嵌入失败: %v", runErr)
	}
	// 计算期间触发重建（推进代际）→ 在途结果必须作废。
	if err := store.RebuildEmbeddings(); err != nil {
		t.Fatalf("Rebuild 失败: %v", err)
	}
	if err := store.CompleteEmbedding(job, vec, actualKey, nil); err != nil {
		t.Fatalf("过期回写不应报错: %v", err)
	}
	if got := store.EmbeddingStatus().Indexed; got != 0 {
		t.Fatalf("过期结果应被丢弃，Indexed 应为 0，实际 %d", got)
	}
}

func TestEmbeddingQueueFailureNoBusyLoop(t *testing.T) {
	store, _ := newEmbedQueueStore(t, &fakeEmbedOCRClient{failText: true})
	// 每个条目失败一次后按源哈希记失败标记：首轮尝试 3 条后队列排空，不忙循环。
	if n := drainEmbeddingQueue(t, store); n != 3 {
		t.Fatalf("首轮应尝试 3 条（各失败一次），实际 %d", n)
	}
	if n := drainEmbeddingQueue(t, store); n != 0 {
		t.Fatalf("失败标记后不应忙循环重试，实际又领 %d 条", n)
	}
	status := store.EmbeddingStatus()
	if status.Indexed != 0 || status.LastError == "" {
		t.Fatalf("失败后状态应含最近错误: %+v", status)
	}
	// Rebuild 清失败标记，可重新尝试。
	if err := store.RebuildEmbeddings(); err != nil {
		t.Fatalf("Rebuild 失败: %v", err)
	}
	job, ok, err := store.NextEmbeddingJob()
	if err != nil || !ok {
		t.Fatalf("Rebuild 后应能重新领取: ok=%v err=%v", ok, err)
	}
	_ = job
}

func TestEmbeddingQueueImageJob(t *testing.T) {
	store := m5OpenHubStore(t)
	store.SetOCRClient(&fakeEmbedOCRClient{})
	img := m5AddCollectionImage(t, store, "橘猫照片", "embed-cat.png", "https://x.com/a/status/1", "一只橘猫")
	// 文本（标题）与图片各一条任务。
	n := drainEmbeddingQueue(t, store)
	if n != 2 {
		t.Fatalf("图片条目应产生 text+image 两条嵌入任务，实际 %d", n)
	}
	status := store.EmbeddingStatus()
	if status.Indexed != 2 {
		t.Fatalf("Indexed 应为 2（text+image），实际 %+v", status)
	}
	// auto 相似：图片条目优先用 image 向量；库内仅此一条时排除自身后为空（不报错）。
	if got := store.SimilarItems(img.ID, "auto", 10); len(got) != 0 {
		t.Fatalf("单条目库 auto 相似应为空，实际 %+v", got)
	}
	if n := drainEmbeddingQueue(t, store); n != 0 {
		t.Fatalf("图片去重后第二轮应为 0，实际 %d", n)
	}
}

func TestEmbeddingRowsMissingTableSafeSkip(t *testing.T) {
	store := m5OpenHubStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15_000_000_000)
	defer cancel()
	if _, err := store.db.Execute(ctx, `DROP TABLE item_embeddings`); err != nil {
		t.Fatalf("删表模拟 V5 无表失败: %v", err)
	}
	// 直接走载入入口：安全跳过不报错，快照为空。
	store.loadEmbeddingRows()
	if got := store.EmbeddingStatus().Indexed; got != 0 {
		t.Fatalf("无表时 Indexed 应为 0，实际 %d", got)
	}
	if got := store.SearchSimilar(EmbeddingSpaceText, "", []float32{1, 0, 0}, 10, 0); got != nil {
		t.Fatalf("无表时检索应返回 nil，实际 %+v", got)
	}
	job, ok, err := store.NextEmbeddingJob()
	if err != nil || ok {
		t.Fatalf("无表时应安全无任务: ok=%v err=%v job=%+v", ok, err, job)
	}
}

func TestSetItemEmbeddingSeedsSnapshot(t *testing.T) {
	store, items := newEmbedQueueStore(t, &fakeEmbedOCRClient{})
	if err := store.SetItemEmbedding(items[0].ID, EmbeddingSpaceText, SwiftTextEmbeddingModelKey, []float32{2, 0, 0}, "hash-a"); err != nil {
		t.Fatalf("SetItemEmbedding 失败: %v", err)
	}
	if err := store.SetItemEmbedding(items[1].ID, EmbeddingSpaceText, SwiftTextEmbeddingModelKey, []float32{0, 3, 0}, "hash-b"); err != nil {
		t.Fatalf("SetItemEmbedding 失败: %v", err)
	}
	hits := store.SearchSimilar(EmbeddingSpaceText, "", []float32{1, 0, 0}, 10, 0)
	if len(hits) != 2 || hits[0].ID != items[0].ID {
		t.Fatalf("种子向量检索异常: %+v", hits)
	}
	if err := store.SetItemEmbedding(items[0].ID, "bogus", "", []float32{1}, ""); err == nil {
		t.Fatal("非法 space 应报错")
	}
	if err := store.SetItemEmbedding("a-999999", EmbeddingSpaceText, "", []float32{1}, ""); err == nil {
		t.Fatal("不存在的条目应报错")
	}
}

type failingAPIEmbeddingClient struct{}

func (failingAPIEmbeddingClient) CreateEmbedding(_ context.Context, _ ai.AIConfig, _ string) ([]float32, error) {
	return nil, errors.New("模拟 Ollama 离线")
}

// TestEmbeddingAPIFallbackUsesActualModelKeyAndDimGuard 验证：
// 1) API 嵌入失败回退 Swift 时按实际 swift:* 模型键落库而非污染 api:* 模型键（B4）；
// 2) 同一 (space, model_key) 写入不同维度向量时被明确拒绝。
func TestEmbeddingAPIFallbackUsesActualModelKeyAndDimGuard(t *testing.T) {
	store, items := newEmbedQueueStore(t, &fakeEmbedOCRClient{})
	store.SetEmbeddingClient(failingAPIEmbeddingClient{})

	job := EmbeddingJob{
		ItemID:     items[0].ID,
		DBID:       itemDBID(items[0]),
		Space:      EmbeddingSpaceText,
		ModelKey:   "api:qwen3-embedding",
		UseAPI:     true,
		APICfg:     ai.AIConfig{BaseURL: "http://127.0.0.1:11434/v1", Model: "qwen3-embedding"},
		Text:       "猫在花园晒太阳",
		SrcHash:    "src-hash-1",
		Generation: store.embeddingGeneration(),
	}
	vec, actualKey, err := store.RunEmbeddingJob(context.Background(), job)
	if err != nil {
		t.Fatalf("API 离线时应回退 Swift 成功，got err=%v", err)
	}
	if actualKey != SwiftTextEmbeddingModelKey {
		t.Fatalf("回退 Swift 应返回 %q，实际 %q", SwiftTextEmbeddingModelKey, actualKey)
	}
	if err := store.CompleteEmbedding(job, vec, actualKey, nil); err != nil {
		t.Fatalf("CompleteEmbedding 失败: %v", err)
	}
	// 确认绝未写入 api:qwen3-embedding 矩阵，而是写入了 swift:* 矩阵。
	if got := store.SearchSimilar(EmbeddingSpaceText, "api:qwen3-embedding", []float32{1, 0, 0}, 5, 0); len(got) != 0 {
		t.Fatalf("回退结果绝不能污染 api:qwen3-embedding 矩阵: %+v", got)
	}
	if got := store.SearchSimilar(EmbeddingSpaceText, SwiftTextEmbeddingModelKey, []float32{1, 0, 0}, 5, 0); len(got) != 1 || got[0].ID != items[0].ID {
		t.Fatalf("回退结果应落在 %s 矩阵: %+v", SwiftTextEmbeddingModelKey, got)
	}
	// 维度一致性守卫：同一 (text, swift:nl-contextual-zh-v1) 已有 3 维向量，尝试写入 2 维向量必须被拒。
	if err := store.SetItemEmbedding(items[1].ID, EmbeddingSpaceText, SwiftTextEmbeddingModelKey, []float32{1, 0}, "hash-mismatch"); err == nil || !strings.Contains(err.Error(), "维度") {
		t.Fatalf("同一模型矩阵写入不同维度向量应被拒绝，实际 err=%v", err)
	}
}

// TestEmbeddingAPIFallbackQueueDrainsWithoutLivelock 验证 N1：
// 配置了 API 嵌入且 API 离线时，经过真实 NextEmbeddingJob 领取循环：
// 1) 每条条目最多领取一次（总领取数 <= 条目数），队列可正常排空绝不死循环；
// 2) 回退向量全部落在 swift:* 矩阵且不污染 api:* 矩阵，同时记录降级原因。
func TestEmbeddingAPIFallbackQueueDrainsWithoutLivelock(t *testing.T) {
	store, items := newEmbedQueueStore(t, &fakeEmbedOCRClient{})
	cfgPath := filepath.Join(t.TempDir(), "ai-config.json")
	settings := ai.DefaultAISettings()
	settings.Providers = []ai.AIProvider{{
		ID:            "p_ollama",
		Name:          "Ollama",
		BaseURL:       "http://127.0.0.1:11434/v1",
		EnabledModels: []ai.AIEnabledModel{{ID: "qwen3-embedding"}},
	}}
	settings.Features[ai.AIFeatureEmbedding] = ai.AIFeatureBinding{
		Enabled:    true,
		ProviderID: "p_ollama",
		Model:      "qwen3-embedding",
	}
	if err := ai.SaveAISettings(cfgPath, settings); err != nil {
		t.Fatalf("保存 AI 测试配置失败: %v", err)
	}
	store.SetAIConfigPath(cfgPath)
	store.SetEmbeddingClient(failingAPIEmbeddingClient{})

	claimed := drainEmbeddingQueue(t, store)
	if claimed != len(items) {
		t.Fatalf("首轮应每条领取一次并排空（期望 %d 次），实际 %d 次", len(items), claimed)
	}
	if again := drainEmbeddingQueue(t, store); again != 0 {
		t.Fatalf("回退落库后第二轮不得再重复领取（防 N1 死循环），实际又领 %d 次", again)
	}
	if got := store.SearchSimilar(EmbeddingSpaceText, "api:qwen3-embedding", []float32{1, 0, 0}, 10, 0); len(got) != 0 {
		t.Fatalf("离线回退绝不能污染 api:qwen3-embedding 矩阵: %+v", got)
	}
	if got := store.SearchSimilar(EmbeddingSpaceText, SwiftTextEmbeddingModelKey, []float32{1, 0, 0}, 10, 0); len(got) != len(items) {
		t.Fatalf("回退向量应全部落在 %s 矩阵（期望 %d 条），实际 %d 条", SwiftTextEmbeddingModelKey, len(items), len(got))
	}
	if status := store.EmbeddingStatus(); !strings.Contains(status.LastError, "回退模型") {
		t.Fatalf("EmbeddingStatus 应记录回退原因，实际 %+v", status)
	}
}

// BenchmarkEmbeddingTopK10K 基准：10,000 条 × 1024 维量化向量点积 TopK，
// 目标 ≤ 20 ms/op（纯 Go 分片并发）。构建成本在计时外。
func BenchmarkEmbeddingTopK10K(b *testing.B) {
	const n = 10000
	const dim = 1024
	rng := rand.New(rand.NewSource(42))
	rows := make(map[int64][]float32, n)
	for i := 1; i <= n; i++ {
		vec := make([]float32, dim)
		for j := range vec {
			vec[j] = rng.Float32()*2 - 1
		}
		rows[int64(i)] = vec
	}
	m := testMatrix(EmbeddingSpaceText, "bench", rows)
	snap := &EmbeddingIndexSnapshot{
		matrices: map[embeddingMatrixKey]*embeddingMatrix{{space: EmbeddingSpaceText, modelKey: "bench"}: m},
		textKey:  "bench", total: n,
	}
	query := make([]float32, dim)
	for j := range query {
		query[j] = rng.Float32()*2 - 1
	}
	if got := snap.SearchSimilar(EmbeddingSpaceText, "bench", query, 10, 0); len(got) != 10 {
		b.Fatalf("TopK 应返回 10 条，实际 %d", len(got))
	}
	b.ResetTimer()
	var sink []ScoredItem
	for i := 0; i < b.N; i++ {
		sink = snap.SearchSimilar(EmbeddingSpaceText, "bench", query, 10, 0)
	}
	_ = sink
}
