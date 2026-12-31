package core

import (
	"assetry/internal/core/identity"
	"assetry/internal/core/model"
	"encoding/json"
	"fmt"
	"github.com/egoist/mygo/plugins/sqlite"
	"math"
	"slices"
	"sort"
	"strings"
)

// 032 资产库视觉相似图去重与 3D 建模弱提示（M2）：
// 完全复用 item_embeddings(space='image', model_key='swift:vn-featureprint-v1') 与无锁点积检索，
// 零新增第三方依赖；范围严格限定资产库条目，收藏夹与截屏永不进入。
// 视觉相似组绝不自动删除，也不进入「一键去重（安全项）」，只能逐组由用户三选一。

const (
	// DedupIgnoredPairsMetaKey 把用户明确排除的相似对以排序后的 (minUID, maxUID) 规范键 JSON 存入 meta 表。
	DedupIgnoredPairsMetaKey      = "dedup_ignored_pairs_v1"
	visualDedupDefaultThreshold   = float32(0.92)
	visualDedupMaxGroupSize       = 12
	visualDedupThresholdTolerance = float64(0.0005)
)

// VisualDedupItem 是视觉相似组内单个条目的展示与保护视图；DedupItem 复用 031 的受保护与合并信息。
type VisualDedupItem struct {
	DedupItem
	Similarity  float64
	PixelWidth  int
	PixelHeight int
}

// PixelArea 用于推荐保留顺序的分辨率比较。
func (v VisualDedupItem) PixelArea() int64 {
	return int64(max(0, v.PixelWidth)) * int64(max(0, v.PixelHeight))
}

// VisualDedupGroup 是一组视觉相似的资产库条目；绝不自动删除，仅逐组由用户选择。
type VisualDedupGroup struct {
	Key                string
	Items              []VisualDedupItem
	RecommendedKeepUID string
	KeepLockedUID      string
	ProtectedOnly      bool
	MinSimilarity      float64
}

// VisualDedupScanResult 是一次视觉相似扫描的汇总；ImageGroups 与 ModelGroups 严格分离。
type VisualDedupScanResult struct {
	ImageGroups []VisualDedupGroup
	ModelGroups []VisualDedupGroup
	// Indexed / Total 是资产库图片的视觉索引真实进度：Indexed 为已建立图片向量的张数。
	Indexed   int
	Total     int
	Threshold float64
	Running   bool
	CanIndex  bool
}

// IgnoredDuplicatePair 是已忽略相似对的管理视图（含当前标题，便于撤销时辨认）。
type IgnoredDuplicatePair struct {
	Key     string
	AUID    string
	BUID    string
	ATitle  string
	BTitle  string
	AExists bool
	BExists bool
}

// VisualPairLinkResult 是「保留两份并关联」的结果。
type VisualPairLinkResult struct {
	Status  string
	Message string
	FromUID string
	ToUID   string
	Ignored bool
}

type visualDedupCandidate struct {
	item model.AssetItem
	dbID int64
	vec  []float32
}

type visualDedupEdge struct {
	i, j  int
	score float64
}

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
	if item.Space != model.ItemSpaceMount {
		return false
	}
	if item.FileHealth.Missing {
		return false
	}
	if s.IsCollectionBoundItem(item) || s.IsScreenshotItem(item) {
		return false
	}
	return true
}

