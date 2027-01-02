package core

import (
	"assetry/internal/core/ai"
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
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
)

const (
	EmbeddingSpaceText          = "text"
	EmbeddingSpaceImage         = "image"
	SwiftTextEmbeddingModelKey  = "swift:nl-contextual-zh-v1"
	SwiftImageEmbeddingModelKey = "swift:vn-featureprint-v1"
	DefaultRRFK                 = 60
	embeddingTextMaxRunes       = 4000
	embeddingTextCacheMax       = 8192
	embeddingParallelMinItems   = 2048
	embeddingParallelMaxWorks   = 16
	embeddingDefaultContext     = 30 * time.Second
)

func apiEmbeddingModelKey(modelName string) string { return "api:" + trim(modelName) }

type EmbeddingStatus struct {
	TextModel, ImageModel, LastError string
	Indexed, Total                   int
	Running                          bool
}
type ScoredItem struct {
	ItemID int64   `json:"itemId"`
	ID     string  `json:"id"`
	Score  float32 `json:"score"`
}
type EmbeddingJob struct {
	ItemID, Space, ModelKey, SrcHash, Text, AbsolutePath string
	DBID, Generation                                     int64
	UseAPI                                               bool
	APICfg                                               ai.AIConfig
}

func QuantizeInt8(vec []float32) (float32, []byte) {
	raw, maxAbs := make([]byte, len(vec)), float32(0)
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
		raw[i] = byte(int8(max(-127, min(127, int(math.Round(float64(v/scale)))))))
	}
	return scale, raw
}
func DotInt8(aScale float32, a []int8, bScale float32, b []int8) float32 {
	n, sum := min(len(a), len(b)), float32(0)
	for i := range n {
		sum += float32(a[i]) * float32(b[i])
	}
	return sum * aScale * bScale
}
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
func DotQueryInt8(query []float32, scale float32, vec []int8) float32 {
	return DotFloat32Int8(query, scale, vec)
}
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
	scale, out := float32(1.0/math.Sqrt(sumSq)), make([]float32, len(vec))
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
func FuseRRF(keywordIDs, vectorIDs []int64, k int) []int64 {
	if k <= 0 {
		k = DefaultRRFK
	}
	type cand struct {
		id              int64
		score           float64
		kwRank, vecRank int
	}
	byID, order := make(map[int64]*cand), make([]int64, 0, len(keywordIDs)+len(vectorIDs))
	apply := func(ids []int64, isKw bool) {
		seen := make(map[int64]bool, len(ids))
		for i, id := range ids {
			if id == 0 || seen[id] {
				continue
			}
			seen[id] = true
			c, ok := byID[id]
			if !ok {
				c = &cand{id: id}
				byID[id], order = c, append(order, id)
			}
			rank := i + 1
			c.score += 1.0 / float64(k+rank)
			if isKw {
				c.kwRank = rank
			} else {
				c.vecRank = rank
			}
		}
	}
	apply(keywordIDs, true)
	apply(vectorIDs, false)
	cands := make([]*cand, len(order))
	for i, id := range order {
		cands[i] = byID[id]
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.score != b.score {
			return a.score > b.score
		}
		aKw, bKw := a.kwRank > 0, b.kwRank > 0
		if aKw != bKw {
			return aKw
		}
		if aKw && a.kwRank != b.kwRank {
			return a.kwRank < b.kwRank
		}
		if a.vecRank != b.vecRank {
			return a.vecRank > 0 && (b.vecRank == 0 || a.vecRank < b.vecRank)
		}
		return a.id < b.id
	})
	out := make([]int64, len(cands))
	for i, c := range cands {
		out[i] = c.id
	}
	return out
}

type embeddingMatrixKey struct{ space, modelKey string }
type embeddingMatrix struct {
	space, modelKey string
	dim             int
	dbIDs           []int64
	scales          []float32
	flatData        []int8
	rows            [][]int8
	indexByID       map[int64]int
}
type EmbeddingIndexSnapshot struct {
	matrices          map[embeddingMatrixKey]*embeddingMatrix
	textKey, imageKey string
	total             int
}

