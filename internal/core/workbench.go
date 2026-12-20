package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"assetry/internal/core/identity"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

var editableTextExts = map[string]bool{
	".md": true, ".markdown": true, ".txt": true, ".json": true, ".jsonc": true, ".yaml": true, ".yml": true,
	".toml": true, ".go": true, ".js": true, ".mjs": true, ".cjs": true, ".ts": true, ".tsx": true, ".jsx": true,
	".py": true, ".html": true, ".htm": true, ".css": true, ".scss": true, ".less": true, ".sql": true,
	".sh": true, ".zsh": true, ".bash": true, ".xml": true, ".csv": true, ".tsv": true, ".log": true,
	".ini": true, ".conf": true, ".cfg": true, ".rb": true, ".java": true, ".c": true, ".h": true,
	".cpp": true, ".hpp": true, ".swift": true, ".rs": true, ".php": true, ".kt": true, ".lua": true,
	".tex": true, ".r": true, ".pl": true, ".vue": true, ".svelte": true,
}

func (s *LibraryStore) CanEditItemText(item model.AssetItem) bool {
	if s == nil || s.db == nil || s.IsLibraryReadOnly || item.RelativePath == "" || item.Space == model.ItemSpaceCollection ||
		item.FileHealth.Missing || item.SizeBytes > libfs.MaxEditableTextBytes || !(model.IsSearchableTextKind(item.Kind) || editableTextExts[model.NormalizeExt(item.Ext)]) {
		return false
	}
	if m, ok := s.MountForItem(item); ok {
		return m.State == model.MountStateOnline && m.Capability.CanWrite()
	}
	return !s.hubMode && s.CurrentLocation != nil
}

func (s *LibraryStore) workbenchMountWritable(mountUID string) (model.Mount, error) {
	if err := s.requireDBWritable("执行文件夹操作"); err != nil {
		return model.Mount{}, err
	}
	m, ok := s.MountByUID(mountUID)
	if !ok {
		return model.Mount{}, fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	if m.State != model.MountStateOnline || !m.Capability.CanWrite() {
		return model.Mount{}, fmt.Errorf("文件夹「%s」离线或只读保护，无法执行文件夹操作", m.DisplayName)
	}
	return m, nil
}

func (s *LibraryStore) checkWorkbenchItemWritable(item model.AssetItem) error {
	if err := s.requireDBWritable("编辑文件"); err != nil {
		return err
	}
	if item.RelativePath == "" || item.Space == model.ItemSpaceCollection {
		return fmt.Errorf("该条目不是挂载空间内的文件，无法编辑")
	}
	m, ok := s.MountForItem(item)
	if !ok || m.State != model.MountStateOnline || !m.Capability.CanWrite() {
		return fmt.Errorf("条目所属文件夹缺失、离线或只读保护，编辑操作已拦截")
	}
	return nil
}

func (s *LibraryStore) itemByMountRelPath(mountID int64, relPath string) (model.AssetItem, bool) {
	if mountID > 0 && relPath != "" {
		for i := range s.baseItems {
			if s.baseItems[i].MountID == mountID && s.baseItems[i].RelativePath == relPath {
				return cloneItem(s.baseItems[i]), true
			}
		}
	}
	return model.AssetItem{}, false
}

func sanitizeWorkbenchFileStem(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			continue
		}
		if strings.ContainsRune(`/\\:*?"<>|`, r) {
			r = '-'
		}
		b.WriteRune(r)
	}
	return model.TruncateRunes(strings.Trim(b.String(), " ._"), 120)
}

func markdownFileNameFor(title string) (string, string) {
	cleaned := firstNonEmpty(sanitizeWorkbenchFileStem(title), "未命名笔记")
	if strings.EqualFold(filepath.Ext(cleaned), ".md") {
		stem := firstNonEmpty(sanitizeWorkbenchFileStem(strings.TrimSuffix(cleaned, filepath.Ext(cleaned))), "未命名笔记")
		return stem + ".md", stem
	}
	return cleaned + ".md", cleaned
}

