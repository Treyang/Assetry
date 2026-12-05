package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"assetry/internal/core/identity"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"github.com/egoist/mygo/plugins/sqlite"
)

// collectionActionTempSeq 为收藏夹转存与导出的暂存文件提供进程内单调序号，
// 与时间戳一起保证临时文件名绝不重复（绝不覆盖已有暂存文件）。
var collectionActionTempSeq atomic.Int64

// SaveToAssetResult 是一次「收藏夹转存为资产」的完整结果。
type SaveToAssetResult struct {
	CreatedItems  []model.AssetItem
	TargetMount   model.Mount
	RelationCount int
}

// ExportCollectionsResult 是「导出收藏夹为 Markdown」的结果摘要。
type ExportCollectionsResult struct {
	OutputPath   string
	GroupCount   int
	ItemCount    int
	BytesWritten int64
}

// ExportMetadataResult 是「导出元数据 JSON」的结果摘要。
type ExportMetadataResult struct {
	OutputPath    string
	MountCount    int
	ItemCount     int
	RelationCount int
	BytesWritten  int64
}

// CreateCollectionNote 在独立收藏夹空间新建一条快记（书签 / 片段 / 随手笔记）。
// 明确写入 space='collection'、asset_tier=NULL、mount_id=NULL：不落本地文件，
// 绝不污染主页资产页与原始资料页；正文同时写入 body 与 note 并进入 FTS5 检索。
func (s *LibraryStore) CreateCollectionNote(title, body, sourceURL string, tags []string) (model.AssetItem, error) {
	if s == nil || s.db == nil {
		return model.AssetItem{}, fmt.Errorf("数据库连接未建立，无法保存收藏速记")
	}
	if s.IsLibraryReadOnly {
		return model.AssetItem{}, fmt.Errorf("当前库处于只读保护模式，无法保存收藏速记")
	}
	if s.IsLibraryDisconnected {
		return model.AssetItem{}, fmt.Errorf("当前库路径已失联，无法保存收藏速记")
	}

	trimmedTitle := strings.TrimSpace(title)
	trimmedBody := strings.TrimSpace(body)
	trimmedURL := strings.TrimSpace(sourceURL)
	if trimmedTitle == "" && trimmedBody == "" && trimmedURL == "" {
		return model.AssetItem{}, fmt.Errorf("标题、正文与来源链接不能同时为空")
	}

	canonicalURL := ""
	if trimmedURL != "" {
		parsed, ok := model.ParseHTTPURL(trimmedURL)
		if !ok {
			return model.AssetItem{}, fmt.Errorf("来源链接格式不合法（需以 http:// 或 https:// 开头）: %q", trimmedURL)
		}
		canonicalURL = parsed.String()
	}

	if trimmedTitle == "" {
		trimmedTitle = collectionNoteTitleFromBody(trimmedBody)
	}
	if trimmedTitle == "" {
		trimmedTitle = collectionNoteTitleFromURL(canonicalURL)
	}
	if trimmedTitle == "" {
		trimmedTitle = "收藏速记"
	}

	kind := model.AssetKindNote
	if trimmedBody == "" && canonicalURL != "" {
		kind = model.AssetKindLink
	}

	now := s.nowFn()
	item := model.AssetItem{
		Title:       trimmedTitle,
		Kind:        kind,
		Note:        trimmedBody,
		Tags:        normalizeCollectionTags(tags),
		SourceURL:   canonicalURL,
		OCR:         model.OCRStatus{Kind: model.OCRStatusNotApplicable},
		AspectRatio: 1.18,
		CreatedAt:   now,
		UpdatedAt:   now,
		ThumbStatus: model.OCRStatusNotApplicable,
		// 收藏夹独立边界：不落文件、不归挂载、不参与资产/原始资料双层归属
		Space:     model.ItemSpaceCollection,
		AssetTier: "",
		MountID:   0,
	}
	bodyForFTS := ""
	if kind == model.AssetKindNote {
		item.BodyRuneCount = utf8.RuneCountInString(trimmedBody)
		item.BodyBytes = len(trimmedBody)
		bodyForFTS = trimmedBody
	}
	rec := ingest.ItemRecordFor(item, "", "", item.Title, "", nil, "", canonicalURL, bodyForFTS)
	saved, err := s.insertItemRecord(rec)
	if err != nil {
		return model.AssetItem{}, fmt.Errorf("保存收藏速记失败: %w", err)
	}
	// AI 已开启且配置合法时让新收藏组卡进入标题摘要队列；未开启时这里是纯空操作。
	s.EnqueueNewCollectionAISummary([]string{saved.ID})
	return saved, nil
}

// collectionNoteTitleFromBody 从正文首行提炼简短标题（去首尾空白，超长按码点截断）。
func collectionNoteTitleFromBody(body string) string {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return ""
	}
	firstLine := trimmed
	if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
		firstLine = strings.TrimSpace(trimmed[:idx])
	}
	return model.TruncateRunes(firstLine, 28)
}

// collectionNoteTitleFromURL 从来源地址提炼「主机 · 末段」形式的简短标题。
func collectionNoteTitleFromURL(rawURL string) string {
	if strings.TrimSpace(rawURL) == "" {
		return ""
	}
	parsed, ok := model.ParseHTTPURL(rawURL)
	if !ok {
		return ""
	}
	host := parsed.Host
	if host == "" {
		host = "网页链接"
	}
	tail := path.Base(parsed.Path)
	title := host
	if tail != "" && tail != "/" && tail != "." {
		title = host + " · " + tail
	}
	return model.TruncateRunes(title, 48)
}