func (s *EmbeddingIndexSnapshot) matrixFor(space, modelKey string) *embeddingMatrix {
	if s == nil {
		return nil
	}
	if modelKey == "" {
		modelKey = pick(space == EmbeddingSpaceImage, s.imageKey, s.textKey)
	}
	return s.matrices[embeddingMatrixKey{space: space, modelKey: modelKey}]
}
func (s *EmbeddingIndexSnapshot) Count(space, modelKey string) int {
	if m := s.matrixFor(space, modelKey); m != nil {
		return len(m.dbIDs)
	}
	return 0
}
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
func (s *EmbeddingIndexSnapshot) VectorFor(space, modelKey string, dbID int64) ([]float32, bool) {
	m := s.matrixFor(space, modelKey)
	if m == nil {
		return nil, false
	}
	idx, ok := m.indexByID[dbID]
	if !ok {
		return nil, false
	}
	row, scale := m.rowSlice(idx), m.scales[idx]
	out := make([]float32, len(row))
	for i, v := range row {
		out[i] = float32(v) * scale
	}
	return out, true
}
func (s *EmbeddingIndexSnapshot) SearchSimilar(space, modelKey string, queryVec []float32, topK int, excludeID int64) []ScoredItem {
	return s.SearchSimilarFiltered(space, modelKey, queryVec, topK, excludeID, nil)
}
func (s *EmbeddingIndexSnapshot) SearchSimilarFiltered(space, modelKey string, queryVec []float32, topK int, excludeID int64, allow func(int64) bool) []ScoredItem {
	m := s.matrixFor(space, modelKey)
	if m == nil || len(queryVec) == 0 || m.dim != len(queryVec) || len(m.dbIDs) == 0 {
		return nil
	}
	if topK <= 0 {
		topK = 10
	}
	workers := 1
	if len(m.dbIDs) >= embeddingParallelMinItems {
		workers = max(1, min(runtime.NumCPU(), embeddingParallelMaxWorks))
	}
	var qInt []int32
	var qScale float32
	var qOK bool
	if len(m.flatData) >= len(m.dbIDs)*m.dim && m.dim > 0 {
		qInt, qScale, qOK = quantizeQueryInt16(queryVec)
	}
	var cands []scoredCandidate
	if workers == 1 {
		cands = m.searchRange(0, len(m.dbIDs), queryVec, qInt, qScale, qOK, topK, excludeID, allow)
	} else {
		var wg sync.WaitGroup
		partials, chunk := make([][]scoredCandidate, workers), (len(m.dbIDs)+workers-1)/workers
		for w := range workers {
			lo, hi := w*chunk, min((w+1)*chunk, len(m.dbIDs))
			if lo >= hi {
				continue
			}
			wg.Add(1)
			go func(slot, lo, hi int) {
				defer wg.Done()
				partials[slot] = m.searchRange(lo, hi, queryVec, qInt, qScale, qOK, topK, excludeID, allow)
			}(w, lo, hi)
		}
		wg.Wait()
		cands = make([]scoredCandidate, 0, topK*workers)
		for _, p := range partials {
			cands = append(cands, p...)
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].id < cands[j].id
	})
	if len(cands) > topK {
		cands = cands[:topK]
	}
	out := make([]ScoredItem, len(cands))
	for i, c := range cands {
		out[i] = ScoredItem{ItemID: c.id, ID: dbItemID(c.id), Score: c.score}
	}
	return out
}

type scoredCandidate struct {
	id    int64
	score float32
}

