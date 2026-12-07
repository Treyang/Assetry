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

// editableTextExts 是文件夹工作台允许直接编辑的文本类扩展名集合（与 model.IsSearchableTextKind 互补）。
var editableTextExts = map[string]bool{
	".md": true, ".markdown": true, ".txt": true, ".json": true, ".jsonc": true, ".yaml": true, ".yml": true,
	".toml": true, ".go": true, ".js": true, ".mjs": true, ".cjs": true, ".ts": true, ".tsx": true, ".jsx": true,
	".py": true, ".html": true, ".htm": true, ".css": true, ".scss": true, ".less": true, ".sql": true,
	".sh": true, ".zsh": true, ".bash": true, ".xml": true, ".csv": true, ".tsv": true, ".log": true,
	".ini": true, ".conf": true, ".cfg": true, ".rb": true, ".java": true, ".c": true, ".h": true,
	".cpp": true, ".hpp": true, ".swift": true, ".rs": true, ".php": true, ".kt": true, ".lua": true,
	".tex": true, ".r": true, ".pl": true, ".vue": true, ".svelte": true,
}

// isEditableTextAsset 判断扩展名/类型是否属于可直接编辑的 UTF-8 文本类文件。
func isEditableTextAsset(ext string, kind model.AssetKind) bool {
	if model.IsSearchableTextKind(kind) {
		return true
	}
	return editableTextExts[model.NormalizeExt(ext)]
}

// CanEditItemText 判断条目是否可以在文件夹工作台里直接编辑：
// 必须是挂载空间内的文本类文件（非收藏夹条目、非缺失、不超过 2 MB 编辑上限），
// 且所属文件夹在线并允许写入（read_only / managed_trash / 离线挂载一律拒绝）。
func (s *LibraryStore) CanEditItemText(item model.AssetItem) bool {
	if s == nil || s.db == nil || s.IsLibraryReadOnly {
		return false
	}
	if item.RelativePath == "" || item.Space == model.ItemSpaceCollection {
		return false
	}
	if item.FileHealth.Missing {
		return false
	}
	if item.SizeBytes > libfs.MaxEditableTextBytes {
		return false
	}
	if !isEditableTextAsset(item.Ext, item.Kind) {
		return false
	}
	if m, ok := s.MountForItem(item); ok {
		return m.State == model.MountStateOnline && m.Capability.CanWrite()
	}
	if s.hubMode {
		// Hub 模式下缺少有效归属挂载的条目（孤儿/陈旧记录）一律不许写，失败关闭。
		return false
	}
	return s.CurrentLocation != nil
}

// workbenchMountWritable 解析一个允许执行工作台写操作（新建/编辑/重命名/建目录）的挂载点：
// 数据库可用、整库未只读、挂载存在且在线、权限必须是 read_write（managed_trash 与 read_only 都拒绝写入）。
func (s *LibraryStore) workbenchMountWritable(mountUID string) (model.Mount, error) {
	if s == nil || s.db == nil {
		return model.Mount{}, fmt.Errorf("数据库尚未初始化，无法执行文件夹操作")
	}
	if s.IsLibraryReadOnly {
		return model.Mount{}, fmt.Errorf("当前处于只读保护模式，无法执行文件夹操作")
	}
	m, ok := s.MountByUID(mountUID)
	if !ok {
		return model.Mount{}, fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	if m.State != model.MountStateOnline {
		return model.Mount{}, fmt.Errorf("文件夹「%s」当前离线或已移除，无法执行文件夹操作", m.DisplayName)
	}
	if !m.Capability.CanWrite() {
		return model.Mount{}, fmt.Errorf("文件夹「%s」已设为只读保护，无法执行文件夹操作", m.DisplayName)
	}
	return m, nil
}

// checkWorkbenchItemWritable 校验单条目的工作台写权限：数据库可用、整库未只读、
// 条目有有效归属挂载且该挂载在线并允许写入。
func (s *LibraryStore) checkWorkbenchItemWritable(item model.AssetItem) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("数据库尚未初始化，无法编辑文件")
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前处于只读保护模式，无法编辑文件")
	}
	if item.RelativePath == "" || item.Space == model.ItemSpaceCollection {
		return fmt.Errorf("该条目不是挂载空间内的文件，无法编辑")
	}
	m, ok := s.MountForItem(item)
	if !ok {
		return fmt.Errorf("条目缺少有效的归属文件夹，编辑操作已拦截")
	}
	if m.State != model.MountStateOnline {
		return fmt.Errorf("文件夹「%s」当前离线或已移除，无法编辑文件", m.DisplayName)
	}
	if !m.Capability.CanWrite() {
		return fmt.Errorf("文件夹「%s」已设为只读保护，编辑操作已拦截", m.DisplayName)
	}
	return nil
}