// normalizeCollectionTags 去空白、去井号前缀并按大小写不敏感去重，保留首次出现的顺序。
func normalizeCollectionTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, raw := range tags {
		clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "#"))
		if clean == "" {
			continue
		}
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// SaveCollectionGroupToAsset 把一条收藏（单条或 X 多图整组）转存为指定可写挂载内的正式资产：
//   - 组内存在真实本地媒体文件时：逐个复制（同卷 clonefile 零额外空间，跨卷普通复制），
//     独占落位绝不覆盖目标目录已有文件；
//   - 组内没有本地媒体文件时（纯文字帖 / 链接 / 记事本）：渲染为干净 .md 文件；
//   - 每个新资产都写入 item_relations 的 saved_from 血缘，原收藏条目与原文件完全保留不动。
func (s *LibraryStore) SaveCollectionGroupToAsset(itemID, targetMountUID string) (SaveToAssetResult, error) {
	var result SaveToAssetResult
	if s == nil || s.db == nil {
		return result, fmt.Errorf("数据库连接未建立，无法转存为资产")
	}
	if s.IsLibraryReadOnly {
		return result, fmt.Errorf("当前库处于只读保护模式，无法转存为资产")
	}
	if s.IsLibraryDisconnected {
		return result, fmt.Errorf("当前库路径已失联，无法转存为资产")
	}
	if s.CurrentLocation == nil {
		return result, fmt.Errorf("数据目录尚未就绪，无法转存为资产")
	}

	target, ok := s.MountByUID(targetMountUID)
	if !ok {
		return result, fmt.Errorf("找不到目标挂载文件夹: %s", targetMountUID)
	}
	if target.Kind == model.MountKindSystemCollections {
		return result, fmt.Errorf("内置收藏夹媒体目录不能作为转存目标，请选择用户文件夹或内置收件箱")
	}
	if target.State != model.MountStateOnline {
		return result, fmt.Errorf("目标文件夹「%s」当前离线，无法转存", target.DisplayName)
	}
	if !target.Capability.CanWrite() {
		return result, fmt.Errorf("目标文件夹「%s」已设为只读保护，无法转存", target.DisplayName)
	}
	if strings.TrimSpace(target.RootPath) == "" {
		return result, fmt.Errorf("目标文件夹「%s」缺少有效路径，无法转存", target.DisplayName)
	}

	targetItem, ok := s.ItemByID(itemID)
	if !ok {
		return result, fmt.Errorf("找不到收藏条目: %s", itemID)
	}
	if !s.isCollectionEntry(targetItem) {
		return result, fmt.Errorf("条目「%s」不属于收藏夹，无法转存", targetItem.Title)
	}
	group, ok := s.GroupForItem(itemID)
	if !ok {
		return result, fmt.Errorf("找不到收藏条目: %s", itemID)
	}
	// 转存得到的新资产会保留来源链接，按组键也会落进同一组卡；
	// Hub 模式下严格仅取 Space='collection' 的真正收藏成员，绝不误把正式资产当作待转存来源。
	members := make([]model.AssetItem, 0, len(group.Members))
	for _, member := range group.Members {
		if !s.isCollectionEntry(member) {
			continue
		}
		members = append(members, member)
	}
	if len(members) == 0 {
		return result, fmt.Errorf("收藏条目没有可转存的成员: %s", itemID)
	}
	collectionGroup := model.ItemGroup{Key: group.Key, Members: members}
	collectionGroup.Cover = members[0]
	if s.isCollectionEntry(group.Cover) {
		collectionGroup.Cover = group.Cover
	}
	for _, member := range members {
		if member.HasExternalVideo {
			collectionGroup.HasVideo = true
		}
		if member.OCR.ExtractedText() != "" {
			collectionGroup.HasOCR = true
		}
	}

	now := s.nowFn()
	plans := make([]collectionSavePlan, 0, len(members)+1)
	mediaSources, mediaErr := s.collectionCopyableMedia(members)
	if mediaErr != nil {
		return result, mediaErr
	}
	if len(mediaSources) > 0 {
		for _, source := range mediaSources {
			plans = append(plans, collectionCopyPlan(source))
		}
		// 带正文、引用、AI 概要或用户备注的多图/图文帖：同步生成帖子 Markdown，防止整组转存丢失帖子正文
		if collectionGroupHasTextContent(collectionGroup) {
			plans = append(plans, collectionMarkdownPlan(collectionGroup))
		}
	} else {
		plans = append(plans, collectionMarkdownPlan(collectionGroup))
	}

	createdFiles := make([]string, 0, len(plans))
	inflightPaths := make([]string, 0, len(plans))
	createdUIDs := make([]string, 0, len(plans))

	// fail 清理本次刚创建的文件、刚写入的数据库行与在途落位登记；
	// 原收藏条目、原收藏文件从头到尾只读，绝不触碰。
	fail := func(cause error) (SaveToAssetResult, error) {
		var cleanupErrs []error
		for _, rel := range inflightPaths {
			s.unregisterCollectionPlacement(target.ID, rel)
		}
		for _, createdPath := range createdFiles {
			if rmErr := os.Remove(createdPath); rmErr != nil && !os.IsNotExist(rmErr) {
				cleanupErrs = append(cleanupErrs, fmt.Errorf("清理刚创建的文件失败（%s）: %w", createdPath, rmErr))
			}
		}
		if len(createdUIDs) > 0 {
			if rollbackErr := s.rollbackSavedAssetRows(createdUIDs); rollbackErr != nil {
				cleanupErrs = append(cleanupErrs, rollbackErr)
			}
		}
		if len(cleanupErrs) > 0 {
			return SaveToAssetResult{}, errors.Join(append([]error{cause}, cleanupErrs...)...)
		}
		return SaveToAssetResult{}, cause
	}

	// 阶段一：把所有文件独占落位到目标挂载根目录。
	for i := range plans {
		plan := &plans[i]
		tmpPath := s.collectionTempPath("save")
		if plan.copyFrom != "" {
			if _, copyErr := libfs.CloneOrCopyFile(plan.copyFrom, tmpPath); copyErr != nil {
				_ = os.Remove(tmpPath)
				return fail(fmt.Errorf("复制收藏文件「%s」到暂存区失败: %w", plan.baseName, copyErr))
			}
		} else {
			if writeErr := libfs.WriteBytesToTemp(plan.content, tmpPath); writeErr != nil {
				_ = os.Remove(tmpPath)
				return fail(fmt.Errorf("写入收藏 Markdown 暂存文件失败: %w", writeErr))
			}
		}

		placedName, placeErr := libfs.PlaceStagedFileIntoDir(target.RootPath, tmpPath, plan.baseName)
		if placeErr != nil {
			// 落位失败时暂存文件可能仍在原处，必须显式清理，绝不静默留下残留。
			if rmErr := libfs.RemoveResidual(tmpPath, placeErr); rmErr != nil {
				return fail(fmt.Errorf("落位收藏文件「%s」失败: %w", plan.baseName, rmErr))
			}
			return fail(fmt.Errorf("落位收藏文件「%s」失败: %w", plan.baseName, placeErr))
		}
		placedPath := filepath.Join(target.RootPath, placedName)
		within, withinErr := libfs.RealPathWithin(target.RootPath, placedPath)
		if withinErr != nil || !within {
			_ = os.Remove(placedPath)
			return fail(fmt.Errorf("落位后的真实路径越出目标文件夹，已拒绝转存: %s", placedPath))
		}
		relPath, relErr := filepath.Rel(target.RootPath, placedPath)
		if relErr != nil {
			_ = os.Remove(placedPath)
			return fail(fmt.Errorf("计算落位相对路径失败: %w", relErr))
		}
		relSlash := filepath.ToSlash(relPath)
		s.registerCollectionPlacement(target.ID, relSlash)
		inflightPaths = append(inflightPaths, relSlash)
		createdFiles = append(createdFiles, placedPath)
		plan.placedPath = placedPath
		plan.placedRelPath = relSlash
		plan.placedExt = filepath.Ext(placedName)
	}

	// 阶段二：逐个落库并写入 saved_from 血缘。
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ds := s.newDBStore()
	created := make([]model.AssetItem, 0, len(plans))
	for i := range plans {
		plan := &plans[i]
		info, statErr := os.Stat(plan.placedPath)
		if statErr != nil {
			return fail(fmt.Errorf("读取刚创建的资产文件失败（%s）: %w", plan.placedPath, statErr))
		}
		body := plan.body
		if plan.copyFrom != "" {
			body, statErr = ingest.ReadBodyForKind(plan.kind, plan.placedPath)
			if statErr != nil {
				return fail(fmt.Errorf("读取复制后的正文失败（%s）: %w", plan.baseName, statErr))
			}
		}
		sha := plan.sha256
		if plan.copyFrom == "" {
			sum := sha256.Sum256(plan.content)
			sha = hex.EncodeToString(sum[:])
		}
		item := model.AssetItem{
			Title:         plan.title,
			Kind:          plan.kind,
			Note:          plan.note,
			Tags:          append([]string(nil), plan.tags...),
			SourceURL:     plan.sourceURL,
			OCR:           plan.ocr,
			AspectRatio:   plan.aspectRatio,
			PixelWidth:    plan.pixelWidth,
			PixelHeight:   plan.pixelHeight,
			LocalFilePath: plan.placedPath,
			CreatedAt:     now,
			UpdatedAt:     now,
			Storage:       "in_place",
			RelativePath:  plan.placedRelPath,
			Sha256:        sha,
			ThumbStatus:   collectionThumbStatusForKind(plan.kind),
			SizeBytes:     info.Size(),
			Ext:           plan.placedExt,
			MountID:       target.ID,
			MountUID:      target.UID,
			Space:         model.ItemSpaceMount,
			AssetTier:     model.AssetTierAsset,
			TierLocked:    true,
		}
		if plan.kind == model.AssetKindText || plan.kind == model.AssetKindNote {
			item.BodyRuneCount = utf8.RuneCountInString(body)
			item.BodyBytes = len(body)
		}
		rec := ingest.ItemRecordFor(item, "in_place", plan.placedRelPath, plan.title, plan.placedExt, info, "", plan.sourceURL, body)
		rec.Sha256 = sha
		rec.OCRText = plan.ocr.ExtractedText()
		saved, insertErr := ds.insertItem(ctx, rec)
		if insertErr != nil {
			return fail(fmt.Errorf("写入转存资产条目失败（%s）: %w", plan.baseName, insertErr))
		}
		created = append(created, saved)
		createdUIDs = append(createdUIDs, saved.UID)

		if len(plan.sourceUIDs) == 0 {
			return fail(fmt.Errorf("来源收藏条目缺少有效 UID，已拒绝写入血缘（%s）", plan.title))
		}
		for _, srcUID := range plan.sourceUIDs {
			normSrc, ok := identity.ParseULID(srcUID)
			if !ok {
				return fail(fmt.Errorf("来源收藏条目缺少有效 UID，已拒绝写入血缘（%s）", plan.title))
			}
			relRes, relErr := s.db.Execute(ctx,
				`INSERT OR IGNORE INTO item_relations (from_uid, to_uid, kind, created_at) VALUES (?, ?, ?, ?)`,
				saved.UID, normSrc, string(model.RelationSavedFrom), now.UnixMilli())
			if relErr != nil {
				return fail(fmt.Errorf("写入 saved_from 血缘失败（%s）: %w", plan.title, relErr))
			}
			if relRes.Changes > 0 {
				result.RelationCount++
			}
		}
	}

	for _, rel := range inflightPaths {
		s.unregisterCollectionPlacement(target.ID, rel)
	}
	for _, saved := range created {
		s.bumpItemRevision(saved.ID)
		s.baseItems = append([]model.AssetItem{saved}, s.baseItems...)
	}
	s.invalidateSearchCache()

	result.CreatedItems = created
	result.TargetMount = target
	return result, nil
}