func worseScored(a, b scoredCandidate) bool {
	if a.score != b.score {
		return a.score < b.score
	}
	return a.id > b.id
}
func pushTopKCand(heap []scoredCandidate, capK int, cand scoredCandidate) []scoredCandidate {
	if len(heap) < capK {
		heap = append(heap, cand)
		for idx := len(heap) - 1; idx > 0; {
			p := (idx - 1) >> 1
			if !worseScored(heap[idx], heap[p]) {
				break
			}
			heap[idx], heap[p], idx = heap[p], heap[idx], p
		}
		return heap
	}
	if worseScored(heap[0], cand) {
		heap[0] = cand
		for idx, n := 0, len(heap); ; {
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
			heap[idx], heap[w], idx = heap[w], heap[idx], w
		}
	}
	return heap
}
func quantizeQueryInt16(q []float32) ([]int32, float32, bool) {
	if len(q) == 0 || len(q) > 4096 {
		return nil, 0, false
	}
	var maxAbs float32
	for _, v := range q {
		if a := float32(math.Abs(float64(v))); a > maxAbs {
			maxAbs = a
		}
	}
	if maxAbs <= 0 {
		return nil, 0, false
	}
	qScale, inv, qInt := maxAbs/4096.0, 4096.0/maxAbs, make([]int32, len(q))
	for i, v := range q {
		qInt[i] = int32(math.Round(float64(v * inv)))
	}
	return qInt, qScale, true
}
func dot4Int32Int8(q []int32, r0, r1, r2, r3 []int8) (int32, int32, int32, int32) {
	n := len(q)
	q, r0, r1, r2, r3 = q[:n:n], r0[:n:n], r1[:n:n], r2[:n:n], r3[:n:n]
	var s0, s1, s2, s3 int32
	k := 0
	for ; k+3 < n; k += 4 {
		q0, q1, q2, q3 := q[k], q[k+1], q[k+2], q[k+3]
		s0 += q0*int32(r0[k]) + q1*int32(r0[k+1]) + q2*int32(r0[k+2]) + q3*int32(r0[k+3])
		s1 += q0*int32(r1[k]) + q1*int32(r1[k+1]) + q2*int32(r1[k+2]) + q3*int32(r1[k+3])
		s2 += q0*int32(r2[k]) + q1*int32(r2[k+1]) + q2*int32(r2[k+2]) + q3*int32(r2[k+3])
		s3 += q0*int32(r3[k]) + q1*int32(r3[k+1]) + q2*int32(r3[k+2]) + q3*int32(r3[k+3])
	}
	for ; k < n; k++ {
		qk := q[k]
		s0 += qk * int32(r0[k])
		s1 += qk * int32(r1[k])
		s2 += qk * int32(r2[k])
		s3 += qk * int32(r3[k])
	}
	return s0, s1, s2, s3
}
func (m *embeddingMatrix) searchRange(lo, hi int, query []float32, qInt []int32, qScale float32, qOK bool, topK int, excludeID int64, allow func(int64) bool) []scoredCandidate {
	capK := min(topK, hi-lo)
	if capK <= 0 {
		return nil
	}
	heap, dim, flat, ids, scales, i := make([]scoredCandidate, 0, capK), m.dim, m.flatData, m.dbIDs, m.scales, lo
	useFlat := len(flat) >= hi*dim && dim > 0
	if useFlat && qOK {
		for ; i+3 < hi; i += 4 {
			base := i * dim
			s0, s1, s2, s3 := dot4Int32Int8(qInt, flat[base:base+dim], flat[base+dim:base+2*dim], flat[base+2*dim:base+3*dim], flat[base+3*dim:base+4*dim])
			scores := [4]int32{s0, s1, s2, s3}
			for lane := range 4 {
				if id := ids[i+lane]; id != excludeID && (allow == nil || allow(id)) {
					heap = pushTopKCand(heap, capK, scoredCandidate{id: id, score: float32(scores[lane]) * qScale * scales[i+lane]})
				}
			}
		}
	}
	for ; i < hi; i++ {
		dbID := ids[i]
		if dbID == excludeID || (allow != nil && !allow(dbID)) {
			continue
		}
		var row []int8
		if useFlat {
			row = flat[i*dim : (i+1)*dim]
		} else {
			row = m.rows[i]
		}
		heap = pushTopKCand(heap, capK, scoredCandidate{id: dbID, score: DotFloat32Int8(query, scales[i], row)})
	}
	return heap
}

type embeddingRowKey struct {
	dbID            int64
	space, modelKey string
}
type embeddingRow struct {
	dbID                     int64
	space, modelKey, srcHash string
	dim                      int
	scale                    float32
	data                     []int8
}

