package core

import (
	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"context"
	"fmt"
	"mime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/sqlite"
)

func (s *LibraryStore) ensureTreeWritable() (libfs.LibraryLocation, error) {
	if s == nil || s.db == nil {
		return libfs.LibraryLocation{}, fmt.Errorf("资产库未就绪")
	}
	if s.IsLibraryReadOnly {
		return libfs.LibraryLocation{}, fmt.Errorf("当前库为只读模式，无法修改资产树")
	}
	if s.CurrentLocation == nil || strings.TrimSpace(s.CurrentLocation.RootPath) == "" {
		return libfs.LibraryLocation{}, fmt.Errorf("主库路径未就绪，无法访问快照存储")
	}
	return *s.CurrentLocation, nil
}

func (s *LibraryStore) resolveTreeItem(idOrUID string) (model.AssetItem, bool) {
	raw := strings.TrimSpace(idOrUID)
	if raw == "" {
		return model.AssetItem{}, false
	}
	if it, ok := s.ItemByUID(raw); ok {
		return it, true
	}
	return s.ItemByID(raw)
}

func (s *LibraryStore) hasAssetTreeTables(ctx context.Context) bool {
	if s == nil || s.db == nil {
		return false
	}
	rows, err := s.db.Query(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('tree_branches', 'tree_placements', 'asset_versions')`)
	if err != nil || len(rows.Values) == 0 || len(rows.Values[0]) == 0 {
		return false
	}
	n, _ := rows.Values[0][0].(int64)
	return n == 3
}

// GetAssetTree 读取资产树完整状态（严格隔离收藏帖及其绑定媒体，不展示空分支或未精选内容）。
func (s *LibraryStore) GetAssetTree() (model.AssetTreeState, error) {
	out := model.AssetTreeState{Branches: []model.TreeBranch{}, Nodes: []model.AssetTreeNode{}}
	if s == nil || s.db == nil {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if !s.hasAssetTreeTables(ctx) {
		return out, nil
	}
	bRows, err := s.db.Query(ctx, `SELECT id, parent_id, name, sort_order, created_at, updated_at FROM tree_branches ORDER BY sort_order ASC, created_at ASC, id ASC`)
	if err != nil {
		return out, fmt.Errorf("读取资产树分支失败: %w", err)
	}
	branchNodes := make([]model.AssetTreeNode, 0, len(bRows.Values))
	for _, row := range bRows.Values {
		b := model.TreeBranch{
			ID:        rowStr(row, 0),
			ParentID:  rowStr(row, 1),
			Name:      rowStr(row, 2),
			SortOrder: int(rowInt(row, 3)),
			CreatedAt: time.UnixMilli(rowInt(row, 4)),
			UpdatedAt: time.UnixMilli(rowInt(row, 5)),
		}
		out.Branches = append(out.Branches, b)
		branchNodes = append(branchNodes, model.AssetTreeNode{
			ID:        b.ID,
			ParentID:  b.ParentID,
			NodeKind:  "branch",
			Name:      b.Name,
			SortOrder: b.SortOrder,
		})
	}
	pRows, err := s.db.Query(ctx, `SELECT item_uid, branch_id, sort_order, usage_hint, COALESCE(pinned_version, 0), retired, updated_at FROM tree_placements WHERE retired = 0 ORDER BY sort_order ASC, updated_at ASC, item_uid ASC`)
	if err != nil {
		return out, fmt.Errorf("读取资产树挂靠关系失败: %w", err)
	}
	placements := make([]model.TreePlacement, 0, len(pRows.Values))
	for _, row := range pRows.Values {
		placements = append(placements, model.TreePlacement{
			ItemUID:       rowStr(row, 0),
			BranchID:      rowStr(row, 1),
			SortOrder:     int(rowInt(row, 2)),
			UsageHint:     rowStr(row, 3),
			PinnedVersion: int(rowInt(row, 4)),
			Retired:       rowInt(row, 5) != 0,
			UpdatedAt:     time.UnixMilli(rowInt(row, 6)),
		})
	}
	versionsByUID := map[string][]model.AssetVersion{}
	if len(placements) > 0 {
		vRows, err := s.db.Query(ctx, `SELECT item_uid, version_num, snapshot_sha, content_kind, byte_size, note, mime_type, ext, created_at FROM asset_versions ORDER BY item_uid ASC, version_num ASC`)
		if err != nil {
			return out, fmt.Errorf("读取资产版本切片失败: %w", err)
		}
		for _, row := range vRows.Values {
			v := model.AssetVersion{
				ItemUID:     rowStr(row, 0),
				VersionNum:  int(rowInt(row, 1)),
				SnapshotSHA: rowStr(row, 2),
				ContentKind: rowStr(row, 3),
				ByteSize:    rowInt(row, 4),
				Note:        rowStr(row, 5),
				MimeType:    rowStr(row, 6),
				Ext:         rowStr(row, 7),
				CreatedAt:   time.UnixMilli(rowInt(row, 8)),
			}
			versionsByUID[v.ItemUID] = append(versionsByUID[v.ItemUID], v)
		}
	}
	assetNodes := make([]model.AssetTreeNode, 0, len(placements))
	for _, p := range placements {
		item, ok := s.ItemByUID(p.ItemUID)
		if !ok || s.IsCollectionBoundItem(item) || item.AssetTier != model.AssetTierAsset {
			continue
		}
		versions := versionsByUID[p.ItemUID]
		if len(versions) == 0 {
			continue
		}
		latest := versions[len(versions)-1].VersionNum
		pinned := p.PinnedVersion
		if pinned < 0 || pinned > latest {
			pinned = 0
		}
		sourceLabel := ""
		if m, hasM := s.MountForItem(item); hasM {
			sourceLabel = m.DisplayName
		}
		assetNodes = append(assetNodes, model.AssetTreeNode{
			ID:            item.UID,
			ParentID:      p.BranchID,
			NodeKind:      "asset",
			Name:          item.Title,
			AssetKind:     treeAssetKindForItem(item),
			ItemID:        item.ID,
			ItemUID:       item.UID,
			SortOrder:     p.SortOrder,
			UsageHint:     p.UsageHint,
			PinnedVersion: pinned,
			LatestVersion: latest,
			Offline:       item.FileHealth.Missing,
			SourceLabel:   sourceLabel,
			Versions:      versions,
		})
	}
	out.Nodes = append(out.Nodes, branchNodes...)
	out.Nodes = append(out.Nodes, assetNodes...)
	return out, nil
}

func treeAssetKindForItem(item model.AssetItem) string {
	switch item.Kind {
	case model.AssetKindImage:
		return "image"
	case model.AssetKindCode:
		return "code"
	default:
		return "note"
	}
}

// CreateTreeBranch 在指定父分支下新建逻辑分支（parentID="" 为主干）。
func (s *LibraryStore) CreateTreeBranch(parentID, name string) (model.TreeBranch, error) {
	if _, err := s.ensureTreeWritable(); err != nil {
		return model.TreeBranch{}, err
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		return model.TreeBranch{}, fmt.Errorf("分支名称不能为空")
	}
	cleanParent := strings.TrimSpace(parentID)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if cleanParent != "" {
		rows, err := s.db.Query(ctx, `SELECT id FROM tree_branches WHERE id = ? LIMIT 1`, cleanParent)
		if err != nil || len(rows.Values) == 0 {
			return model.TreeBranch{}, fmt.Errorf("找不到上级分支")
		}
	}
	now := s.nowFn()
	nowMs := now.UnixMilli()
	id := "br-" + identity.NewULID(now)
	var nextOrder int
	if rows, err := s.db.Query(ctx, `SELECT COALESCE(MAX(sort_order), -1) + 1 FROM tree_branches WHERE parent_id = ?`, cleanParent); err == nil && len(rows.Values) > 0 {
		nextOrder = int(rowInt(rows.Values[0], 0))
	}
	if _, err := s.db.Execute(ctx, `INSERT INTO tree_branches(id, parent_id, name, sort_order, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`, id, cleanParent, cleanName, nextOrder, nowMs, nowMs); err != nil {
		return model.TreeBranch{}, fmt.Errorf("创建分支失败: %w", err)
	}
	s.bumpItemRevision("")
	s.invalidateSearchCache()
	return model.TreeBranch{ID: id, ParentID: cleanParent, Name: cleanName, SortOrder: nextOrder, CreatedAt: now, UpdatedAt: now}, nil
}

// RenameTreeBranch 重命名逻辑分支。
func (s *LibraryStore) RenameTreeBranch(id, name string) error {
	if _, err := s.ensureTreeWritable(); err != nil {
		return err
	}
	cleanID, cleanName := strings.TrimSpace(id), strings.TrimSpace(name)
	if cleanID == "" || cleanName == "" {
		return fmt.Errorf("分支标识或名称不能为空")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := s.db.Execute(ctx, `UPDATE tree_branches SET name = ?, updated_at = ? WHERE id = ?`, cleanName, s.nowFn().UnixMilli(), cleanID)
	if err != nil {
		return fmt.Errorf("重命名分支失败: %w", err)
	}
	if res.Changes == 0 {
		return fmt.Errorf("找不到目标分支")
	}
	s.bumpItemRevision("")
	s.invalidateSearchCache()
	return nil
}

// DeleteTreeBranch 删除分支并将直属子节点上移至上级分支，绝不丢失资产与版本历史。
func (s *LibraryStore) DeleteTreeBranch(id string) error {
	if _, err := s.ensureTreeWritable(); err != nil {
		return err
	}
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return fmt.Errorf("分支标识不能为空")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT parent_id FROM tree_branches WHERE id = ? LIMIT 1`, cleanID)
	if err != nil || len(rows.Values) == 0 {
		return fmt.Errorf("找不到目标分支")
	}
	parentID := rowStr(rows.Values[0], 0)
	nowMs := s.nowFn().UnixMilli()
	stmts := []sqlite.Statement{
		{SQL: `UPDATE tree_branches SET parent_id = ?, updated_at = ? WHERE parent_id = ?`, Args: []any{parentID, nowMs, cleanID}},
		{SQL: `UPDATE tree_placements SET branch_id = ?, updated_at = ? WHERE branch_id = ?`, Args: []any{parentID, nowMs, cleanID}},
		{SQL: `DELETE FROM tree_branches WHERE id = ?`, Args: []any{cleanID}},
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("删除分支失败: %w", err)
	}
	s.bumpItemRevision("")
	s.invalidateSearchCache()
	return nil
}

// MoveTreeNode 仅调整分支/资产在树上的逻辑归属与顺序，绝不移动、改名或复制原文件。
func (s *LibraryStore) MoveTreeNode(id, targetParentID, beforeID string) error {
	if _, err := s.ensureTreeWritable(); err != nil {
		return err
	}
	cleanID, cleanParent, cleanBefore := strings.TrimSpace(id), strings.TrimSpace(targetParentID), strings.TrimSpace(beforeID)
	if cleanID == "" {
		return fmt.Errorf("节点标识不能为空")
	}
	if cleanID == cleanBefore {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	bRows, err := s.db.Query(ctx, `SELECT id, parent_id, sort_order FROM tree_branches ORDER BY sort_order ASC, id ASC`)
	if err != nil {
		return fmt.Errorf("读取分支结构失败: %w", err)
	}
	branchParent := map[string]string{}
	for _, r := range bRows.Values {
		branchParent[rowStr(r, 0)] = rowStr(r, 1)
	}
	if cleanParent != "" {
		if _, ok := branchParent[cleanParent]; !ok {
			return fmt.Errorf("目标分支不存在")
		}
	}
	_, isBranch := branchParent[cleanID]
	if isBranch {
		for p := cleanParent; p != ""; p = branchParent[p] {
			if p == cleanID {
				return fmt.Errorf("不能将分支移动到自身或其子分支下")
			}
		}
	}
	pRows, err := s.db.Query(ctx, `SELECT item_uid, branch_id, sort_order FROM tree_placements WHERE retired = 0 ORDER BY sort_order ASC, item_uid ASC`)
	if err != nil {
		return fmt.Errorf("读取节点顺序失败: %w", err)
	}
	placementBranch := map[string]string{}
	for _, r := range pRows.Values {
		placementBranch[rowStr(r, 0)] = rowStr(r, 1)
	}
	if !isBranch {
		if _, ok := placementBranch[cleanID]; !ok {
			return fmt.Errorf("找不到目标资产节点")
		}
	}
	type sibling struct {
		id       string
		isBranch bool
	}
	var siblings []sibling
	for _, r := range bRows.Values {
		bid, bp := rowStr(r, 0), rowStr(r, 1)
		if bp == cleanParent && bid != cleanID {
			siblings = append(siblings, sibling{id: bid, isBranch: true})
		}
	}
	for _, r := range pRows.Values {
		uid, bp := rowStr(r, 0), rowStr(r, 1)
		if bp == cleanParent && uid != cleanID {
			siblings = append(siblings, sibling{id: uid, isBranch: false})
		}
	}
	insertAt := len(siblings)
	if cleanBefore != "" {
		for i, sib := range siblings {
			if sib.id == cleanBefore {
				insertAt = i
				break
			}
		}
	}
	moving := sibling{id: cleanID, isBranch: isBranch}
	reordered := make([]sibling, 0, len(siblings)+1)
	reordered = append(reordered, siblings[:insertAt]...)
	reordered = append(reordered, moving)
	reordered = append(reordered, siblings[insertAt:]...)
	nowMs := s.nowFn().UnixMilli()
	stmts := make([]sqlite.Statement, 0, len(reordered))
	for i, sib := range reordered {
		if sib.isBranch {
			stmts = append(stmts, sqlite.Statement{SQL: `UPDATE tree_branches SET parent_id = ?, sort_order = ?, updated_at = ? WHERE id = ?`, Args: []any{cleanParent, i, nowMs, sib.id}})
		} else {
			stmts = append(stmts, sqlite.Statement{SQL: `UPDATE tree_placements SET branch_id = ?, sort_order = ?, updated_at = ? WHERE item_uid = ?`, Args: []any{cleanParent, i, nowMs, sib.id}})
		}
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("更新资产树位置失败: %w", err)
	}
	s.bumpItemRevision("")
	s.invalidateSearchCache()
	return nil
}

// CurateAsset 将普通资料/作品明确精选为个人资产并挂载到资产树。
// 若已有历史切片则直接恢复挂靠；否则创建 V1 不可变快照（写快照失败不上树）。
func (s *LibraryStore) CurateAsset(itemIDOrUID, branchID, usageHint, note string) (model.AssetVersion, error) {
	loc, err := s.ensureTreeWritable()
	if err != nil {
		return model.AssetVersion{}, err
	}
	item, ok := s.resolveTreeItem(itemIDOrUID)
	if !ok {
		return model.AssetVersion{}, fmt.Errorf("找不到要精选的条目")
	}
	if s.IsCollectionBoundItem(item) {
		return model.AssetVersion{}, fmt.Errorf("收藏帖请先「转存为资产」生成独立副本，再精选上树")
	}
	cleanBranch := strings.TrimSpace(branchID)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if cleanBranch != "" {
		rows, err := s.db.Query(ctx, `SELECT id FROM tree_branches WHERE id = ? LIMIT 1`, cleanBranch)
		if err != nil || len(rows.Values) == 0 {
			return model.AssetVersion{}, fmt.Errorf("目标分支不存在")
		}
	}
	// 先检查是否已有历史版本切片（撤销精选后恢复上树保留完整历史）。
	existingRows, err := s.db.Query(ctx, `SELECT version_num, snapshot_sha, content_kind, byte_size, note, mime_type, ext, created_at FROM asset_versions WHERE item_uid = ? ORDER BY version_num DESC LIMIT 1`, item.UID)
	if err != nil {
		return model.AssetVersion{}, fmt.Errorf("查询资产历史版本失败: %w", err)
	}
	now := s.nowFn()
	nowMs := now.UnixMilli()
	var version model.AssetVersion
	var stmts []sqlite.Statement
	if len(existingRows.Values) > 0 {
		r := existingRows.Values[0]
		version = model.AssetVersion{
			ItemUID:     item.UID,
			VersionNum:  int(rowInt(r, 0)),
			SnapshotSHA: rowStr(r, 1),
			ContentKind: rowStr(r, 2),
			ByteSize:    rowInt(r, 3),
			Note:        rowStr(r, 4),
			MimeType:    rowStr(r, 5),
			Ext:         rowStr(r, 6),
			CreatedAt:   time.UnixMilli(rowInt(r, 7)),
		}
	} else {
		sha, size, contentKind, mimeType, ext, snapErr := s.captureItemSnapshot(loc, item, "")
		if snapErr != nil {
			return model.AssetVersion{}, snapErr
		}
		version = model.AssetVersion{
			ItemUID:     item.UID,
			VersionNum:  1,
			SnapshotSHA: sha,
			ContentKind: contentKind,
			ByteSize:    size,
			Note:        strings.TrimSpace(note),
			MimeType:    mimeType,
			Ext:         ext,
			CreatedAt:   now,
		}
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT INTO asset_versions(item_uid, version_num, snapshot_sha, content_kind, byte_size, note, mime_type, ext, created_at) VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?)`,
			Args: []any{item.UID, sha, contentKind, size, version.Note, mimeType, ext, nowMs},
		})
	}
	var nextOrder int
	if rows, err := s.db.Query(ctx, `SELECT COALESCE(MAX(sort_order), -1) + 1 FROM tree_placements WHERE branch_id = ? AND retired = 0`, cleanBranch); err == nil && len(rows.Values) > 0 {
		nextOrder = int(rowInt(rows.Values[0], 0))
	}
	stmts = append(stmts,
		sqlite.Statement{SQL: `INSERT INTO tree_placements(item_uid, branch_id, sort_order, usage_hint, pinned_version, retired, updated_at) VALUES (?, ?, ?, ?, NULL, 0, ?) ON CONFLICT(item_uid) DO UPDATE SET branch_id = excluded.branch_id, usage_hint = CASE WHEN excluded.usage_hint != '' THEN excluded.usage_hint ELSE tree_placements.usage_hint END, retired = 0, updated_at = excluded.updated_at`, Args: []any{item.UID, cleanBranch, nextOrder, strings.TrimSpace(usageHint), nowMs}},
		sqlite.Statement{SQL: `UPDATE items SET asset_tier = 'asset', tier_locked = 1, updated_at = ? WHERE id = ?`, Args: []any{nowMs, itemDBID(item)}},
	)
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return model.AssetVersion{}, fmt.Errorf("精选上树失败: %w", err)
	}
	_ = s.reloadItemsFromDB()
	s.bumpItemRevision(item.ID)
	s.invalidateSearchCache()
	return version, nil
}

// CommitAssetVersion 为已有资产追加新版本切片（绝不修改已有快照或覆盖 pinned_version）。
func (s *LibraryStore) CommitAssetVersion(itemIDOrUID, textContent, note string) (model.AssetVersion, error) {
	loc, err := s.ensureTreeWritable()
	if err != nil {
		return model.AssetVersion{}, err
	}
	item, ok := s.resolveTreeItem(itemIDOrUID)
	if !ok {
		return model.AssetVersion{}, fmt.Errorf("找不到目标资产")
	}
	if s.IsCollectionBoundItem(item) {
		return model.AssetVersion{}, fmt.Errorf("收藏帖不可直接提交资产版本")
	}
	sha, size, contentKind, mimeType, ext, err := s.captureItemSnapshot(loc, item, textContent)
	if err != nil {
		return model.AssetVersion{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT COALESCE(MAX(version_num), 0) + 1 FROM asset_versions WHERE item_uid = ?`, item.UID)
	if err != nil || len(rows.Values) == 0 {
		return model.AssetVersion{}, fmt.Errorf("读取当前版本号失败: %w", err)
	}
	nextVer := int(rowInt(rows.Values[0], 0))
	if nextVer < 1 {
		nextVer = 1
	}
	now := s.nowFn()
	nowMs := now.UnixMilli()
	cleanNote := strings.TrimSpace(note)
	stmts := []sqlite.Statement{
		{SQL: `INSERT INTO asset_versions(item_uid, version_num, snapshot_sha, content_kind, byte_size, note, mime_type, ext, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, Args: []any{item.UID, nextVer, sha, contentKind, size, cleanNote, mimeType, ext, nowMs}},
		{SQL: `INSERT INTO tree_placements(item_uid, branch_id, sort_order, usage_hint, pinned_version, retired, updated_at) VALUES (?, '', 0, '', NULL, 0, ?) ON CONFLICT(item_uid) DO UPDATE SET retired = 0, updated_at = excluded.updated_at`, Args: []any{item.UID, nowMs}},
		{SQL: `UPDATE items SET asset_tier = 'asset', tier_locked = 1, updated_at = ? WHERE id = ?`, Args: []any{nowMs, itemDBID(item)}},
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return model.AssetVersion{}, fmt.Errorf("保存新版本失败: %w", err)
	}
	_ = s.reloadItemsFromDB()
	s.bumpItemRevision(item.ID)
	s.invalidateSearchCache()
	return model.AssetVersion{
		ItemUID:     item.UID,
		VersionNum:  nextVer,
		SnapshotSHA: sha,
		ContentKind: contentKind,
		ByteSize:    size,
		Note:        cleanNote,
		MimeType:    mimeType,
		Ext:         ext,
		CreatedAt:   now,
	}, nil
}

// SetAssetPinnedVersion 设置资产展示版本（0 表示恢复跟随最新提交；>=1 固定该版本）。
func (s *LibraryStore) SetAssetPinnedVersion(itemIDOrUID string, versionNum int) error {
	if _, err := s.ensureTreeWritable(); err != nil {
		return err
	}
	item, ok := s.resolveTreeItem(itemIDOrUID)
	if !ok {
		return fmt.Errorf("找不到目标资产")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var pinArg any
	if versionNum > 0 {
		rows, err := s.db.Query(ctx, `SELECT 1 FROM asset_versions WHERE item_uid = ? AND version_num = ? LIMIT 1`, item.UID, versionNum)
		if err != nil || len(rows.Values) == 0 {
			return fmt.Errorf("找不到目标版本 V%d", versionNum)
		}
		pinArg = versionNum
	}
	res, err := s.db.Execute(ctx, `UPDATE tree_placements SET pinned_version = ?, updated_at = ? WHERE item_uid = ?`, pinArg, s.nowFn().UnixMilli(), item.UID)
	if err != nil {
		return fmt.Errorf("更新展示版本失败: %w", err)
	}
	if res.Changes == 0 {
		return fmt.Errorf("该条目尚未加入资产树")
	}
	s.bumpItemRevision(item.ID)
	s.invalidateSearchCache()
	return nil
}

// RetireTreeAsset 取消精选：移出资产树但完整保留原文件和全部版本切片历史。
func (s *LibraryStore) RetireTreeAsset(itemIDOrUID string) error {
	if _, err := s.ensureTreeWritable(); err != nil {
		return err
	}
	item, ok := s.resolveTreeItem(itemIDOrUID)
	if !ok {
		return fmt.Errorf("找不到目标资产")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nowMs := s.nowFn().UnixMilli()
	stmts := []sqlite.Statement{
		{SQL: `UPDATE tree_placements SET retired = 1, updated_at = ? WHERE item_uid = ?`, Args: []any{nowMs, item.UID}},
		{SQL: `UPDATE items SET asset_tier = 'source', tier_locked = 0, updated_at = ? WHERE id = ?`, Args: []any{nowMs, itemDBID(item)}},
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("取消精选失败: %w", err)
	}
	_ = s.reloadItemsFromDB()
	s.bumpItemRevision(item.ID)
	s.invalidateSearchCache()
	return nil
}

// GetAssetVersions 返回指定资产的全部版本切片与当前固定版本信息。
func (s *LibraryStore) GetAssetVersions(itemIDOrUID string) ([]model.AssetVersion, int, error) {
	if s == nil || s.db == nil {
		return nil, 0, nil
	}
	item, ok := s.resolveTreeItem(itemIDOrUID)
	if !ok {
		return nil, 0, fmt.Errorf("找不到目标条目")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !s.hasAssetTreeTables(ctx) {
		return nil, 0, nil
	}
	pinned := 0
	if rows, err := s.db.Query(ctx, `SELECT COALESCE(pinned_version, 0) FROM tree_placements WHERE item_uid = ? LIMIT 1`, item.UID); err == nil && len(rows.Values) > 0 {
		pinned = int(rowInt(rows.Values[0], 0))
	}
	vRows, err := s.db.Query(ctx, `SELECT item_uid, version_num, snapshot_sha, content_kind, byte_size, note, mime_type, ext, created_at FROM asset_versions WHERE item_uid = ? ORDER BY version_num ASC`, item.UID)
	if err != nil {
		return nil, 0, fmt.Errorf("读取资产版本失败: %w", err)
	}
	out := make([]model.AssetVersion, 0, len(vRows.Values))
	for _, row := range vRows.Values {
		out = append(out, model.AssetVersion{
			ItemUID:     rowStr(row, 0),
			VersionNum:  int(rowInt(row, 1)),
			SnapshotSHA: rowStr(row, 2),
			ContentKind: rowStr(row, 3),
			ByteSize:    rowInt(row, 4),
			Note:        rowStr(row, 5),
			MimeType:    rowStr(row, 6),
			Ext:         rowStr(row, 7),
			CreatedAt:   time.UnixMilli(rowInt(row, 8)),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].VersionNum < out[j].VersionNum })
	return out, pinned, nil
}

// ReadAssetVersionText 读取文本类快照正文；非文本快照返回空文本与版本元信息。
func (s *LibraryStore) ReadAssetVersionText(itemIDOrUID string, versionNum int) (model.AssetVersion, string, error) {
	if s == nil || s.db == nil || s.CurrentLocation == nil {
		return model.AssetVersion{}, "", fmt.Errorf("资产库未就绪")
	}
	versions, pinned, err := s.GetAssetVersions(itemIDOrUID)
	if err != nil {
		return model.AssetVersion{}, "", err
	}
	if len(versions) == 0 {
		return model.AssetVersion{}, "", fmt.Errorf("该资产暂无版本切片")
	}
	targetNum := versionNum
	if targetNum <= 0 {
		if pinned > 0 {
			targetNum = pinned
		} else {
			targetNum = versions[len(versions)-1].VersionNum
		}
	}
	var chosen *model.AssetVersion
	for i := range versions {
		if versions[i].VersionNum == targetNum {
			chosen = &versions[i]
			break
		}
	}
	if chosen == nil {
		return model.AssetVersion{}, "", fmt.Errorf("找不到版本 V%d", targetNum)
	}
	if chosen.ContentKind != "text" {
		return *chosen, "", nil
	}
	data, err := libfs.ReadSnapshotBytes(*s.CurrentLocation, chosen.SnapshotSHA)
	if err != nil {
		return *chosen, "", err
	}
	if !utf8.Valid(data) {
		return *chosen, "", nil
	}
	return *chosen, string(data), nil
}

// SnapshotPathBySHA 返回只读快照路径及规范化后的 snapshots 根目录（供 assetry-media://snapshot/<sha> 使用）。
func (s *LibraryStore) SnapshotPathBySHA(sha string) (string, string, bool) {
	if s == nil || s.CurrentLocation == nil {
		return "", "", false
	}
	target, ok := libfs.SnapshotFilePath(*s.CurrentLocation, sha)
	if !ok {
		return "", "", false
	}
	root := s.CurrentLocation.SnapshotsDirPath()
	if realRoot, err := libfs.EvalRealPath(root); err == nil {
		root = realRoot
	}
	return target, root, true
}

func (s *LibraryStore) captureItemSnapshot(loc libfs.LibraryLocation, item model.AssetItem, overrideText string) (sha string, size int64, contentKind, mimeType, ext string, err error) {
	if overrideText != "" {
		if len(overrideText) > libfs.MaxAssetTextSnapshotBytes {
			return "", 0, "", "", "", fmt.Errorf("文本内容超过单次切片上限（%d KiB）", libfs.MaxAssetTextSnapshotBytes>>10)
		}
		sha, size, err = libfs.WriteSnapshotBytes(loc, []byte(overrideText))
		return sha, size, "text", "text/plain; charset=utf-8", ".txt", err
	}
	absPath := s.ItemAbsPath(item)
	ext = strings.ToLower(strings.TrimSpace(item.Ext))
	if absPath != "" && !item.FileHealth.Missing {
		if item.Kind == model.AssetKindImage {
			sha, size, err = libfs.WriteSnapshotFromFile(loc, absPath)
			mt := mime.TypeByExtension(ext)
			if mt == "" {
				mt = "image/png"
			}
			return sha, size, "image", mt, ext, err
		}
		sha, size, err = libfs.WriteSnapshotFromFile(loc, absPath)
		kind := "file"
		if item.Kind == model.AssetKindText || item.Kind == model.AssetKindNote || item.Kind == model.AssetKindCode || ext == ".md" || ext == ".txt" {
			kind = "text"
		}
		mt := mime.TypeByExtension(ext)
		if mt == "" && kind == "text" {
			mt = "text/plain; charset=utf-8"
		}
		return sha, size, kind, mt, ext, err
	}
	// 无实体文件的笔记/链接直接快照其正文/备注/URL。
	body := strings.TrimSpace(item.Note)
	if body == "" {
		body = strings.TrimSpace(item.SourceURL)
	}
	if body == "" {
		body = strings.TrimSpace(item.Title)
	}
	if body == "" {
		return "", 0, "", "", "", fmt.Errorf("条目内容为空且原文件不可用，无法创建 V1 快照")
	}
	sha, size, err = libfs.WriteSnapshotBytes(loc, []byte(body))
	return sha, size, "text", "text/plain; charset=utf-8", ".txt", err
}
