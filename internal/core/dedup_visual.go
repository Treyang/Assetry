package core

import (
	"assetry/internal/core/identity"
	"assetry/internal/core/model"
	"encoding/json"
	"fmt"
	"github.com/egoist/mygo/plugins/sqlite"
	"math"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
)

const (
	DedupIgnoredPairsMetaKey      = "dedup_ignored_pairs_v1"
	visualDedupDefaultThreshold   = float32(0.92)
	visualDedupMaxGroupSize       = 12
	visualDedupThresholdTolerance = float64(0.0005)
)

type VisualDedupItem struct {
	DedupItem
	Similarity              float64
	PixelWidth, PixelHeight int
}

func (v VisualDedupItem) PixelArea() int64 {
	return int64(max(0, v.PixelWidth)) * int64(max(0, v.PixelHeight))
}

type (
	VisualDedupGroup struct {
		Key                               string
		Items                             []VisualDedupItem
		RecommendedKeepUID, KeepLockedUID string
		ProtectedOnly                     bool
		MinSimilarity                     float64
	}
	VisualDedupScanResult struct {
		ImageGroups, ModelGroups []VisualDedupGroup
		Indexed, Total           int
		Threshold                float64
		Running, CanIndex        bool
	}
	IgnoredDuplicatePair struct {
		Key, AUID, BUID, ATitle, BTitle string
		AExists, BExists                bool
	}
	VisualPairLinkResult struct {
		Status, Message, FromUID, ToUID string
		Ignored                         bool
	}
	visualDedupCandidate struct {
		item model.AssetItem
		dbID int64
		vec  []float32
	}
	visualDedupEdge struct {
		i, j  int
		score float64
	}
)

var visualDedupModelExts = []string{"blend", "glb", "gltf", "obj", "stl", "fbx", "ply", "3mf", "dae"}