func (s *LibraryStore) EmbeddingSnapshot() *EmbeddingIndexSnapshot {
	if s == nil {
		return nil
	}
	return s.embeddingSnapshot.Load()
}
func (s *LibraryStore) SearchSimilar(space, modelKey string, queryVec []float32, topK int, excludeID int64) []ScoredItem {
	return s.EmbeddingSnapshot().SearchSimilar(space, modelKey, queryVec, topK, excludeID)
}
func (s *LibraryStore) SimilarItems(itemID, space string, limit int) []ScoredItem {
	idx, snap := s.findItemIndex(itemID), s.EmbeddingSnapshot()
	if idx < 0 || snap == nil {
		return nil
	}
	if limit <= 0 {
		limit = 12
	}
	item, dbID := s.baseItems[idx], itemDBID(s.baseItems[idx])
	var order []string
	switch strings.ToLower(trim(space)) {
	case EmbeddingSpaceText:
		order = []string{EmbeddingSpaceText}
	case EmbeddingSpaceImage:
		order = []string{EmbeddingSpaceImage}
	case "", "auto":
		order = pick(item.Kind == model.AssetKindImage, []string{EmbeddingSpaceImage, EmbeddingSpaceText}, []string{EmbeddingSpaceText})
	default:
		return nil
	}
	for _, sp := range order {
		if vec, ok := snap.VectorFor(sp, "", dbID); ok {
			collection := s.IsCollectionBoundItem(item)
			s.ensureItemDBIDIndex()
			return snap.SearchSimilarFiltered(sp, "", vec, limit, dbID, func(id int64) bool {
				i, exists := s.lookupItemIdxByDBID(id)
				return exists && !s.IsScreenshotItem(s.baseItems[i]) && s.IsCollectionBoundItem(s.baseItems[i]) == collection
			})
		}
	}
	return nil
}
func (s *LibraryStore) embeddingGeneration() int64 {
	return withLock(&s.embedMu, func() int64 { return s.embedGeneration })
}
func (s *LibraryStore) recordEmbeddingError(msg string) {
	doLock(&s.embedMu, func() { s.embedLastError = trim(msg) })
}
func embeddingInflightKey(dbID int64, space string) string { return fmt.Sprintf("%d|%s", dbID, space) }
func embeddingFailedKey(dbID int64, space, srcHash string) string {
	return fmt.Sprintf("%d|%s|%s", dbID, space, srcHash)
}
func (s *LibraryStore) publishEmbeddingSnapshot() {
	if s == nil {
		return
	}
	textKey := withLock(&s.embedMu, func() string { return s.embedActiveTextKey })
	textKey = firstNonEmpty(textKey, s.dominantEmbeddingKey(EmbeddingSpaceText))
	imageKey := firstNonEmpty(s.dominantEmbeddingKey(EmbeddingSpaceImage), SwiftImageEmbeddingModelKey)
	grouped := make(map[embeddingMatrixKey][]embeddingRow)
	for _, r := range s.embedRows {
		k := embeddingMatrixKey{space: r.space, modelKey: r.modelKey}
		grouped[k] = append(grouped[k], r)
	}
	matrices, total := make(map[embeddingMatrixKey]*embeddingMatrix, len(grouped)), 0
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
		m := &embeddingMatrix{space: k.space, modelKey: k.modelKey, dim: dim, dbIDs: make([]int64, len(rows)), scales: make([]float32, len(rows)), flatData: flat, rows: make([][]int8, len(rows)), indexByID: make(map[int64]int, len(rows))}
		for i, r := range rows {
			m.dbIDs[i], m.scales[i], m.rows[i], m.indexByID[r.dbID] = r.dbID, r.scale, r.data, i
			if dim > 0 && len(r.data) == dim {
				copy(flat[i*dim:(i+1)*dim], r.data)
			} else if dim > 0 {
				m.flatData = nil
			}
		}
		matrices[k] = m
		total += len(rows)
	}
	s.embeddingSnapshot.Store(&EmbeddingIndexSnapshot{matrices: matrices, textKey: textKey, imageKey: imageKey, total: total})
}
func (s *LibraryStore) dominantEmbeddingKey(space string) string {
	counts, best, bestCount := make(map[string]int), "", 0
	for _, r := range s.embedRows {
		if r.space == space {
			counts[r.modelKey]++
		}
	}
	for k, n := range counts {
		if n > bestCount || (n == bestCount && (best == "" || k < best)) {
			best, bestCount = k, n
		}
	}
	return best
}
func (s *LibraryStore) resetEmbeddingState() {
	if s == nil {
		return
	}
	doLock(&s.embedMu, func() {
		s.embedGeneration++
		s.embedInflight, s.embedFailed, s.embedLastError = make(map[string]bool), make(map[string]bool), ""
	})
	s.embedRows, s.embedTextCache = make(map[embeddingRowKey]embeddingRow), make(map[string]embeddingTextCacheEntry)
	s.embeddingSnapshot.Store(&EmbeddingIndexSnapshot{matrices: map[embeddingMatrixKey]*embeddingMatrix{}})
}
func (s *LibraryStore) embeddingTableExists(ctx context.Context) bool {
	if s == nil {
		return false
	}
	ok, _ := dbTableExists(ctx, s.db, "item_embeddings")
	return ok
}
func (s *LibraryStore) loadEmbeddingRows() {
	if s == nil {
		return
	}
	s.resetEmbeddingState()
	if s.db == nil {
		return
	}
	ctx, cancel := dbCtx()
	defer cancel()
	if !s.embeddingTableExists(ctx) {
		return
	}
	rows, err := s.db.Query(ctx, `SELECT item_id, space, model_key, dim, scale, vec, src_hash FROM item_embeddings`)
	if err != nil {
		msg := fmt.Sprintf("读取语义嵌入索引失败：%v（语义检索暂不可用，关键词检索不受影响）", err)
		s.recordEmbeddingError(msg)
		s.notifyMain(model.NoticeError, msg)
		return
	}
	for _, raw := range rows.Values {
		if len(raw) < 7 {
			continue
		}
		dbID, space, modelKey := rowInt(raw, 0), trim(rowStr(raw, 1)), trim(rowStr(raw, 2))
		data := int8sFromBytes(blobBytes(raw[5]))
		dim := int(rowInt(raw, 3))
		dim = pick(dim > 0, dim, len(data))
		if dbID <= 0 || (space != EmbeddingSpaceText && space != EmbeddingSpaceImage) || modelKey == "" || len(data) == 0 || dim != len(data) {
			continue
		}
		s.embedRows[embeddingRowKey{dbID: dbID, space: space, modelKey: modelKey}] = embeddingRow{dbID: dbID, space: space, modelKey: modelKey, dim: dim, scale: float32(rowFloat(raw, 4)), data: data, srcHash: rowStr(raw, 6)}
	}
	s.publishEmbeddingSnapshot()
}
func blobBytes(v any) []byte {
	switch b := v.(type) {
	case []byte:
		return append([]byte(nil), b...)
	case string:
		return []byte(b)
	}
	return nil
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
func (s *LibraryStore) resolveActiveTextModel() (string, ai.AIConfig, bool) {
	if s == nil || trim(s.aiConfigPath) == "" {
		return SwiftTextEmbeddingModelKey, ai.AIConfig{}, false
	}
	settings, err := ai.LoadAISettings(trim(s.aiConfigPath))
	if err != nil {
		return SwiftTextEmbeddingModelKey, ai.AIConfig{}, false
	}
	fallback := func() (string, ai.AIConfig, bool) {
		s.setActiveTextKey(SwiftTextEmbeddingModelKey)
		return SwiftTextEmbeddingModelKey, ai.AIConfig{}, false
	}
	if b := settings.Features[ai.AIFeatureEmbedding]; !b.Enabled || trim(b.ProviderID) == "" || trim(b.Model) == "" {
		return fallback()
	}
	cfg, err := settings.ResolveFeature(ai.AIFeatureEmbedding)
	if err != nil {
		return fallback()
	}
	cfg = ai.NormalizeAIConfig(cfg)
	cfg.Enabled = true
	if _, err := ai.BuildEmbeddingsURL(cfg.BaseURL); err != nil {
		return fallback()
	}
	key := apiEmbeddingModelKey(cfg.Model)
	s.setActiveTextKey(key)
	return key, cfg, true
}
func (s *LibraryStore) setActiveTextKey(key string) {
	doLock(&s.embedMu, func() { s.embedActiveTextKey = key })
}
func (s *LibraryStore) EmbeddingStatus() EmbeddingStatus {
	if s == nil {
		return EmbeddingStatus{TextModel: SwiftTextEmbeddingModelKey, ImageModel: SwiftImageEmbeddingModelKey}
	}
	textKey, _, _ := s.resolveActiveTextModel()
	indexed := 0
	if snap := s.EmbeddingSnapshot(); snap != nil {
		indexed = snap.Count(EmbeddingSpaceText, textKey) + snap.Count(EmbeddingSpaceImage, SwiftImageEmbeddingModelKey)
	}
	var running bool
	var lastErr string
	doLock(&s.embedMu, func() { running, lastErr = len(s.embedInflight) > 0, s.embedLastError })
	return EmbeddingStatus{TextModel: textKey, ImageModel: SwiftImageEmbeddingModelKey, Indexed: indexed, Total: len(s.baseItems), Running: running, LastError: lastErr}
}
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
		if ec, ok := s.aiClient.(ai.EmbeddingClient); ok {
			return ec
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
func (s *LibraryStore) EmbedTextForQuery(ctx context.Context, text string) (vec []float32, key string, err error) {
	defer catchErr(&err)
	guard(s == nil, "尚未连接资产库，无法计算查询向量")
	trimmed := trim(text)
	guard(trimmed == "", "查询文本为空，无法计算查询向量")
	if ctx == nil {
		ctx = context.Background()
	}
	if textKey, cfg, useAPI := s.resolveActiveTextModel(); useAPI {
		if v, e := s.embeddingAPIClient().CreateEmbedding(ctx, cfg, trimmed); e == nil && len(v) > 0 {
			return v, textKey, nil
		}
		check(ctx.Err())
	}
	return s.runSwiftEmbedText(ocrhelper.WithHighPriority(ctx), trimmed)
}
func (s *LibraryStore) runSwiftEmbedText(ctx context.Context, text string) ([]float32, string, error) {
	return s.runSwiftEmbed(ctx, ocrhelper.OCRRequest{Op: ocrhelper.OCROpEmbed, Mode: ocrhelper.EmbedModeText, Text: text})
}
func (s *LibraryStore) runSwiftEmbed(ctx context.Context, req ocrhelper.OCRRequest) (vec []float32, modelKey string, err error) {
	defer catchErr(&err)
	res := mustWrap(s.swiftEmbedClient().Run(ctx, req))("调用 Swift 嵌入失败")
	if trim(res.Status) != "ready" || len(res.Vector) == 0 {
		msg := firstNonEmpty(trim(res.Error), "Swift 嵌入未返回向量")
		if code := trim(res.Code); code != "" {
			msg = fmt.Sprintf("%s（错误码 %s）", msg, code)
		}
		fail(msg)
	}
	guardf(res.Dim > 0 && res.Dim != len(res.Vector), "Swift 嵌入返回维度不一致（声明 %d，实际 %d）", res.Dim, len(res.Vector))
	normalized := NormalizeL2(res.Vector)
	guard(normalized == nil, "Swift 嵌入返回零向量，已放弃本次结果")
	modelKey = firstNonEmpty(trim(res.ModelKey), pick(req.Mode == ocrhelper.EmbedModeImage, SwiftImageEmbeddingModelKey, SwiftTextEmbeddingModelKey))
	return normalized, modelKey, nil
}
func embeddingTextForItem(item model.AssetItem) string {
	raw := []string{trim(item.Title), trim(item.OCR.ExtractedText()), trim(item.ExternalPostText), trim(item.Note), trim(item.AISummary), strings.Join(item.Tags, " ")}
	parts := raw[:0]
	for _, s := range raw {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return model.TruncateRunes(strings.Join(parts, "\n"), embeddingTextMaxRunes)
}
func embeddingTextSrcHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

type embeddingTextStamp struct {
	updatedNs                                      int64
	ocrKind                                        string
	ocrLen, noteLen, titleLen, summaryLen, tagsLen int
}
type embeddingTextCacheEntry struct {
	stamp      embeddingTextStamp
	text, hash string
}

func (s *LibraryStore) embeddingTextAndHash(item model.AssetItem) (string, string) {
	stamp := embeddingTextStamp{item.UpdatedAt.UnixNano(), string(item.OCR.Kind), len(item.OCR.Text), len(item.Note), len(item.Title), len(item.AISummary), len(item.Tags)}
	s.embedTextCache = nonNilMap(s.embedTextCache)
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
	return embeddingTextSrcHash(fmt.Sprintf("%s|%d|%d", absPath, info.Size(), info.ModTime().UnixNano()))
}
func (s *LibraryStore) embeddingTaskClaimable(dbID int64, space, modelKey, srcHash string) bool {
	if row, ok := s.embedRows[embeddingRowKey{dbID: dbID, space: space, modelKey: modelKey}]; ok && row.srcHash == srcHash {
		return false
	}
	return withLock(&s.embedMu, func() bool {
		return !s.embedInflight[embeddingInflightKey(dbID, space)] && !s.embedFailed[embeddingFailedKey(dbID, space, srcHash)]
	})
}
func (s *LibraryStore) claimEmbeddingJob(job EmbeddingJob) EmbeddingJob {
	doLock(&s.embedMu, func() {
		s.embedInflight = nonNilMap(s.embedInflight)
		s.embedInflight[embeddingInflightKey(job.DBID, job.Space)] = true
		job.Generation = s.embedGeneration
	})
	return job
}
func (s *LibraryStore) NextEmbeddingJob() (EmbeddingJob, bool, error) {
	if err := s.checkThumbQueueWritable("领取嵌入任务"); err != nil {
		return EmbeddingJob{}, false, err
	}
	ctx, cancel := dbCtx()
	defer cancel()
	if !s.embeddingTableExists(ctx) {
		return EmbeddingJob{}, false, nil
	}
	textKey, apiCfg, useAPI := s.resolveActiveTextModel()
	for _, item := range s.baseItems {
		if dbID := itemDBID(item); dbID > 0 {
			if text, hash := s.embeddingTextAndHash(item); text != "" && s.embeddingTaskClaimable(dbID, EmbeddingSpaceText, textKey, hash) {
				return s.claimEmbeddingJob(EmbeddingJob{ItemID: item.ID, DBID: dbID, Space: EmbeddingSpaceText, ModelKey: textKey, SrcHash: hash, Text: text, UseAPI: useAPI, APICfg: apiCfg}), true, nil
			}
		}
	}
	for _, item := range s.baseItems {
		if item.Kind != model.AssetKindImage || s.isItemMountOffline(item) {
			continue
		}
		dbID, absPath := itemDBID(item), firstNonEmpty(trim(item.LocalFilePath), s.ItemAbsPath(item))
		if dbID <= 0 || absPath == "" {
			continue
		}
		if info, err := os.Stat(absPath); err == nil && !info.IsDir() {
			if hash := imageEmbeddingSrcHash(absPath, info); s.embeddingTaskClaimable(dbID, EmbeddingSpaceImage, SwiftImageEmbeddingModelKey, hash) {
				return s.claimEmbeddingJob(EmbeddingJob{ItemID: item.ID, DBID: dbID, Space: EmbeddingSpaceImage, ModelKey: SwiftImageEmbeddingModelKey, SrcHash: hash, AbsolutePath: absPath}), true, nil
			}
		}
	}
	return EmbeddingJob{}, false, nil
}
func (s *LibraryStore) EmbeddingContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), embeddingDefaultContext)
}
func (s *LibraryStore) RunEmbeddingJob(ctx context.Context, job EmbeddingJob) (vec []float32, key string, err error) {
	defer catchErr(&err)
	if ctx == nil {
		ctx = context.Background()
	}
	switch job.Space {
	case EmbeddingSpaceText:
		guardf(trim(job.Text) == "", "嵌入任务缺少文本（条目 %s）", job.ItemID)
		if job.UseAPI {
			if v, e := s.embeddingAPIClient().CreateEmbedding(ctx, job.APICfg, job.Text); e == nil && len(v) > 0 {
				return v, job.ModelKey, nil
			}
			check(ctx.Err())
		}
		return s.runSwiftEmbedText(ctx, job.Text)
	case EmbeddingSpaceImage:
		guardf(trim(job.AbsolutePath) == "", "图片嵌入任务缺少路径（条目 %s）", job.ItemID)
		return s.runSwiftEmbed(ctx, ocrhelper.OCRRequest{Op: ocrhelper.OCROpEmbed, Mode: ocrhelper.EmbedModeImage, Path: job.AbsolutePath})
	default:
		failf("未知嵌入空间: %q（只允许 text / image）", job.Space)
		return nil, "", nil
	}
}
func (s *LibraryStore) recordEmbeddingFailure(job EmbeddingJob, err error) {
	doLock(&s.embedMu, func() {
		s.embedFailed = nonNilMap(s.embedFailed)
		s.embedFailed[embeddingFailedKey(job.DBID, job.Space, job.SrcHash)] = true
		s.embedLastError = trim(err.Error())
	})
}
func (s *LibraryStore) CompleteEmbedding(job EmbeddingJob, vec []float32, actualModelKey string, runErr error) error {
	gen := withLock(&s.embedMu, func() int64 {
		delete(s.embedInflight, embeddingInflightKey(job.DBID, job.Space))
		return s.embedGeneration
	})
	if job.Generation != gen {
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
	modelKey := firstNonEmpty(trim(actualModelKey), job.ModelKey)
	if err := s.writeItemEmbedding(job.DBID, job.Space, modelKey, job.SrcHash, vec); err != nil {
		if s.IsLibraryReadOnly || s.IsLibraryDisconnected || s.db == nil {
			return nil
		}
		s.recordEmbeddingFailure(job, err)
		return err
	}
	if modelKey != job.ModelKey {
		s.recordEmbeddingFailure(job, fmt.Errorf("主嵌入模型 %s 暂不可用，已写入回退模型 %s", job.ModelKey, modelKey))
		return nil
	}
	doLock(&s.embedMu, func() {
		delete(s.embedFailed, embeddingFailedKey(job.DBID, job.Space, job.SrcHash))
		s.embedLastError = ""
	})
	return nil
}
func (s *LibraryStore) SetItemEmbedding(itemID, space, modelKey string, vec []float32, srcHash string) (err error) {
	defer catchErr(&err)
	guard(s == nil, "尚未连接资产库，无法写入嵌入向量")
	space = strings.ToLower(trim(space))
	guardf(space != EmbeddingSpaceText && space != EmbeddingSpaceImage, "无效的嵌入空间: %q（只允许 text / image）", space)
	idx := s.findItemIndex(trim(itemID))
	guardf(idx < 0, "找不到条目: %s", itemID)
	if trim(modelKey) == "" {
		if space == EmbeddingSpaceText {
			modelKey, _, _ = s.resolveActiveTextModel()
		} else {
			modelKey = SwiftImageEmbeddingModelKey
		}
	}
	return s.writeItemEmbedding(itemDBID(s.baseItems[idx]), space, trim(modelKey), trim(srcHash), vec)
}
func (s *LibraryStore) writeItemEmbedding(dbID int64, space, modelKey, srcHash string, vec []float32) (err error) {
	defer catchErr(&err)
	guard(dbID <= 0, "条目尚未落库，无法写入嵌入向量")
	normalized := NormalizeL2(vec)
	guard(normalized == nil, "嵌入向量为空或零向量，已拒绝写入")
	for k, existing := range s.embedRows {
		guardf(k.space == space && k.modelKey == modelKey && k.dbID != dbID && existing.dim > 0 && existing.dim != len(normalized), "嵌入向量维度与现有矩阵不一致（模型 %s 现有 %d 维，本次 %d 维），已拒绝写入防污染矩阵", modelKey, existing.dim, len(normalized))
	}
	scale, raw := QuantizeInt8(normalized)
	ctx, cancel := dbCtx()
	defer cancel()
	guard(!s.embeddingTableExists(ctx), "当前库缺少 item_embeddings 派生表（需 V6 库结构），嵌入向量未写入")
	mustWrap(s.db.Execute(ctx, `INSERT INTO item_embeddings(item_id, space, model_key, dim, scale, vec, src_hash, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(item_id, space, model_key) DO UPDATE SET
dim=excluded.dim, scale=excluded.scale, vec=excluded.vec, src_hash=excluded.src_hash, updated_at=excluded.updated_at`,
		dbID, space, modelKey, len(normalized), float64(scale), raw, srcHash, s.nowFn().UnixMilli()))("写入嵌入向量失败")
	s.embedRows = nonNilMap(s.embedRows)
	s.embedRows[embeddingRowKey{dbID: dbID, space: space, modelKey: modelKey}] = embeddingRow{dbID: dbID, space: space, modelKey: modelKey, dim: len(normalized), scale: scale, data: int8sFromBytes(raw), srcHash: srcHash}
	if space == EmbeddingSpaceText {
		doLock(&s.embedMu, func() {
			if s.embedActiveTextKey == "" {
				s.embedActiveTextKey = modelKey
			}
		})
	}
	s.publishEmbeddingSnapshot()
	return nil
}
func (s *LibraryStore) RebuildEmbeddings() (err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("重新生成语义嵌入"))
	ctx, cancel := dbCtx()
	defer cancel()
	guard(!s.embeddingTableExists(ctx), "当前库缺少 item_embeddings 派生表（需 V6 库结构），无法重建嵌入")
	mustWrap(s.db.Execute(ctx, `DELETE FROM item_embeddings`))("清空旧嵌入向量失败")
	s.resetEmbeddingState()
	return nil
}
