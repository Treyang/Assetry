package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"assetry/internal/core/ai"
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"assetry/internal/core/schema"
)

// 018 M5 双后端语义嵌入与混合检索:
//   - 文本嵌入优先走已配置的 OpenAI/Ollama /v1/embeddings，未配置或失败回退常驻 Swift NLContextualEmbedding；
//   - 图片特征始终走常驻 Swift VNGenerateImageFeaturePrintRequest；
//   - 向量以 int8 + scale 紧凑量化存入 V6 item_embeddings，开库加载为只读原子矩阵快照（atomic.Pointer），
//     查询协程无锁读取；纯关键词检索路径完全不触碰本文件，保持 µs 级零退化。
// SQLite 写入与内存行表变更仅限主线程（Next/Complete/Set/Rebuild/Load 入口），
// RunEmbeddingJob 与 EmbedTextForQuery 在主线程外执行网络/子进程调用。

const (
	EmbeddingSpaceText  = "text"
	EmbeddingSpaceImage = "image"

	// SwiftTextEmbeddingModelKey 文本端侧模型键（与 Swift Embedder.textModelKey 一致）。
	SwiftTextEmbeddingModelKey = "swift:nl-contextual-zh-v1"
	// SwiftImageEmbeddingModelKey 图片端侧模型键（与 Swift Embedder.imageModelKey 一致）。
	SwiftImageEmbeddingModelKey = "swift:vn-featureprint-v1"

	// DefaultRRFK 是标准 RRF 融合常数（k=60）。
	DefaultRRFK = 60

	embeddingTextMaxRunes     = 4000
	embeddingTextCacheMax     = 8192
	embeddingParallelMinItems = 2048
	embeddingParallelMaxWorks = 8
	embeddingDefaultContext   = 30 * time.Second
)

func apiEmbeddingModelKey(modelName string) string {
	return "api:" + strings.TrimSpace(modelName)
}

// EmbeddingStatus 是语义嵌入队列的只读状态快照（供检查器与设置页展示）。
type EmbeddingStatus struct {
	TextModel  string
	ImageModel string
	Indexed    int
	Total      int
	Running    bool
	LastError  string
}

// ScoredItem 是向量检索命中的一条候选（ItemID 为库内自增数字 id，ID 为 "a-<n>" 条目 id 形态）。
type ScoredItem struct {
	ItemID int64   `json:"itemId"`
	ID     string  `json:"id"`
	Score  float32 `json:"score"`
}

// EmbeddingJob 是主线程领取的一次嵌入任务；携带文本或图片路径、模型键与代际，
// worker 算完经 CompleteEmbedding 回写时代际不符的结果一律作废（切库/只读/重建后）。
type EmbeddingJob struct {
	ItemID       string
	DBID         int64
	Space        string // text | image
	ModelKey     string
	SrcHash      string
	Text         string
	AbsolutePath string
	Generation   int64
	UseAPI       bool
	APICfg       ai.AIConfig
}

// ---- 量化与点积（纯函数，worker/查询协程安全） ----

// QuantizeInt8 以 maxAbs/127 为 scale 把 float 向量量化为 int8 字节（每 1024 维约 1 KB）。
// 零向量返回 scale=1 与全零字节；结果可经 DotInt8/DotFloat32Int8 还原近似点积，相对误差极低。
func QuantizeInt8(vec []float32) (float32, []byte) {
	raw := make([]byte, len(vec))
	var maxAbs float32
	for _, v := range vec {
		if a := float32(math.Abs(float64(v))); a > maxAbs {
			maxAbs = a
		}
	}
	if maxAbs <= 0 {
		return 1, raw
	}
	scale := maxAbs / 127
	for i, v := range vec {
		q := int(math.Round(float64(v / scale)))
		if q > 127 {
			q = 127
		} else if q < -127 {
			q = -127
		}
		raw[i] = byte(int8(q))
	}
	return scale, raw
}

// DotInt8 计算两个量化向量的近似点积：aScale*bScale*Σ(a_i*b_i)，长度取较短者。
func DotInt8(aScale float32, a []int8, bScale float32, b []int8) float32 {
	n := min(len(a), len(b))
	var sum float32
	for i := 0; i < n; i++ {
		sum += float32(a[i]) * float32(b[i])
	}
	return sum * aScale * bScale
}

// DotFloat32Int8 计算 float 查询向量与 int8 库向量的点积（scale 为库向量量化尺度）。
func DotFloat32Int8(query []float32, scale float32, vec []int8) float32 {
	n := min(len(query), len(vec))
	if n == 0 {
		return 0
	}
	q, v := query[:n:n], vec[:n:n]
	var s0, s1, s2, s3 float32
	i := 0
	for ; i+7 < n; i += 8 {
		s0 += q[i]*float32(v[i]) + q[i+4]*float32(v[i+4])
		s1 += q[i+1]*float32(v[i+1]) + q[i+5]*float32(v[i+5])
		s2 += q[i+2]*float32(v[i+2]) + q[i+6]*float32(v[i+6])
		s3 += q[i+3]*float32(v[i+3]) + q[i+7]*float32(v[i+7])
	}
	sum := (s0 + s1) + (s2 + s3)
	for ; i < n; i++ {
		sum += q[i] * float32(v[i])
	}
	return sum * scale
}

// DotQueryInt8 与 DotFloat32Int8 等价（查询侧命名的别名入口）。
func DotQueryInt8(query []float32, scale float32, vec []int8) float32 {
	return DotFloat32Int8(query, scale, vec)
}

// NormalizeL2 返回向量的 L2 归一化副本；空向量或零向量返回 nil。
func NormalizeL2(vec []float32) []float32 {
	var sumSq float64
	for _, v := range vec {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return nil
		}
		sumSq += float64(v) * float64(v)
	}
	if sumSq <= 0 {
		return nil
	}
	scale := float32(1.0 / math.Sqrt(sumSq))
	out := make([]float32, len(vec))
	for i, v := range vec {
		out[i] = v * scale
	}
	return out
}