// visualDedupDuplicateShas 返回已被 031 精确重复覆盖（同 sha256 出现 >= 2 次）的 sha256 集合，
// 这些同内容副本不重复出现在视觉相似组里。
func (s *LibraryStore) visualDedupDuplicateShas() (map[string]bool, error) {
	out := make(map[string]bool, 4)
	rows, err := s.dbQuery(`SELECT i.sha256 FROM items i JOIN mounts m ON m.id = i.mount_id
		WHERE i.deleted_at IS NULL AND i.missing = 0 AND i.space = 'mount'
		  AND i.sha256 IS NOT NULL AND i.sha256 <> ''
		  AND m.kind NOT IN (?, ?)
		GROUP BY i.sha256 HAVING COUNT(*) >= 2`,
		string(model.MountKindSystemScreenshots), string(model.MountKindSystemCollections))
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

// ScanVisualDuplicates 扫描资产库视觉相似图与 3D 建模外观近似组：
// 阈值默认 0.92，支持严格 0.95 / 标准 0.92 / 宽松 0.88；连通分量 + 单组上限防滚雪球误聚。
func (s *LibraryStore) ScanVisualDuplicates(threshold float64) (result VisualDedupScanResult, err error) {
	defer catchErr(&err)
	guardf(s == nil || s.db == nil, "数据库未打开，无法扫描视觉相似图")
	th, err := normalizeVisualDedupThreshold(threshold)
	check(err)
	result.Threshold = float64(th)
	result.ImageGroups = make([]VisualDedupGroup, 0, 4)
	result.ModelGroups = make([]VisualDedupGroup, 0, 2)
	ignored, err := s.loadIgnoredPairKeys()
	check(err)
	dupShas, err := s.visualDedupDuplicateShas()
	check(err)
	treePinned, err := s.activeTreePlacedUIDs()
	check(err)
	related, err := s.relationLinkedUIDs()
	check(err)
	snap := s.EmbeddingSnapshot()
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
			// 已归属 031 精确重复组的同内容副本不重复打扰。
			continue
		}
		cand := visualDedupCandidate{item: item, dbID: dbID, vec: vec}
		if isModel {
			models = append(models, cand)
		} else {
			images = append(images, cand)
		}
	}
	result.ImageGroups = s.buildVisualGroups(images, th, ignored, treePinned, related, snap)
	result.ModelGroups = s.buildVisualGroups(models, th, ignored, treePinned, related, snap)
	var running bool
	doLock(&s.embedMu, func() { running = len(s.embedInflight) > 0 })
	result.Running = running
	result.CanIndex = !s.IsLibraryReadOnly && !s.IsLibraryDisconnected && result.Indexed < result.Total
	return result, nil
}

