package core

import (
	"assetry/internal/core/ai"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/egoist/mygo/plugins/sqlite"
)

// 031 精确字节去重（M1）：范围严格限定资产库普通条目（space = 'mount'、非收藏绑定、
// 非截屏挂载、未软删除、未缺失），收藏夹与截屏永远不进入去重中心。

// DedupItem 是重复组内单个副本的去重视图：只放判定与展示所需字段。
type DedupItem struct {
	Item            model.AssetItem
	MountName       string
	InPlace         bool
	Protected       bool
	ProtectedReason string
	TreePinned      bool
	HasRelations    bool
	// NeedsInPlaceConfirm 表示移除该项会把用户库内原文件移入系统废纸篓，必须二次确认。
	NeedsInPlaceConfirm bool
	TagCount            int
	NoteRunes           int
	OCRReady            bool
}

// Richness 反映标签/备注/OCR 的信息量，仅用于推荐保留项的兜底排序。
func (d DedupItem) Richness() int {
	return d.TagCount*2 + pick(d.NoteRunes > 0, 2, 0) + pick(d.OCRReady, 1, 0)
}

// DedupGroup 是一组字节完全相同的副本；RecommendedKeepUID 为按优先级算出的默认保留项。
type DedupGroup struct {
	SHA256             string
	SizeBytes          int64
	Items              []DedupItem
	RecommendedKeepUID string
	// KeepLockedUID 非空时表示组内只有该项可保留（受保护项禁止移除），前端据此禁用其他单选。
	KeepLockedUID string
	// ProtectedOnly 表示组内没有任何可移除副本，只能展示。
	ProtectedOnly bool
	// SafeToBulkMerge 表示无受保护项且不含需二次确认的库内原文件，可被「一键去重」直接处理。
	SafeToBulkMerge bool
	RemovableCount  int
	RemovableBytes  int64
}

// DedupScanResult 是一次精确扫描的汇总结果。
type DedupScanResult struct {
	Groups  []DedupGroup
	Scanned int
	Hashed  int
	Skipped int
}

// DuplicateMergePlan 是一次合并的完整预演：前端用它展示标签并集、备注增量预览与二次确认项。
type DuplicateMergePlan struct {
	Keep                   DedupItem
	Remove                 []DedupItem
	RemoveBytes            int64
	MergedTags             []string
	AddedTags              []string
	MergedNote             string
	NoteChanged            bool
	AppendedSources        []string
	Relations              int
	RequiresInPlaceConfirm bool
	CanMerge               bool
	Problem                string
	remaps                 []relationRemap
}

// DuplicateMergeRequest 是真正执行合并的入参；ConfirmInPlace 对应库内原文件的二次确认。
type DuplicateMergeRequest struct {
	KeepID         string
	RemoveIDs      []string
	ConfirmInPlace bool
	NoteOverride   string
}

// DuplicateMergeResult 回报合并结果；Status 取值 performed / needs_confirm / failed。
type DuplicateMergeResult struct {
	Status     string
	Message    string
	KeepID     string
	Removed    int
	CanUndo    bool
	MergedTags []string
	MergedNote string
}

// BatchMergeResult 是「一键去重（安全项）」的汇总。
type BatchMergeResult struct {
	Groups  int
	Removed int
	Bytes   int64
	Skipped int
	CanUndo bool
	Message string
}

// DedupAINoteResult 是可选 AI 同义整理的产物，仅在用户显式点击后产生。
type DedupAINoteResult struct {
	Note  string
	Model string
}

type dedupCandidate struct {
	dbID   int64
	size   int64
	mtime  int64
	sha256 string
	item   model.AssetItem
}

// relationRemap 记录一条需要改挂的血缘：old 为库里现有行，new 为合并后的端点。
type relationRemap struct {
	fromUID, toUID, kind, newFromUID, newToUID string
	createdAt                                  int64
}

// ScanExactDuplicates 两阶段扫描资产库精确重复：先用 SQL 按 size 预筛候选，
// 再对缺失或疑似过期的 sha256 经 libfs.RealPathWithin 校验后补算并回填 items.sha256。
func (s *LibraryStore) ScanExactDuplicates() (result DedupScanResult, err error) {
	defer catchErr(&err)
	guardf(s == nil || s.db == nil, "数据库未打开，无法扫描精确重复")
	result.Groups = make([]DedupGroup, 0, 4)
	sizes, err := s.duplicateCandidateSizes()
	check(err)
	if len(sizes) == 0 {
		return result, nil
	}
	candidates, err := s.duplicateCandidates(sizes)
	check(err)
	result.Scanned = len(candidates)
	if len(candidates) == 0 {
		return result, nil
	}
	usage := s.dedupUsage()
	byHash := make(map[string][]DedupItem, len(candidates))
	for _, cand := range candidates {
		sha, backfilled, skip := s.ensureCandidateHash(cand)
		if backfilled {
			result.Hashed++
		}
		if skip || sha == "" {
			result.Skipped++
			continue
		}
		item, ok := s.ItemByID(cand.item.ID)
		if !ok {
			result.Skipped++
			continue
		}
		if s.IsCollectionBoundItem(item) || s.IsScreenshotItem(item) {
			continue
		}
		byHash[sha] = append(byHash[sha], s.buildDedupItem(item, usage))
	}
	for sha, items := range byHash {
		if len(items) < 2 {
			continue
		}
		result.Groups = append(result.Groups, buildDedupGroup(sha, items))
	}
	sort.Slice(result.Groups, func(i, j int) bool {
		if result.Groups[i].SizeBytes != result.Groups[j].SizeBytes {
			return result.Groups[i].SizeBytes > result.Groups[j].SizeBytes
		}
		return result.Groups[i].SHA256 < result.Groups[j].SHA256
	})
	return result, nil
}