func int8sFromBytes(raw []byte) []int8 {
	out := make([]int8, len(raw))
	for i, b := range raw {
		out[i] = int8(b)
	}
	return out
}

// ---- RRF 融合（标准公式，纯函数） ----

// FuseRRF 按标准 Reciprocal Rank Fusion 融合关键词排名与向量排名：score = Σ 1/(k + rank)，rank 从 1 起。
// k<=0 时取 DefaultRRFK(60)；同分时保持关键词优先级（关键词排名靠前者优先，其次向量排名，最后按 id 升序确定性破平）。
// 输入列表内重复 id 只计首次出现名次；空输入返回空切片（非 nil 亦可，调用方按 len 判断）。
func FuseRRF(keywordIDs []int64, vectorIDs []int64, k int) []int64 {
	if k <= 0 {
		k = DefaultRRFK
	}
	type candidate struct {
		id      int64
		score   float64
		kwRank  int // 0 表示不在关键词列表
		vecRank int // 0 表示不在向量列表
	}
	byID := make(map[int64]*candidate)
	order := make([]int64, 0, len(keywordIDs)+len(vectorIDs))
	apply := func(ids []int64, isKeyword bool) {
		seen := make(map[int64]bool, len(ids))
		for i, id := range ids {
			if id == 0 || seen[id] {
				continue
			}
			seen[id] = true
			rank := i + 1
			c, ok := byID[id]
			if !ok {
				c = &candidate{id: id}
				byID[id] = c
				order = append(order, id)
			}
			c.score += 1.0 / float64(k+rank)
			if isKeyword {
				c.kwRank = rank
			} else {
				c.vecRank = rank
			}
		}
	}
	apply(keywordIDs, true)
	apply(vectorIDs, false)
	cands := make([]*candidate, 0, len(order))
	for _, id := range order {
		cands = append(cands, byID[id])
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.score != b.score {
			return a.score > b.score
		}
		// 关键词优先：有关键词名次者胜；都有时名次靠前者胜。
		aHasKw, bHasKw := a.kwRank > 0, b.kwRank > 0
		if aHasKw != bHasKw {
			return aHasKw
		}
		if aHasKw && a.kwRank != b.kwRank {
			return a.kwRank < b.kwRank
		}
		if a.vecRank != b.vecRank {
			if a.vecRank == 0 {
				return false
			}
			if b.vecRank == 0 {
				return true
			}
			return a.vecRank < b.vecRank
		}
		return a.id < b.id
	})
	out := make([]int64, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.id)
	}
	return out
}

// ---- 只读原子矩阵快照 ----

type embeddingMatrixKey struct {
	space    string
	modelKey string
}

type embeddingMatrix struct {
	space     string
	modelKey  string
	dim       int
	dbIDs     []int64
	scales    []float32
	flatData  []int8
	rows      [][]int8
	indexByID map[int64]int
}

// EmbeddingIndexSnapshot 是按 (space, model_key) 隔离的只读向量矩阵集合，
// 经 atomic.Pointer 原子发布（与 MediaSnapshot 同构），查询协程无锁读取、永不变更已发布内容。
type EmbeddingIndexSnapshot struct {
	matrices map[embeddingMatrixKey]*embeddingMatrix
	textKey  string
	imageKey string
	total    int
}

func (s *EmbeddingIndexSnapshot) activeKeyForSpace(space string) string {
	if s == nil {
		return ""
	}
	if space == EmbeddingSpaceImage {
		return s.imageKey
	}
	return s.textKey
}

// Count 返回指定 (space, model_key) 的矩阵条数（modelKey 为空取该 space 的激活模型）。
func (s *EmbeddingIndexSnapshot) Count(space, modelKey string) int {
	if s == nil {
		return 0
	}
	key := modelKey
	if key == "" {
		key = s.activeKeyForSpace(space)
	}
	if m := s.matrices[embeddingMatrixKey{space: space, modelKey: key}]; m != nil {
		return len(m.dbIDs)
	}
	return 0
}

// Total 返回快照内全部向量行数。
func (s *EmbeddingIndexSnapshot) Total() int {
	if s == nil {
		return 0
	}
	return s.total
}

func (m *embeddingMatrix) rowSlice(i int) []int8 {
	if len(m.flatData) > 0 && m.dim > 0 {
		off := i * m.dim
		return m.flatData[off : off+m.dim]
	}
	return m.rows[i]
}

// VectorFor 返回指定条目在该空间/模型下的反量化向量副本（不存在返回 ok=false）。
func (s *EmbeddingIndexSnapshot) VectorFor(space, modelKey string, dbID int64) ([]float32, bool) {
	if s == nil {
		return nil, false
	}
	key := modelKey
	if key == "" {
		key = s.activeKeyForSpace(space)
	}
	m := s.matrices[embeddingMatrixKey{space: space, modelKey: key}]
	if m == nil {
		return nil, false
	}
	idx, ok := m.indexByID[dbID]
	if !ok {
		return nil, false
	}
	row := m.rowSlice(idx)
	out := make([]float32, len(row))
	scale := m.scales[idx]
	for i, v := range row {
		out[i] = float32(v) * scale
	}
	return out, true
}

