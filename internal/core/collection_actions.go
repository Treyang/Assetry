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

var collectionActionTempSeq atomic.Int64

type SaveToAssetResult struct {
	CreatedItems  []model.AssetItem
	TargetMount   model.Mount
	RelationCount int
}

type ExportCollectionsResult struct {
	OutputPath   string
	GroupCount   int
	ItemCount    int
	BytesWritten int64
}

type ExportMetadataResult struct {
	OutputPath    string
	MountCount    int
	ItemCount     int
	RelationCount int
	BytesWritten  int64
}

// CreateCollectionNote 在独立收藏夹空间新建一条快记（space='collection'，不落本地文件）。
func (s *LibraryStore) CreateCollectionNote(title, body, sourceURL string, tags []string) (model.AssetItem, error) {
	if err := s.requireDBWritable("保存收藏速记"); err != nil {
		return model.AssetItem{}, err
	}
	trimmedTitle, trimmedBody, trimmedURL := strings.TrimSpace(title), strings.TrimSpace(body), strings.TrimSpace(sourceURL)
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
		trimmedTitle = firstNonEmpty(collectionNoteTitleFromBody(trimmedBody), collectionNoteTitleFromURL(canonicalURL), "收藏速记")
	}
	kind := model.AssetKindNote
	if trimmedBody == "" && canonicalURL != "" {
		kind = model.AssetKindLink
	}
	now := s.nowFn()
	item := model.AssetItem{
		Title: trimmedTitle, Kind: kind, Note: trimmedBody, Tags: normalizeCollectionTags(tags),
		SourceURL: canonicalURL, OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable},
		AspectRatio: 1.18, CreatedAt: now, UpdatedAt: now,
		ThumbStatus: model.OCRStatusNotApplicable, Space: model.ItemSpaceCollection,
	}
	bodyForFTS := ""
	if kind == model.AssetKindNote {
		item.BodyRuneCount, item.BodyBytes, bodyForFTS = utf8.RuneCountInString(trimmedBody), len(trimmedBody), trimmedBody
	}
	saved, err := s.insertItemRecord(ingest.ItemRecordFor(item, "", "", item.Title, "", nil, "", canonicalURL, bodyForFTS))
	if err != nil {
		return model.AssetItem{}, fmt.Errorf("保存收藏速记失败: %w", err)
	}
	s.EnqueueNewCollectionAISummary([]string{saved.ID})
	return saved, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func collectionNoteTitleFromBody(body string) string {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return ""
	}
	if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	return model.TruncateRunes(trimmed, 28)
}

func collectionNoteTitleFromURL(rawURL string) string {
	parsed, ok := model.ParseHTTPURL(strings.TrimSpace(rawURL))
	if !ok {
		return ""
	}
	host := firstNonEmpty(parsed.Host, "网页链接")
	if tail := path.Base(parsed.Path); tail != "" && tail != "/" && tail != "." {
		host += " · " + tail
	}
	return model.TruncateRunes(host, 48)
}

func normalizeCollectionTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, raw := range tags {
		clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "#"))
		key := strings.ToLower(clean)
		if clean == "" || seen[key] {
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

// SaveCollectionGroupToAsset 将收藏单条或 X 多图整组转存为目标可写挂载中的正式资产并写 saved_from 血缘。
func (s *LibraryStore) SaveCollectionGroupToAsset(itemID, targetMountUID string) (SaveToAssetResult, error) {
	var result SaveToAssetResult
	if err := s.requireDBWritable("转存为资产"); err != nil {
		return result, err
	}
	if s.CurrentLocation == nil {
		return result, fmt.Errorf("数据目录尚未就绪，无法转存为资产")
	}
	target, ok := s.MountByUID(targetMountUID)
	if !ok {
		return result, fmt.Errorf("找不到目标挂载文件夹: %s", targetMountUID)
	}
	switch {
	case target.Kind == model.MountKindSystemCollections:
		return result, fmt.Errorf("内置收藏夹媒体目录不能作为转存目标，请选择用户文件夹或内置收件箱")
	case target.State != model.MountStateOnline:
		return result, fmt.Errorf("目标文件夹「%s」当前离线，无法转存", target.DisplayName)
	case !target.Capability.CanWrite():
		return result, fmt.Errorf("目标文件夹「%s」已设为只读保护，无法转存", target.DisplayName)
	case strings.TrimSpace(target.RootPath) == "":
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
	members := make([]model.AssetItem, 0, len(group.Members))
	for _, m := range group.Members {
		if s.isCollectionEntry(m) {
			members = append(members, m)
		}
	}
	if len(members) == 0 {
		return result, fmt.Errorf("收藏条目没有可转存的成员: %s", itemID)
	}
	collectionGroup := model.ItemGroup{Key: group.Key, Members: members, Cover: members[0]}
	if s.isCollectionEntry(group.Cover) {
		collectionGroup.Cover = group.Cover
	}
	for _, m := range members {
		collectionGroup.HasVideo = collectionGroup.HasVideo || m.HasExternalVideo
		collectionGroup.HasOCR = collectionGroup.HasOCR || m.OCR.ExtractedText() != ""
	}

	now := s.nowFn()
	mediaSources, mediaErr := s.collectionCopyableMedia(members)
	if mediaErr != nil {
		return result, mediaErr
	}
	plans := make([]collectionSavePlan, 0, len(members)+1)
	if len(mediaSources) > 0 {
		for _, src := range mediaSources {
			plans = append(plans, collectionCopyPlan(src))
		}
		if collectionGroupHasTextContent(collectionGroup) {
			plans = append(plans, collectionMarkdownPlan(collectionGroup))
		}
	} else {
		plans = append(plans, collectionMarkdownPlan(collectionGroup))
	}

	var createdFiles, inflightPaths, createdUIDs []string
	fail := func(cause error) (SaveToAssetResult, error) {
		var cleanupErrs []error
		for _, rel := range inflightPaths {
			s.unregisterCollectionPlacement(target.ID, rel)
		}
		for _, p := range createdFiles {
			if rmErr := os.Remove(p); rmErr != nil && !os.IsNotExist(rmErr) {
				cleanupErrs = append(cleanupErrs, fmt.Errorf("清理刚创建的文件失败（%s）: %w", p, rmErr))
			}
		}
		if len(createdUIDs) > 0 {
			if rbErr := s.rollbackSavedAssetRows(createdUIDs); rbErr != nil {
				cleanupErrs = append(cleanupErrs, rbErr)
			}
		}
		if len(cleanupErrs) > 0 {
			return SaveToAssetResult{}, errors.Join(append([]error{cause}, cleanupErrs...)...)
		}
		return SaveToAssetResult{}, cause
	}

	for i := range plans {
		plan := &plans[i]
		tmpPath := s.collectionTempPath("save")
		if plan.copyFrom != "" {
			if _, err := libfs.CloneOrCopyFile(plan.copyFrom, tmpPath); err != nil {
				_ = os.Remove(tmpPath)
				return fail(fmt.Errorf("复制收藏文件「%s」到暂存区失败: %w", plan.baseName, err))
			}
		} else if err := libfs.WriteBytesToTemp(plan.content, tmpPath); err != nil {
			_ = os.Remove(tmpPath)
			return fail(fmt.Errorf("写入收藏 Markdown 暂存文件失败: %w", err))
		}
		placedName, placeErr := libfs.PlaceStagedFileIntoDir(target.RootPath, tmpPath, plan.baseName)
		if placeErr != nil {
			return fail(fmt.Errorf("落位收藏文件「%s」失败: %w", plan.baseName, libfs.RemoveResidual(tmpPath, placeErr)))
		}
		placedPath := filepath.Join(target.RootPath, placedName)
		if within, err := libfs.RealPathWithin(target.RootPath, placedPath); err != nil || !within {
			_ = os.Remove(placedPath)
			return fail(fmt.Errorf("落位后的真实路径越出目标文件夹，已拒绝转存: %s", placedPath))
		}
		relPath, err := filepath.Rel(target.RootPath, placedPath)
		if err != nil {
			_ = os.Remove(placedPath)
			return fail(fmt.Errorf("计算落位相对路径失败: %w", err))
		}
		relSlash := filepath.ToSlash(relPath)
		s.registerCollectionPlacement(target.ID, relSlash)
		inflightPaths = append(inflightPaths, relSlash)
		createdFiles = append(createdFiles, placedPath)
		plan.placedPath, plan.placedRelPath, plan.placedExt = placedPath, relSlash, filepath.Ext(placedName)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ds := s.newDBStore()
	created := make([]model.AssetItem, 0, len(plans))
	for i := range plans {
		plan := &plans[i]
		info, err := os.Stat(plan.placedPath)
		if err != nil {
			return fail(fmt.Errorf("读取刚创建的资产文件失败（%s）: %w", plan.placedPath, err))
		}
		body, sha := plan.body, plan.sha256
		if plan.copyFrom != "" {
			if body, err = ingest.ReadBodyForKind(plan.kind, plan.placedPath); err != nil {
				return fail(fmt.Errorf("读取复制后的正文失败（%s）: %w", plan.baseName, err))
			}
		} else {
			sum := sha256.Sum256(plan.content)
			sha = hex.EncodeToString(sum[:])
		}
		item := model.AssetItem{
			Title: plan.title, Kind: plan.kind, Note: plan.note, Tags: append([]string(nil), plan.tags...),
			SourceURL: plan.sourceURL, OCR: plan.ocr, AspectRatio: plan.aspectRatio,
			PixelWidth: plan.pixelWidth, PixelHeight: plan.pixelHeight, LocalFilePath: plan.placedPath,
			CreatedAt: now, UpdatedAt: now, Storage: "in_place", RelativePath: plan.placedRelPath,
			Sha256: sha, ThumbStatus: collectionThumbStatusForKind(plan.kind), SizeBytes: info.Size(),
			Ext: plan.placedExt, MountID: target.ID, MountUID: target.UID,
			Space: model.ItemSpaceMount, AssetTier: model.AssetTierAsset, TierLocked: true,
		}
		if plan.kind == model.AssetKindText || plan.kind == model.AssetKindNote {
			item.BodyRuneCount, item.BodyBytes = utf8.RuneCountInString(body), len(body)
		}
		rec := ingest.ItemRecordFor(item, "in_place", plan.placedRelPath, plan.title, plan.placedExt, info, "", plan.sourceURL, body)
		rec.Sha256, rec.OCRText = sha, plan.ocr.ExtractedText()
		saved, err := ds.insertItem(ctx, rec)
		if err != nil {
			return fail(fmt.Errorf("写入转存资产条目失败（%s）: %w", plan.baseName, err))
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
	result.CreatedItems, result.TargetMount = created, target
	return result, nil
}

func (s *LibraryStore) SavedAssetUIDsForSource(sourceUID string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	norm, ok := identity.ParseULID(sourceUID)
	if !ok {
		return nil, fmt.Errorf("来源条目 uid 格式非法: %q", sourceUID)
	}
	if exists, err := collectionTableExists(s.db, "item_relations"); err != nil {
		return nil, fmt.Errorf("检查血缘表失败: %w", err)
	} else if !exists {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx,
		`SELECT r.from_uid FROM item_relations r
JOIN items i ON i.uid = r.from_uid AND i.deleted_at IS NULL
WHERE r.to_uid = ? AND r.kind = ? ORDER BY r.created_at ASC, r.from_uid ASC`, norm, string(model.RelationSavedFrom))
	if err != nil {
		return nil, fmt.Errorf("查询已转存资产失败: %w", err)
	}
	out := make([]string, 0, len(rows.Values))
	for _, row := range rows.Values {
		if len(row) > 0 {
			if uid, ok := row[0].(string); ok && uid != "" {
				out = append(out, uid)
			}
		}
	}
	return out, nil
}

func (s *LibraryStore) ResolveWritableDropMount(preferredMountUID string) (model.Mount, bool) {
	if s == nil {
		return model.Mount{}, false
	}
	if strings.TrimSpace(preferredMountUID) != "" {
		if m, ok := s.MountByUID(preferredMountUID); ok && collectionMountAcceptsDrop(m) {
			return m, true
		}
	}
	if inbox, ok := s.InboxMount(); ok && collectionMountAcceptsDrop(inbox) {
		return inbox, true
	}
	return model.Mount{}, false
}

func collectionMountAcceptsDrop(m model.Mount) bool {
	return m.State == model.MountStateOnline && m.Capability.CanWrite() && m.Kind != model.MountKindSystemCollections
}

func (s *LibraryStore) ExportCollectionsMarkdown(destPath string) (ExportCollectionsResult, error) {
	var result ExportCollectionsResult
	if s == nil {
		return result, fmt.Errorf("资产库尚未就绪，无法导出收藏夹")
	}
	var items []model.AssetItem
	for _, item := range s.ReadItemsView() {
		if s.isCollectionEntry(item) {
			items = append(items, item)
		}
	}
	groups := model.GroupItems(items)
	savedMap, err := s.savedAssetUIDsMap()
	if err != nil {
		return result, err
	}
	var b strings.Builder
	b.WriteString("# assetry 收藏夹导出\n\n")
	b.WriteString("- 导出时间：" + s.nowFn().Format("2006-01-02 15:04:05") + "\n")
	b.WriteString(fmt.Sprintf("- 收藏条目：%d 条，共 %d 组\n\n", len(items), len(groups)))
	if len(groups) == 0 {
		b.WriteString("暂无收藏内容。\n")
	} else {
		for i, group := range groups {
			if i > 0 {
				b.WriteString("\n---\n\n")
			}
			b.WriteString(renderCollectionGroupMarkdown(group, collectionMarkdownOptions{
				HeadingPrefix: "## ", IncludeSavedState: true,
				SavedUIDs: savedUIDsForGroup(savedMap, group), IncludeLocalMedia: true,
			}))
		}
	}
	written, resolved, err := writeExportFileAtomic(destPath, []byte(b.String()))
	if err != nil {
		return result, err
	}
	return ExportCollectionsResult{OutputPath: resolved, GroupCount: len(groups), ItemCount: len(items), BytesWritten: written}, nil
}

func (s *LibraryStore) ExportLibraryMetadataJSON(destPath string) (ExportMetadataResult, error) {
	var result ExportMetadataResult
	if s == nil {
		return result, fmt.Errorf("资产库尚未就绪，无法导出元数据")
	}
	mounts, items := s.Mounts(), s.ReadItemsView()
	relations, err := s.exportItemRelations()
	if err != nil {
		return result, err
	}
	doc := collectionMetadataDocument{
		ExportedAt: s.nowFn().Format(time.RFC3339), LibraryUID: s.LibraryUID(), HubMode: s.IsHubMode(),
		Mounts:    make([]collectionMetadataMount, 0, len(mounts)),
		Items:     make([]collectionMetadataItem, 0, len(items)),
		Relations: make([]collectionMetadataRelation, 0, len(relations)),
	}
	for _, m := range mounts {
		doc.Mounts = append(doc.Mounts, collectionMetadataMount{
			UID: m.UID, Kind: string(m.Kind), DefaultTier: string(m.DefaultTier), Template: string(m.Template),
			Capability: string(m.Capability), DisplayName: m.DisplayName, RootPath: m.RootPath,
			State: string(m.State), CreatedAt: collectionExportTime(m.CreatedAt), UpdatedAt: collectionExportTime(m.UpdatedAt),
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
			UID: item.UID, Title: item.Title, Kind: string(item.Kind), Space: string(space),
			AssetTier: string(item.AssetTier), TierLocked: item.TierLocked, MountUID: mountUID,
			RelPath: item.RelativePath, Tags: append([]string{}, item.Tags...), Note: item.Note,
			SourceURL: item.SourceURL, AISummary: item.AISummary, OCRText: item.OCR.ExtractedText(),
			CreatedAt: collectionExportTime(item.CreatedAt), UpdatedAt: collectionExportTime(item.UpdatedAt),
		})
	}
	for _, rel := range relations {
		doc.Relations = append(doc.Relations, collectionMetadataRelation{
			FromUID: rel.FromUID, ToUID: rel.ToUID, Kind: string(rel.Kind), CreatedAt: collectionExportTime(rel.CreatedAt),
		})
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return result, fmt.Errorf("生成元数据 JSON 失败: %w", err)
	}
	written, resolved, err := writeExportFileAtomic(destPath, append(data, '\n'))
	if err != nil {
		return result, err
	}
	return ExportMetadataResult{
		OutputPath: resolved, MountCount: len(doc.Mounts), ItemCount: len(doc.Items),
		RelationCount: len(doc.Relations), BytesWritten: written,
	}, nil
}

type collectionMediaSource struct {
	member  model.AssetItem
	absPath string
}

func (s *LibraryStore) isCollectionEntry(item model.AssetItem) bool {
	if s != nil && s.hubMode {
		return item.Space == model.ItemSpaceCollection
	}
	return item.Space == model.ItemSpaceCollection || model.IsCollectionItem(item)
}

type collectionSavePlan struct {
	sourceUIDs                           []string
	title                                string
	kind                                 model.AssetKind
	note                                 string
	tags                                 []string
	sourceURL                            string
	ocr                                  model.OCRStatus
	aspectRatio                          float64
	pixelWidth, pixelHeight              int
	sha256, copyFrom, body, baseName     string
	content                              []byte
	placedPath, placedRelPath, placedExt string
}

func (s *LibraryStore) collectionCopyableMedia(members []model.AssetItem) ([]collectionMediaSource, error) {
	out := make([]collectionMediaSource, 0, len(members))
	for _, m := range members {
		if strings.TrimSpace(m.RelativePath) == "" {
			continue
		}
		if m.FileHealth.Missing {
			return nil, fmt.Errorf("收藏媒体文件「%s」已缺失，已中止整组转存（避免漏转成员）", m.Title)
		}
		absPath := s.ItemAbsPath(m)
		if absPath == "" {
			return nil, fmt.Errorf("无法定位收藏媒体文件「%s」的本地路径，已中止整组转存", m.Title)
		}
		info, err := os.Stat(absPath)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("收藏媒体文件「%s」缺失或不可访问，已中止整组转存", m.Title)
		}
		f, err := os.Open(absPath)
		if err != nil {
			return nil, fmt.Errorf("无法读取收藏媒体文件「%s」: %w", m.Title, err)
		}
		_ = f.Close()
		out = append(out, collectionMediaSource{member: m, absPath: absPath})
	}
	return out, nil
}

func collectionGroupHasTextContent(group model.ItemGroup) bool {
	post := model.ParseGroupPost(group)
	return firstNonEmpty(collectionGroupBody(group, post), collectionQuotedBlock(post), collectionGroupAISummary(group), collectionGroupNote(group)) != ""
}

func collectionCopyPlan(source collectionMediaSource) collectionSavePlan {
	m := source.member
	baseName := filepath.Base(source.absPath)
	ext := filepath.Ext(baseName)
	kind := m.Kind
	if kind == "" || kind == model.AssetKindOther {
		if d := model.AssetKindFromFileExt(ext); d != model.AssetKindOther {
			kind = d
		}
	}
	title := firstNonEmpty(strings.TrimSpace(m.Title), strings.TrimSuffix(baseName, ext))
	aspect := m.AspectRatio
	if aspect <= 0 {
		aspect = 1.24
	}
	ocr := m.OCR
	if ocr.Kind == "" {
		ocr = model.OCRStatus{Kind: model.OCRStatusNotApplicable}
	}
	return collectionSavePlan{
		sourceUIDs: []string{m.UID}, title: title, kind: kind, note: m.Note,
		tags: append([]string(nil), m.Tags...), sourceURL: m.SourceURL, ocr: ocr,
		aspectRatio: aspect, pixelWidth: m.PixelWidth, pixelHeight: m.PixelHeight,
		sha256: m.Sha256, copyFrom: source.absPath, baseName: baseName,
	}
}

func collectionMarkdownPlan(group model.ItemGroup) collectionSavePlan {
	title := firstNonEmpty(strings.TrimSpace(model.DisplayTitleForGroup(group)), "收藏转存")
	content := renderCollectionGroupMarkdown(group, collectionMarkdownOptions{HeadingPrefix: "# "})
	sourceUIDs := make([]string, 0, len(group.Members))
	seen := make(map[string]bool, len(group.Members))
	for _, m := range group.Members {
		if norm, ok := identity.ParseULID(m.UID); ok && !seen[norm] {
			seen[norm] = true
			sourceUIDs = append(sourceUIDs, norm)
		}
	}
	if len(sourceUIDs) == 0 && group.Cover.UID != "" {
		sourceUIDs = append(sourceUIDs, group.Cover.UID)
	}
	return collectionSavePlan{
		sourceUIDs: sourceUIDs, title: title, kind: model.AssetKindText,
		note: collectionGroupNote(group), tags: collectionGroupTags(group),
		sourceURL: collectionGroupSourceURL(group), ocr: model.OCRStatus{Kind: model.OCRStatusNotApplicable},
		aspectRatio: 1.18, content: []byte(content), body: content, baseName: collectionMarkdownFileName(title),
	}
}

func collectionMarkdownFileName(title string) string {
	base := path.Base(strings.ReplaceAll(title, "\\", "/"))
	var b strings.Builder
	for _, r := range base {
		if r < 0x20 || r == 0x7f {
			continue
		}
		if r == ':' {
			b.WriteRune('-')
		} else {
			b.WriteRune(r)
		}
	}
	stem := strings.Trim(b.String(), " ._")
	if stem == "" || stem == "." || stem == ".." {
		stem = "收藏转存"
	}
	stem = model.TruncateRunes(stem, 80)
	if strings.EqualFold(path.Ext(stem), ".md") {
		return stem
	}
	return stem + ".md"
}

func collectionThumbStatusForKind(kind model.AssetKind) model.OCRStatusKind {
	if kind == model.AssetKindImage {
		return model.OCRStatusPending
	}
	return model.OCRStatusNotApplicable
}

func (s *LibraryStore) collectionTempPath(label string) string {
	root := ""
	if s.CurrentLocation != nil {
		root = s.CurrentLocation.TmpDirPath()
	}
	return filepath.Join(root, fmt.Sprintf("%s-%d-%d.tmp", label, s.nowFn().UnixNano(), collectionActionTempSeq.Add(1)))
}

func (s *LibraryStore) registerCollectionPlacement(mountID int64, relPath string) {
	if rt := s.currentIngestRuntime(); rt != nil {
		rt.RegisterMountInflight(mountID, relPath)
	}
}

func (s *LibraryStore) unregisterCollectionPlacement(mountID int64, relPath string) {
	if rt := s.currentIngestRuntime(); rt != nil {
		rt.RemoveMountInflight(mountID, relPath)
	}
}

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

func (s *LibraryStore) savedAssetUIDsMap() (map[string][]string, error) {
	if s == nil || s.db == nil {
		return map[string][]string{}, nil
	}
	if exists, err := collectionTableExists(s.db, "item_relations"); err != nil {
		return nil, fmt.Errorf("检查血缘表失败: %w", err)
	} else if !exists {
		return map[string][]string{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx,
		`SELECT r.to_uid, r.from_uid FROM item_relations r
JOIN items i ON i.uid = r.from_uid AND i.deleted_at IS NULL
WHERE r.kind = ? ORDER BY r.created_at ASC, r.from_uid ASC`, string(model.RelationSavedFrom))
	if err != nil {
		return nil, fmt.Errorf("查询已转存资产失败: %w", err)
	}
	out := make(map[string][]string, len(rows.Values))
	for _, row := range rows.Values {
		if len(row) >= 2 {
			toUID, _ := row[0].(string)
			fromUID, _ := row[1].(string)
			if toUID != "" && fromUID != "" {
				out[toUID] = append(out[toUID], fromUID)
			}
		}
	}
	return out, nil
}

func savedUIDsForGroup(savedMap map[string][]string, group model.ItemGroup) []string {
	if len(savedMap) == 0 {
		return nil
	}
	var out []string
	seen := make(map[string]bool, len(group.Members))
	for _, m := range group.Members {
		for _, uid := range savedMap[m.UID] {
			if uid != "" && !seen[uid] {
				seen[uid] = true
				out = append(out, uid)
			}
		}
	}
	return out
}

type collectionMarkdownOptions struct {
	HeadingPrefix     string
	IncludeSavedState bool
	SavedUIDs         []string
	IncludeLocalMedia bool
}

func renderCollectionGroupMarkdown(group model.ItemGroup, opts collectionMarkdownOptions) string {
	title := firstNonEmpty(strings.TrimSpace(model.DisplayTitleForGroup(group)), "未命名收藏")
	heading := firstNonEmpty(opts.HeadingPrefix, "## ")
	post := model.ParseGroupPost(group)
	var b strings.Builder
	b.WriteString(heading + collectionMarkdownInline(title) + "\n\n")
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
		b.WriteString("**AI 概要**\n\n" + summary + "\n\n")
	}
	body := collectionGroupBody(group, post)
	if body != "" {
		b.WriteString("**正文**\n\n" + body + "\n\n")
	}
	if quoted := collectionQuotedBlock(post); quoted != "" {
		b.WriteString("**引用**\n\n" + quoted + "\n")
	}
	if note := collectionGroupNote(group); note != "" && note != body && note != sourceURL {
		b.WriteString("**备注**\n\n" + note + "\n\n")
	}
	if opts.IncludeLocalMedia {
		if relPaths := collectionGroupLocalRelPaths(group); len(relPaths) > 0 {
			b.WriteString("**关联本地文件**\n\n")
			for _, p := range relPaths {
				b.WriteString("- `" + p + "`\n")
			}
			b.WriteString("\n")
		}
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

func collectionMarkdownInline(text string) string {
	return strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(strings.TrimSpace(text)))
}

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

func firstGroupField(group model.ItemGroup, get func(model.AssetItem) string) string {
	if v := strings.TrimSpace(get(group.Cover)); v != "" {
		return v
	}
	for _, m := range group.Members {
		if v := strings.TrimSpace(get(m)); v != "" {
			return v
		}
	}
	return ""
}

func collectionGroupSourceURL(g model.ItemGroup) string {
	return firstGroupField(g, func(i model.AssetItem) string { return i.SourceURL })
}

func collectionGroupAISummary(g model.ItemGroup) string {
	return firstGroupField(g, func(i model.AssetItem) string { return i.AISummary })
}

func collectionGroupTags(group model.ItemGroup) []string {
	var all []string
	for _, m := range group.Members {
		all = append(all, m.Tags...)
	}
	return normalizeCollectionTags(all)
}

func collectionGroupBody(group model.ItemGroup, post model.ExternalPostContent) string {
	body := firstNonEmpty(strings.TrimSpace(post.Text), firstGroupField(group, func(i model.AssetItem) string { return i.Note }))
	if body == collectionGroupSourceURL(group) {
		return ""
	}
	return body
}

func collectionGroupNote(group model.ItemGroup) string {
	if model.IsXPostGroup(group) {
		return strings.TrimSpace(model.ExtractGroupUserNote(group))
	}
	return firstGroupField(group, func(i model.AssetItem) string { return i.Note })
}

func collectionQuotedBlock(post model.ExternalPostContent) string {
	qt, qu := strings.TrimSpace(post.QuotedText), strings.TrimSpace(post.QuotedURL)
	if qt == "" && qu == "" {
		return ""
	}
	var b strings.Builder
	if qt != "" {
		for _, line := range strings.Split(qt, "\n") {
			b.WriteString("> " + strings.TrimRight(line, "\r") + "\n")
		}
	}
	if author := strings.TrimSpace(post.QuotedAuthor); author != "" {
		b.WriteString(">\n> —— " + collectionMarkdownInline(author) + "\n")
	}
	if qu != "" {
		b.WriteString(">\n> " + qu + "\n")
	}
	return b.String()
}

func collectionGroupLocalRelPaths(group model.ItemGroup) []string {
	out := make([]string, 0, len(group.Members))
	seen := make(map[string]bool, len(group.Members))
	for _, m := range group.Members {
		if p := strings.TrimSpace(m.RelativePath); p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

type collectionMetadataDocument struct {
	ExportedAt string                       `json:"exported_at"`
	LibraryUID string                       `json:"library_uid"`
	HubMode    bool                         `json:"hub_mode"`
	Mounts     []collectionMetadataMount    `json:"mounts"`
	Items      []collectionMetadataItem     `json:"items"`
	Relations  []collectionMetadataRelation `json:"relations"`
}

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

type collectionMetadataRelation struct {
	FromUID   string `json:"from_uid"`
	ToUID     string `json:"to_uid"`
	Kind      string `json:"kind"`
	CreatedAt string `json:"created_at"`
}

func (s *LibraryStore) exportItemRelations() ([]model.ItemRelation, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if exists, err := collectionTableExists(s.db, "item_relations"); err != nil {
		return nil, fmt.Errorf("检查血缘表失败: %w", err)
	} else if !exists {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT from_uid, to_uid, kind, created_at FROM item_relations ORDER BY created_at ASC, from_uid ASC, to_uid ASC`)
	if err != nil {
		return nil, fmt.Errorf("读取血缘记录失败: %w", err)
	}
	out := make([]model.ItemRelation, 0, len(rows.Values))
	for _, row := range rows.Values {
		if len(row) >= 4 {
			out = append(out, model.ItemRelation{
				FromUID: asString(row[0]), ToUID: asString(row[1]),
				Kind: model.RelationKind(asString(row[2])), CreatedAt: time.UnixMilli(asInt64(row[3])),
			})
		}
	}
	return out, nil
}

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

func collectionExportTime(t time.Time) string {
	if t.IsZero() || t.UnixMilli() <= 0 {
		return ""
	}
	return t.Format(time.RFC3339)
}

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
	if info, err := os.Stat(abs); err == nil && info.IsDir() {
		return 0, "", fmt.Errorf("导出目标是一个文件夹，请指定具体文件名: %s", abs)
	} else if err != nil && !os.IsNotExist(err) {
		return 0, "", fmt.Errorf("检查导出目标失败: %w", err)
	}
	dir := filepath.Dir(abs)
	if info, err := os.Stat(dir); err != nil {
		return 0, "", fmt.Errorf("导出目录不可用: %w", err)
	} else if !info.IsDir() {
		return 0, "", fmt.Errorf("导出目录不是文件夹: %s", dir)
	}
	tmp, err := os.CreateTemp(dir, ".assetry-export-*")
	if err != nil {
		return 0, "", fmt.Errorf("创建导出临时文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func(cause error) (int64, string, error) { _ = tmp.Close(); _ = os.Remove(tmpPath); return 0, "", cause }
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