// SavedAssetUIDsForSource 返回由该收藏/原始资料转存得到的资产 UID 列表（仅活跃未删除条目），
// 供界面展示「已转存」状态与血缘直跳；没有转存记录时返回空切片。
func (s *LibraryStore) SavedAssetUIDsForSource(sourceUID string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	norm, ok := identity.ParseULID(sourceUID)
	if !ok {
		return nil, fmt.Errorf("来源条目 uid 格式非法: %q", sourceUID)
	}
	exists, err := collectionTableExists(s.db, "item_relations")
	if err != nil {
		return nil, fmt.Errorf("检查血缘表失败: %w", err)
	}
	if !exists {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx,
		`SELECT r.from_uid FROM item_relations r
JOIN items i ON i.uid = r.from_uid AND i.deleted_at IS NULL
WHERE r.to_uid = ? AND r.kind = ?
ORDER BY r.created_at ASC, r.from_uid ASC`, norm, string(model.RelationSavedFrom))
	if err != nil {
		return nil, fmt.Errorf("查询已转存资产失败: %w", err)
	}
	out := make([]string, 0, len(rows.Values))
	for _, row := range rows.Values {
		if len(row) == 0 {
			continue
		}
		if uid, ok := row[0].(string); ok && uid != "" {
			out = append(out, uid)
		}
	}
	return out, nil
}