// SearchSimilar 对指定 (space, modelKey) 矩阵做纯 Go 点积 TopK（modelKey 为空取该空间激活模型）。
// 数据量 >=2048 时自动多核分片并发归并；维度不符或无矩阵返回 nil（调用方回落关键词检索）。
func (s *EmbeddingIndexSnapshot) SearchSimilar(space, modelKey string, queryVec []float32, topK int, excludeID int64) []ScoredItem {
	if s == nil || len(queryVec) == 0 {
		return nil
	}
	key := modelKey
	if key == "" {
		key = s.activeKeyForSpace(space)
	}
	m := s.matrices[embeddingMatrixKey{space: space, modelKey: key}]
	if m == nil || m.dim != len(queryVec) || len(m.dbIDs) == 0 {
		return nil
	}
	if topK <= 0 {
		topK = 10
	}
	workers := 1
	if len(m.dbIDs) >= embeddingParallelMinItems {
		workers = min(runtime.NumCPU(), embeddingParallelMaxWorks)
		if workers < 1 {
			workers = 1
		}
	}
	if workers == 1 {
		return m.searchRange(0, len(m.dbIDs), queryVec, topK, excludeID)
	}
	var wg sync.WaitGroup
	partials := make([][]ScoredItem, workers)
	chunk := (len(m.dbIDs) + workers - 1) / workers
	for w := 0; w < workers; w++ {
		lo := w * chunk
		hi := min(lo+chunk, len(m.dbIDs))
		if lo >= hi {
			continue
		}
		wg.Add(1)
		go func(slot, lo, hi int) {
			defer wg.Done()
			partials[slot] = m.searchRange(lo, hi, queryVec, topK, excludeID)
		}(w, lo, hi)
	}
	wg.Wait()
	merged := make([]ScoredItem, 0, topK*workers)
	for _, p := range partials {
		merged = append(merged, p...)
	}
	sortScoredItems(merged)
	if len(merged) > topK {
		merged = merged[:topK]
	}
	return merged
}

type scoredCandidate struct {
	id    int64
	score float32
}

// worseScored 返回 a 是否排在 b 后面（用于维护最小堆：堆顶是最差元素）。
func worseScored(a, b scoredCandidate) bool {
	if a.score != b.score {
		return a.score < b.score
	}
	return a.id > b.id
}

func (m *embeddingMatrix) searchRange(lo, hi int, query []float32, topK int, excludeID int64) []ScoredItem {
	capK := min(topK, hi-lo)
	if capK <= 0 {
		return nil
	}
	heap := make([]scoredCandidate, 0, capK)
	dim := m.dim
	flat := m.flatData
	useFlat := len(flat) >= hi*dim && dim > 0
	for i := lo; i < hi; i++ {
		dbID := m.dbIDs[i]
		if dbID == excludeID {
			continue
		}
		var row []int8
		if useFlat {
			off := i * dim
			row = flat[off : off+dim]
		} else {
			row = m.rows[i]
		}
		sc := DotFloat32Int8(query, m.scales[i], row)
		cand := scoredCandidate{id: dbID, score: sc}
		if len(heap) < capK {
			heap = append(heap, cand)
			// sift up
			idx := len(heap) - 1
			for idx > 0 {
				p := (idx - 1) >> 1
				if !worseScored(heap[idx], heap[p]) {
					break
				}
				heap[idx], heap[p] = heap[p], heap[idx]
				idx = p
			}
		} else if worseScored(heap[0], cand) {
			heap[0] = cand
			// sift down
			idx, n := 0, len(heap)
			for {
				l := idx*2 + 1
				if l >= n {
					break
				}
				w := l
				if r := l + 1; r < n && worseScored(heap[r], heap[l]) {
					w = r
				}
				if !worseScored(heap[w], heap[idx]) {
					break
				}
				heap[idx], heap[w] = heap[w], heap[idx]
				idx = w
			}
		}
	}
	out := make([]ScoredItem, len(heap))
	for i, c := range heap {
		out[i] = ScoredItem{ItemID: c.id, ID: dbItemID(c.id), Score: c.score}
	}
	sortScoredItems(out)
	return out
}

func sortScoredItems(items []ScoredItem) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Score != items[j].Score {
			return items[i].Score > items[j].Score
		}
		return items[i].ItemID < items[j].ItemID
	})
}

// ---- LibraryStore 嵌入状态与索引行表（主线程写、原子快照读） ----

type embeddingRowKey struct {
	dbID     int64
	space    string
	modelKey string
}

type embeddingRow struct {
	dbID     int64
	space    string
	modelKey string
	dim      int
	scale    float32
	data     []int8 // 不可变：写入后永不原地修改，快照可安全共享引用
	srcHash  string
}

func (s *LibraryStore) EmbeddingSnapshot() *EmbeddingIndexSnapshot {
	if s == nil {
		return nil
	}
	return s.embeddingSnapshot.Load()
}

// SearchSimilar 在当前快照上检索（modelKey 为空取该空间激活模型），无矩阵/维度不符返回 nil。
func (s *LibraryStore) SearchSimilar(space, modelKey string, queryVec []float32, topK int, excludeID int64) []ScoredItem {
	if s == nil {
		return nil
	}
	return s.EmbeddingSnapshot().SearchSimilar(space, modelKey, queryVec, topK, excludeID)
}

// SimilarItems 按条目自身已存向量在指定空间（auto 时图片优先 image、无向量退回 text）取 TopN 相似项，排除自身。
func (s *LibraryStore) SimilarItems(itemID string, space string, limit int) []ScoredItem {
	if s == nil {
		return nil
	}
	idx := s.findItemIndex(itemID)
	if idx < 0 {
		return nil
	}
	if limit <= 0 {
		limit = 12
	}
	item := s.baseItems[idx]
	dbID := itemDBID(item)
	snap := s.EmbeddingSnapshot()
	if snap == nil {
		return nil
	}
	var order []string
	switch strings.ToLower(strings.TrimSpace(space)) {
	case EmbeddingSpaceText:
		order = []string{EmbeddingSpaceText}
	case EmbeddingSpaceImage:
		order = []string{EmbeddingSpaceImage}
	case "", "auto":
		if item.Kind == model.AssetKindImage {
			order = []string{EmbeddingSpaceImage, EmbeddingSpaceText}
		} else {
			order = []string{EmbeddingSpaceText}
		}
	default:
		return nil
	}
	for _, sp := range order {
		vec, ok := snap.VectorFor(sp, "", dbID)
		if !ok {
			continue
		}
		hits := snap.SearchSimilar(sp, "", vec, limit, dbID)
		// 快照可能含已删条目的行（行表不随删除清理）：只保留当前仍在内存索引中的条目。
		kept := hits[:0]
		for _, hit := range hits {
			if s.findItemIndex(hit.ID) >= 0 {
				kept = append(kept, hit)
			}
		}
		return kept
	}
	return nil
}