func editableBodyForKind(kind model.AssetKind, absPath string) (string, error) {
	if !model.IsSearchableTextKind(kind) {
		return "", nil
	}
	return ingest.ReadBodyForKind(kind, absPath)
}

type authoredFileSpec struct {
	mount                            model.Mount
	relDir, fileName, title, content string
	sourceUIDs                       []string
	exactName                        bool
}

func (s *LibraryStore) indexNewMountFile(mountID int64, relPath, absPath, explicitTitle, precomputedSha string, tier model.AssetTier, tierLocked, cleanupOnErr bool) (model.AssetItem, error) {
	if rt := s.ingestRuntime; rt != nil {
		rt.RegisterMountInflight(mountID, relPath)
		defer rt.RemoveMountInflight(mountID, relPath)
	}
	removeFile := func() error {
		if !cleanupOnErr {
			return nil
		}
		if err := os.Remove(absPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		libfs.SyncDirBestEffort(filepath.Dir(absPath))
		return nil
	}
	now := s.nowFn()
	info, err := os.Stat(absPath)
	if err != nil {
		_ = removeFile()
		return model.AssetItem{}, fmt.Errorf("读取新建文件状态失败: %w", err)
	}
	sha := precomputedSha
	if sha == "" {
		if sha, err = libfs.Sha256File(absPath); err != nil {
			_ = removeFile()
			return model.AssetItem{}, err
		}
	}
	fileBase := filepath.Base(absPath)
	ext := filepath.Ext(fileBase)
	kind, title := model.AssetKindFromFileExt(ext), firstNonEmpty(strings.TrimSpace(explicitTitle), strings.TrimSuffix(fileBase, ext), fileBase)
	body, err := editableBodyForKind(kind, absPath)
	if err != nil {
		_ = removeFile()
		return model.AssetItem{}, err
	}
	item := ingest.BuildFileItemForKind(absPath, ext, kind, title, info.Size(), now)
	item.UID, item.Storage, item.RelativePath, item.MountID, item.Space, item.AssetTier, item.TierLocked, item.Sha256, item.SizeBytes = identity.NewULID(now), "in_place", relPath, mountID, model.ItemSpaceMount, tier, tierLocked, sha, info.Size()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	saved, err := s.newDBStore().insertItem(ctx, ingest.ItemRecord{Item: item, Storage: "in_place", RelPath: relPath, Name: title, Ext: ext, Size: info.Size(), Mtime: info.ModTime().UnixMilli(), Sha256: sha, SourcePath: absPath, Body: body})
	if err != nil {
		if rmErr := removeFile(); rmErr != nil {
			return model.AssetItem{}, fmt.Errorf("%w（清理新建文件失败: %v，残留: %s）", err, rmErr, absPath)
		}
		return model.AssetItem{}, err
	}
	return saved, nil
}

func (s *LibraryStore) createAuthoredFile(spec authoredFileSpec) (model.AssetItem, error) {
	sources := make([]model.AssetItem, 0, len(spec.sourceUIDs))
	for _, uid := range spec.sourceUIDs {
		src, ok := s.ItemByUID(uid)
		if !ok {
			return model.AssetItem{}, fmt.Errorf("找不到来源资料（或已删除），无法记录血缘: %s", uid)
		}
		sources = append(sources, src)
	}
	finalRelPath, absPath, err := libfs.CreateNewFileInMount(spec.mount.RootPath, spec.relDir, spec.fileName, []byte(spec.content))
	if err != nil {
		return model.AssetItem{}, err
	}
	expectedRel := spec.fileName
	if strings.TrimSpace(spec.relDir) != "" {
		expectedRel = path.Join(path.Clean(spec.relDir), spec.fileName)
	}
	if spec.exactName && finalRelPath != expectedRel {
		_ = os.Remove(absPath)
		return model.AssetItem{}, fmt.Errorf("目标文件已存在（同名文件占用了该路径），请刷新后重试: %s", expectedRel)
	}
	inserted, err := s.indexNewMountFile(spec.mount.ID, finalRelPath, absPath, spec.title, "", spec.mount.DefaultTier.DefaultTierForAuthoredFile(), false, true)
	if err != nil {
		return model.AssetItem{}, err
	}
	for _, src := range sources {
		if err := s.AddItemRelation(inserted.UID, src.UID, model.RelationDerivedFrom); err != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			rbErr := s.rollbackAuthoredFile(ctx, s.newDBStore(), inserted, absPath)
			cancel()
			if rbErr != nil {
				return model.AssetItem{}, fmt.Errorf("写入血缘关联失败: %w（回滚失败: %v）", err, rbErr)
			}
			return model.AssetItem{}, fmt.Errorf("写入血缘关联失败: %w", err)
		}
	}
	if err := s.reloadItemsFromDB(); err != nil {
		return inserted, err
	}
	saved, ok := s.ItemByID(inserted.ID)
	if !ok {
		return inserted, fmt.Errorf("新建文件已落库但内存索引未刷新: %s", inserted.ID)
	}
	s.bumpItemRevision(saved.ID)
	s.invalidateSearchCache()
	return saved, nil
}