// CountKnownDuplicateGroups 只做 SQL 层「已知 sha256 相同」的快速统计，用于侧栏角标；
// 完整补算与聚类交给 ScanExactDuplicates，避免启动时为每个挂载文件算哈希。
func (s *LibraryStore) CountKnownDuplicateGroups() int {
	if s == nil || s.db == nil {
		return 0
	}
	rows, err := s.dbQuery(`SELECT COUNT(*) FROM (
		SELECT i.sha256 FROM items i JOIN mounts m ON m.id = i.mount_id
		WHERE i.deleted_at IS NULL AND i.missing = 0 AND i.space = 'mount' AND i.size > 0
		  AND i.sha256 IS NOT NULL AND i.sha256 <> ''
		  AND m.kind NOT IN (?, ?)
		GROUP BY i.sha256 HAVING COUNT(*) >= 2)`, string(model.MountKindSystemScreenshots), string(model.MountKindSystemCollections))
	if err != nil || len(rows.Values) == 0 {
		return 0
	}
	return int(asInt64(rows.Values[0][0]))
}

// CountIngestDuplicates 在批量收容提交后统计「本批条目在库内还存在同 sha256 的副本」的项数。
// 只读查询，不阻塞也不打断拖入流程；库内尚无 sha256 的旧条目不计入。
func (s *LibraryStore) CountIngestDuplicates(itemIDs []string) int {
	if s == nil || s.db == nil || len(itemIDs) == 0 {
		return 0
	}
	perSHA := make(map[string]int, len(itemIDs))
	for _, id := range dedupNonEmpty(itemIDs) {
		item, ok := s.ItemByID(id)
		if !ok || item.Sha256 == "" || item.Space != model.ItemSpaceMount || s.IsCollectionBoundItem(item) || s.IsScreenshotItem(item) {
			continue
		}
		perSHA[item.Sha256]++
	}
	total := 0
	for sha, submitted := range perSHA {
		rows, err := s.dbQuery(`SELECT COUNT(*) FROM items i JOIN mounts m ON m.id = i.mount_id
			WHERE i.deleted_at IS NULL AND i.missing = 0 AND i.space = 'mount' AND i.sha256 = ?
			  AND m.kind NOT IN (?, ?)`, sha, string(model.MountKindSystemScreenshots), string(model.MountKindSystemCollections))
		if err != nil || len(rows.Values) == 0 {
			continue
		}
		if asInt64(rows.Values[0][0]) >= 2 {
			total += submitted
		}
	}
	return total
}

// FindExistingBySHA256 返回库内与本条目同 sha256 的其他资产库条目（排除自身与收藏/截屏）。
func (s *LibraryStore) FindExistingBySHA256(itemID string) []model.AssetItem {
	if s == nil || s.db == nil {
		return nil
	}
	item, ok := s.ItemByID(itemID)
	if !ok || item.Sha256 == "" {
		return nil
	}
	rows, err := s.dbQuery(`SELECT i.uid FROM items i JOIN mounts m ON m.id = i.mount_id
		WHERE i.deleted_at IS NULL AND i.missing = 0 AND i.space = 'mount' AND i.sha256 = ?
		  AND i.uid <> ? AND m.kind NOT IN (?, ?) ORDER BY i.created_at ASC`,
		item.Sha256, item.UID, string(model.MountKindSystemScreenshots), string(model.MountKindSystemCollections))
	if err != nil {
		return nil
	}
	out := make([]model.AssetItem, 0, len(rows.Values))
	for _, r := range rows.Values {
		if found, found2 := s.ItemByUID(rowStr(r, 0)); found2 && !s.IsCollectionBoundItem(found) && !s.IsScreenshotItem(found) {
			out = append(out, found)
		}
	}
	return out
}

func (s *LibraryStore) duplicateCandidateSizes() ([]int64, error) {
	rows, err := s.dbQuery(`SELECT i.size FROM items i JOIN mounts m ON m.id = i.mount_id
		WHERE i.deleted_at IS NULL AND i.missing = 0 AND i.size > 0 AND i.space = 'mount'
		  AND m.kind NOT IN (?, ?)
		GROUP BY i.size HAVING COUNT(*) >= 2`,
		string(model.MountKindSystemScreenshots), string(model.MountKindSystemCollections))
	if err != nil {
		return nil, fmt.Errorf("按大小预筛重复候选失败: %w", err)
	}
	sizes := make([]int64, 0, len(rows.Values))
	for _, r := range rows.Values {
		if size := rowInt(r, 0); size > 0 {
			sizes = append(sizes, size)
		}
	}
	return sizes, nil
}