func (s *LibraryStore) embeddingGeneration() int64 {
	s.embedMu.Lock()
	defer s.embedMu.Unlock()
	return s.embedGeneration
}

func (s *LibraryStore) recordEmbeddingError(msg string) {
	s.embedMu.Lock()
	s.embedLastError = strings.TrimSpace(msg)
	s.embedMu.Unlock()
}

func embeddingInflightKey(dbID int64, space string) string {
	return fmt.Sprintf("%d|%s", dbID, space)
}

func embeddingFailedKey(dbID int64, space, srcHash string) string {
	return fmt.Sprintf("%d|%s|%s", dbID, space, srcHash)
}

// publishEmbeddingSnapshot 从主线程行表构建新快照并原子发布（行字节不可变，仅拷贝行头与索引）。
func (s *LibraryStore) publishEmbeddingSnapshot() {
	if s == nil {
		return
	}
	s.embedMu.Lock()
	textKey := s.embedActiveTextKey
	s.embedMu.Unlock()
	if textKey == "" {
		textKey = s.dominantEmbeddingKey(EmbeddingSpaceText)
	}
	imageKey := s.dominantEmbeddingKey(EmbeddingSpaceImage)
	if imageKey == "" {
		imageKey = SwiftImageEmbeddingModelKey
	}
	grouped := make(map[embeddingMatrixKey][]embeddingRow)
	for _, row := range s.embedRows {
		k := embeddingMatrixKey{space: row.space, modelKey: row.modelKey}
		grouped[k] = append(grouped[k], row)
	}
	matrices := make(map[embeddingMatrixKey]*embeddingMatrix, len(grouped))
	total := 0
	for k, rows := range grouped {
		sort.Slice(rows, func(i, j int) bool { return rows[i].dbID < rows[j].dbID })
		dim := 0
		if len(rows) > 0 {
			dim = rows[0].dim
		}
		var flat []int8
		if dim > 0 {
			flat = make([]int8, len(rows)*dim)
		}
		m := &embeddingMatrix{
			space: k.space, modelKey: k.modelKey, dim: dim,
			dbIDs: make([]int64, len(rows)), scales: make([]float32, len(rows)),
			flatData: flat, rows: make([][]int8, len(rows)), indexByID: make(map[int64]int, len(rows)),
		}
		for i, row := range rows {
			m.dbIDs[i] = row.dbID
			m.scales[i] = row.scale
			m.rows[i] = row.data
			if dim > 0 && len(row.data) == dim {
				copy(flat[i*dim:(i+1)*dim], row.data)
			} else if dim > 0 {
				m.flatData = nil
			}
			m.indexByID[row.dbID] = i
		}
		matrices[k] = m
		total += len(rows)
	}
	s.embeddingSnapshot.Store(&EmbeddingIndexSnapshot{
		matrices: matrices, textKey: textKey, imageKey: imageKey, total: total,
	})
}

func (s *LibraryStore) dominantEmbeddingKey(space string) string {
	counts := make(map[string]int)
	for _, row := range s.embedRows {
		if row.space == space {
			counts[row.modelKey]++
		}
	}
	best, bestCount := "", 0
	for key, n := range counts {
		if n > bestCount || (n == bestCount && (best == "" || key < best)) {
			best, bestCount = key, n
		}
	}
	return best
}

// resetEmbeddingState 清空行表/在途/失败标记并推进代际作废在途结果，随后发布空快照（切库/关库/重建共用，主线程调用）。
func (s *LibraryStore) resetEmbeddingState() {
	if s == nil {
		return
	}
	s.embedMu.Lock()
	s.embedGeneration++
	s.embedInflight = make(map[string]bool)
	s.embedFailed = make(map[string]bool)
	s.embedLastError = ""
	s.embedMu.Unlock()
	s.embedRows = make(map[embeddingRowKey]embeddingRow)
	s.embedTextCache = make(map[string]embeddingTextCacheEntry)
	s.embeddingSnapshot.Store(&EmbeddingIndexSnapshot{matrices: map[embeddingMatrixKey]*embeddingMatrix{}})
}

func (s *LibraryStore) embeddingTableExists(ctx context.Context) bool {
	if s == nil || s.db == nil {
		return false
	}
	cols, err := schema.TableColumns(ctx, s.db, "item_embeddings")
	return err == nil && len(cols) > 0
}

// loadEmbeddingRows 开库后把 V6 item_embeddings 全量载入主线程行表并发布快照；
// 旧 V5 只读库无表时安全跳过（空索引），读取失败明确通知且不阻塞开库（派生数据可重建）。
func (s *LibraryStore) loadEmbeddingRows() {
	if s == nil {
		return
	}
	s.resetEmbeddingState()
	if s.db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if !s.embeddingTableExists(ctx) {
		return
	}
	rows, err := s.db.Query(ctx, `SELECT item_id, space, model_key, dim, scale, vec, src_hash FROM item_embeddings`)
	if err != nil {
		s.recordEmbeddingError(fmt.Sprintf("读取语义嵌入索引失败：%v（语义检索暂不可用，关键词检索不受影响）", err))
		s.notifyMain(model.NoticeError, fmt.Sprintf("读取语义嵌入索引失败：%v（语义检索暂不可用，关键词检索不受影响）", err))
		return
	}
	for _, raw := range rows.Values {
		if len(raw) < 7 {
			continue
		}
		dbID := rowInt(raw, 0)
		space := strings.TrimSpace(rowStr(raw, 1))
		modelKey := strings.TrimSpace(rowStr(raw, 2))
		if dbID <= 0 || (space != EmbeddingSpaceText && space != EmbeddingSpaceImage) || modelKey == "" {
			continue
		}
		data := int8sFromBytes(blobBytes(raw[5]))
		if len(data) == 0 {
			continue
		}
		dim := int(rowInt(raw, 3))
		if dim <= 0 {
			dim = len(data)
		}
		if dim != len(data) {
			continue
		}
		scale := float32(rowFloat(raw, 4))
		srcHash := rowStr(raw, 6)
		s.embedRows[embeddingRowKey{dbID: dbID, space: space, modelKey: modelKey}] = embeddingRow{
			dbID: dbID, space: space, modelKey: modelKey, dim: dim, scale: scale, data: data, srcHash: srcHash,
		}
	}
	s.publishEmbeddingSnapshot()
}