// itemByMountRelPath 在内存条目里按 (mount_id, rel_path) 查找活跃条目
// （V4 该组合是唯一索引，最多命中一条）。
func (s *LibraryStore) itemByMountRelPath(mountID int64, relPath string) (model.AssetItem, bool) {
	if mountID <= 0 || relPath == "" {
		return model.AssetItem{}, false
	}
	for i := range s.baseItems {
		item := s.baseItems[i]
		if item.MountID == mountID && item.RelativePath == relPath {
			return cloneItem(item), true
		}
	}
	return model.AssetItem{}, false
}

// sanitizeWorkbenchFileStem 把用户标题清洗成单层安全文件名主干：
// 去掉控制字符、把路径分隔符替换成连字符、裁掉首尾空格与点号，并按码点截断防超长。
func sanitizeWorkbenchFileStem(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r < 0x20 || r == 0x7f:
			continue
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteRune('-')
		default:
			b.WriteRune(r)
		}
	}
	stem := strings.Trim(b.String(), " ._")
	stem = model.TruncateRunes(stem, 120)
	return stem
}

// markdownFileNameFor 由标题生成安全的 Markdown 文件名：空标题用「未命名笔记」，
// 未带 .md 后缀时自动补齐；同时返回清洗后的标题主干（用于默认正文的一级标题）。
func markdownFileNameFor(title string) (fileName string, stem string) {
	cleaned := sanitizeWorkbenchFileStem(title)
	if cleaned == "" {
		cleaned = "未命名笔记"
	}
	if strings.EqualFold(filepath.Ext(cleaned), ".md") {
		stem = sanitizeWorkbenchFileStem(strings.TrimSuffix(cleaned, filepath.Ext(cleaned)))
		if stem == "" {
			stem = "未命名笔记"
		}
		return stem + ".md", stem
	}
	return cleaned + ".md", cleaned
}

// editableBodyForText 返回文本类条目应落库的搜索正文（沿用 ingest 的 256 KB 截断与 HTML 去标签口径）。
func editableBodyForKind(kind model.AssetKind, absPath string) (string, error) {
	if !model.IsSearchableTextKind(kind) {
		return "", nil
	}
	return ingest.ReadBodyForKind(kind, absPath)
}

// authoredFileSpec 描述一次「应用内新建文件」的落盘 + 入库 + 血缘写入参数。
type authoredFileSpec struct {
	// mount 是目标挂载点（调用方已校验在线且可写）。
	mount model.Mount
	// relDir 是挂载内目标子目录（空串表示挂载根）。
	relDir string
	// fileName 是期望文件名（冲突时由 libfs.CreateNewFileInMount 自动加后缀）。
	fileName string
	// title 是条目展示标题。
	title string
	// content 是要写入的完整文件内容。
	content string
	// sourceUIDs 是要写入 derived_from 血缘的来源条目 uid 列表。
	sourceUIDs []string
	// exactName 为真时要求落盘文件名必须与 fileName 完全一致（日记场景，冲突即报错而不是另起名）。
	exactName bool
}