func (s *LibraryStore) duplicateCandidates(sizes []int64) ([]dedupCandidate, error) {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(sizes)), ",")
	args := make([]any, 0, len(sizes)+2)
	args = append(args, string(model.MountKindSystemScreenshots), string(model.MountKindSystemCollections))
	for _, size := range sizes {
		args = append(args, size)
	}
	rows, err := s.dbQuery(`SELECT i.id, i.size, COALESCE(i.mtime, 0), COALESCE(i.sha256, '')
		FROM items i JOIN mounts m ON m.id = i.mount_id
		WHERE i.deleted_at IS NULL AND i.missing = 0 AND i.size > 0 AND i.space = 'mount'
		  AND m.kind NOT IN (?, ?) AND i.size IN (`+placeholders+`)
		ORDER BY i.size DESC, i.created_at ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("读取重复候选条目失败: %w", err)
	}
	byDBID := make(map[int64]string, len(s.baseItems))
	for _, it := range s.baseItems {
		if dbID := itemDBID(it); dbID > 0 {
			byDBID[dbID] = it.ID
		}
	}
	out := make([]dedupCandidate, 0, len(rows.Values))
	for _, r := range rows.Values {
		dbID := rowInt(r, 0)
		item, ok := s.ItemByID(byDBID[dbID])
		if !ok {
			continue
		}
		if s.IsCollectionBoundItem(item) || s.IsScreenshotItem(item) {
			continue
		}
		out = append(out, dedupCandidate{dbID: dbID, size: rowInt(r, 1), mtime: rowInt(r, 2), sha256: trim(rowStr(r, 3)), item: item})
	}
	return out, nil
}

// ensureCandidateHash 在 sha256 缺失或磁盘 size/mtime 与库记录不一致时补算并回填；
// 离线、路径越界或不可读的文件返回 skip=true（由调用方计数，不静默丢组）。
func (s *LibraryStore) ensureCandidateHash(cand dedupCandidate) (sha string, backfilled, skip bool) {
	abs, ok := s.dedupItemAbsPath(cand.item)
	if !ok {
		return cand.sha256, false, cand.sha256 == ""
	}
	info, statErr := os.Stat(abs)
	readable := statErr == nil && info.Mode().IsRegular()
	if cand.sha256 != "" && (!readable || (info.Size() == cand.size && info.ModTime().UnixMilli() == cand.mtime)) {
		return cand.sha256, false, false
	}
	if !readable {
		return cand.sha256, false, cand.sha256 == ""
	}
	sum, hashErr := libfs.Sha256File(abs)
	if hashErr != nil {
		return cand.sha256, false, cand.sha256 == ""
	}
	backfilled = sum != cand.sha256
	s.backfillItemSha256(cand, info, sum)
	return sum, backfilled, false
}

func (s *LibraryStore) backfillItemSha256(cand dedupCandidate, info os.FileInfo, sum string) {
	if s.IsLibraryReadOnly || s.db == nil {
		return
	}
	if _, err := s.dbExec(`UPDATE items SET sha256 = ?, size = ?, mtime = ? WHERE id = ? AND deleted_at IS NULL`, sum, info.Size(), info.ModTime().UnixMilli(), cand.dbID); err != nil {
		return
	}
	if idx := s.findItemIndex(cand.item.ID); idx >= 0 {
		s.baseItems[idx].Sha256, s.baseItems[idx].SizeBytes = sum, info.Size()
	}
}

func (s *LibraryStore) dedupItemAbsPath(item model.AssetItem) (string, bool) {
	if trim(item.RelativePath) == "" {
		return "", false
	}
	root, ok := s.MountRootForItem(item)
	if !ok || trim(root) == "" {
		return "", false
	}
	abs := filepath.Join(root, filepath.FromSlash(item.RelativePath))
	if within, err := libfs.RealPathWithin(root, abs); err != nil || !within {
		return "", false
	}
	return abs, true
}

type dedupUsage struct {
	tree, related, works map[string]bool
}

// 作品与精选分别维护。取消精选不应让手稿或版本链成为可清理的副本。
func (s *LibraryStore) dedupUsage() dedupUsage {
	usage := dedupUsage{tree: must(s.activeTreePlacedUIDs()), related: must(s.relationLinkedUIDs()), works: make(map[string]bool)}
	for _, w := range s.works() {
		for _, ref := range w.Refs {
			usage.works[ref.UID] = true
		}
	}
	return usage
}

func (s *LibraryStore) buildDedupItem(item model.AssetItem, usage dedupUsage) DedupItem {
	treePinned, related := usage.tree[item.UID], usage.related[item.UID]
	view := DedupItem{
		Item: item, InPlace: item.Storage == "in_place", TreePinned: treePinned, HasRelations: related,
		NeedsInPlaceConfirm: s.requiresInPlaceDeleteConfirm(item),
		TagCount:            len(item.Tags), NoteRunes: len([]rune(strings.TrimSpace(item.Note))), OCRReady: trim(item.OCR.Text) != "",
	}
	if m, ok := s.MountForItem(item); ok {
		view.MountName = m.DisplayName
		for _, reason := range []string{
			pick(treePinned, "资产树精选在用", ""),
			pick(usage.works[item.UID], "作品正在使用", ""),
			pick(m.State != model.MountStateOnline, "文件夹离线", ""),
			pick(!m.Capability.CanTrash(), "只读挂载", ""),
		} {
			if reason != "" {
				view.Protected, view.ProtectedReason = true, reason
				break
			}
		}
	} else {
		view.Protected, view.ProtectedReason = true, pick(treePinned, "资产树精选在用", "找不到归属文件夹")
	}
	return view
}

func buildDedupGroup(sha string, items []DedupItem) DedupGroup {
	group := DedupGroup{SHA256: sha, SizeBytes: items[0].Item.SizeBytes, Items: items}
	slices.SortStableFunc(group.Items, dedupKeepRank)
	group.RecommendedKeepUID = group.Items[0].Item.UID
	protected := make([]DedupItem, 0, len(items))
	for _, it := range items {
		if it.Protected {
			protected = append(protected, it)
		}
	}
	group.ProtectedOnly = len(protected) == len(items)
	if len(protected) == 1 {
		group.KeepLockedUID = protected[0].Item.UID
	}
	needsInPlace := false
	for _, it := range items {
		// 保留项本身不会被移除，可移除副本数只数推荐保留项之外的未受保护项。
		if it.Protected || it.Item.UID == group.RecommendedKeepUID {
			continue
		}
		group.RemovableCount++
		group.RemovableBytes += max(0, it.Item.SizeBytes)
		if it.NeedsInPlaceConfirm {
			needsInPlace = true
		}
	}
	group.SafeToBulkMerge = len(protected) == 0 && !needsInPlace && group.RemovableCount > 0
	return group
}

// dedupKeepRank 实现推荐保留优先级：资产树精选在用 > 只读/离线（无法移除）> 库内原文件 >
// 标签/备注/OCR 更丰富 > 最早入库；受保护项天然排在前面，保证默认推荐项一定能保留。
func dedupKeepRank(a, b DedupItem) int {
	flag := func(v bool) int { return pick(v, 1, 0) }
	for _, cmp := range []int{
		flag(b.TreePinned) - flag(a.TreePinned),
		flag(b.Protected) - flag(a.Protected),
		flag(b.InPlace) - flag(a.InPlace),
		b.Richness() - a.Richness(),
	} {
		if cmp != 0 {
			return cmp
		}
	}
	if at, bt := a.Item.CreatedAt.UnixMilli(), b.Item.CreatedAt.UnixMilli(); at != bt {
		return pick(at < bt, -1, 1)
	}
	return strings.Compare(a.Item.UID, b.Item.UID)
}

// MergeNotesIncremental 是默认的零 AI 备注增量合并：按行/句归一去重，跳过完全一致或
// 已被另一方完整包含的句子，保留项原文在前、被移除项的新增差异句在后。
func MergeNotesIncremental(keep, extra string) string {
	keepText, extraText := trim(keep), trim(extra)
	if extraText == "" {
		return keepText
	}
	if keepText == "" {
		return extraText
	}
	known := make(map[string]bool, 8)
	for _, unit := range splitNoteUnits(keepText) {
		if norm := normalizeNoteUnit(unit); norm != "" {
			known[strings.ToLower(norm)] = true
		}
	}
	keepNorm := strings.ToLower(normalizeNoteUnit(keepText))
	added := make([]string, 0, 4)
	for _, unit := range splitNoteUnits(extraText) {
		norm := normalizeNoteUnit(unit)
		if norm == "" {
			continue
		}
		lower := strings.ToLower(norm)
		if known[lower] || strings.Contains(keepNorm, lower) {
			continue
		}
		known[lower] = true
		added = append(added, trim(unit))
	}
	if len(added) == 0 {
		return keepText
	}
	return keepText + "\n" + strings.Join(added, "\n")
}

// splitNoteUnits 按换行与句末标点切句，保留标点原文；空行与纯空白片段丢弃。
func splitNoteUnits(text string) []string {
	out := make([]string, 0, 8)
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if trim(line) == "" {
			continue
		}
		runes, start := []rune(line), 0
		for i := 0; i < len(runes); i++ {
			if !isNoteSentenceEnd(runes, i) {
				continue
			}
			if seg := trim(string(runes[start : i+1])); seg != "" {
				out = append(out, seg)
			}
			start = i + 1
		}
		if seg := trim(string(runes[start:])); seg != "" {
			out = append(out, seg)
		}
	}
	return out
}

func isNoteSentenceEnd(runes []rune, i int) bool {
	switch runes[i] {
	case '。', '！', '？', '；', '!', '?', ';':
		return true
	case '.':
		// 小数点（3.5）不当作句末，避免把数字切碎。
		if i > 0 && i+1 < len(runes) && runes[i-1] >= '0' && runes[i-1] <= '9' && runes[i+1] >= '0' && runes[i+1] <= '9' {
			return false
		}
		return i+1 >= len(runes) || runes[i+1] == ' '
	}
	return false
}

const noteUnitTrimCutset = " \t。．.、，,；;：:！!？?～~…\"'“”‘’()（）[]【】"

func normalizeNoteUnit(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	joined := strings.Trim(strings.Join(fields, " "), noteUnitTrimCutset)
	for _, prefix := range []string{"- ", "* ", "• ", "· "} {
		joined = strings.TrimPrefix(joined, prefix)
	}
	// 去掉「1. 」这类行首序号，避免带序号与不带序号被当成两句。
	if idx := strings.Index(joined, ". "); idx > 0 && idx <= 3 {
		if _, err := fmt.Sscanf(joined[:idx], "%d", new(int)); err == nil {
			joined = joined[idx+2:]
		}
	}
	return strings.Trim(joined, noteUnitTrimCutset)
}

// mergeTagUnion 忽略大小写取并集并保留首次出现的大小写，同时返回真正新增的标签。
func mergeTagUnion(base []string, extras ...[]string) (merged, added []string) {
	merged = make([]string, 0, len(base)+4)
	seen := make(map[string]bool, len(base)+4)
	add := func(tag string) bool {
		clean := trim(strings.TrimPrefix(trim(tag), "#"))
		if clean == "" || seen[strings.ToLower(clean)] {
			return false
		}
		seen[strings.ToLower(clean)] = true
		merged = append(merged, clean)
		return true
	}
	for _, tag := range base {
		add(tag)
	}
	for _, list := range extras {
		for _, tag := range list {
			if add(tag) {
				added = append(added, trim(strings.TrimPrefix(trim(tag), "#")))
			}
		}
	}
	return merged, added
}

func (s *LibraryStore) resolveDedupItem(idOrUID string) (model.AssetItem, bool) {
	if item, ok := s.ItemByID(idOrUID); ok {
		return item, true
	}
	return s.ItemByUID(idOrUID)
}

// PreviewDuplicateMerge 预演一次精确重复合并：严格校验 sha256 与大小一致，再算标签并集、
// 备注增量合并、补充出处与血缘改挂数量。不写库、不移动文件。
func (s *LibraryStore) PreviewDuplicateMerge(keepID string, removeIDs []string) (plan DuplicateMergePlan, err error) {
	return s.previewMergeInternal(keepID, removeIDs, false)
}

// PreviewVisualDuplicateMerge 预演一次视觉相似合并：视觉相似图天然尺寸/格式/字节不同，
// 因此只跳过精确去重的 sha256/size 硬校验，其余保护、标签并集、备注增量与血缘改挂规则完全一致。
// 031 精确去重自身的 PreviewDuplicateMerge 仍然严格拒绝内容或大小不一致的条目。
func (s *LibraryStore) PreviewVisualDuplicateMerge(keepID string, removeIDs []string) (plan DuplicateMergePlan, err error) {
	return s.previewMergeInternal(keepID, removeIDs, true)
}

func (s *LibraryStore) previewMergeInternal(keepID string, removeIDs []string, visual bool) (plan DuplicateMergePlan, err error) {
	defer catchErr(&err)
	guardf(s == nil || s.db == nil, "数据库未打开，无法预览去重合并")
	keep, ok := s.resolveDedupItem(keepID)
	guardf(!ok, "找不到要保留的条目: %s", keepID)
	guardf(s.IsCollectionBoundItem(keep) || s.IsScreenshotItem(keep), "「%s」属于收藏夹或截屏，不参与去重", keep.Title)
	usage := s.dedupUsage()
	plan.Keep = s.buildDedupItem(keep, usage)
	removeSet := make(map[string]bool, len(removeIDs))
	removes := make([]model.AssetItem, 0, len(removeIDs))
	for _, id := range dedupNonEmpty(removeIDs) {
		item, found := s.resolveDedupItem(id)
		if !found || removeSet[item.UID] {
			continue
		}
		guardf(item.UID == keep.UID, "保留项不能同时被移除: %s", keep.Title)
		guardf(s.IsCollectionBoundItem(item) || s.IsScreenshotItem(item), "「%s」属于收藏夹或截屏，不参与去重", item.Title)
		if !visual {
			guardf(trim(keep.Sha256) != "" && trim(item.Sha256) != "" && item.Sha256 != keep.Sha256, "「%s」与保留项内容不一致，已拒绝合并", item.Title)
			guardf(keep.SizeBytes > 0 && item.SizeBytes > 0 && keep.SizeBytes != item.SizeBytes, "「%s」与保留项大小不一致，已拒绝合并", item.Title)
		}
		removeSet[item.UID] = true
		removes = append(removes, item)
		plan.Remove = append(plan.Remove, s.buildDedupItem(item, usage))
		plan.RemoveBytes += max(0, item.SizeBytes)
		if s.requiresInPlaceDeleteConfirm(item) {
			plan.RequiresInPlaceConfirm = true
		}
	}
	guardf(len(removes) == 0, "请选择至少一个要移除的重复副本")
	plan.CanMerge = true
	for _, view := range plan.Remove {
		if view.Protected {
			plan.CanMerge, plan.Problem = false, fmt.Sprintf("「%s」%s，禁止作为移除对象", view.Item.Title, view.ProtectedReason)
			break
		}
	}
	extraNotes, extraTags := make([]string, 0, len(removes)), make([][]string, 0, len(removes))
	for _, item := range removes {
		extraNotes = append(extraNotes, item.Note)
		extraTags = append(extraTags, item.Tags)
	}
	plan.MergedTags, plan.AddedTags = mergeTagUnion(keep.Tags, extraTags...)
	plan.MergedNote = MergeNotesIncremental(keep.Note, strings.Join(extraNotes, "\n"))
	if sourceLines := s.dedupSourceLines(keep, removes); len(sourceLines) > 0 {
		appendix := "补充出处（去重合并）：\n" + strings.Join(sourceLines, "\n")
		plan.MergedNote = pick(trim(plan.MergedNote) == "", appendix, plan.MergedNote+"\n\n"+appendix)
		plan.AppendedSources = sourceLines
	}
	plan.NoteChanged = trim(plan.MergedNote) != trim(keep.Note)
	plan.remaps, err = s.planRelationRemap(keep.UID, removeSet)
	check(err)
	for _, rm := range plan.remaps {
		if rm.newFromUID != "" {
			plan.Relations++
		}
	}
	return plan, nil
}

// dedupSourceLines 把被移除项独有的来源链接与库内原文件位置整理成可追溯的补充出处行，
// 绝不覆盖保留项原有主 source_url。
func (s *LibraryStore) dedupSourceLines(keep model.AssetItem, removes []model.AssetItem) []string {
	seen := make(map[string]bool, 4)
	lines := make([]string, 0, 4)
	keepNote := strings.ToLower(keep.Note)
	push := func(line string) {
		key := strings.ToLower(line)
		if line == "" || seen[key] || strings.Contains(keepNote, key) {
			return
		}
		seen[key] = true
		lines = append(lines, line)
	}
	for _, item := range removes {
		if url := trim(item.SourceURL); url != "" && !strings.EqualFold(url, trim(keep.SourceURL)) {
			push("- 来源链接：" + url)
		}
		if item.Storage == "in_place" && trim(item.RelativePath) != "" {
			if m, ok := s.MountForItem(item); ok {
				push("- 原文件位置：" + m.DisplayName + "/" + item.RelativePath)
			}
		}
	}
	return lines
}

func (s *LibraryStore) planRelationRemap(keepUID string, removeSet map[string]bool) ([]relationRemap, error) {
	if len(removeSet) == 0 {
		return nil, nil
	}
	uids := make([]any, 0, len(removeSet))
	for uid := range removeSet {
		uids = append(uids, uid)
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(uids)), ",")
	args := append(slices.Clone(uids), uids...)
	rows, err := s.dbQuery(`SELECT from_uid, to_uid, kind, created_at FROM item_relations
		WHERE from_uid IN (`+placeholders+`) OR to_uid IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("读取待改挂的血缘引用失败: %w", err)
	}
	seen := make(map[string]bool, len(rows.Values))
	out := make([]relationRemap, 0, len(rows.Values))
	for _, r := range rows.Values {
		from, to, kind := rowStr(r, 0), rowStr(r, 1), rowStr(r, 2)
		newFrom, newTo := from, to
		if removeSet[from] {
			newFrom = keepUID
		}
		if removeSet[to] {
			newTo = keepUID
		}
		if newFrom == newTo {
			// 两端都落在同组副本上时改挂会形成自环，只丢弃这条旧引用。
			out = append(out, relationRemap{fromUID: from, toUID: to, kind: kind, createdAt: rowInt(r, 3)})
			continue
		}
		if newFrom == from && newTo == to {
			continue
		}
		key := newFrom + "\x00" + newTo + "\x00" + kind
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, relationRemap{fromUID: from, toUID: to, kind: kind, createdAt: rowInt(r, 3), newFromUID: newFrom, newToUID: newTo})
	}
	return out, nil
}