// ResolveWritableDropMount 解析刘海/拖入的默认落点：
// 优先使用调用方指定的在线可写用户文件夹；指定为空、离线、只读或指向内置收藏夹媒体目录时，
// 自动回落内置收件箱。内置收件箱本身不可写时返回 false，绝不返回一个不可落点的挂载。
func (s *LibraryStore) ResolveWritableDropMount(preferredMountUID string) (model.Mount, bool) {
	if s == nil {
		return model.Mount{}, false
	}
	if strings.TrimSpace(preferredMountUID) != "" {
		if m, ok := s.MountByUID(preferredMountUID); ok && collectionMountAcceptsDrop(m) {
			return m, true
		}
	}
	inbox, ok := s.InboxMount()
	if !ok || !collectionMountAcceptsDrop(inbox) {
		return model.Mount{}, false
	}
	return inbox, true
}

// collectionMountAcceptsDrop 判断挂载是否可作为新文件落点：在线、可写且不是内置收藏夹媒体目录。
func collectionMountAcceptsDrop(m model.Mount) bool {
	return m.State == model.MountStateOnline &&
		m.Capability.CanWrite() &&
		m.Kind != model.MountKindSystemCollections
}

// ExportCollectionsMarkdown 把全部收藏夹条目按组卡渲染为 Markdown 并原子写入目标路径。
func (s *LibraryStore) ExportCollectionsMarkdown(destPath string) (ExportCollectionsResult, error) {
	var result ExportCollectionsResult
	if s == nil {
		return result, fmt.Errorf("资产库尚未就绪，无法导出收藏夹")
	}
	items := make([]model.AssetItem, 0)
	for _, item := range s.Items() {
		if s.isCollectionEntry(item) {
			items = append(items, item)
		}
	}
	groups := model.GroupItems(items)
	savedMap, err := s.savedAssetUIDsMap()
	if err != nil {
		return result, err
	}
	now := s.nowFn()

	var b strings.Builder
	b.WriteString("# assetry 收藏夹导出\n\n")
	b.WriteString("- 导出时间：" + now.Format("2006-01-02 15:04:05") + "\n")
	b.WriteString(fmt.Sprintf("- 收藏条目：%d 条，共 %d 组\n\n", len(items), len(groups)))
	if len(groups) == 0 {
		b.WriteString("暂无收藏内容。\n")
	} else {
		for i, group := range groups {
			if i > 0 {
				b.WriteString("\n---\n\n")
			}
			b.WriteString(renderCollectionGroupMarkdown(group, collectionMarkdownOptions{
				HeadingPrefix:     "## ",
				IncludeSavedState: true,
				SavedUIDs:         savedUIDsForGroup(savedMap, group),
				IncludeLocalMedia: true,
			}))
		}
	}
	data := []byte(b.String())
	written, resolved, writeErr := writeExportFileAtomic(destPath, data)
	if writeErr != nil {
		return result, writeErr
	}
	result.OutputPath = resolved
	result.GroupCount = len(groups)
	result.ItemCount = len(items)
	result.BytesWritten = written
	return result, nil
}

// ExportLibraryMetadataJSON 把挂载、条目与血缘导出为结构化 JSON（绝不包含任何 API Key 或配对凭证）。
func (s *LibraryStore) ExportLibraryMetadataJSON(destPath string) (ExportMetadataResult, error) {
	var result ExportMetadataResult
	if s == nil {
		return result, fmt.Errorf("资产库尚未就绪，无法导出元数据")
	}
	now := s.nowFn()
	mounts := s.Mounts()
	items := s.Items()
	relations, err := s.exportItemRelations()
	if err != nil {
		return result, err
	}

	doc := collectionMetadataDocument{
		ExportedAt: now.Format(time.RFC3339),
		LibraryUID: s.LibraryUID(),
		HubMode:    s.IsHubMode(),
		Mounts:     make([]collectionMetadataMount, 0, len(mounts)),
		Items:      make([]collectionMetadataItem, 0, len(items)),
		Relations:  make([]collectionMetadataRelation, 0, len(relations)),
	}
	for _, m := range mounts {
		doc.Mounts = append(doc.Mounts, collectionMetadataMount{
			UID:         m.UID,
			Kind:        string(m.Kind),
			DefaultTier: string(m.DefaultTier),
			Template:    string(m.Template),
			Capability:  string(m.Capability),
			DisplayName: m.DisplayName,
			RootPath:    m.RootPath,
			State:       string(m.State),
			CreatedAt:   collectionExportTime(m.CreatedAt),
			UpdatedAt:   collectionExportTime(m.UpdatedAt),
		})
	}
	for _, item := range items {
		space := item.Space
		if space == "" {
			space = model.ItemSpaceMount
		}
		mountUID := item.MountUID
		if m, ok := s.MountForItem(item); ok {
			mountUID = m.UID
		}
		doc.Items = append(doc.Items, collectionMetadataItem{
			UID:        item.UID,
			Title:      item.Title,
			Kind:       string(item.Kind),
			Space:      string(space),
			AssetTier:  string(item.AssetTier),
			TierLocked: item.TierLocked,
			MountUID:   mountUID,
			RelPath:    item.RelativePath,
			Tags:       append([]string{}, item.Tags...),
			Note:       item.Note,
			SourceURL:  item.SourceURL,
			AISummary:  item.AISummary,
			OCRText:    item.OCR.ExtractedText(),
			CreatedAt:  collectionExportTime(item.CreatedAt),
			UpdatedAt:  collectionExportTime(item.UpdatedAt),
		})
	}
	for _, rel := range relations {
		doc.Relations = append(doc.Relations, collectionMetadataRelation{
			FromUID:   rel.FromUID,
			ToUID:     rel.ToUID,
			Kind:      string(rel.Kind),
			CreatedAt: collectionExportTime(rel.CreatedAt),
		})
	}

	data, marshalErr := json.MarshalIndent(doc, "", "  ")
	if marshalErr != nil {
		return result, fmt.Errorf("生成元数据 JSON 失败: %w", marshalErr)
	}
	data = append(data, '\n')
	written, resolved, writeErr := writeExportFileAtomic(destPath, data)
	if writeErr != nil {
		return result, writeErr
	}
	result.OutputPath = resolved
	result.MountCount = len(doc.Mounts)
	result.ItemCount = len(doc.Items)
	result.RelationCount = len(doc.Relations)
	result.BytesWritten = written
	return result, nil
}

// MARK: - 转存计划与复制辅助

// collectionMediaSource 是组内一个带真实本地文件的媒体成员。
type collectionMediaSource struct {
	member  model.AssetItem
	absPath string
}