func (s *LibraryStore) rollbackAuthoredFile(ctx context.Context, ds *dbStore, inserted model.AssetItem, absPath string) error {
	var errs []string
	if id := itemDBID(inserted); id > 0 {
		if _, err := ds.db.Transaction(ctx, []sqlite.Statement{
			{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}},
			{SQL: `DELETE FROM item_tags WHERE item_id = ?`, Args: []any{id}},
			{SQL: `DELETE FROM ocr_text WHERE item_id = ?`, Args: []any{id}},
			{SQL: `DELETE FROM items WHERE id = ?`, Args: []any{id}},
		}); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if err := os.Remove(absPath); err != nil && !os.IsNotExist(err) {
		errs = append(errs, err.Error())
	} else {
		libfs.SyncDirBestEffort(filepath.Dir(absPath))
	}
	if err := s.reloadItemsFromDB(); err != nil {
		errs = append(errs, err.Error())
	}
	s.invalidateSearchCache()
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "；"))
	}
	return nil
}

func (s *LibraryStore) CreateMountMarkdown(mountUID, relDir, title, initialContent string, sourceUIDs []string) (model.AssetItem, error) {
	m, err := s.workbenchMountWritable(mountUID)
	if err != nil {
		return model.AssetItem{}, err
	}
	fileName, stem := markdownFileNameFor(title)
	if initialContent == "" {
		initialContent = fmt.Sprintf("# %s\n\n", stem)
	}
	return s.createAuthoredFile(authoredFileSpec{m, relDir, fileName, stem, initialContent, sourceUIDs, false})
}