// MergeDuplicateGroup 执行一组合并：先把待移除副本经既有废纸篓路径移入系统废纸篓（可 ⌘Z 单步撤回），
// 成功后再落库标签并集、备注增量合并与血缘改挂。含库内原文件时必须先 ConfirmInPlace。
func (s *LibraryStore) MergeDuplicateGroup(req DuplicateMergeRequest) (DuplicateMergeResult, error) {
	var result DuplicateMergeResult
	var err error
	func() {
		defer catchErr(&err)
		check(s.requireDBWritable("合并重复项"))
		result, err = s.mergeDuplicateGroup(req, false, false)
	}()
	return result, err
}

// MergeVisualDuplicateGroup 执行一组合并视觉相似图：复用 031 的血缘改挂、补充出处、标签并集、
// 备注增量合并、只读/资产树硬保护与 in_place 二次确认，但跳过精确去重的同字节/同大小硬校验。
// 副本仍走系统废纸篓路径，可 ⌘Z 单步撤回。
func (s *LibraryStore) MergeVisualDuplicateGroup(req DuplicateMergeRequest) (DuplicateMergeResult, error) {
	var result DuplicateMergeResult
	var err error
	func() {
		defer catchErr(&err)
		check(s.requireDBWritable("合并视觉相似项"))
		result, err = s.mergeDuplicateGroup(req, false, true)
	}()
	return result, err
}

