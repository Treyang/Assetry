package core

import (
	"assetry/internal/core/identity"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo/plugins/sqlite"
	"mime"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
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

func (s *LibraryStore) GetAssetTree() (model.AssetTreeState, error) {
	out := model.AssetTreeState{Branches: []model.TreeBranch{}, Nodes: []model.AssetTreeNode{}}
	if s == nil || s.db == nil {
		return out, nil
	}
	ctx, cancel := dbCtx()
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
		b := model.TreeBranch{ID: rowStr(row, 0), ParentID: rowStr(row, 1), Name: rowStr(row, 2), SortOrder: int(rowInt(row, 3)), CreatedAt: time.UnixMilli(rowInt(row, 4)), UpdatedAt: time.UnixMilli(rowInt(row, 5))}
		out.Branches = append(out.Branches, b)
		branchNodes = append(branchNodes, model.AssetTreeNode{ID: b.ID, ParentID: b.ParentID, NodeKind: "branch", Name: b.Name, SortOrder: b.SortOrder})
	}
	pRows, err := s.db.Query(ctx, `SELECT item_uid, branch_id, sort_order, usage_hint, COALESCE(pinned_version, 0), retired, updated_at FROM tree_placements WHERE retired = 0 ORDER BY sort_order ASC, updated_at ASC, item_uid ASC`)
	if err != nil {
		return out, fmt.Errorf("读取资产树挂靠关系失败: %w", err)
	}
	placements := make([]model.TreePlacement, 0, len(pRows.Values))
	for _, row := range pRows.Values {
		placements = append(placements, model.TreePlacement{ItemUID: rowStr(row, 0), BranchID: rowStr(row, 1), SortOrder: int(rowInt(row, 2)), UsageHint: rowStr(row, 3), PinnedVersion: int(rowInt(row, 4)), Retired: rowInt(row, 5) != 0, UpdatedAt: time.UnixMilli(rowInt(row, 6))})
	}
	versionsByUID := map[string][]model.AssetVersion{}
	if len(placements) > 0 {
		vRows, err := s.db.Query(ctx, `SELECT item_uid, version_num, snapshot_sha, content_kind, byte_size, note, mime_type, ext, created_at FROM asset_versions ORDER BY item_uid ASC, version_num ASC`)
		if err != nil {
			return out, fmt.Errorf("读取资产版本切片失败: %w", err)
		}
		for _, row := range vRows.Values {
			v := model.AssetVersion{ItemUID: rowStr(row, 0), VersionNum: int(rowInt(row, 1)), SnapshotSHA: rowStr(row, 2), ContentKind: rowStr(row, 3), ByteSize: rowInt(row, 4), Note: rowStr(row, 5), MimeType: rowStr(row, 6), Ext: rowStr(row, 7), CreatedAt: time.UnixMilli(rowInt(row, 8))}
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
		stmt(`UPDATE tree_branches SET parent_id = ?, updated_at = ? WHERE parent_id = ?`, parentID, nowMs, cleanID),
		stmt(`UPDATE tree_placements SET branch_id = ?, updated_at = ? WHERE branch_id = ?`, parentID, nowMs, cleanID),
		stmt(`DELETE FROM tree_branches WHERE id = ?`, cleanID),
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("删除分支失败: %w", err)
	}
	s.bumpItemRevision("")
	s.invalidateSearchCache()
	return nil
}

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
			stmts = append(stmts, stmt(`UPDATE tree_branches SET parent_id = ?, sort_order = ?, updated_at = ? WHERE id = ?`, cleanParent, i, nowMs, sib.id))
		} else {
			stmts = append(stmts, stmt(`UPDATE tree_placements SET branch_id = ?, sort_order = ?, updated_at = ? WHERE item_uid = ?`, cleanParent, i, nowMs, sib.id))
		}
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("更新资产树位置失败: %w", err)
	}
	s.bumpItemRevision("")
	s.invalidateSearchCache()
	return nil
}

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
		version = model.AssetVersion{ItemUID: item.UID, VersionNum: int(rowInt(r, 0)), SnapshotSHA: rowStr(r, 1), ContentKind: rowStr(r, 2), ByteSize: rowInt(r, 3), Note: rowStr(r, 4), MimeType: rowStr(r, 5), Ext: rowStr(r, 6), CreatedAt: time.UnixMilli(rowInt(r, 7))}
	} else {
		sha, size, contentKind, mimeType, ext, snapErr := s.captureItemSnapshot(loc, item, "")
		if snapErr != nil {
			return model.AssetVersion{}, snapErr
		}
		version = model.AssetVersion{ItemUID: item.UID, VersionNum: 1, SnapshotSHA: sha, ContentKind: contentKind, ByteSize: size, Note: strings.TrimSpace(note), MimeType: mimeType, Ext: ext, CreatedAt: now}
		stmts = append(stmts, stmt(`INSERT INTO asset_versions(item_uid, version_num, snapshot_sha, content_kind, byte_size, note, mime_type, ext, created_at) VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?)`, item.UID, sha, contentKind, size, version.Note, mimeType, ext, nowMs))
	}
	var nextOrder int
	if rows, err := s.db.Query(ctx, `SELECT COALESCE(MAX(sort_order), -1) + 1 FROM tree_placements WHERE branch_id = ? AND retired = 0`, cleanBranch); err == nil && len(rows.Values) > 0 {
		nextOrder = int(rowInt(rows.Values[0], 0))
	}
	stmts = append(stmts,
		stmt(`INSERT INTO tree_placements(item_uid, branch_id, sort_order, usage_hint, pinned_version, retired, updated_at) VALUES (?, ?, ?, ?, NULL, 0, ?) ON CONFLICT(item_uid) DO UPDATE SET branch_id = excluded.branch_id, usage_hint = CASE WHEN excluded.usage_hint != '' THEN excluded.usage_hint ELSE tree_placements.usage_hint END, retired = 0, updated_at = excluded.updated_at`, item.UID, cleanBranch, nextOrder, strings.TrimSpace(usageHint), nowMs),
		stmt(`UPDATE items SET asset_tier = 'asset', tier_locked = 1, updated_at = ? WHERE id = ?`, nowMs, itemDBID(item)),
	)
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return model.AssetVersion{}, fmt.Errorf("精选上树失败: %w", err)
	}
	_ = s.reloadItemsFromDB()
	s.bumpItemRevision(item.ID)
	s.invalidateSearchCache()
	return version, nil
}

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
		stmt(`INSERT INTO asset_versions(item_uid, version_num, snapshot_sha, content_kind, byte_size, note, mime_type, ext, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, item.UID, nextVer, sha, contentKind, size, cleanNote, mimeType, ext, nowMs),
		stmt(`INSERT INTO tree_placements(item_uid, branch_id, sort_order, usage_hint, pinned_version, retired, updated_at) VALUES (?, '', 0, '', NULL, 0, ?) ON CONFLICT(item_uid) DO UPDATE SET retired = 0, updated_at = excluded.updated_at`, item.UID, nowMs),
		stmt(`UPDATE items SET asset_tier = 'asset', tier_locked = 1, updated_at = ? WHERE id = ?`, nowMs, itemDBID(item)),
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return model.AssetVersion{}, fmt.Errorf("保存新版本失败: %w", err)
	}
	_ = s.reloadItemsFromDB()
	s.bumpItemRevision(item.ID)
	s.invalidateSearchCache()
	return model.AssetVersion{ItemUID: item.UID, VersionNum: nextVer, SnapshotSHA: sha, ContentKind: contentKind, ByteSize: size, Note: cleanNote, MimeType: mimeType, Ext: ext, CreatedAt: now}, nil
}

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
		stmt(`UPDATE tree_placements SET retired = 1, updated_at = ? WHERE item_uid = ?`, nowMs, item.UID),
		stmt(`UPDATE items SET asset_tier = 'source', tier_locked = 0, updated_at = ? WHERE id = ?`, nowMs, itemDBID(item)),
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("取消精选失败: %w", err)
	}
	_ = s.reloadItemsFromDB()
	s.bumpItemRevision(item.ID)
	s.invalidateSearchCache()
	return nil
}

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
		out = append(out, model.AssetVersion{ItemUID: rowStr(row, 0), VersionNum: int(rowInt(row, 1)), SnapshotSHA: rowStr(row, 2), ContentKind: rowStr(row, 3), ByteSize: rowInt(row, 4), Note: rowStr(row, 5), MimeType: rowStr(row, 6), Ext: rowStr(row, 7), CreatedAt: time.UnixMilli(rowInt(row, 8))})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].VersionNum < out[j].VersionNum })
	return out, pinned, nil
}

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

var editableTextExts = map[string]bool{".md": true, ".markdown": true, ".txt": true, ".json": true, ".jsonc": true, ".yaml": true, ".yml": true, ".toml": true, ".go": true, ".js": true, ".mjs": true, ".cjs": true, ".ts": true, ".tsx": true, ".jsx": true, ".py": true, ".html": true, ".htm": true, ".css": true, ".scss": true, ".less": true, ".sql": true, ".sh": true, ".zsh": true, ".bash": true, ".xml": true, ".csv": true, ".tsv": true, ".log": true, ".ini": true, ".conf": true, ".cfg": true, ".rb": true, ".java": true, ".c": true, ".h": true, ".cpp": true, ".hpp": true, ".swift": true, ".rs": true, ".php": true, ".kt": true, ".lua": true, ".tex": true, ".r": true, ".pl": true, ".vue": true, ".svelte": true}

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
	if m, ok := s.MountForItem(item); !ok || m.State != model.MountStateOnline || !m.Capability.CanWrite() {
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
	ctx, cancel := dbCtx()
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
			ctx, cancel := dbCtx()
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
		if _, err := ds.db.Transaction(ctx, []sqlite.Statement{stmt(`DELETE FROM items_fts WHERE rowid = ?`, id), stmt(`DELETE FROM item_tags WHERE item_id = ?`, id), stmt(`DELETE FROM ocr_text WHERE item_id = ?`, id), stmt(`DELETE FROM items WHERE id = ?`, id)}); err != nil {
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
	ctx, cancel := dbCtx()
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
	stmts := append([]sqlite.Statement{stmt(`UPDATE items SET size = ?, mtime = ?, sha256 = ?, body = ?, asset_tier = ?, tier_locked = ?, updated_at = ? WHERE id = ?`, snap.Size, snap.MtimeNs/int64(time.Millisecond), snap.Sha256, schema.NullableString(body), nullableTier(tier), boolToInt(tierLocked), s.nowFn().UnixMilli(), id)}, fts...)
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
	ctx, cancel := dbCtx()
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
	stmts := append([]sqlite.Statement{stmt(`UPDATE items SET rel_path = ?, name = ?, ext = ?, kind = ?, body = ?, size = ?, mtime = ?, inode = ?, missing = 0, updated_at = ? WHERE id = ?`, newRelPath, title, ext, string(kind), schema.NullableString(body), info.Size(), info.ModTime().UnixMilli(), inode, s.nowFn().UnixMilli(), id)}, fts...)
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