func blobBytes(v any) []byte {
	switch b := v.(type) {
	case []byte:
		return append([]byte(nil), b...)
	case string:
		return []byte(b)
	default:
		return nil
	}
}

func rowFloat(row []any, i int) float64 {
	if i >= 0 && i < len(row) {
		switch n := row[i].(type) {
		case float64:
			return n
		case int64:
			return float64(n)
		}
	}
	return 0
}

// ---- 激活模型解析（双后端策略） ----

// resolveActiveTextModel 解析当前激活文本模型：已启用且绑定的 embedding API 配置优先；
// 未配置/未启用/残缺时回退 Swift 端侧模型键。结果同步进激活缓存供快照发布复用。
func (s *LibraryStore) resolveActiveTextModel() (string, ai.AIConfig, bool) {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return SwiftTextEmbeddingModelKey, ai.AIConfig{}, false
	}
	settings, err := ai.LoadAISettings(strings.TrimSpace(s.aiConfigPath))
	if err != nil {
		return SwiftTextEmbeddingModelKey, ai.AIConfig{}, false
	}
	binding := settings.Features[ai.AIFeatureEmbedding]
	if !binding.Enabled || strings.TrimSpace(binding.ProviderID) == "" || strings.TrimSpace(binding.Model) == "" {
		s.setActiveTextKey(SwiftTextEmbeddingModelKey)
		return SwiftTextEmbeddingModelKey, ai.AIConfig{}, false
	}
	cfg, err := settings.ResolveFeature(ai.AIFeatureEmbedding)
	if err != nil {
		s.setActiveTextKey(SwiftTextEmbeddingModelKey)
		return SwiftTextEmbeddingModelKey, ai.AIConfig{}, false
	}
	cfg = ai.NormalizeAIConfig(cfg)
	cfg.Enabled = true
	if _, err := ai.BuildEmbeddingsURL(cfg.BaseURL); err != nil {
		s.setActiveTextKey(SwiftTextEmbeddingModelKey)
		return SwiftTextEmbeddingModelKey, ai.AIConfig{}, false
	}
	key := apiEmbeddingModelKey(cfg.Model)
	s.setActiveTextKey(key)
	return key, cfg, true
}

func (s *LibraryStore) setActiveTextKey(key string) {
	s.embedMu.Lock()
	s.embedActiveTextKey = key
	s.embedMu.Unlock()
}

// EmbeddingStatus 返回当前激活文本/图片模型、已索引条数、总条目数、运行态与最近错误。
func (s *LibraryStore) EmbeddingStatus() EmbeddingStatus {
	if s == nil {
		return EmbeddingStatus{TextModel: SwiftTextEmbeddingModelKey, ImageModel: SwiftImageEmbeddingModelKey}
	}
	textKey, _, _ := s.resolveActiveTextModel()
	snap := s.EmbeddingSnapshot()
	indexed := 0
	if snap != nil {
		indexed = snap.Count(EmbeddingSpaceText, textKey) + snap.Count(EmbeddingSpaceImage, SwiftImageEmbeddingModelKey)
	}
	s.embedMu.Lock()
	running := len(s.embedInflight) > 0
	lastErr := s.embedLastError
	s.embedMu.Unlock()
	return EmbeddingStatus{
		TextModel: textKey, ImageModel: SwiftImageEmbeddingModelKey,
		Indexed: indexed, Total: len(s.baseItems), Running: running, LastError: lastErr,
	}
}

// SetEmbeddingClient 注入 API 嵌入客户端（测试替身）；为空时按 aiClient 类型断言或默认 OpenAICompatClient。
func (s *LibraryStore) SetEmbeddingClient(c ai.EmbeddingClient) {
	if s != nil {
		s.embeddingClient = c
	}
}

func (s *LibraryStore) embeddingAPIClient() ai.EmbeddingClient {
	if s != nil {
		if s.embeddingClient != nil {
			return s.embeddingClient
		}
		if s.aiClient != nil {
			if ec, ok := s.aiClient.(ai.EmbeddingClient); ok {
				return ec
			}
		}
	}
	return ai.OpenAICompatClient{}
}

func (s *LibraryStore) swiftEmbedClient() ocrhelper.OCRClient {
	if s != nil && s.ocrClient != nil {
		return s.ocrClient
	}
	return ocrhelper.SwiftOCRHelperClient{}
}