func (s *LibraryStore) OpenOrCreateJournalToday(mountUID string, now time.Time) (model.AssetItem, bool, error) {
	m, ok := s.MountByUID(mountUID)
	if !ok || m.State == model.MountStateRemoved {
		return model.AssetItem{}, false, fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	if now.IsZero() {
		now = s.triageNow()
	}
	y, mo, d := now.Date()
	dirRel, title := fmt.Sprintf("%04d/%02d", y, int(mo)), fmt.Sprintf("%04d-%02d-%02d", y, int(mo), d)
	fileName, relPath := title+".md", path.Join(dirRel, title+".md")
	if existing, found := s.itemByMountRelPath(m.ID, relPath); found {
		return existing, false, nil
	}
	if _, statErr := os.Lstat(filepath.Join(m.RootPath, filepath.FromSlash(relPath))); statErr == nil {
		if _, err := s.ReconcileMount(mountUID); err != nil {
			return model.AssetItem{}, false, fmt.Errorf("索引已有日记文件失败: %w", err)
		}
		if existing, found := s.itemByMountRelPath(m.ID, relPath); found {
			return existing, false, nil
		}
		return model.AssetItem{}, false, fmt.Errorf("已有日记文件但未能入库（可能是空文件），请手动检查: %s", relPath)
	} else if !os.IsNotExist(statErr) {
		return model.AssetItem{}, false, fmt.Errorf("检查日记文件失败: %w", statErr)
	}
	writable, err := s.workbenchMountWritable(mountUID)
	if err != nil {
		return model.AssetItem{}, false, err
	}
	if err := libfs.EnsureSubdirsInMount(writable.RootPath, dirRel); err != nil {
		return model.AssetItem{}, false, err
	}
	created, err := s.createAuthoredFile(authoredFileSpec{writable, dirRel, fileName, title, fmt.Sprintf("# %s\n\n", title), nil, true})
	return created, err == nil, err
}

func (s *LibraryStore) CreateNoteFromSource(sourceItemID, targetMountUID, title, initialContent string) (model.AssetItem, error) {
	source, ok := s.ItemByID(sourceItemID)
	if !ok {
		return model.AssetItem{}, fmt.Errorf("找不到来源资料: %s", sourceItemID)
	}
	if _, ok := identity.ParseULID(source.UID); !ok {
		return model.AssetItem{}, fmt.Errorf("来源资料缺少有效标识，无法记录血缘关联")
	}
	targetUID := strings.TrimSpace(targetMountUID)
	if targetUID == "" {
		if source.Space == model.ItemSpaceCollection {
			return model.AssetItem{}, fmt.Errorf("收藏夹条目不属于挂载空间，请选择一个可写文件夹作为新笔记的目标位置")
		}
		m, hasMount := s.MountForItem(source)
		if !hasMount || m.State != model.MountStateOnline || !m.Capability.CanWrite() {
			return model.AssetItem{}, fmt.Errorf("来源资料所在文件夹不可写，请选择一个可写文件夹作为新笔记的目标位置")
		}
		targetUID = m.UID
	}
	sourceTitle := firstNonEmpty(strings.TrimSpace(source.Title), "未命名资料")
	noteTitle := firstNonEmpty(strings.TrimSpace(title), "笔记 - "+sourceTitle)
	if initialContent == "" {
		initialContent = fmt.Sprintf("# %s\n\n> 来源：%s\n\n", noteTitle, sourceTitle)
	}
	return s.CreateMountMarkdown(targetUID, "", noteTitle, initialContent, []string{source.UID})
}

func (s *LibraryStore) ReadEditableTextItem(itemID string) (libfs.TextFileSnapshot, error) {
	item, ok := s.ItemByID(itemID)
	if !ok {
		return libfs.TextFileSnapshot{}, fmt.Errorf("找不到条目: %s", itemID)
	}
	if item.RelativePath == "" || item.Space == model.ItemSpaceCollection {
		return libfs.TextFileSnapshot{}, fmt.Errorf("该条目不是挂载空间内的文件，无法编辑")
	}
	root, ok := s.MountRootForItem(item)
	if !ok {
		return libfs.TextFileSnapshot{}, fmt.Errorf("条目缺少有效的归属文件夹，无法读取文件")
	}
	return libfs.ReadEditableTextFile(root, item.RelativePath)
}

func (s *LibraryStore) SaveEditableTextItem(itemID, content string, expected libfs.TextFileSnapshot) (model.AssetItem, libfs.TextFileSnapshot, error) {
	item, ok := s.ItemByID(itemID)
	if !ok {
		return model.AssetItem{}, libfs.TextFileSnapshot{}, fmt.Errorf("找不到条目: %s", itemID)
	}
	if err := s.checkWorkbenchItemWritable(item); err != nil {
		return model.AssetItem{}, libfs.TextFileSnapshot{}, err
	}
	root, ok := s.MountRootForItem(item)
	if !ok {
		return model.AssetItem{}, libfs.TextFileSnapshot{}, fmt.Errorf("条目缺少有效的归属文件夹，无法保存文件")
	}
	snap, err := libfs.SaveEditableTextFileAtomic(root, item.RelativePath, content, expected)
	if err != nil {
		return model.AssetItem{}, libfs.TextFileSnapshot{}, err
	}
	if err := s.persistEditedTextItem(item, item.RelativePath, snap, item.AssetTier, item.TierLocked); err != nil {
		return model.AssetItem{}, snap, fmt.Errorf("文件已写入磁盘，但更新索引失败: %w", err)
	}
	updated, ok := s.ItemByID(item.ID)
	if !ok {
		return model.AssetItem{}, snap, fmt.Errorf("文件已保存，但条目索引未能刷新: %s", item.ID)
	}
	return updated, snap, nil
}

func (s *LibraryStore) SaveEditableTextItemAsCopy(itemID, content string) (model.AssetItem, libfs.TextFileSnapshot, error) {
	item, ok := s.ItemByID(itemID)
	if !ok {
		return model.AssetItem{}, libfs.TextFileSnapshot{}, fmt.Errorf("找不到条目: %s", itemID)
	}
	if err := s.checkWorkbenchItemWritable(item); err != nil {
		return model.AssetItem{}, libfs.TextFileSnapshot{}, err
	}
	root, hasRoot := s.MountRootForItem(item)
	m, hasMount := s.MountForItem(item)
	if !hasRoot || !hasMount {
		return model.AssetItem{}, libfs.TextFileSnapshot{}, fmt.Errorf("条目缺少有效的归属文件夹，无法另存副本")
	}
	newRel, absPath, snap, err := libfs.SaveTextFileCopyAtomic(root, item.RelativePath, content)
	if err != nil {
		return model.AssetItem{}, libfs.TextFileSnapshot{}, err
	}
	tier := item.AssetTier
	if tier == "" {
		tier = m.DefaultTier.DefaultTierForAuthoredFile()
	}
	saved, err := s.indexNewMountFile(item.MountID, newRel, absPath, "", snap.Sha256, tier, item.TierLocked, true)
	if err != nil {
		return model.AssetItem{}, snap, err
	}
	if err := s.reloadItemsFromDB(); err != nil {
		return saved, snap, err
	}
	loaded, ok := s.ItemByID(saved.ID)
	if !ok {
		return saved, snap, fmt.Errorf("副本已落库但索引未刷新: %s", saved.ID)
	}
	s.bumpItemRevision(loaded.ID)
	s.invalidateSearchCache()
	return loaded, snap, nil
}

func (s *LibraryStore) persistEditedTextItem(item model.AssetItem, relPath string, snap libfs.TextFileSnapshot, tier model.AssetTier, tierLocked bool) error {
	id := itemDBID(item)
	if id <= 0 {
		return fmt.Errorf("条目尚未落库: %s", item.ID)
	}
	root, ok := s.MountRootForItem(item)
	if !ok {
		return fmt.Errorf("条目缺少有效的归属文件夹")
	}
	body, err := editableBodyForKind(item.Kind, filepath.Join(root, filepath.FromSlash(relPath)))
	if err != nil {
		return err
	}
	if snap.Size > libfs.MaxEditableTextBytes {
		body = model.TruncateUTF8Bytes([]byte(body), 256*1024)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ds := s.newDBStore()
	ocr, err := ds.reconcileOCRState(ctx, id)
	if err != nil {
		return err
	}
	fts, err := ds.reconcileFTSStatements(ctx, reconcileRow{id: id, kind: item.Kind}, item.Title, body, ocr)
	if err != nil {
		return err
	}
	stmts := append([]sqlite.Statement{{
		SQL:  `UPDATE items SET size = ?, mtime = ?, sha256 = ?, body = ?, asset_tier = ?, tier_locked = ?, updated_at = ? WHERE id = ?`,
		Args: []any{snap.Size, snap.MtimeNs / int64(time.Millisecond), snap.Sha256, schema.NullableString(body), nullableTier(tier), boolToInt(tierLocked), s.nowFn().UnixMilli(), id},
	}}, fts...)
	if _, err := ds.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("更新条目与搜索索引失败: %w", err)
	}
	if err := s.reloadItemsFromDB(); err != nil {
		return err
	}
	if loaded, ok := s.ItemByID(item.ID); ok {
		s.bumpItemRevision(loaded.ID)
	}
	s.invalidateSearchCache()
	return nil
}

func (s *LibraryStore) RenameMountItem(itemID, newFileName string) (model.AssetItem, error) {
	item, ok := s.ItemByID(itemID)
	if !ok {
		return model.AssetItem{}, fmt.Errorf("找不到条目: %s", itemID)
	}
	if err := s.checkWorkbenchItemWritable(item); err != nil {
		return model.AssetItem{}, err
	}
	root, ok := s.MountRootForItem(item)
	if !ok {
		return model.AssetItem{}, fmt.Errorf("条目缺少有效的归属文件夹，无法重命名")
	}
	oldRelPath, oldBase := item.RelativePath, filepath.Base(filepath.FromSlash(item.RelativePath))
	newRelPath, newAbsPath, err := libfs.RenameFileInMount(root, oldRelPath, newFileName)
	if err != nil || newRelPath == oldRelPath {
		return item, err
	}
	if err := s.persistRenamedItem(item, newRelPath, newAbsPath); err != nil {
		if _, _, undoErr := libfs.RenameFileInMount(root, newRelPath, oldBase); undoErr != nil {
			return model.AssetItem{}, fmt.Errorf("%w（改回原名也失败: %v）", err, undoErr)
		}
		return model.AssetItem{}, fmt.Errorf("%w（已把磁盘文件改回原名 %s）", err, oldRelPath)
	}
	updated, ok := s.ItemByID(item.ID)
	if !ok {
		return model.AssetItem{}, fmt.Errorf("重命名已落库但索引未刷新: %s", item.ID)
	}
	return updated, nil
}

func (s *LibraryStore) persistRenamedItem(item model.AssetItem, newRelPath, newAbsPath string) error {
	id := itemDBID(item)
	if id <= 0 {
		return fmt.Errorf("条目尚未落库: %s", item.ID)
	}
	info, err := os.Stat(newAbsPath)
	if err != nil {
		return fmt.Errorf("读取重命名后的文件状态失败: %w", err)
	}
	_, inode, err := libfs.StatDirIdentity(newAbsPath)
	if err != nil {
		return fmt.Errorf("读取重命名后的文件 inode 失败: %w", err)
	}
	fileBase := filepath.Base(newAbsPath)
	ext := filepath.Ext(fileBase)
	title, kind := firstNonEmpty(strings.TrimSuffix(fileBase, ext), fileBase), model.AssetKindFromFileExt(ext)
	body, err := editableBodyForKind(kind, newAbsPath)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ds := s.newDBStore()
	ocr, err := ds.reconcileOCRState(ctx, id)
	if err != nil {
		return err
	}
	fts, err := ds.reconcileFTSStatements(ctx, reconcileRow{id: id, kind: kind}, title, body, ocr)
	if err != nil {
		return err
	}
	stmts := append([]sqlite.Statement{{
		SQL:  `UPDATE items SET rel_path = ?, name = ?, ext = ?, kind = ?, body = ?, size = ?, mtime = ?, inode = ?, missing = 0, updated_at = ? WHERE id = ?`,
		Args: []any{newRelPath, title, ext, string(kind), schema.NullableString(body), info.Size(), info.ModTime().UnixMilli(), inode, s.nowFn().UnixMilli(), id},
	}}, fts...)
	if _, err := ds.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("更新重命名条目失败: %w", err)
	}
	if err := s.reloadItemsFromDB(); err != nil {
		return err
	}
	s.bumpItemRevision(item.ID)
	s.invalidateSearchCache()
	return nil
}

func (s *LibraryStore) CreateMountSubdir(mountUID, parentRelDir, dirName string) (string, error) {
	m, err := s.workbenchMountWritable(mountUID)
	if err != nil {
		return "", err
	}
	return libfs.CreateSubdirInMount(m.RootPath, parentRelDir, dirName)
}

func nullableTier(tier model.AssetTier) any {
	if tier == model.AssetTierAsset || tier == model.AssetTierSource {
		return string(tier)
	}
	return nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