// isCollectionEntry 判断条目是否真正归属收藏夹：
// Hub 模式下严格以 Space='collection' 为准，绝不把携带平台 URL 的正式资产（Space='mount'）误判为收藏夹；
// 仅非 Hub 历史单库模式下回退到 model.IsCollectionItem。
func (s *LibraryStore) isCollectionEntry(item model.AssetItem) bool {
	if s != nil && s.hubMode {
		return item.Space == model.ItemSpaceCollection
	}
	return item.Space == model.ItemSpaceCollection || model.IsCollectionItem(item)
}

// collectionSavePlan 描述一个待创建资产的文件来源与落库事实。
type collectionSavePlan struct {
	sourceUIDs []string
	title      string
	kind       model.AssetKind
	note       string
	tags       []string
	sourceURL  string
	ocr        model.OCRStatus

	aspectRatio   float64
	pixelWidth    int
	pixelHeight   int
	sha256        string
	copyFrom      string
	content       []byte
	body          string
	baseName      string
	placedPath    string
	placedRelPath string
	placedExt     string
}

// collectionCopyableMedia 校验并返回组内所有带本地文件的媒体成员；
// 失败关闭：只要任一带本地文件路径的成员缺失或不可读，立即报错中止整组转存，绝不静默丢弃组成员。
func (s *LibraryStore) collectionCopyableMedia(members []model.AssetItem) ([]collectionMediaSource, error) {
	out := make([]collectionMediaSource, 0, len(members))
	for _, member := range members {
		if strings.TrimSpace(member.RelativePath) == "" {
			continue
		}
		if member.FileHealth.Missing {
			return nil, fmt.Errorf("收藏媒体文件「%s」已缺失，已中止整组转存（避免漏转成员）", member.Title)
		}
		absPath := s.ItemAbsPath(member)
		if absPath == "" {
			return nil, fmt.Errorf("无法定位收藏媒体文件「%s」的本地路径，已中止整组转存", member.Title)
		}
		info, err := os.Stat(absPath)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("收藏媒体文件「%s」缺失或不可访问，已中止整组转存", member.Title)
		}
		f, openErr := os.Open(absPath)
		if openErr != nil {
			return nil, fmt.Errorf("无法读取收藏媒体文件「%s」: %w", member.Title, openErr)
		}
		_ = f.Close()
		out = append(out, collectionMediaSource{member: member, absPath: absPath})
	}
	return out, nil
}

// collectionGroupHasTextContent 判断收藏组卡是否带有需要伴随保存的帖子正文、引用、AI 概要或个人备注。
func collectionGroupHasTextContent(group model.ItemGroup) bool {
	post := model.ParseGroupPost(group)
	if strings.TrimSpace(collectionGroupBody(group, post)) != "" {
		return true
	}
	if strings.TrimSpace(collectionQuotedBlock(post)) != "" {
		return true
	}
	if strings.TrimSpace(collectionGroupAISummary(group)) != "" {
		return true
	}
	if strings.TrimSpace(collectionGroupNote(group)) != "" {
		return true
	}
	return false
}

// collectionCopyPlan 为单个媒体成员构造「复制原文件」的转存计划。
func collectionCopyPlan(source collectionMediaSource) collectionSavePlan {
	member := source.member
	baseName := filepath.Base(source.absPath)
	ext := filepath.Ext(baseName)
	kind := member.Kind
	if kind == "" || kind == model.AssetKindOther {
		if derived := model.AssetKindFromFileExt(ext); derived != model.AssetKindOther {
			kind = derived
		}
	}
	title := strings.TrimSpace(member.Title)
	if title == "" {
		title = strings.TrimSuffix(baseName, ext)
	}
	aspect := member.AspectRatio
	if aspect <= 0 {
		aspect = 1.24
	}
	ocr := member.OCR
	if ocr.Kind == "" {
		ocr = model.OCRStatus{Kind: model.OCRStatusNotApplicable}
	}
	return collectionSavePlan{
		sourceUIDs:  []string{member.UID},
		title:       title,
		kind:        kind,
		note:        member.Note,
		tags:        append([]string(nil), member.Tags...),
		sourceURL:   member.SourceURL,
		ocr:         ocr,
		aspectRatio: aspect,
		pixelWidth:  member.PixelWidth,
		pixelHeight: member.PixelHeight,
		sha256:      member.Sha256,
		copyFrom:    source.absPath,
		baseName:    baseName,
	}
}

// collectionMarkdownPlan 为没有本地媒体文件的收藏（纯文字帖 / 链接 / 记事本）构造 Markdown 转存计划。
func collectionMarkdownPlan(group model.ItemGroup) collectionSavePlan {
	title := strings.TrimSpace(model.DisplayTitleForGroup(group))
	if title == "" {
		title = "收藏转存"
	}
	content := renderCollectionGroupMarkdown(group, collectionMarkdownOptions{
		HeadingPrefix:     "# ",
		IncludeSavedState: false,
		IncludeLocalMedia: false,
	})
	sourceUIDs := make([]string, 0, len(group.Members))
	seenUID := make(map[string]bool, len(group.Members))
	for _, m := range group.Members {
		if norm, ok := identity.ParseULID(m.UID); ok && !seenUID[norm] {
			seenUID[norm] = true
			sourceUIDs = append(sourceUIDs, norm)
		}
	}
	if len(sourceUIDs) == 0 && group.Cover.UID != "" {
		sourceUIDs = append(sourceUIDs, group.Cover.UID)
	}
	return collectionSavePlan{
		sourceUIDs:  sourceUIDs,
		title:       title,
		kind:        model.AssetKindText,
		note:        collectionGroupNote(group),
		tags:        collectionGroupTags(group),
		sourceURL:   collectionGroupSourceURL(group),
		ocr:         model.OCRStatus{Kind: model.OCRStatusNotApplicable},
		aspectRatio: 1.18,
		content:     []byte(content),
		body:        content,
		baseName:    collectionMarkdownFileName(title),
	}
}