// EmbedTextForQuery 在主线程外计算查询文本向量（API 优先、失败回退 Swift），返回向量与实际模型键。
// 调用方负责给 ctx 设短超时；失败时返回 error 由上层静默回落纯关键词检索。
func (s *LibraryStore) EmbedTextForQuery(ctx context.Context, text string) ([]float32, string, error) {
	if s == nil {
		return nil, "", fmt.Errorf("尚未连接资产库，无法计算查询向量")
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, "", fmt.Errorf("查询文本为空，无法计算查询向量")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	textKey, cfg, useAPI := s.resolveActiveTextModel()
	if useAPI {
		if vec, err := s.embeddingAPIClient().CreateEmbedding(ctx, cfg, trimmed); err == nil && len(vec) > 0 {
			return vec, textKey, nil
		}
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		// API 已配置但失败（离线等）：继续尝试端侧回退，两者皆败才由上层回落关键词。
	}
	vec, swiftKey, err := s.runSwiftEmbedText(ocrhelper.WithHighPriority(ctx), trimmed)
	if err != nil {
		return nil, "", err
	}
	return vec, swiftKey, nil
}

func (s *LibraryStore) runSwiftEmbedText(ctx context.Context, text string) ([]float32, string, error) {
	return s.runSwiftEmbed(ctx, ocrhelper.OCRRequest{Op: ocrhelper.OCROpEmbed, Mode: ocrhelper.EmbedModeText, Text: text})
}

func (s *LibraryStore) runSwiftEmbed(ctx context.Context, req ocrhelper.OCRRequest) ([]float32, string, error) {
	res, err := s.swiftEmbedClient().Run(ctx, req)
	if err != nil {
		return nil, "", fmt.Errorf("调用 Swift 嵌入失败: %w", err)
	}
	if strings.TrimSpace(res.Status) != "ready" || len(res.Vector) == 0 {
		msg := strings.TrimSpace(res.Error)
		if msg == "" {
			msg = "Swift 嵌入未返回向量"
		}
		if code := strings.TrimSpace(res.Code); code != "" {
			msg = fmt.Sprintf("%s（错误码 %s）", msg, code)
		}
		return nil, "", fmt.Errorf("%s", msg)
	}
	if res.Dim > 0 && res.Dim != len(res.Vector) {
		return nil, "", fmt.Errorf("Swift 嵌入返回维度不一致（声明 %d，实际 %d）", res.Dim, len(res.Vector))
	}
	normalized := NormalizeL2(res.Vector)
	if normalized == nil {
		return nil, "", fmt.Errorf("Swift 嵌入返回零向量，已放弃本次结果")
	}
	modelKey := strings.TrimSpace(res.ModelKey)
	if modelKey == "" {
		if req.Mode == ocrhelper.EmbedModeImage {
			modelKey = SwiftImageEmbeddingModelKey
		} else {
			modelKey = SwiftTextEmbeddingModelKey
		}
	}
	return normalized, modelKey, nil
}

// ---- 嵌入文本组装与源哈希 ----

// embeddingTextForItem 组装条目文本嵌入源（标题优先，其次正文/OCR/帖子正文/备注/标签/概要），并截断至上限码点。
func embeddingTextForItem(item model.AssetItem) string {
	parts := []string{
		strings.TrimSpace(item.Title),
		strings.TrimSpace(item.OCR.ExtractedText()),
		strings.TrimSpace(item.ExternalPostText),
		strings.TrimSpace(item.Note),
		strings.TrimSpace(item.AISummary),
	}
	if len(item.Tags) > 0 {
		parts = append(parts, strings.Join(item.Tags, " "))
	}
	joined := strings.Join(nonEmptyStrings(parts), "\n")
	return model.TruncateRunes(joined, embeddingTextMaxRunes)
}

func nonEmptyStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func embeddingTextSrcHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// embeddingTextStamp 是条目文本源的内容指纹（更新时刻 + 各字段长度）：
// 全部条目写路径（mutateItem/SetItemOCR 等）都推进 UpdatedAt，故指纹不变即可复用缓存的组装文本与哈希。
type embeddingTextStamp struct {
	updatedNs  int64
	ocrKind    string
	ocrLen     int
	noteLen    int
	titleLen   int
	summaryLen int
	tagsLen    int
}

type embeddingTextCacheEntry struct {
	stamp embeddingTextStamp
	text  string
	hash  string
}

// embeddingTextAndHash 返回条目嵌入源文本与源哈希（主线程调用，带指纹缓存免每轮领取重复组装+SHA）。
func (s *LibraryStore) embeddingTextAndHash(item model.AssetItem) (string, string) {
	stamp := embeddingTextStamp{
		updatedNs:  item.UpdatedAt.UnixNano(),
		ocrKind:    string(item.OCR.Kind),
		ocrLen:     len(item.OCR.Text),
		noteLen:    len(item.Note),
		titleLen:   len(item.Title),
		summaryLen: len(item.AISummary),
		tagsLen:    len(item.Tags),
	}
	if s.embedTextCache == nil {
		s.embedTextCache = make(map[string]embeddingTextCacheEntry)
	}
	if entry, ok := s.embedTextCache[item.ID]; ok && entry.stamp == stamp {
		return entry.text, entry.hash
	}
	text := embeddingTextForItem(item)
	hash := embeddingTextSrcHash(text)
	if len(s.embedTextCache) >= embeddingTextCacheMax {
		s.embedTextCache = make(map[string]embeddingTextCacheEntry)
	}
	s.embedTextCache[item.ID] = embeddingTextCacheEntry{stamp: stamp, text: text, hash: hash}
	return text, hash
}

func imageEmbeddingSrcHash(absPath string, info os.FileInfo) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d", absPath, info.Size(), info.ModTime().UnixNano())))
	return hex.EncodeToString(sum[:])
}

// ---- 嵌入队列（领取/执行/回写，与 OCR/视觉队列同构） ----

func (s *LibraryStore) hasEmbeddingRow(dbID int64, space, modelKey, srcHash string) bool {
	row, ok := s.embedRows[embeddingRowKey{dbID: dbID, space: space, modelKey: modelKey}]
	return ok && row.srcHash == srcHash
}

func (s *LibraryStore) embeddingTaskClaimable(dbID int64, space, modelKey, srcHash string) bool {
	if s.hasEmbeddingRow(dbID, space, modelKey, srcHash) {
		return false
	}
	s.embedMu.Lock()
	defer s.embedMu.Unlock()
	if s.embedInflight[embeddingInflightKey(dbID, space)] {
		return false
	}
	return !s.embedFailed[embeddingFailedKey(dbID, space, srcHash)]
}

func (s *LibraryStore) claimEmbeddingJob(job EmbeddingJob) EmbeddingJob {
	s.embedMu.Lock()
	if s.embedInflight == nil {
		s.embedInflight = make(map[string]bool)
	}
	s.embedInflight[embeddingInflightKey(job.DBID, job.Space)] = true
	job.Generation = s.embedGeneration
	s.embedMu.Unlock()
	return job
}