func (s *LibraryStore) mergeDuplicateGroup(req DuplicateMergeRequest, quiet, visual bool) (result DuplicateMergeResult, err error) {
	defer catchErr(&err)
	plan, err := s.previewMergeInternal(req.KeepID, req.RemoveIDs, visual)
	check(err)
	result.KeepID = plan.Keep.Item.ID
	if !plan.CanMerge {
		result.Status, result.Message = "failed", plan.Problem
		return result, nil
	}
	if plan.RequiresInPlaceConfirm && !req.ConfirmInPlace {
		result.Status = "needs_confirm"
		result.Message = fmt.Sprintf("所选副本含库内原文件：确认后会把 %d 个副本移入系统废纸篓（稍后可 ⌘Z 撤回）", len(plan.Remove))
		return result, nil
	}
	removeIDs := make([]string, 0, len(plan.Remove))
	for _, it := range plan.Remove {
		removeIDs = append(removeIDs, it.Item.ID)
	}
	outcome := s.deleteMembersWithConfirm(removeIDs, true)
	if outcome == DeleteNeedsInPlaceConfirm {
		outcome = s.ConfirmPendingInPlaceDelete()
	}
	if outcome != DeletePerformed {
		result.Status, result.Message = "failed", "合并未执行：副本移入系统废纸篓失败，库内条目与文件均已保留"
		return result, nil
	}
	removedIDs := make([]string, 0, len(removeIDs))
	for _, id := range removeIDs {
		if _, still := s.ItemByID(id); !still {
			removedIDs = append(removedIDs, id)
		}
	}
	if result.Removed = len(removedIDs); result.Removed == 0 {
		result.Status, result.Message = "failed", "合并未执行：没有副本被成功移入系统废纸篓"
		return result, nil
	}
	// 只并入真正被移除的副本，未删除成功项继续留在库里，其元数据不做迁移。
	// 注意：已被移入废纸篓的项已不在 s.baseItems 中，必须基于删除前的 plan.Remove 快照重算。
	if result.Removed != len(removeIDs) {
		removedSet := make(map[string]bool, len(removedIDs))
		for _, id := range removedIDs {
			removedSet[id] = true
		}
		keptRemoves := make([]DedupItem, 0, len(removedIDs))
		removeItems := make([]model.AssetItem, 0, len(removedIDs))
		removeUIDs := make(map[string]bool, len(removedIDs))
		for _, rv := range plan.Remove {
			if removedSet[rv.Item.ID] {
				keptRemoves = append(keptRemoves, rv)
				removeItems = append(removeItems, rv.Item)
				removeUIDs[rv.Item.UID] = true
			}
		}
		extraNotes, extraTags := make([]string, 0, len(removeItems)), make([][]string, 0, len(removeItems))
		for _, item := range removeItems {
			extraNotes = append(extraNotes, item.Note)
			extraTags = append(extraTags, item.Tags)
		}
		plan.Remove = keptRemoves
		plan.MergedTags, plan.AddedTags = mergeTagUnion(plan.Keep.Item.Tags, extraTags...)
		plan.MergedNote = MergeNotesIncremental(plan.Keep.Item.Note, strings.Join(extraNotes, "\n"))
		if sourceLines := s.dedupSourceLines(plan.Keep.Item, removeItems); len(sourceLines) > 0 {
			appendix := "补充出处（去重合并）：\n" + strings.Join(sourceLines, "\n")
			plan.MergedNote = pick(trim(plan.MergedNote) == "", appendix, plan.MergedNote+"\n\n"+appendix)
			plan.AppendedSources = sourceLines
		}
		plan.NoteChanged = trim(plan.MergedNote) != trim(plan.Keep.Item.Note)
		plan.remaps, err = s.planRelationRemap(plan.Keep.Item.UID, removeUIDs)
		check(err)
	}
	note := pick(trim(req.NoteOverride) != "", trim(req.NoteOverride), plan.MergedNote)
	if err := s.applyDedupMerge(plan.Keep.Item, plan, note); err != nil {
		result.Status = "failed"
		result.Message = fmt.Sprintf("副本已移入系统废纸篓（可 ⌘Z 撤回），但标签/备注合并写入失败：%v", err)
		return result, nil
	}
	result.Status, result.MergedTags, result.MergedNote, result.CanUndo = "performed", plan.MergedTags, note, s.HasUndoableDelete()
	result.Message = fmt.Sprintf("已保留「%s」并移除 %d 个副本；标签 %d 个，备注已增量合并（⌘Z 可撤回删除）",
		plan.Keep.Item.Title, result.Removed, len(plan.MergedTags))
	if !quiet {
		s.notifyMain(model.NoticeInfo, result.Message)
	}
	return result, nil
}