// collectionMarkdownFileName 把标题消毒成单层安全的 .md 文件名（去目录、控制字符与首尾点号）。
func collectionMarkdownFileName(title string) string {
	cleaned := strings.ReplaceAll(title, "\\", "/")
	base := path.Base(cleaned)
	var builder strings.Builder
	for _, r := range base {
		if r < 0x20 || r == 0x7f {
			continue
		}
		if r == ':' {
			builder.WriteRune('-')
			continue
		}
		builder.WriteRune(r)
	}
	stem := strings.Trim(builder.String(), " ._")
	if stem == "" || stem == "." || stem == ".." {
		stem = "收藏转存"
	}
	stem = model.TruncateRunes(stem, 80)
	if strings.EqualFold(path.Ext(stem), ".md") {
		return stem
	}
	return stem + ".md"
}

// collectionThumbStatusForKind 返回新资产条目的缩略图初始状态：图片需要生成缩略图，其余不适用。
func collectionThumbStatusForKind(kind model.AssetKind) model.OCRStatusKind {
	if kind == model.AssetKindImage {
		return model.OCRStatusPending
	}
	return model.OCRStatusNotApplicable
}

// collectionTempPath 在数据目录 .assetry/tmp/ 下生成一个唯一暂存路径。
func (s *LibraryStore) collectionTempPath(label string) string {
	seq := collectionActionTempSeq.Add(1)
	root := ""
	if s.CurrentLocation != nil {
		root = s.CurrentLocation.TmpDirPath()
	}
	return filepath.Join(root, fmt.Sprintf("%s-%d-%d.tmp", label, s.nowFn().UnixNano(), seq))
}

// registerCollectionPlacement 把刚落位的文件登记进在途落位表，防止后台对账把它误扫成新文件。
func (s *LibraryStore) registerCollectionPlacement(mountID int64, relPath string) {
	if rt := s.currentIngestRuntime(); rt != nil {
		rt.RegisterMountInflight(mountID, relPath)
	}
}

// unregisterCollectionPlacement 注销在途落位登记。
func (s *LibraryStore) unregisterCollectionPlacement(mountID int64, relPath string) {
	if rt := s.currentIngestRuntime(); rt != nil {
		rt.RemoveMountInflight(mountID, relPath)
	}
}