// NextEmbeddingJob 领取下一条待嵌入任务（文本全量优先，其次图片特征），并标记在途防重复领取。
// 无表（旧 V5 只读库）时返回无任务且不报错；领取仅扫描内存行表，不写库（去重靠 src_hash 与行表比对）。
func (s *LibraryStore) NextEmbeddingJob() (EmbeddingJob, bool, error) {
	if err := s.checkThumbQueueWritable("领取嵌入任务"); err != nil {
		return EmbeddingJob{}, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if !s.embeddingTableExists(ctx) {
		return EmbeddingJob{}, false, nil
	}
	textKey, apiCfg, useAPI := s.resolveActiveTextModel()
	// 第一遍：文本嵌入（组装文本非空且当前模型行缺失/源已变更；全量扫描不设上限，靠指纹缓存免重复组装）。
	for i := 0; i < len(s.baseItems); i++ {
		item := s.baseItems[i]
		dbID := itemDBID(item)
		if dbID <= 0 {
			continue
		}
		text, hash := s.embeddingTextAndHash(item)
		if text == "" {
			continue
		}
		if !s.embeddingTaskClaimable(dbID, EmbeddingSpaceText, textKey, hash) {
			continue
		}
		job := EmbeddingJob{
			ItemID: item.ID, DBID: dbID, Space: EmbeddingSpaceText, ModelKey: textKey,
			SrcHash: hash, Text: text, UseAPI: useAPI, APICfg: apiCfg,
		}
		return s.claimEmbeddingJob(job), true, nil
	}
	// 第二遍：图片特征（仅图片本体、挂载在线、文件可定位）。
	for i := 0; i < len(s.baseItems); i++ {
		item := s.baseItems[i]
		if item.Kind != model.AssetKindImage || s.isItemMountOffline(item) {
			continue
		}
		dbID := itemDBID(item)
		if dbID <= 0 {
			continue
		}
		absPath := firstNonEmpty(strings.TrimSpace(item.LocalFilePath), s.ItemAbsPath(item))
		if absPath == "" {
			continue
		}
		info, err := os.Stat(absPath)
		if err != nil || info.IsDir() {
			continue
		}
		hash := imageEmbeddingSrcHash(absPath, info)
		if !s.embeddingTaskClaimable(dbID, EmbeddingSpaceImage, SwiftImageEmbeddingModelKey, hash) {
			continue
		}
		job := EmbeddingJob{
			ItemID: item.ID, DBID: dbID, Space: EmbeddingSpaceImage, ModelKey: SwiftImageEmbeddingModelKey,
			SrcHash: hash, AbsolutePath: absPath,
		}
		return s.claimEmbeddingJob(job), true, nil
	}
	return EmbeddingJob{}, false, nil
}

// EmbeddingContext 返回嵌入 worker 的默认超时上下文（30 秒：含 Swift 冷载与 API 往返）。
func (s *LibraryStore) EmbeddingContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), embeddingDefaultContext)
}

// RunEmbeddingJob 在 worker goroutine 中计算一条嵌入任务的向量及实际产出的模型键（不碰数据库）。
// 文本任务：API 优先，失败回退 Swift（ctx 已取消时不回退）；图片任务始终走 Swift。
// 返回 actualModelKey 以确保 API 回退 Swift 时按真实端侧模型键落库，绝不污染 API 模型矩阵。
func (s *LibraryStore) RunEmbeddingJob(ctx context.Context, job EmbeddingJob) ([]float32, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	switch job.Space {
	case EmbeddingSpaceText:
		if strings.TrimSpace(job.Text) == "" {
			return nil, "", fmt.Errorf("嵌入任务缺少文本（条目 %s）", job.ItemID)
		}
		if job.UseAPI {
			if vec, err := s.embeddingAPIClient().CreateEmbedding(ctx, job.APICfg, job.Text); err == nil && len(vec) > 0 {
				return vec, job.ModelKey, nil
			}
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
		}
		return s.runSwiftEmbedText(ctx, job.Text)
	case EmbeddingSpaceImage:
		if strings.TrimSpace(job.AbsolutePath) == "" {
			return nil, "", fmt.Errorf("图片嵌入任务缺少路径（条目 %s）", job.ItemID)
		}
		return s.runSwiftEmbed(ctx, ocrhelper.OCRRequest{Op: ocrhelper.OCROpEmbed, Mode: ocrhelper.EmbedModeImage, Path: job.AbsolutePath})
	default:
		return nil, "", fmt.Errorf("未知嵌入空间: %q（只允许 text / image）", job.Space)
	}
}

func (s *LibraryStore) releaseEmbeddingInflight(job EmbeddingJob) {
	s.embedMu.Lock()
	delete(s.embedInflight, embeddingInflightKey(job.DBID, job.Space))
	s.embedMu.Unlock()
}

func (s *LibraryStore) recordEmbeddingFailure(job EmbeddingJob, err error) {
	s.embedMu.Lock()
	if s.embedFailed == nil {
		s.embedFailed = make(map[string]bool)
	}
	s.embedFailed[embeddingFailedKey(job.DBID, job.Space, job.SrcHash)] = true
	s.embedMu.Unlock()
	s.recordEmbeddingError(err.Error())
}