func (s *LibraryStore) applyDedupMerge(keep model.AssetItem, plan DuplicateMergePlan, note string) error {
	dbID := itemDBID(keep)
	if dbID <= 0 {
		return fmt.Errorf("保留项尚未落库，无法写入合并结果")
	}
	ctx, cancel := dbCtx()
	defer cancel()
	ds := &dbStore{db: s.db}
	existingBody, err := ds.queryStr(ctx, "读取条目正文", `SELECT body FROM items WHERE id = ?`, dbID)
	if err != nil {
		return err
	}
	candidate := cloneItem(keep)
	candidate.Note, candidate.Tags, candidate.UpdatedAt = note, slices.Clone(plan.MergedTags), s.nowFn()
	nowMs := candidate.UpdatedAt.UnixMilli()
	var stmts []sqlite.Statement
	ftsItem := candidate
	if candidate.Kind == model.AssetKindNote && !model.IsXPostItem(candidate) {
		existingBody = note
		stmts = append(stmts, stmt(`UPDATE items SET note = ?, body = ?, updated_at = ? WHERE id = ?`, schema.NullableString(note), schema.NullableString(note), nowMs, dbID))
	} else {
		stmts = append(stmts, stmt(`UPDATE items SET note = ?, updated_at = ? WHERE id = ?`, schema.NullableString(note), nowMs, dbID))
	}
	if ftsItem.OCR.Kind == model.OCRStatusReady && ftsItem.OCR.Text == "" {
		if ocrTxt, oErr := ds.queryStr(ctx, "读取条目 OCR 正文", `SELECT text FROM ocr_text WHERE item_id = ?`, dbID); oErr == nil {
			ftsItem.OCR.Text = ocrTxt
		}
	}
	stmts = append(stmts, stmt(`DELETE FROM item_tags WHERE item_id = ?`, dbID))
	stmts = itemTagIDs(stmts, candidate)
	stmts = append(stmts, stmt(`DELETE FROM tags WHERE id NOT IN (SELECT DISTINCT tag_id FROM item_tags)`))
	stmts = appendDedupRelationStmts(stmts, plan.remaps)
	stmts = appendFTSReplace(stmts, dbID, schema.BuildItemFTSBody(ftsItem, existingBody))
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("写入合并结果失败: %w", err)
	}
	if idx := s.findItemIndex(candidate.ID); idx >= 0 {
		s.baseItems[idx] = candidate
	}
	s.bumpItemRevision(candidate.ID)
	s.invalidateSearchCache()
	return nil
}