// rollbackSavedAssetRows 硬删除本次转存刚写入的条目、标签关联、OCR 与 FTS 行，供失败清理使用。
func (s *LibraryStore) rollbackSavedAssetRows(uids []string) error {
	if s == nil || s.db == nil || len(uids) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	stmts := make([]sqlite.Statement, 0, len(uids)*5+1)
	for _, uid := range uids {
		stmts = append(stmts,
			sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid IN (SELECT id FROM items WHERE uid = ?)`, Args: []any{uid}},
			sqlite.Statement{SQL: `DELETE FROM ocr_text WHERE item_id IN (SELECT id FROM items WHERE uid = ?)`, Args: []any{uid}},
			sqlite.Statement{SQL: `DELETE FROM item_tags WHERE item_id IN (SELECT id FROM items WHERE uid = ?)`, Args: []any{uid}},
			sqlite.Statement{SQL: `DELETE FROM item_relations WHERE from_uid = ?`, Args: []any{uid}},
			sqlite.Statement{SQL: `DELETE FROM items WHERE uid = ?`, Args: []any{uid}},
		)
	}
	stmts = append(stmts, sqlite.Statement{SQL: `DELETE FROM tags WHERE id NOT IN (SELECT DISTINCT tag_id FROM item_tags)`})
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("回滚刚写入的转存资产失败: %w", err)
	}
	return nil
}

// savedAssetUIDsMap 一次性读取全部 saved_from 血缘，按来源 UID 聚合（跳过已删除的资产条目）。
func (s *LibraryStore) savedAssetUIDsMap() (map[string][]string, error) {
	if s == nil || s.db == nil {
		return map[string][]string{}, nil
	}
	exists, err := collectionTableExists(s.db, "item_relations")
	if err != nil {
		return nil, fmt.Errorf("检查血缘表失败: %w", err)
	}
	if !exists {
		return map[string][]string{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx,
		`SELECT r.to_uid, r.from_uid FROM item_relations r
JOIN items i ON i.uid = r.from_uid AND i.deleted_at IS NULL
WHERE r.kind = ?
ORDER BY r.created_at ASC, r.from_uid ASC`, string(model.RelationSavedFrom))
	if err != nil {
		return nil, fmt.Errorf("查询已转存资产失败: %w", err)
	}
	out := make(map[string][]string, len(rows.Values))
	for _, row := range rows.Values {
		if len(row) < 2 {
			continue
		}
		toUID, _ := row[0].(string)
		fromUID, _ := row[1].(string)
		if toUID == "" || fromUID == "" {
			continue
		}
		out[toUID] = append(out[toUID], fromUID)
	}
	return out, nil
}

// savedUIDsForGroup 汇总组内全部成员已转存得到的资产 UID（去重，保持首次出现顺序）。
func savedUIDsForGroup(savedMap map[string][]string, group model.ItemGroup) []string {
	if len(savedMap) == 0 {
		return nil
	}
	out := make([]string, 0, len(group.Members))
	seen := make(map[string]bool, len(group.Members))
	for _, member := range group.Members {
		for _, uid := range savedMap[member.UID] {
			if uid == "" || seen[uid] {
				continue
			}
			seen[uid] = true
			out = append(out, uid)
		}
	}
	return out
}

// MARK: - Markdown 渲染

// collectionMarkdownOptions 控制收藏组卡的 Markdown 渲染口径。
type collectionMarkdownOptions struct {
	HeadingPrefix     string
	IncludeSavedState bool
	SavedUIDs         []string
	IncludeLocalMedia bool
}

// renderCollectionGroupMarkdown 把一张收藏组卡渲染为干净 Markdown：
// 标题、平台/作者/时间、来源链接、标签、AI 概要、正文、引用、个人备注与关联本地文件。
func renderCollectionGroupMarkdown(group model.ItemGroup, opts collectionMarkdownOptions) string {
	title := strings.TrimSpace(model.DisplayTitleForGroup(group))
	if title == "" {
		title = "未命名收藏"
	}
	heading := opts.HeadingPrefix
	if heading == "" {
		heading = "## "
	}
	post := model.ParseGroupPost(group)

	var b strings.Builder
	b.WriteString(heading)
	b.WriteString(collectionMarkdownInline(title))
	b.WriteString("\n\n")

	platformName := "收藏夹"
	if spec, ok := model.PlatformInfo(model.PlatformForGroup(group)); ok {
		platformName = spec.DisplayName
	}
	b.WriteString("- 平台：" + platformName + "\n")
	if author := collectionGroupAuthor(post); author != "" {
		b.WriteString("- 作者：" + author + "\n")
	}
	if published := strings.TrimSpace(post.PublishedAt); published != "" {
		b.WriteString("- 发布时间：" + collectionMarkdownInline(published) + "\n")
	}
	sourceURL := collectionGroupSourceURL(group)
	if sourceURL != "" {
		b.WriteString("- 来源：" + sourceURL + "\n")
	}
	if tags := collectionGroupTags(group); len(tags) > 0 {
		b.WriteString("- 标签：" + strings.Join(tags, "、") + "\n")
	}
	if !group.Cover.CreatedAt.IsZero() {
		b.WriteString("- 收藏时间：" + group.Cover.CreatedAt.Format("2006-01-02 15:04:05") + "\n")
	}
	if opts.IncludeSavedState {
		if len(opts.SavedUIDs) > 0 {
			b.WriteString("- 已转存：" + strings.Join(opts.SavedUIDs, "、") + "\n")
		} else {
			b.WriteString("- 已转存：否\n")
		}
	}
	b.WriteString("\n")

	if summary := collectionGroupAISummary(group); summary != "" {
		b.WriteString("**AI 概要**\n\n")
		b.WriteString(summary)
		b.WriteString("\n\n")
	}
	body := collectionGroupBody(group, post)
	if body != "" {
		b.WriteString("**正文**\n\n")
		b.WriteString(body)
		b.WriteString("\n\n")
	}
	if quoted := collectionQuotedBlock(post); quoted != "" {
		b.WriteString("**引用**\n\n")
		b.WriteString(quoted)
		b.WriteString("\n")
	}
	note := collectionGroupNote(group)
	if note != "" && note != body && note != sourceURL {
		b.WriteString("**备注**\n\n")
		b.WriteString(note)
		b.WriteString("\n\n")
	}
	if opts.IncludeLocalMedia {
		if relPaths := collectionGroupLocalRelPaths(group); len(relPaths) > 0 {
			b.WriteString("**关联本地文件**\n\n")
			for _, relPath := range relPaths {
				b.WriteString("- `" + relPath + "`\n")
			}
			b.WriteString("\n")
		}
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// collectionMarkdownInline 把标题/发布时间压成单行，避免破坏 Markdown 结构。
func collectionMarkdownInline(text string) string {
	replaced := strings.NewReplacer("\r", " ", "\n", " ").Replace(strings.TrimSpace(text))
	return strings.TrimSpace(replaced)
}

// collectionGroupAuthor 返回「姓名 (@handle)」形式的作者展示文本。
func collectionGroupAuthor(post model.ExternalPostContent) string {
	name := strings.TrimSpace(post.AuthorName)
	handle := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(post.AuthorHandle), "@"))
	switch {
	case name != "" && handle != "":
		return name + " (@" + handle + ")"
	case name != "":
		return name
	case handle != "":
		return "@" + handle
	default:
		return ""
	}
}

// collectionGroupSourceURL 返回组卡来源地址：封面优先，缺失时按成员顺序补齐。
func collectionGroupSourceURL(group model.ItemGroup) string {
	if url := strings.TrimSpace(group.Cover.SourceURL); url != "" {
		return url
	}
	for _, member := range group.Members {
		if url := strings.TrimSpace(member.SourceURL); url != "" {
			return url
		}
	}
	return ""
}

// collectionGroupTags 汇总组内标签（大小写不敏感去重，保持首次出现顺序）。
func collectionGroupTags(group model.ItemGroup) []string {
	out := make([]string, 0)
	seen := make(map[string]bool)
	for _, member := range group.Members {
		for _, tag := range member.Tags {
			clean := strings.TrimSpace(tag)
			if clean == "" {
				continue
			}
			key := strings.ToLower(clean)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, clean)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// collectionGroupAISummary 返回组卡 AI 概要：封面优先，缺失时按成员顺序补齐。
func collectionGroupAISummary(group model.ItemGroup) string {
	if summary := strings.TrimSpace(group.Cover.AISummary); summary != "" {
		return summary
	}
	for _, member := range group.Members {
		if summary := strings.TrimSpace(member.AISummary); summary != "" {
			return summary
		}
	}
	return ""
}

// collectionGroupBody 返回组卡正文：X 帖子用结构化原帖正文，非 X 收藏用条目备注；
// 当正文与来源链接完全相同时不重复输出。
func collectionGroupBody(group model.ItemGroup, post model.ExternalPostContent) string {
	body := strings.TrimSpace(post.Text)
	if body == "" {
		body = strings.TrimSpace(group.Cover.Note)
	}
	if body == "" {
		for _, member := range group.Members {
			if note := strings.TrimSpace(member.Note); note != "" {
				body = note
				break
			}
		}
	}
	if body == collectionGroupSourceURL(group) {
		return ""
	}
	return body
}

// collectionGroupNote 返回用户手写的个人备注；非 X 收藏的备注本身即正文，由渲染层去重。
func collectionGroupNote(group model.ItemGroup) string {
	if model.IsXPostGroup(group) {
		return strings.TrimSpace(model.ExtractGroupUserNote(group))
	}
	if note := strings.TrimSpace(group.Cover.Note); note != "" {
		return note
	}
	for _, member := range group.Members {
		if note := strings.TrimSpace(member.Note); note != "" {
			return note
		}
	}
	return ""
}

// collectionQuotedBlock 把被引用帖子渲染成 Markdown 引用块（含作者与原文链接）。
func collectionQuotedBlock(post model.ExternalPostContent) string {
	quotedText := strings.TrimSpace(post.QuotedText)
	quotedURL := strings.TrimSpace(post.QuotedURL)
	if quotedText == "" && quotedURL == "" {
		return ""
	}
	var b strings.Builder
	if quotedText != "" {
		for _, line := range strings.Split(quotedText, "\n") {
			b.WriteString("> " + strings.TrimRight(line, "\r") + "\n")
		}
	}
	author := strings.TrimSpace(post.QuotedAuthor)
	if author != "" {
		b.WriteString(">\n> —— " + collectionMarkdownInline(author) + "\n")
	}
	if quotedURL != "" {
		b.WriteString(">\n> " + quotedURL + "\n")
	}
	return b.String()
}

// collectionGroupLocalRelPaths 返回组内真实存在的本地文件相对路径（去重，保持成员顺序）。
func collectionGroupLocalRelPaths(group model.ItemGroup) []string {
	out := make([]string, 0, len(group.Members))
	seen := make(map[string]bool, len(group.Members))
	for _, member := range group.Members {
		relPath := strings.TrimSpace(member.RelativePath)
		if relPath == "" || seen[relPath] {
			continue
		}
		seen[relPath] = true
		out = append(out, relPath)
	}
	return out
}

// MARK: - 元数据导出与原子写入

// collectionMetadataDocument 是导出元数据 JSON 的顶层结构（不含任何密钥或配对凭证）。
type collectionMetadataDocument struct {
	ExportedAt string                       `json:"exported_at"`
	LibraryUID string                       `json:"library_uid"`
	HubMode    bool                         `json:"hub_mode"`
	Mounts     []collectionMetadataMount    `json:"mounts"`
	Items      []collectionMetadataItem     `json:"items"`
	Relations  []collectionMetadataRelation `json:"relations"`
}

// collectionMetadataMount 是导出 JSON 中的单个挂载点事实。
type collectionMetadataMount struct {
	UID         string `json:"uid"`
	Kind        string `json:"kind"`
	DefaultTier string `json:"default_tier"`
	Template    string `json:"template"`
	Capability  string `json:"capability"`
	DisplayName string `json:"display_name"`
	RootPath    string `json:"root_path"`
	State       string `json:"state"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// collectionMetadataItem 是导出 JSON 中的单条内容事实。
type collectionMetadataItem struct {
	UID        string   `json:"uid"`
	Title      string   `json:"title"`
	Kind       string   `json:"kind"`
	Space      string   `json:"space"`
	AssetTier  string   `json:"asset_tier"`
	TierLocked bool     `json:"tier_locked"`
	MountUID   string   `json:"mount_uid"`
	RelPath    string   `json:"rel_path"`
	Tags       []string `json:"tags"`
	Note       string   `json:"note"`
	SourceURL  string   `json:"source_url"`
	AISummary  string   `json:"ai_summary"`
	OCRText    string   `json:"ocr_text"`
	CreatedAt  string   `json:"created_at"`
	UpdatedAt  string   `json:"updated_at"`
}

// collectionMetadataRelation 是导出 JSON 中的单条血缘事实。
type collectionMetadataRelation struct {
	FromUID   string `json:"from_uid"`
	ToUID     string `json:"to_uid"`
	Kind      string `json:"kind"`
	CreatedAt string `json:"created_at"`
}

// exportItemRelations 读取全部血缘记录；旧库没有 item_relations 表时返回空集合。
func (s *LibraryStore) exportItemRelations() ([]model.ItemRelation, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	exists, err := collectionTableExists(s.db, "item_relations")
	if err != nil {
		return nil, fmt.Errorf("检查血缘表失败: %w", err)
	}
	if !exists {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx,
		`SELECT from_uid, to_uid, kind, created_at FROM item_relations ORDER BY created_at ASC, from_uid ASC, to_uid ASC`)
	if err != nil {
		return nil, fmt.Errorf("读取血缘记录失败: %w", err)
	}
	out := make([]model.ItemRelation, 0, len(rows.Values))
	for _, row := range rows.Values {
		if len(row) < 4 {
			continue
		}
		out = append(out, model.ItemRelation{
			FromUID:   asString(row[0]),
			ToUID:     asString(row[1]),
			Kind:      model.RelationKind(asString(row[2])),
			CreatedAt: time.UnixMilli(asInt64(row[3])),
		})
	}
	return out, nil
}

// collectionTableExists 查询 SQLite 中是否存在指定表（旧库缺表时导出降级为空集合）。
func collectionTableExists(db *sqlite.DB, name string) (bool, error) {
	if db == nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rows, err := db.Query(ctx, `SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ? LIMIT 1`, name)
	if err != nil {
		return false, err
	}
	return len(rows.Values) > 0, nil
}

// collectionExportTime 把时间格式化为 RFC3339；零值返回空串。
func collectionExportTime(t time.Time) string {
	if t.IsZero() || t.UnixMilli() <= 0 {
		return ""
	}
	return t.Format(time.RFC3339)
}

// writeExportFileAtomic 用「同目录临时文件 + fsync + os.Rename」原子写入目标路径：
// 拒绝空路径与目标为文件夹；成功后返回写入字节数与解析后的绝对路径。
func writeExportFileAtomic(destPath string, data []byte) (int64, string, error) {
	trimmed := strings.TrimSpace(destPath)
	if trimmed == "" {
		return 0, "", fmt.Errorf("导出路径不能为空")
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return 0, "", fmt.Errorf("解析导出路径失败: %w", err)
	}
	abs = filepath.Clean(abs)
	if info, statErr := os.Stat(abs); statErr == nil {
		if info.IsDir() {
			return 0, "", fmt.Errorf("导出目标是一个文件夹，请指定具体文件名: %s", abs)
		}
	} else if !os.IsNotExist(statErr) {
		return 0, "", fmt.Errorf("检查导出目标失败: %w", statErr)
	}
	dir := filepath.Dir(abs)
	dirInfo, dirErr := os.Stat(dir)
	if dirErr != nil {
		return 0, "", fmt.Errorf("导出目录不可用: %w", dirErr)
	}
	if !dirInfo.IsDir() {
		return 0, "", fmt.Errorf("导出目录不是文件夹: %s", dir)
	}

	tmp, err := os.CreateTemp(dir, ".assetry-export-*")
	if err != nil {
		return 0, "", fmt.Errorf("创建导出临时文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func(cause error) (int64, string, error) {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return 0, "", cause
	}
	if _, err := tmp.Write(data); err != nil {
		return cleanup(fmt.Errorf("写入导出内容失败: %w", err))
	}
	if err := tmp.Sync(); err != nil {
		return cleanup(fmt.Errorf("fsync 导出文件失败: %w", err))
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return 0, "", fmt.Errorf("关闭导出临时文件失败: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		_ = os.Remove(tmpPath)
		return 0, "", fmt.Errorf("设置导出文件权限失败: %w", err)
	}
	if err := os.Rename(tmpPath, abs); err != nil {
		_ = os.Remove(tmpPath)
		return 0, "", fmt.Errorf("原子替换导出文件失败: %w", err)
	}
	libfs.SyncDirBestEffort(dir)
	return int64(len(data)), abs, nil
}