// createAuthoredFile 是「应用内新建 Markdown/日记/提炼笔记」的唯一落库路径：
// 先校验来源条目存在，再独占写盘，随后单事务写入 items + items_fts，
// 紧跟写入 item_relations（derived_from）血缘；任一步失败都会清理刚创建的文件与索引行。
func (s *LibraryStore) createAuthoredFile(spec authoredFileSpec) (model.AssetItem, error) {
	sources := make([]model.AssetItem, 0, len(spec.sourceUIDs))
	for _, uid := range spec.sourceUIDs {
		source, ok := s.ItemByUID(uid)
		if !ok {
			return model.AssetItem{}, fmt.Errorf("找不到来源资料（或已删除），无法记录血缘: %s", uid)
		}
		sources = append(sources, source)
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
		if rmErr := os.Remove(absPath); rmErr != nil && !os.IsNotExist(rmErr) {
			return model.AssetItem{}, fmt.Errorf("目标文件名已被占用，且清理刚创建的文件失败: %v（残留: %s）", rmErr, absPath)
		}
		return model.AssetItem{}, fmt.Errorf("目标文件已存在（同名文件占用了该路径），请刷新后重试: %s", expectedRel)
	}

	// 在途落位登记：后台扫描即使先看到这个文件，也按在途跳过，绝不重复插入
	if rt := s.ingestRuntime; rt != nil {
		rt.RegisterMountInflight(spec.mount.ID, finalRelPath)
		defer rt.RemoveMountInflight(spec.mount.ID, finalRelPath)
	}

	now := s.nowFn()
	info, err := os.Stat(absPath)
	if err != nil {
		_ = os.Remove(absPath)
		return model.AssetItem{}, fmt.Errorf("读取新建文件状态失败: %w", err)
	}
	sha, err := libfs.Sha256File(absPath)
	if err != nil {
		_ = os.Remove(absPath)
		return model.AssetItem{}, err
	}
	fileBase := filepath.Base(absPath)
	ext := filepath.Ext(fileBase)
	kind := model.AssetKindFromFileExt(ext)
	title := spec.title
	if strings.TrimSpace(title) == "" {
		title = strings.TrimSuffix(fileBase, ext)
	}
	body, err := editableBodyForKind(kind, absPath)
	if err != nil {
		_ = os.Remove(absPath)
		return model.AssetItem{}, err
	}
	item := ingest.BuildFileItemForKind(absPath, ext, kind, title, info.Size(), now)
	item.UID = identity.NewULID(now)
	item.Storage = "in_place"
	item.RelativePath = finalRelPath
	item.MountID = spec.mount.ID
	item.Space = model.ItemSpaceMount
	item.AssetTier = spec.mount.DefaultTier.DefaultTierForAuthoredFile()
	item.TierLocked = false
	item.Sha256 = sha
	item.SizeBytes = info.Size()

	rec := ingest.ItemRecord{
		Item:       item,
		Storage:    "in_place",
		RelPath:    finalRelPath,
		Name:       title,
		Ext:        ext,
		Size:       info.Size(),
		Mtime:      info.ModTime().UnixMilli(),
		Sha256:     sha,
		SourcePath: absPath,
		Body:       body,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ds := s.newDBStore()
	inserted, err := ds.insertItem(ctx, rec)
	if err != nil {
		if rmErr := os.Remove(absPath); rmErr != nil && !os.IsNotExist(rmErr) {
			return model.AssetItem{}, fmt.Errorf("%w（清理新建文件失败: %v，残留: %s）", err, rmErr, absPath)
		}
		libfs.SyncDirBestEffort(filepath.Dir(absPath))
		return model.AssetItem{}, err
	}

	if err := s.writeAuthoredRelations(inserted, sources); err != nil {
		cleanupErr := s.rollbackAuthoredFile(ctx, ds, inserted, absPath)
		if cleanupErr != nil {
			return model.AssetItem{}, fmt.Errorf("%w（回滚新建文件也失败: %v）", err, cleanupErr)
		}
		return model.AssetItem{}, err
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

// writeAuthoredRelations 写入 derived_from 血缘（新条目 → 每个来源资料）。
func (s *LibraryStore) writeAuthoredRelations(inserted model.AssetItem, sources []model.AssetItem) error {
	for _, source := range sources {
		if err := s.AddItemRelation(inserted.UID, source.UID, model.RelationDerivedFrom); err != nil {
			return fmt.Errorf("写入血缘关联失败: %w", err)
		}
	}
	return nil
}

// rollbackAuthoredFile 回滚一次失败的新建：删除索引行与刚创建的文件（尽力而为，失败明确报错）。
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

// CreateMountMarkdown 在指定可写文件夹（及其子目录）内新建 Markdown 笔记并立即入库：
// 文件名自动清洗并补齐 .md 后缀、冲突时自动加后缀绝不覆盖；
// 条目 Storage=in_place、Space=mount、归属阶段取该文件夹的「应用内新建」默认值
// （混合工作区新建笔记默认 asset）；传入 sourceUIDs 时以 derived_from 写入双向血缘。
func (s *LibraryStore) CreateMountMarkdown(mountUID, relDir, title, initialContent string, sourceUIDs []string) (model.AssetItem, error) {
	m, err := s.workbenchMountWritable(mountUID)
	if err != nil {
		return model.AssetItem{}, err
	}
	fileName, stem := markdownFileNameFor(title)
	content := initialContent
	if content == "" {
		content = fmt.Sprintf("# %s\n\n", stem)
	}
	return s.createAuthoredFile(authoredFileSpec{
		mount:      m,
		relDir:     relDir,
		fileName:   fileName,
		title:      stem,
		content:    content,
		sourceUIDs: sourceUIDs,
	})
}

// OpenOrCreateJournalToday 打开（必要时创建）日记模板当天的 `YYYY/MM/YYYY-MM-DD.md`：
//   - 库中已有该路径的活跃条目：直接返回 (existing, false, nil)，绝不改动文件；
//   - 磁盘已有该文件但尚未入库：先对账索引再返回，绝不覆盖用户已有日记；
//   - 都没有：要求文件夹在线可写，逐段创建 YYYY/MM 后独占新建并入库，返回 (item, true, nil)。
func (s *LibraryStore) OpenOrCreateJournalToday(mountUID string, now time.Time) (model.AssetItem, bool, error) {
	m, ok := s.MountByUID(mountUID)
	if !ok || m.State == model.MountStateRemoved {
		return model.AssetItem{}, false, fmt.Errorf("找不到挂载文件夹: %s", mountUID)
	}
	if now.IsZero() {
		if s.nowFn != nil {
			now = s.nowFn()
		} else {
			now = time.Now()
		}
	}
	year, month, day := now.Date()
	dirRel := fmt.Sprintf("%04d/%02d", year, int(month))
	title := fmt.Sprintf("%04d-%02d-%02d", year, int(month), day)
	fileName := title + ".md"
	relPath := path.Join(dirRel, fileName)

	if existing, found := s.itemByMountRelPath(m.ID, relPath); found {
		return existing, false, nil
	}
	absPath := filepath.Join(m.RootPath, filepath.FromSlash(relPath))
	if _, statErr := os.Lstat(absPath); statErr == nil {
		// 磁盘文件已存在但还没入库：先对账，绝不覆盖用户已有的日记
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
	created, err := s.createAuthoredFile(authoredFileSpec{
		mount:     writable,
		relDir:    dirRel,
		fileName:  fileName,
		title:     title,
		content:   fmt.Sprintf("# %s\n\n", title),
		exactName: true,
	})
	if err != nil {
		return model.AssetItem{}, false, err
	}
	return created, true, nil
}

// CreateNoteFromSource 基于某条资料新建笔记：
// 默认就地新建在来源条目所在挂载根目录（来源不在挂载空间或该文件夹不可写时必须显式指定目标）；
// 标题与正文留空时按来源生成，并自动写入 derived_from 双向血缘。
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
	sourceTitle := strings.TrimSpace(source.Title)
	if sourceTitle == "" {
		sourceTitle = "未命名资料"
	}
	noteTitle := strings.TrimSpace(title)
	if noteTitle == "" {
		noteTitle = "笔记 - " + sourceTitle
	}
	content := initialContent
	if content == "" {
		content = fmt.Sprintf("# %s\n\n> 来源：%s\n\n", noteTitle, sourceTitle)
	}
	return s.CreateMountMarkdown(targetUID, "", noteTitle, content, []string{source.UID})
}

// ReadEditableTextItem 读取条目的编辑基线（只读文件夹也允许读取用于只读查看）。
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

// SaveEditableTextItem 原子保存条目正文：写盘前复验打开时的 (大小, mtime, sha256) 三元组基线，
// 文件已被外部程序修改时返回 libfs.ErrExternalConflict 且原文件绝不被覆盖；
// 写盘成功后单事务更新 items 的 size/mtime/sha256/body/updated_at 与 items_fts，并同步内存索引。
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

// SaveEditableTextItemAsCopy 冲突时把当前编辑器内容另存为原文件同目录的独占副本：
// 新文件独占创建（绝不覆盖已有文件），并立即入库（继承原条目的资产/原始资料阶段）。
func (s *LibraryStore) SaveEditableTextItemAsCopy(itemID, content string) (model.AssetItem, libfs.TextFileSnapshot, error) {
	item, ok := s.ItemByID(itemID)
	if !ok {
		return model.AssetItem{}, libfs.TextFileSnapshot{}, fmt.Errorf("找不到条目: %s", itemID)
	}
	if err := s.checkWorkbenchItemWritable(item); err != nil {
		return model.AssetItem{}, libfs.TextFileSnapshot{}, err
	}
	root, ok := s.MountRootForItem(item)
	if !ok {
		return model.AssetItem{}, libfs.TextFileSnapshot{}, fmt.Errorf("条目缺少有效的归属文件夹，无法另存副本")
	}
	m, ok := s.MountForItem(item)
	if !ok {
		return model.AssetItem{}, libfs.TextFileSnapshot{}, fmt.Errorf("条目缺少有效的归属文件夹，无法另存副本")
	}
	newRel, absPath, snap, err := libfs.SaveTextFileCopyAtomic(root, item.RelativePath, content)
	if err != nil {
		return model.AssetItem{}, libfs.TextFileSnapshot{}, err
	}

	now := s.nowFn()
	info, err := os.Stat(absPath)
	if err != nil {
		return model.AssetItem{}, snap, fmt.Errorf("读取副本文件状态失败: %w", err)
	}
	fileBase := filepath.Base(absPath)
	ext := filepath.Ext(fileBase)
	kind := model.AssetKindFromFileExt(ext)
	title := strings.TrimSuffix(fileBase, ext)
	if title == "" {
		title = fileBase
	}
	body, err := editableBodyForKind(kind, absPath)
	if err != nil {
		return model.AssetItem{}, snap, err
	}
	tier := item.AssetTier
	if tier == "" {
		tier = m.DefaultTier.DefaultTierForAuthoredFile()
	}
	newItem := ingest.BuildFileItemForKind(absPath, ext, kind, title, info.Size(), now)
	newItem.UID = identity.NewULID(now)
	newItem.Storage = "in_place"
	newItem.RelativePath = newRel
	newItem.MountID = item.MountID
	newItem.Space = model.ItemSpaceMount
	newItem.AssetTier = tier
	newItem.TierLocked = item.TierLocked
	newItem.Sha256 = snap.Sha256
	newItem.SizeBytes = info.Size()

	if rt := s.ingestRuntime; rt != nil {
		rt.RegisterMountInflight(item.MountID, newRel)
		defer rt.RemoveMountInflight(item.MountID, newRel)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	saved, err := s.newDBStore().insertItem(ctx, ingest.ItemRecord{
		Item:       newItem,
		Storage:    "in_place",
		RelPath:    newRel,
		Name:       title,
		Ext:        ext,
		Size:       info.Size(),
		Mtime:      info.ModTime().UnixMilli(),
		Sha256:     snap.Sha256,
		SourcePath: absPath,
		Body:       body,
	})
	if err != nil {
		if rmErr := os.Remove(absPath); rmErr != nil && !os.IsNotExist(rmErr) {
			return model.AssetItem{}, snap, fmt.Errorf("%w（清理刚创建的副本失败: %v，残留: %s）", err, rmErr, absPath)
		}
		libfs.SyncDirBestEffort(filepath.Dir(absPath))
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

// persistEditedTextItem 把一次成功写盘的内容同步进 SQLite（items 四列 + items_fts）与内存索引。
// relPath 允许与条目原相对路径不同（重命名场景），body 按 kind 重新从磁盘抽取。
func (s *LibraryStore) persistEditedTextItem(item model.AssetItem, relPath string, snap libfs.TextFileSnapshot, tier model.AssetTier, tierLocked bool) error {
	id := itemDBID(item)
	if id <= 0 {
		return fmt.Errorf("条目尚未落库: %s", item.ID)
	}
	root, ok := s.MountRootForItem(item)
	if !ok {
		return fmt.Errorf("条目缺少有效的归属文件夹")
	}
	absPath := filepath.Join(root, filepath.FromSlash(relPath))
	body, err := editableBodyForKind(item.Kind, absPath)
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
	nowMs := s.nowFn().UnixMilli()
	stmts := append([]sqlite.Statement{
		{SQL: `UPDATE items SET size = ?, mtime = ?, sha256 = ?, body = ?, asset_tier = ?, tier_locked = ?, updated_at = ? WHERE id = ?`,
			Args: []any{snap.Size, snap.MtimeNs / int64(time.Millisecond), snap.Sha256, schema.NullableString(body), nullableTier(tier), boolToInt(tierLocked), nowMs, id}},
	}, fts...)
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

// RenameMountItem 在挂载内原地重命名条目文件（硬链接独占防覆盖），随后更新 items 的
// rel_path/name/ext/kind/size/mtime/inode 与 items_fts；uid、标签、备注与血缘关联全部保持不变。
// 数据库更新失败时尽力把磁盘文件改回原名。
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
	oldRelPath := item.RelativePath
	oldBase := filepath.Base(filepath.FromSlash(oldRelPath))
	newRelPath, newAbsPath, err := libfs.RenameFileInMount(root, oldRelPath, newFileName)
	if err != nil {
		return model.AssetItem{}, err
	}
	if newRelPath == oldRelPath {
		return item, nil
	}
	if err := s.persistRenamedItem(item, newRelPath, newAbsPath); err != nil {
		// 数据库没更新成功：尽力把磁盘文件改回原名，避免磁盘与索引长期不一致
		if _, _, undoErr := libfs.RenameFileInMount(root, newRelPath, oldBase); undoErr != nil {
			return model.AssetItem{}, fmt.Errorf("%w（磁盘文件已改名为 %s，改回原名也失败: %v）", err, newRelPath, undoErr)
		}
		return model.AssetItem{}, fmt.Errorf("%w（已把磁盘文件改回原名 %s）", err, oldRelPath)
	}
	updated, ok := s.ItemByID(item.ID)
	if !ok {
		return model.AssetItem{}, fmt.Errorf("重命名已落库但索引未刷新: %s", item.ID)
	}
	return updated, nil
}

// persistRenamedItem 把重命名结果写进 SQLite：rel_path/name/ext/kind/size/mtime/inode + FTS 重建。
// 只改文件定位与展示名，uid/标签/备注/血缘一行不动。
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
	title := strings.TrimSuffix(fileBase, ext)
	if title == "" {
		title = fileBase
	}
	kind := model.AssetKindFromFileExt(ext)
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
	nowMs := s.nowFn().UnixMilli()
	stmts := append([]sqlite.Statement{
		{SQL: `UPDATE items SET rel_path = ?, name = ?, ext = ?, kind = ?, body = ?, size = ?, mtime = ?, inode = ?, missing = 0, updated_at = ? WHERE id = ?`,
			Args: []any{newRelPath, title, ext, string(kind), schema.NullableString(body), info.Size(), info.ModTime().UnixMilli(), inode, nowMs, id}},
	}, fts...)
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

// CreateMountSubdir 在可写文件夹（及其子目录）内新建一层子目录，返回新目录的 POSIX 相对路径。
func (s *LibraryStore) CreateMountSubdir(mountUID, parentRelDir, dirName string) (string, error) {
	m, err := s.workbenchMountWritable(mountUID)
	if err != nil {
		return "", err
	}
	return libfs.CreateSubdirInMount(m.RootPath, parentRelDir, dirName)
}

// nullableTier 把资产阶段转成 SQLite 参数（空阶段存 NULL）。
func nullableTier(tier model.AssetTier) any {
	if tier == model.AssetTierAsset || tier == model.AssetTierSource {
		return string(tier)
	}
	return nil
}

// boolToInt 把布尔值转成 SQLite 的 0/1。
func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