// appendDedupRelationStmts 把被移除副本的血缘改挂到保留项：先 INSERT OR IGNORE 新关系再删旧行，
// 自环（from == to）只删不建，避免主键冲突与指向已删除条目的悬空引用。
func appendDedupRelationStmts(stmts []sqlite.Statement, remaps []relationRemap) []sqlite.Statement {
	for _, rm := range remaps {
		if rm.newFromUID != "" && rm.newToUID != "" && rm.newFromUID != rm.newToUID {
			stmts = append(stmts, stmt(`INSERT OR IGNORE INTO item_relations (from_uid, to_uid, kind, created_at) VALUES (?, ?, ?, ?)`, rm.newFromUID, rm.newToUID, rm.kind, rm.createdAt))
		}
		stmts = append(stmts, stmt(`DELETE FROM item_relations WHERE from_uid = ? AND to_uid = ? AND kind = ?`, rm.fromUID, rm.toUID, rm.kind))
	}
	return stmts
}

// MergeSafeDuplicates 一键去重（安全项）：只处理无受保护项、且不含库内原文件的精确重复组，
// 受保护或含原文件的组留给前端逐组确认。每组独立入撤回栈，可逐组 ⌘Z 撤回。
func (s *LibraryStore) MergeSafeDuplicates() (result BatchMergeResult, err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("一键去重"))
	scan, err := s.ScanExactDuplicates()
	check(err)
	for _, group := range scan.Groups {
		if !group.SafeToBulkMerge {
			result.Skipped++
			continue
		}
		removes := make([]string, 0, len(group.Items)-1)
		for _, it := range group.Items {
			if it.Item.UID != group.RecommendedKeepUID {
				removes = append(removes, it.Item.ID)
			}
		}
		merged, mergeErr := s.mergeDuplicateGroup(DuplicateMergeRequest{KeepID: group.RecommendedKeepUID, RemoveIDs: removes}, true, false)
		if mergeErr != nil || merged.Status != "performed" {
			result.Skipped++
			continue
		}
		result.Groups++
		result.Removed += merged.Removed
		result.Bytes += group.SizeBytes * int64(merged.Removed)
	}
	result.CanUndo = s.HasUndoableDelete()
	result.Message = pick(result.Groups > 0,
		fmt.Sprintf("已一键清理 %d 组重复（移除 %d 个副本，可逐组 ⌘Z 撤回）", result.Groups, result.Removed),
		pick(result.Skipped > 0, "没有可一键去重的安全重复组：受保护或含库内原文件的组需逐组确认", "没有发现可清理的精确重复"))
	return result, nil
}