func (s *LibraryStore) buildVisualGroups(cands []visualDedupCandidate, threshold float32, ignored map[string]bool, treePinned, related map[string]bool, snap *EmbeddingIndexSnapshot) []VisualDedupGroup {
	out := make([]VisualDedupGroup, 0, 4)
	if len(cands) < 2 || snap == nil {
		return out
	}
	byDBID := make(map[int64]int, len(cands))
	for i, cand := range cands {
		byDBID[cand.dbID] = i
	}
	allow := func(id int64) bool {
		_, ok := byDBID[id]
		return ok
	}
	edges := make([]visualDedupEdge, 0, len(cands)*2)
	for i, cand := range cands {
		hits := snap.SearchSimilarFiltered(EmbeddingSpaceImage, SwiftImageEmbeddingModelKey, cand.vec, len(cands), cand.dbID, allow)
		for _, hit := range hits {
			j, ok := byDBID[hit.ItemID]
			if !ok || j <= i {
				continue
			}
			score := float64(hit.Score)
			if score < float64(threshold) {
				continue
			}
			// 防御性双保险：同非空 sha256 的精确重复对绝不出现在视觉相似组里。
			if sa, sb := trim(cands[i].item.Sha256), trim(cands[j].item.Sha256); sa != "" && sa == sb {
				continue
			}
			if ignored[ignoredPairKey(cands[i].item.UID, cands[j].item.UID)] {
				continue
			}
			edges = append(edges, visualDedupEdge{i: i, j: j, score: score})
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
	parent, members := make([]int, len(cands)), make([][]int, len(cands))
	for i := range len(cands) {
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
		// 已被用户忽略的任一对都不能重新落进同一个视觉相似组。
		for _, ma := range members[ra] {
			for _, mb := range members[rb] {
				if ignored[ignoredPairKey(cands[ma].item.UID, cands[mb].item.UID)] {
					return -1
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
	edgeMin := make(map[int]float64, len(cands))
	for _, edge := range edges {
		root := canonUnion(edge.i, edge.j)
		if root < 0 {
			continue
		}
		if cur, ok := edgeMin[root]; !ok || edge.score < cur {
			edgeMin[root] = edge.score
		}
	}
	// 合并后每个根重新汇总其内部最小连边相似度，避免跨根合并时丢失另一侧值。
	for _, edge := range edges {
		ri, rj := find(edge.i), find(edge.j)
		if ri == rj {
			if cur, ok := edgeMin[ri]; !ok || edge.score < cur {
				edgeMin[ri] = edge.score
			}
		}
	}
	for i := range len(cands) {
		if find(i) != i || len(members[i]) < 2 {
			continue
		}
		memberSet := make(map[int]bool, len(members[i]))
		uidList := make([]string, 0, len(members[i]))
		for _, m := range members[i] {
			memberSet[m] = true
			uidList = append(uidList, cands[m].item.UID)
		}
		sort.Slice(uidList, func(a, b int) bool { return strings.Compare(uidList[a], uidList[b]) < 0 })
		group := VisualDedupGroup{Key: strings.Join(uidList, "|"), MinSimilarity: edgeMin[i]}
		group.Items = make([]VisualDedupItem, 0, len(members[i]))
		// 组内条目与推荐保留项的点积相似度用于并排对照展示。
		for _, m := range members[i] {
			view := VisualDedupItem{
				DedupItem:  s.buildDedupItem(cands[m].item, treePinned[cands[m].item.UID], related[cands[m].item.UID]),
				PixelWidth: cands[m].item.PixelWidth, PixelHeight: cands[m].item.PixelHeight,
			}
			group.Items = append(group.Items, view)
		}
		slices.SortStableFunc(group.Items, visualDedupKeepRank)
		group.RecommendedKeepUID = group.Items[0].Item.UID
		protected := make([]string, 0, len(group.Items))
		for _, view := range group.Items {
			if view.Protected {
				protected = append(protected, view.Item.UID)
			}
		}
		group.ProtectedOnly = len(protected) == len(group.Items)
		if len(protected) == 1 {
			group.KeepLockedUID = protected[0]
		}
		// 把条目的相似度相对推荐保留项补全（与推荐保留项本身记 100%）。
		for k := range group.Items {
			if group.Items[k].Item.UID == group.RecommendedKeepUID {
				group.Items[k].Similarity = 1
				continue
			}
			group.Items[k].Similarity = visualDedupDot(snap, group.RecommendedKeepUID, group.Items[k].Item.UID, dbIDsByUID(cands))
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

func dbIDsByUID(cands []visualDedupCandidate) map[string]int64 {
	out := make(map[string]int64, len(cands))
	for _, c := range cands {
		out[c.item.UID] = c.dbID
	}
	return out
}

// visualDedupDot 读取两枚图片向量的点积相似度（快照内无锁只读）。
func visualDedupDot(snap *EmbeddingIndexSnapshot, uidA, uidB string, dbIDs map[string]int64) float64 {
	aID, okA := dbIDs[uidA]
	bID, okB := dbIDs[uidB]
	if !okA || !okB || snap == nil {
		return 0
	}
	vecA, ok := snap.VectorFor(EmbeddingSpaceImage, SwiftImageEmbeddingModelKey, aID)
	if !ok || len(vecA) == 0 {
		return 0
	}
	var sum float64
	vecB, ok := snap.VectorFor(EmbeddingSpaceImage, SwiftImageEmbeddingModelKey, bID)
	if !ok || len(vecB) != len(vecA) {
		return 0
	}
	for i, v := range vecA {
		sum += float64(v) * float64(vecB[i])
	}
	return sum
}

// visualDedupKeepRank 实现 032 推荐保留顺序：
// 资产树精选在用 > 受保护（只读/离线） > 像素分辨率更高 > 无损/原格式偏好 > 字节体积更大 > 最早入库。
func visualDedupKeepRank(a, b VisualDedupItem) int {
	flag := func(v bool) int { return pick(v, 1, 0) }
	for _, cmp := range []int{
		flag(b.TreePinned) - flag(a.TreePinned),
		flag(b.Protected) - flag(a.Protected),
		pick(b.PixelArea() > a.PixelArea(), 1, 0) - pick(a.PixelArea() > b.PixelArea(), 1, 0),
		flag(visualDedupExtIsLossless(b.Item.Ext)) - flag(visualDedupExtIsLossless(a.Item.Ext)),
	} {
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

// ---- 已忽略相似对持久化（meta 表键 dedup_ignored_pairs_v1，原子读写、不升 V8） ----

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
	sort.Slice(out, func(a, b int) bool { return strings.Compare(out[a], out[b]) < 0 })
	return out
}

func (s *LibraryStore) loadIgnoredPairKeys() (map[string]bool, error) {
	out := make(map[string]bool, 8)
	if s == nil || s.db == nil {
		return out, nil
	}
	rows, err := s.dbQuery(`SELECT value FROM meta WHERE key = ?`, DedupIgnoredPairsMetaKey)
	if err != nil {
		return nil, fmt.Errorf("读取已忽略相似对失败: %w", err)
	}
	if len(rows.Values) == 0 || len(rows.Values[0]) == 0 {
		return out, nil
	}
	raw := trim(rowStr(rows.Values[0], 0))
	if raw == "" {
		return out, nil
	}
	var list []string
	if jErr := json.Unmarshal([]byte(raw), &list); jErr != nil {
		return nil, fmt.Errorf("已忽略相似对 JSON 已损坏（meta[%s]）: %w", DedupIgnoredPairsMetaKey, jErr)
	}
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

// IgnoreDuplicatePair 把这一对记为「不是重复」永久忽略：下次重扫不再出现，可撤销。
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
	keys, lerr := s.loadIgnoredPairKeys()
	check(lerr)
	keys[key] = true
	stm, serr := s.ignoredPairsMetaStatement(keys)
	check(serr)
	_, txErr := s.dbTx([]sqlite.Statement{stm})
	check(txErr)
	return nil
}

// UnignoreDuplicatePair 撤销已忽略相似对，撤销后重新扫描会重新检出。
func (s *LibraryStore) UnignoreDuplicatePair(uidA, uidB string) (err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("撤销忽略视觉相似对"))
	key := ignoredPairKey(uidA, uidB)
	guardf(key == "", "相似对规范键无效")
	keys, lerr := s.loadIgnoredPairKeys()
	check(lerr)
	if !keys[key] {
		return nil
	}
	delete(keys, key)
	stm, serr := s.ignoredPairsMetaStatement(keys)
	check(serr)
	_, txErr := s.dbTx([]sqlite.Statement{stm})
	check(txErr)
	return nil
}

// ListIgnoredDuplicatePairs 列出全部已忽略相似对（排序稳定），供界面查看并撤销。
func (s *LibraryStore) ListIgnoredDuplicatePairs() (pairs []IgnoredDuplicatePair, err error) {
	defer catchErr(&err)
	guardf(s == nil || s.db == nil, "数据库未打开，无法读取已忽略相似对")
	keys, lerr := s.loadIgnoredPairKeys()
	check(lerr)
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

// LinkVisualPairAsRelated 是「留作关联（改版参考）」：不删任何文件，
// 写入 item_relations(from_uid=后者, to_uid=前者, kind='derived_from') 并加入忽略列表避免反复提醒。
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
	keys, lerr := s.loadIgnoredPairKeys()
	check(lerr)
	key := ignoredPairKey(keep.UID, other.UID)
	guardf(key == "", "相似对规范键无效")
	keys[key] = true
	metaStm, serr := s.ignoredPairsMetaStatement(keys)
	check(serr)
	nowMs := s.nowFn().UnixMilli()
	relStm := stmt(`INSERT OR IGNORE INTO item_relations (from_uid, to_uid, kind, created_at) VALUES (?, ?, ?, ?)`, fromUID, toUID, string(model.RelationDerivedFrom), nowMs)
	_, txErr := s.dbTx([]sqlite.Statement{relStm, metaStm})
	check(txErr)
	result.Status = "linked"
	result.Message = fmt.Sprintf("已保留两份并记录为改版参考关联（未删除任何文件，也不再重复提醒）")
	result.FromUID, result.ToUID, result.Ignored = fromUID, toUID, true
	return result, nil
}

// VisualIndexProgress 返回资产库图片视觉索引真实进度：已建立图片向量的张数 / 资产库图片总张数。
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

// CountTotalDuplicateGroups 汇总侧栏角标：已知 sha256 精确重复组 + 默认阈值 0.92 下的视觉相似图片组。
// 全程不触盘计算哈希，适合启动与刷新期轻量调用。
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

// RequestVisualEmbeddingIndex 校验可写并返回尚未建立图片向量的资产库图片张数；
// 后台嵌入队列仍由界面层 pumpEmbeddings 按 pace 节流领取，不伪造任何向量结果。
func (s *LibraryStore) RequestVisualEmbeddingIndex() (pending int, err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("补充视觉索引"))
	indexed, total, perr := s.VisualIndexProgress()
	check(perr)
	return max(0, total-indexed), nil
}