// CompleteEmbedding 把 worker 结果写库（主线程）；代际作废/条目已删静默丢弃，
// 执行失败按 (条目,空间,源哈希) 记失败标记防忙循环（源变更或重建后自动重试）。
// actualModelKey 非空时以其作为落库模型键（例如 API 失败回退 Swift 时写 swift:* 而非 api:*）。
func (s *LibraryStore) CompleteEmbedding(job EmbeddingJob, vec []float32, actualModelKey string, runErr error) error {
	s.releaseEmbeddingInflight(job)
	if job.Generation != s.embeddingGeneration() {
		return nil
	}
	if runErr != nil {
		s.recordEmbeddingFailure(job, runErr)
		return nil
	}
	if len(vec) == 0 {
		s.recordEmbeddingFailure(job, fmt.Errorf("嵌入结果为空向量（条目 %s）", job.ItemID))
		return nil
	}
	if s.findItemIndex(job.ItemID) < 0 {
		return nil
	}
	modelKey := strings.TrimSpace(actualModelKey)
	if modelKey == "" {
		modelKey = job.ModelKey
	}
	if err := s.writeItemEmbedding(job.DBID, job.Space, modelKey, job.SrcHash, vec); err != nil {
		if s.IsLibraryReadOnly || s.IsLibraryDisconnected || s.db == nil {
			return nil
		}
		s.recordEmbeddingFailure(job, err)
		return err
	}
	if modelKey != job.ModelKey {
		// 主目标模型（例如离线 Ollama API 或缺失的简体中文端侧模型）已降级写入回退模型键：
		// 回退向量照常落库供降级查询使用，但对本次源哈希记失败标记，防止 NextEmbeddingJob 因目标键缺行而反复领取死循环；
		// 内容变更、RebuildEmbeddings 或重启库时会自动重新尝试主目标模型。
		s.recordEmbeddingFailure(job, fmt.Errorf("主嵌入模型 %s 暂不可用，已写入回退模型 %s", job.ModelKey, modelKey))
		return nil
	}
	s.embedMu.Lock()
	delete(s.embedFailed, embeddingFailedKey(job.DBID, job.Space, job.SrcHash))
	s.embedMu.Unlock()
	s.recordEmbeddingError("")
	return nil
}

// SetItemEmbedding 在主线程直接写入一条量化向量并发布新快照（队列回写与测试种子共用）。
// modelKey 为空时按空间取激活文本模型/图片端侧模型；srcHash 为空时留空（下次领取会因哈希不一致重嵌）。
func (s *LibraryStore) SetItemEmbedding(itemID, space, modelKey string, vec []float32, srcHash string) error {
	if s == nil {
		return fmt.Errorf("尚未连接资产库，无法写入嵌入向量")
	}
	space = strings.ToLower(strings.TrimSpace(space))
	if space != EmbeddingSpaceText && space != EmbeddingSpaceImage {
		return fmt.Errorf("无效的嵌入空间: %q（只允许 text / image）", space)
	}
	idx := s.findItemIndex(strings.TrimSpace(itemID))
	if idx < 0 {
		return fmt.Errorf("找不到条目: %s", itemID)
	}
	if strings.TrimSpace(modelKey) == "" {
		if space == EmbeddingSpaceText {
			modelKey, _, _ = s.resolveActiveTextModel()
		} else {
			modelKey = SwiftImageEmbeddingModelKey
		}
	}
	return s.writeItemEmbedding(itemDBID(s.baseItems[idx]), space, strings.TrimSpace(modelKey), strings.TrimSpace(srcHash), vec)
}

func (s *LibraryStore) writeItemEmbedding(dbID int64, space, modelKey, srcHash string, vec []float32) error {
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法写入嵌入向量")
	}
	normalized := NormalizeL2(vec)
	if normalized == nil {
		return fmt.Errorf("嵌入向量为空或零向量，已拒绝写入")
	}
	// 维度一致性守卫：同一 (space, model_key) 矩阵中已存在其他条目时，绝不允许写入不同维度向量。
	for k, existing := range s.embedRows {
		if k.space == space && k.modelKey == modelKey && k.dbID != dbID && existing.dim > 0 && existing.dim != len(normalized) {
			return fmt.Errorf("嵌入向量维度与现有矩阵不一致（模型 %s 现有 %d 维，本次 %d 维），已拒绝写入防污染矩阵", modelKey, existing.dim, len(normalized))
		}
	}
	scale, raw := QuantizeInt8(normalized)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if !s.embeddingTableExists(ctx) {
		return fmt.Errorf("当前库缺少 item_embeddings 派生表（需 V6 库结构），嵌入向量未写入")
	}
	nowMs := s.nowFn().UnixMilli()
	if _, err := s.db.Execute(ctx, `INSERT INTO item_embeddings(item_id, space, model_key, dim, scale, vec, src_hash, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(item_id, space, model_key) DO UPDATE SET dim = excluded.dim, scale = excluded.scale,
vec = excluded.vec, src_hash = excluded.src_hash, updated_at = excluded.updated_at`,
		dbID, space, modelKey, len(normalized), float64(scale), raw, srcHash, nowMs); err != nil {
		return fmt.Errorf("写入嵌入向量失败: %w", err)
	}
	if s.embedRows == nil {
		s.embedRows = make(map[embeddingRowKey]embeddingRow)
	}
	s.embedRows[embeddingRowKey{dbID: dbID, space: space, modelKey: modelKey}] = embeddingRow{
		dbID: dbID, space: space, modelKey: modelKey, dim: len(normalized),
		scale: scale, data: int8sFromBytes(raw), srcHash: srcHash,
	}
	if space == EmbeddingSpaceText {
		s.embedMu.Lock()
		if s.embedActiveTextKey == "" {
			s.embedActiveTextKey = modelKey
		}
		s.embedMu.Unlock()
	}
	s.publishEmbeddingSnapshot()
	return nil
}

// RebuildEmbeddings 清空当前 item_embeddings 并推进代际作废在途结果（随后排队重新计算，主线程调用）。
func (s *LibraryStore) RebuildEmbeddings() error {
	if err := s.requireDBWritable("重新生成语义嵌入"); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if !s.embeddingTableExists(ctx) {
		return fmt.Errorf("当前库缺少 item_embeddings 派生表（需 V6 库结构），无法重建嵌入")
	}
	if _, err := s.db.Execute(ctx, `DELETE FROM item_embeddings`); err != nil {
		return fmt.Errorf("清空旧嵌入向量失败: %w", err)
	}
	s.resetEmbeddingState()
	return nil
}