// AIMergeDuplicateNotes 是对备注做「AI 整理重复意思」的显式动作：只有用户点击且已配置可用模型时才发请求，
// 未配置或未点击时零网络请求。
func (s *LibraryStore) AIMergeDuplicateNotes(ctx context.Context, keepID string, removeIDs []string) (out DedupAINoteResult, err error) {
	defer catchErr(&err)
	plan, err := s.PreviewDuplicateMerge(keepID, removeIDs)
	check(err)
	guardf(trim(plan.MergedNote) == "", "这组副本没有可整理的备注内容")
	cfg, err := s.AIActionConfig(ai.AIFeatureSummarize)
	checkf(err, "尚未配置可用的 AI 模型，AI 整理已跳过（离线增量合并仍可用）")
	checkf(validateAIConfigForUse(cfg), "AI 模型不可用")
	completer, ok := s.aiClientOrDefault().(ai.AIChatCompleter)
	guard(!ok, "当前 AI 客户端不支持对话补全，AI 整理已跳过")
	if ctx == nil {
		ctx = context.Background()
	}
	user := "备注 A：\n" + model.TruncateRunes(plan.Keep.Item.Note, 4000) + "\n\n备注 B：\n" + model.TruncateRunes(strings.Join(collectDedupRemoveNotes(plan.Remove), "\n"), 4000)
	system := dedupAINoteSystemPrompt
	merged := trim(must(completer.CompleteChat(ctx, cfg, system, user, 1200)))
	guardf(merged == "", "AI 未返回可用内容，备注保持离线增量合并结果")
	return DedupAINoteResult{Note: merged, Model: trim(cfg.Model)}, nil
}

// 031 可选 AI 同义整理的系统提示：只做合并去重与措辞归并，不新增事实、不删信息。
const dedupAINoteSystemPrompt = "你是文本编辑。下面给出两条重复文件的备注，请合并为一条：\n" +
	"1. 重复表达同一意思的句子只保留一句，措辞取更清楚的那句；\n" +
	"2. 双方独有的事实、数字、链接、人名与位置信息必须全部保留，不得新增原文没有的内容；\n" +
	"3. 保持原有小标题与列表层级，只输出合并后的备注正文，不要解释、不要 Markdown 代码块。"

func collectDedupRemoveNotes(items []DedupItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		if note := trim(it.Item.Note); note != "" {
			out = append(out, note)
		}
	}
	return out
}