func visualDedupExtIsModel(ext string) bool {
	clean := strings.TrimPrefix(strings.ToLower(trim(ext)), ".")
	return slices.Contains(visualDedupModelExts, clean)
}
func visualDedupExtIsLossless(ext string) bool {
	switch strings.TrimPrefix(strings.ToLower(trim(ext)), ".") {
	case "png", "tiff", "tif", "webp", "bmp":
		return true
	}
	return false
}
func normalizeVisualDedupThreshold(th float64) (float32, error) {
	if th <= 0 {
		return visualDedupDefaultThreshold, nil
	}
	for _, cand := range []float32{0.95, 0.92, 0.88} {
		if math.Abs(th-float64(cand)) <= visualDedupThresholdTolerance {
			return cand, nil
		}
	}
	return 0, fmt.Errorf("无效的视觉相似度阈值 %v（只支持严格 0.95 / 标准 0.92 / 宽松 0.88）", th)
}
func (s *LibraryStore) isVisualDedupAssetItem(item model.AssetItem) bool {
	return item.Space == model.ItemSpaceMount && !item.FileHealth.Missing && s.personalItem(item)
}
func (s *LibraryStore) visualDedupDuplicateShas() (map[string]bool, error) {
	out := make(map[string]bool, 4)
	rows, err := s.dbQuery(`SELECT i.sha256 `+dedupMountWhere+` AND i.sha256 IS NOT NULL AND i.sha256 <> '' GROUP BY i.sha256 HAVING COUNT(*) >= 2`, dedupMountArgs()...)
	if err != nil {
		return nil, fmt.Errorf("读取精确重复 sha256 集合失败: %w", err)
	}
	for _, r := range rows.Values {
		if sha := trim(rowStr(r, 0)); sha != "" {
			out[sha] = true
		}
	}
	return out, nil
}
func (s *LibraryStore) ScanVisualDuplicates(threshold float64) (result VisualDedupScanResult, err error) {
	defer catchErr(&err)
	guardf(s == nil || s.db == nil, "数据库未打开，无法扫描视觉相似图")
	th := must(normalizeVisualDedupThreshold(threshold))
	result.Threshold = float64(th)
	result.ImageGroups = make([]VisualDedupGroup, 0, 4)
	result.ModelGroups = make([]VisualDedupGroup, 0, 2)
	ignored := must(s.loadIgnoredPairKeys())
	dupShas := must(s.visualDedupDuplicateShas())
	usage, snap := s.dedupUsage(), s.EmbeddingSnapshot()
	images, models := make([]visualDedupCandidate, 0, 16), make([]visualDedupCandidate, 0, 8)
	for _, item := range s.baseItems {
		if !s.isVisualDedupAssetItem(item) {
			continue
		}
		isModel := visualDedupExtIsModel(item.Ext)
		if !isModel && item.Kind != model.AssetKindImage {
			continue
		}
		dbID := itemDBID(item)
		var vec []float32
		hasVec := false
		if snap != nil && dbID > 0 {
			if v, ok := snap.VectorFor(EmbeddingSpaceImage, SwiftImageEmbeddingModelKey, dbID); ok && len(v) > 0 {
				vec, hasVec = v, true
			}
		}
		if !isModel {
			result.Total++
			if hasVec {
				result.Indexed++
			}
		}
		if !hasVec {
			continue
		}
		if sha := trim(item.Sha256); sha != "" && dupShas[sha] {
			continue
		}
		cand := visualDedupCandidate{item: item, dbID: dbID, vec: vec}
		if isModel {
			models = append(models, cand)
		} else {
			images = append(images, cand)
		}
	}
	result.ImageGroups = s.buildVisualGroups(images, th, ignored, usage, snap)
	result.ModelGroups = s.buildVisualGroups(models, th, ignored, usage, snap)
	var running bool
	doLock(&s.embedMu, func() {
		running = len(s.embedInflight) > 0
	})
	result.Running = running
	result.CanIndex = !s.IsLibraryReadOnly && !s.IsLibraryDisconnected && result.Indexed < result.Total
	return result, nil
}
func dotFloat32(a, b []float32) float64 {
	n := min(len(a), len(b))
	a, b = a[:n:n], b[:n:n]
	var s0, s1, s2, s3 float32
	k := 0
	for ; k+3 < n; k += 4 {
		s0 += a[k] * b[k]
		s1 += a[k+1] * b[k+1]
		s2 += a[k+2] * b[k+2]
		s3 += a[k+3] * b[k+3]
	}
	sum := float64(s0+s1) + float64(s2+s3)
	for ; k < n; k++ {
		sum += float64(a[k]) * float64(b[k])
	}
	return sum
}
func dot4x4Int8(q0, q1, q2, q3, r0, r1, r2, r3 []int8) (res [16]int32) {
	n := len(q0)
	q0, q1, q2, q3 = q0[:n:n], q1[:n:n], q2[:n:n], q3[:n:n]
	r0, r1, r2, r3 = r0[:n:n], r1[:n:n], r2[:n:n], r3[:n:n]
	var c00, c01, c02, c03 int32
	var c10, c11, c12, c13 int32
	var c20, c21, c22, c23 int32
	var c30, c31, c32, c33 int32
	for k := 0; k < n; k++ {
		a0, a1, a2, a3 := int32(q0[k]), int32(q1[k]), int32(q2[k]), int32(q3[k])
		b0, b1, b2, b3 := int32(r0[k]), int32(r1[k]), int32(r2[k]), int32(r3[k])
		c00 += a0 * b0
		c01 += a0 * b1
		c02 += a0 * b2
		c03 += a0 * b3
		c10 += a1 * b0
		c11 += a1 * b1
		c12 += a1 * b2
		c13 += a1 * b3
		c20 += a2 * b0
		c21 += a2 * b1
		c22 += a2 * b2
		c23 += a2 * b3
		c30 += a3 * b0
		c31 += a3 * b1
		c32 += a3 * b2
		c33 += a3 * b3
	}
	return [16]int32{c00, c01, c02, c03, c10, c11, c12, c13, c20, c21, c22, c23, c30, c31, c32, c33}
}
func dot1Int8(a, b []int8) int32 {
	n := len(a)
	a, b = a[:n:n], b[:n:n]
	var s0, s1, s2, s3 int32
	k := 0
	for ; k+3 < n; k += 4 {
		s0 += int32(a[k]) * int32(b[k])
		s1 += int32(a[k+1]) * int32(b[k+1])
		s2 += int32(a[k+2]) * int32(b[k+2])
		s3 += int32(a[k+3]) * int32(b[k+3])
	}
	s := s0 + s1 + s2 + s3
	for ; k < n; k++ {
		s += int32(a[k]) * int32(b[k])
	}
	return s
}
func quantizeVisualCandidates(cands []visualDedupCandidate) (flat []int8, scales []float32, dim int, ok bool) {
	n := len(cands)
	if n < 2 || len(cands[0].vec) == 0 {
		return nil, nil, 0, false
	}
	dim = len(cands[0].vec)
	for i := 1; i < n; i++ {
		if len(cands[i].vec) != dim {
			return nil, nil, 0, false
		}
	}
	flat = make([]int8, n*dim)
	scales = make([]float32, n)
	for i, c := range cands {
		var maxAbs float32
		for _, v := range c.vec {
			if v < 0 {
				v = -v
			}
			if v > maxAbs {
				maxAbs = v
			}
		}
		if maxAbs <= 0 {
			continue
		}
		scales[i] = maxAbs / 127.0
		inv, dst := 127.0/maxAbs, flat[i*dim:(i+1)*dim]
		for k, v := range c.vec {
			q := int32(math.Round(float64(v * inv)))
			if q > 127 {
				q = 127
			} else if q < -127 {
				q = -127
			}
			dst[k] = int8(q)
		}
	}
	return flat, scales, dim, true
}
func (s *LibraryStore) buildVisualGroups(cands []visualDedupCandidate, threshold float32, ignored map[string]bool, usage dedupUsage, snap *EmbeddingIndexSnapshot) []VisualDedupGroup {
	out, n := make([]VisualDedupGroup, 0, 4), len(cands)
	if n < 2 || snap == nil {
		return out
	}
	shas := make([]string, n)
	for i := range cands {
		shas[i] = trim(cands[i].item.Sha256)
	}
	th64 := float64(threshold)
	checkPair := func(i, j int, outEdges *[]visualDedupEdge) {
		if shas[i] != "" && shas[i] == shas[j] {
			return
		}
		score := dotFloat32(cands[i].vec, cands[j].vec)
		if score < th64 {
			return
		}
		if len(ignored) > 0 && ignored[ignoredPairKey(cands[i].item.UID, cands[j].item.UID)] {
			return
		}
		*outEdges = append(*outEdges, visualDedupEdge{i: i, j: j, score: score})
	}
	var edges []visualDedupEdge
	if flat, scales, dim, ok := quantizeVisualCandidates(cands); ok {
		preMargin := threshold - 0.03
		scanBlock4 := func(i0 int, local *[]visualDedupEdge) {
			iEnd := min(i0+4, n)
			for a := i0; a < iEnd; a++ {
				if scales[a] <= 0 {
					continue
				}
				lim, qa := preMargin/scales[a], flat[a*dim:(a+1)*dim]
				for b := a + 1; b < iEnd; b++ {
					if float32(dot1Int8(qa, flat[b*dim:(b+1)*dim]))*scales[b] >= lim {
						checkPair(a, b, local)
					}
				}
			}
			if i0+4 > n {
				return
			}
			q0, q1, q2, q3 := flat[i0*dim:(i0+1)*dim], flat[(i0+1)*dim:(i0+2)*dim], flat[(i0+2)*dim:(i0+3)*dim], flat[(i0+3)*dim:(i0+4)*dim]
			var lims [4]float32
			for a := range 4 {
				if scales[i0+a] > 0 {
					lims[a] = preMargin / scales[i0+a]
				} else {
					lims[a] = math.MaxFloat32
				}
			}
			j := i0 + 4
			for ; j+3 < n; j += 4 {
				b := j * dim
				c := dot4x4Int8(q0, q1, q2, q3, flat[b:b+dim], flat[b+dim:b+2*dim], flat[b+2*dim:b+3*dim], flat[b+3*dim:b+4*dim])
				sj0, sj1, sj2, sj3 := scales[j], scales[j+1], scales[j+2], scales[j+3]
				for a := range 4 {
					lim, base := lims[a], a*4
					if float32(c[base])*sj0 >= lim {
						checkPair(i0+a, j, local)
					}
					if float32(c[base+1])*sj1 >= lim {
						checkPair(i0+a, j+1, local)
					}
					if float32(c[base+2])*sj2 >= lim {
						checkPair(i0+a, j+2, local)
					}
					if float32(c[base+3])*sj3 >= lim {
						checkPair(i0+a, j+3, local)
					}
				}
			}
			for ; j < n; j++ {
				rj, sj := flat[j*dim:(j+1)*dim], scales[j]
				for a := range 4 {
					if float32(dot1Int8(flat[(i0+a)*dim:(i0+a+1)*dim], rj))*sj >= lims[a] {
						checkPair(i0+a, j, local)
					}
				}
			}
		}
		workers := 1
		if n >= 64 {
			workers = min(max(1, runtime.GOMAXPROCS(0)), 16)
		}
		if workers == 1 {
			edges = make([]visualDedupEdge, 0, min(n*2, 128))
			for i0 := 0; i0 < n-1; i0 += 4 {
				scanBlock4(i0, &edges)
			}
		} else {
			partials := make([][]visualDedupEdge, workers)
			var wg sync.WaitGroup
			for w := range workers {
				wg.Add(1)
				go func(slot int) {
					defer wg.Done()
					local := make([]visualDedupEdge, 0, 16)
					for i0 := slot * 4; i0 < n-1; i0 += workers * 4 {
						scanBlock4(i0, &local)
					}
					partials[slot] = local
				}(w)
			}
			wg.Wait()
			total := 0
			for _, p := range partials {
				total += len(p)
			}
			edges = make([]visualDedupEdge, 0, total)
			for _, p := range partials {
				edges = append(edges, p...)
			}
		}
	} else {
		edges = make([]visualDedupEdge, 0, min(n*2, 128))
		for i := 0; i < n-1; i++ {
			for j := i + 1; j < n; j++ {
				if len(cands[i].vec) == len(cands[j].vec) {
					checkPair(i, j, &edges)
				}
			}
		}
	}
	if len(edges) == 0 {
		return out
	}
	sort.SliceStable(edges, func(a, b int) bool {
		if edges[a].score != edges[b].score {
			return edges[a].score > edges[b].score
		}
		if edges[a].i != edges[b].i {
			return edges[a].i < edges[b].i
		}
		return edges[a].j < edges[b].j
	})
	parent, members := make([]int, n), make([][]int, n)
	for i := range n {
		parent[i], members[i] = i, []int{i}
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	canonUnion := func(a, b int) int {
		ra, rb := find(a), find(b)
		if ra == rb {
			return ra
		}
		if len(members[ra])+len(members[rb]) > visualDedupMaxGroupSize {
			return -1
		}
		if len(ignored) > 0 {
			for _, ma := range members[ra] {
				for _, mb := range members[rb] {
					if ignored[ignoredPairKey(cands[ma].item.UID, cands[mb].item.UID)] {
						return -1
					}
				}
			}
		}
		if len(members[ra]) < len(members[rb]) {
			ra, rb = rb, ra
		}
		parent[rb] = ra
		members[ra] = append(members[ra], members[rb]...)
		members[rb] = nil
		return ra
	}
	edgeMin := make(map[int]float64, len(edges))
	for _, edge := range edges {
		root := canonUnion(edge.i, edge.j)
		if root < 0 {
			continue
		}
		if cur, ok := edgeMin[root]; !ok || edge.score < cur {
			edgeMin[root] = edge.score
		}
	}
	for _, edge := range edges {
		ri, rj := find(edge.i), find(edge.j)
		if ri == rj {
			if cur, ok := edgeMin[ri]; !ok || edge.score < cur {
				edgeMin[ri] = edge.score
			}
		}
	}
	for i := range n {
		if find(i) != i || len(members[i]) < 2 {
			continue
		}
		mems := members[i]
		uidList, uidIdx := make([]string, 0, len(mems)), make(map[string]int, len(mems))
		for _, m := range mems {
			uid := cands[m].item.UID
			uidList, uidIdx[uid] = append(uidList, uid), m
		}
		slices.Sort(uidList)
		group := VisualDedupGroup{Key: strings.Join(uidList, "|"), MinSimilarity: edgeMin[i], Items: make([]VisualDedupItem, 0, len(mems))}
		for _, m := range mems {
			group.Items = append(group.Items, VisualDedupItem{DedupItem: s.buildDedupItem(cands[m].item, usage), PixelWidth: cands[m].item.PixelWidth, PixelHeight: cands[m].item.PixelHeight})
		}
		slices.SortStableFunc(group.Items, visualDedupKeepRank)
		group.RecommendedKeepUID = group.Items[0].Item.UID
		protectedCount, lockedUID := 0, ""
		for _, view := range group.Items {
			if view.Protected {
				protectedCount++
				lockedUID = view.Item.UID
			}
		}
		group.ProtectedOnly = protectedCount == len(group.Items)
		if protectedCount == 1 {
			group.KeepLockedUID = lockedUID
		}
		keepVec := cands[uidIdx[group.RecommendedKeepUID]].vec
		for k := range group.Items {
			if group.Items[k].Item.UID == group.RecommendedKeepUID {
				group.Items[k].Similarity = 1
				continue
			}
			if mIdx, ok := uidIdx[group.Items[k].Item.UID]; ok && len(keepVec) == len(cands[mIdx].vec) {
				group.Items[k].Similarity = dotFloat32(keepVec, cands[mIdx].vec)
			}
		}
		out = append(out, group)
	}
	sort.SliceStable(out, func(a, b int) bool {
		if len(out[a].Items) != len(out[b].Items) {
			return len(out[a].Items) > len(out[b].Items)
		}
		if out[a].MinSimilarity != out[b].MinSimilarity {
			return out[a].MinSimilarity > out[b].MinSimilarity
		}
		return strings.Compare(out[a].Key, out[b].Key) < 0
	})
	return out
}
func visualDedupKeepRank(a, b VisualDedupItem) int {
	flag := func(v bool) int {
		return pick(v, 1, 0)
	}
	for _, cmp := range []int{flag(b.TreePinned) - flag(a.TreePinned), flag(b.Protected) - flag(a.Protected), pick(b.PixelArea() > a.PixelArea(), 1, 0) - pick(a.PixelArea() > b.PixelArea(), 1, 0), flag(visualDedupExtIsLossless(b.Item.Ext)) - flag(visualDedupExtIsLossless(a.Item.Ext))} {
		if cmp != 0 {
			return cmp
		}
	}
	if a.Item.SizeBytes != b.Item.SizeBytes {
		return pick(a.Item.SizeBytes > b.Item.SizeBytes, -1, 1)
	}
	if at, bt := a.Item.CreatedAt.UnixMilli(), b.Item.CreatedAt.UnixMilli(); at != bt {
		return pick(at < bt, -1, 1)
	}
	return strings.Compare(a.Item.UID, b.Item.UID)
}
func ignoredPairKey(uidA, uidB string) string {
	a, b := trim(uidA), trim(uidB)
	if a == "" || b == "" || a == b {
		return ""
	}
	if strings.Compare(a, b) > 0 {
		a, b = b, a
	}
	return a + "|" + b
}
func splitIgnoredPairKey(key string) (string, string) {
	parts := strings.Split(trim(key), "|")
	if len(parts) != 2 {
		return "", ""
	}
	norm := ignoredPairKey(parts[0], parts[1])
	if norm == "" {
		return "", ""
	}
	return strings.Split(norm, "|")[0], strings.Split(norm, "|")[1]
}
func sortedIgnoredPairKeys(keys map[string]bool) []string {
	out := make([]string, 0, len(keys))
	for key, on := range keys {
		if on && key != "" {
			out = append(out, key)
		}
	}
	sort.Slice(out, func(a, b int) bool {
		return strings.Compare(out[a], out[b]) < 0
	})
	return out
}
func (s *LibraryStore) loadIgnoredPairKeys() (_ map[string]bool, err error) {
	defer catchErr(&err)
	out := make(map[string]bool, 8)
	if s == nil || s.db == nil {
		return out, nil
	}
	rows, err := s.dbQuery(`SELECT value FROM meta WHERE key = ?`, DedupIgnoredPairsMetaKey)
	checkf(err, "读取已忽略相似对失败")
	if len(rows.Values) == 0 || len(rows.Values[0]) == 0 {
		return out, nil
	}
	raw := trim(rowStr(rows.Values[0], 0))
	if raw == "" {
		return out, nil
	}
	var list []string
	checkf(json.Unmarshal([]byte(raw), &list), "已忽略相似对 JSON 已损坏（meta[%s]）", DedupIgnoredPairsMetaKey)
	for _, key := range list {
		a, b := splitIgnoredPairKey(key)
		if norm := ignoredPairKey(a, b); norm != "" {
			out[norm] = true
		}
	}
	return out, nil
}
func (s *LibraryStore) ignoredPairsMetaStatement(keys map[string]bool) (sqlite.Statement, error) {
	data, err := json.Marshal(sortedIgnoredPairKeys(keys))
	if err != nil {
		return sqlite.Statement{}, fmt.Errorf("序列化已忽略相似对失败: %w", err)
	}
	return stmt(`INSERT OR REPLACE INTO meta(key, value) VALUES (?, ?)`, DedupIgnoredPairsMetaKey, string(data)), nil
}
func (s *LibraryStore) IgnoreDuplicatePair(uidA, uidB string) (err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("忽略视觉相似对"))
	a, okA := s.resolveDedupItem(uidA)
	b, okB := s.resolveDedupItem(uidB)
	guardf(!okA, "找不到要忽略的条目: %s", uidA)
	guardf(!okB, "找不到要忽略的条目: %s", uidB)
	guardf(a.UID == b.UID, "不能把条目与自身记为已忽略相似对")
	guardf(s.IsCollectionBoundItem(a) || s.IsScreenshotItem(a) || s.IsCollectionBoundItem(b) || s.IsScreenshotItem(b), "收藏夹或截屏不参与去重")
	key := ignoredPairKey(a.UID, b.UID)
	guardf(key == "", "相似对规范键无效")
	keys := must(s.loadIgnoredPairKeys())
	keys[key] = true
	stm := must(s.ignoredPairsMetaStatement(keys))
	_ = must(s.dbTx([]sqlite.Statement{stm}))
	return nil
}
func (s *LibraryStore) UnignoreDuplicatePair(uidA, uidB string) (err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("撤销忽略视觉相似对"))
	key := ignoredPairKey(uidA, uidB)
	guardf(key == "", "相似对规范键无效")
	keys := must(s.loadIgnoredPairKeys())
	if !keys[key] {
		return nil
	}
	delete(keys, key)
	stm := must(s.ignoredPairsMetaStatement(keys))
	_ = must(s.dbTx([]sqlite.Statement{stm}))
	return nil
}
func (s *LibraryStore) ListIgnoredDuplicatePairs() (pairs []IgnoredDuplicatePair, err error) {
	defer catchErr(&err)
	guardf(s == nil || s.db == nil, "数据库未打开，无法读取已忽略相似对")
	keys := must(s.loadIgnoredPairKeys())
	ordered := sortedIgnoredPairKeys(keys)
	pairs = make([]IgnoredDuplicatePair, 0, len(ordered))
	for _, key := range ordered {
		a, b := splitIgnoredPairKey(key)
		pair := IgnoredDuplicatePair{Key: key, AUID: a, BUID: b}
		if item, ok := s.ItemByUID(a); ok {
			pair.ATitle, pair.AExists = item.Title, true
		}
		if item, ok := s.ItemByUID(b); ok {
			pair.BTitle, pair.BExists = item.Title, true
		}
		pairs = append(pairs, pair)
	}
	return pairs, nil
}
func (s *LibraryStore) LinkVisualPairAsRelated(keepID, otherID string) (result VisualPairLinkResult, err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("保留两份并关联"))
	keep, ok := s.resolveDedupItem(keepID)
	guardf(!ok, "找不到要保留的条目: %s", keepID)
	other, ok2 := s.resolveDedupItem(otherID)
	guardf(!ok2, "找不到要关联的条目: %s", otherID)
	guardf(keep.UID == other.UID, "不能将条目与自身建立关联")
	guardf(s.IsCollectionBoundItem(keep) || s.IsScreenshotItem(keep) || s.IsCollectionBoundItem(other) || s.IsScreenshotItem(other), "收藏夹或截屏不参与去重")
	fromUID, okFrom := identity.ParseULID(other.UID)
	toUID, okTo := identity.ParseULID(keep.UID)
	guardf(!okFrom || !okTo, "留作关联的条目 uid 格式非法")
	guardf(fromUID == toUID, "不能将条目与自身建立血缘关联")
	keys := must(s.loadIgnoredPairKeys())
	key := ignoredPairKey(keep.UID, other.UID)
	guardf(key == "", "相似对规范键无效")
	keys[key] = true
	metaStm := must(s.ignoredPairsMetaStatement(keys))
	nowMs := s.nowFn().UnixMilli()
	relStm := stmt(`INSERT OR IGNORE INTO item_relations (from_uid, to_uid, kind, created_at) VALUES (?, ?, ?, ?)`, fromUID, toUID, string(model.RelationDerivedFrom), nowMs)
	_ = must(s.dbTx([]sqlite.Statement{relStm, metaStm}))
	result.Status = "linked"
	result.Message = fmt.Sprintf("已保留两份并记录为改版参考关联（未删除任何文件，也不再重复提醒）")
	result.FromUID, result.ToUID, result.Ignored = fromUID, toUID, true
	return result, nil
}
func (s *LibraryStore) VisualIndexProgress() (indexed, total int, err error) {
	defer catchErr(&err)
	guardf(s == nil || s.db == nil, "数据库未打开，无法统计视觉索引")
	snap := s.EmbeddingSnapshot()
	for _, item := range s.baseItems {
		if !s.isVisualDedupAssetItem(item) || visualDedupExtIsModel(item.Ext) || item.Kind != model.AssetKindImage {
			continue
		}
		total++
		dbID := itemDBID(item)
		if snap != nil && dbID > 0 {
			if vec, ok := snap.VectorFor(EmbeddingSpaceImage, SwiftImageEmbeddingModelKey, dbID); ok && len(vec) > 0 {
				indexed++
			}
		}
	}
	return indexed, total, nil
}
func (s *LibraryStore) CountTotalDuplicateGroups() int {
	total := s.CountKnownDuplicateGroups()
	if s == nil || s.db == nil {
		return total
	}
	if scan, err := s.ScanVisualDuplicates(float64(visualDedupDefaultThreshold)); err == nil {
		total += len(scan.ImageGroups)
	}
	return total
}
func (s *LibraryStore) RequestVisualEmbeddingIndex() (pending int, err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("补充视觉索引"))
	indexed, total, perr := s.VisualIndexProgress()
	check(perr)
	return max(0, total-indexed), nil
}
