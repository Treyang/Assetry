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
	if s.CurrentLocation == nil || trim(s.CurrentLocation.RootPath) == "" {
		return libfs.LibraryLocation{}, fmt.Errorf("主库路径未就绪，无法访问快照存储")
	}
	return *s.CurrentLocation, nil
}
func (s *LibraryStore) resolveTreeItem(idOrUID string) (model.AssetItem, bool) {
	raw := trim(idOrUID)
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
	return err == nil && len(rows.Values) > 0 && rowInt(rows.Values[0], 0) == 3
}
func scanAssetVersionRow(row []any, uidOverride string) model.AssetVersion {
	o := pick(uidOverride != "", -1, 0)
	uid := pick(uidOverride != "", uidOverride, rowStr(row, 0))
	return model.AssetVersion{ItemUID: uid, VersionNum: int(rowInt(row, 1+o)), SnapshotSHA: rowStr(row, 2+o), ContentKind: rowStr(row, 3+o), ByteSize: rowInt(row, 4+o), Note: rowStr(row, 5+o), MimeType: rowStr(row, 6+o), Ext: rowStr(row, 7+o), CreatedAt: time.UnixMilli(rowInt(row, 8+o))}
}
func (s *LibraryStore) touchTree(itemID string) {
	s.bumpItemRevision(itemID)
	s.invalidateSearchCache()
}
func (s *LibraryStore) GetAssetTree() (out model.AssetTreeState, err error) {
	defer catchErr(&err)
	out = model.AssetTreeState{Branches: []model.TreeBranch{}, Nodes: []model.AssetTreeNode{}}
	if s == nil || s.db == nil {
		return out, nil
	}
	ctx, cancel := dbCtx()
	defer cancel()
	if !s.hasAssetTreeTables(ctx) {
		return out, nil
	}
	bRows := mustWrap(s.db.Query(ctx, `SELECT id, parent_id, name, sort_order, created_at, updated_at FROM tree_branches ORDER BY sort_order ASC, created_at ASC, id ASC`))("读取资产树分支失败")
	branchNodes := make([]model.AssetTreeNode, 0, len(bRows.Values))
	for _, row := range bRows.Values {
		b := model.TreeBranch{ID: rowStr(row, 0), ParentID: rowStr(row, 1), Name: rowStr(row, 2), SortOrder: int(rowInt(row, 3)), CreatedAt: time.UnixMilli(rowInt(row, 4)), UpdatedAt: time.UnixMilli(rowInt(row, 5))}
		out.Branches = append(out.Branches, b)
		branchNodes = append(branchNodes, model.AssetTreeNode{ID: b.ID, ParentID: b.ParentID, NodeKind: "branch", Name: b.Name, SortOrder: b.SortOrder})
	}
	pRows := mustWrap(s.db.Query(ctx, `SELECT item_uid, branch_id, sort_order, usage_hint, COALESCE(pinned_version, 0), retired, updated_at FROM tree_placements WHERE retired = 0 ORDER BY sort_order ASC, updated_at ASC, item_uid ASC`))("读取资产树挂靠关系失败")
	placements := make([]model.TreePlacement, 0, len(pRows.Values))
	for _, row := range pRows.Values {
		placements = append(placements, model.TreePlacement{ItemUID: rowStr(row, 0), BranchID: rowStr(row, 1), SortOrder: int(rowInt(row, 2)), UsageHint: rowStr(row, 3), PinnedVersion: int(rowInt(row, 4)), Retired: rowInt(row, 5) != 0, UpdatedAt: time.UnixMilli(rowInt(row, 6))})
	}
	versionsByUID := map[string][]model.AssetVersion{}
	if len(placements) > 0 {
		vRows := mustWrap(s.db.Query(ctx, `SELECT item_uid, version_num, snapshot_sha, content_kind, byte_size, note, mime_type, ext, created_at FROM asset_versions ORDER BY item_uid ASC, version_num ASC`))("读取资产版本切片失败")
		for _, row := range vRows.Values {
			v := scanAssetVersionRow(row, "")
			versionsByUID[v.ItemUID] = append(versionsByUID[v.ItemUID], v)
		}
	}
	assetNodes := make([]model.AssetTreeNode, 0, len(placements))
	for _, p := range placements {
		item, ok := s.ItemByUID(p.ItemUID)
		versions := versionsByUID[p.ItemUID]
		if !ok || s.IsScreenshotItem(item) || s.IsCollectionBoundItem(item) || item.AssetTier != model.AssetTierAsset || len(versions) == 0 {
			continue
		}
		latest := versions[len(versions)-1].VersionNum
		pinned := pick(p.PinnedVersion >= 0 && p.PinnedVersion <= latest, p.PinnedVersion, 0)
		sourceLabel := ""
		if m, hasM := s.MountForItem(item); hasM {
			sourceLabel = m.DisplayName
		}
		assetNodes = append(assetNodes, model.AssetTreeNode{ID: item.UID, ParentID: p.BranchID, NodeKind: "asset", Name: item.Title, AssetKind: treeAssetKindForItem(item), ItemID: item.ID, ItemUID: item.UID, SortOrder: p.SortOrder, UsageHint: p.UsageHint, PinnedVersion: pinned, LatestVersion: latest, Offline: item.FileHealth.Missing, SourceLabel: sourceLabel, Versions: versions})
	}
	out.Nodes = append(append(out.Nodes, branchNodes...), assetNodes...)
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
func (s *LibraryStore) CreateTreeBranch(parentID, name string) (out model.TreeBranch, err error) {
	defer catchErr(&err)
	must(s.ensureTreeWritable())
	cleanName, cleanParent := trim(name), trim(parentID)
	guardf(cleanName == "", "分支名称不能为空")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if cleanParent != "" {
		rows, qErr := s.db.Query(ctx, `SELECT id FROM tree_branches WHERE id = ? LIMIT 1`, cleanParent)
		guardf(qErr != nil || len(rows.Values) == 0, "找不到上级分支")
	}
	now := s.nowFn()
	nowMs, id, nextOrder := now.UnixMilli(), "br-"+identity.NewULID(now), 0
	if rows, qErr := s.db.Query(ctx, `SELECT COALESCE(MAX(sort_order), -1) + 1 FROM tree_branches WHERE parent_id = ?`, cleanParent); qErr == nil && len(rows.Values) > 0 {
		nextOrder = int(rowInt(rows.Values[0], 0))
	}
	mustWrap(s.db.Execute(ctx, `INSERT INTO tree_branches(id, parent_id, name, sort_order, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`, id, cleanParent, cleanName, nextOrder, nowMs, nowMs))("创建分支失败")
	s.touchTree("")
	return model.TreeBranch{ID: id, ParentID: cleanParent, Name: cleanName, SortOrder: nextOrder, CreatedAt: now, UpdatedAt: now}, nil
}
func (s *LibraryStore) RenameTreeBranch(id, name string) (err error) {
	defer catchErr(&err)
	must(s.ensureTreeWritable())
	cleanID, cleanName := trim(id), trim(name)
	guardf(cleanID == "" || cleanName == "", "分支标识或名称不能为空")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res := mustWrap(s.db.Execute(ctx, `UPDATE tree_branches SET name = ?, updated_at = ? WHERE id = ?`, cleanName, s.nowFn().UnixMilli(), cleanID))("重命名分支失败")
	guardf(res.Changes == 0, "找不到目标分支")
	s.touchTree("")
	return nil
}
func (s *LibraryStore) DeleteTreeBranch(id string) (err error) {
	defer catchErr(&err)
	must(s.ensureTreeWritable())
	cleanID := trim(id)
	guardf(cleanID == "", "分支标识不能为空")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rows, qErr := s.db.Query(ctx, `SELECT parent_id FROM tree_branches WHERE id = ? LIMIT 1`, cleanID)
	guardf(qErr != nil || len(rows.Values) == 0, "找不到目标分支")
	parentID, nowMs := rowStr(rows.Values[0], 0), s.nowFn().UnixMilli()
	mustWrap(s.db.Transaction(ctx, []sqlite.Statement{
		stmt(`UPDATE tree_branches SET parent_id = ?, updated_at = ? WHERE parent_id = ?`, parentID, nowMs, cleanID),
		stmt(`UPDATE tree_placements SET branch_id = ?, updated_at = ? WHERE branch_id = ?`, parentID, nowMs, cleanID),
		stmt(`DELETE FROM tree_branches WHERE id = ?`, cleanID),
	}))("删除分支失败")
	s.touchTree("")
	return nil
}
func (s *LibraryStore) MoveTreeNode(id, targetParentID, beforeID string) (err error) {
	defer catchErr(&err)
	must(s.ensureTreeWritable())
	cleanID, cleanParent, cleanBefore := trim(id), trim(targetParentID), trim(beforeID)
	guardf(cleanID == "", "节点标识不能为空")
	if cleanID == cleanBefore {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	bRows := mustWrap(s.db.Query(ctx, `SELECT id, parent_id, sort_order FROM tree_branches ORDER BY sort_order ASC, id ASC`))("读取分支结构失败")
	branchParent := map[string]string{}
	for _, r := range bRows.Values {
		branchParent[rowStr(r, 0)] = rowStr(r, 1)
	}
	if cleanParent != "" {
		_, ok := branchParent[cleanParent]
		guardf(!ok, "目标分支不存在")
	}
	_, isBranch := branchParent[cleanID]
	if isBranch {
		for p := cleanParent; p != ""; p = branchParent[p] {
			guardf(p == cleanID, "不能将分支移动到自身或其子分支下")
		}
	}
	pRows := mustWrap(s.db.Query(ctx, `SELECT item_uid, branch_id, sort_order FROM tree_placements WHERE retired = 0 ORDER BY sort_order ASC, item_uid ASC`))("读取节点顺序失败")
	placementBranch := map[string]string{}
	for _, r := range pRows.Values {
		placementBranch[rowStr(r, 0)] = rowStr(r, 1)
	}
	if !isBranch {
		_, ok := placementBranch[cleanID]
		guardf(!ok, "找不到目标资产节点")
	}
	type sibling struct {
		id       string
		isBranch bool
	}
	var siblings []sibling
	for _, r := range bRows.Values {
		if bid, bp := rowStr(r, 0), rowStr(r, 1); bp == cleanParent && bid != cleanID {
			siblings = append(siblings, sibling{bid, true})
		}
	}
	for _, r := range pRows.Values {
		if uid, bp := rowStr(r, 0), rowStr(r, 1); bp == cleanParent && uid != cleanID {
			siblings = append(siblings, sibling{uid, false})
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
	reordered := append(append(append(make([]sibling, 0, len(siblings)+1), siblings[:insertAt]...), sibling{cleanID, isBranch}), siblings[insertAt:]...)
	nowMs, stmts := s.nowFn().UnixMilli(), make([]sqlite.Statement, len(reordered))
	for i, sib := range reordered {
		stmts[i] = pick(sib.isBranch,
			stmt(`UPDATE tree_branches SET parent_id = ?, sort_order = ?, updated_at = ? WHERE id = ?`, cleanParent, i, nowMs, sib.id),
			stmt(`UPDATE tree_placements SET branch_id = ?, sort_order = ?, updated_at = ? WHERE item_uid = ?`, cleanParent, i, nowMs, sib.id))
	}
	mustWrap(s.db.Transaction(ctx, stmts))("更新资产树位置失败")
	s.touchTree("")
	return nil
}
func (s *LibraryStore) CurateAsset(itemIDOrUID, branchID, usageHint, note string) (version model.AssetVersion, err error) {
	defer catchErr(&err)
	loc := must(s.ensureTreeWritable())
	item, ok := s.resolveTreeItem(itemIDOrUID)
	guardf(!ok, "找不到要精选的条目")
	guardf(s.IsScreenshotItem(item), "请先将截屏移到普通文件夹再精选")
	guardf(s.IsCollectionBoundItem(item), "收藏帖请先「转存为资产」生成独立副本，再精选上树")
	cleanBranch := trim(branchID)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if cleanBranch != "" {
		rows, qErr := s.db.Query(ctx, `SELECT id FROM tree_branches WHERE id = ? LIMIT 1`, cleanBranch)
		guardf(qErr != nil || len(rows.Values) == 0, "目标分支不存在")
	}
	existingRows := mustWrap(s.db.Query(ctx, `SELECT version_num, snapshot_sha, content_kind, byte_size, note, mime_type, ext, created_at FROM asset_versions WHERE item_uid = ? ORDER BY version_num DESC LIMIT 1`, item.UID))("查询资产历史版本失败")
	now := s.nowFn()
	nowMs := now.UnixMilli()
	var stmts []sqlite.Statement
	if len(existingRows.Values) > 0 {
		version = scanAssetVersionRow(existingRows.Values[0], item.UID)
	} else {
		sha, size, contentKind, mimeType, ext, snapErr := s.captureItemSnapshot(loc, item, "")
		check(snapErr)
		version = model.AssetVersion{ItemUID: item.UID, VersionNum: 1, SnapshotSHA: sha, ContentKind: contentKind, ByteSize: size, Note: trim(note), MimeType: mimeType, Ext: ext, CreatedAt: now}
		stmts = append(stmts, stmt(`INSERT INTO asset_versions(item_uid, version_num, snapshot_sha, content_kind, byte_size, note, mime_type, ext, created_at) VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?)`, item.UID, sha, contentKind, size, version.Note, mimeType, ext, nowMs))
	}
	nextOrder := 0
	if rows, qErr := s.db.Query(ctx, `SELECT COALESCE(MAX(sort_order), -1) + 1 FROM tree_placements WHERE branch_id = ? AND retired = 0`, cleanBranch); qErr == nil && len(rows.Values) > 0 {
		nextOrder = int(rowInt(rows.Values[0], 0))
	}
	stmts = append(stmts,
		stmt(`INSERT INTO tree_placements(item_uid, branch_id, sort_order, usage_hint, pinned_version, retired, updated_at) VALUES (?, ?, ?, ?, NULL, 0, ?) ON CONFLICT(item_uid) DO UPDATE SET branch_id = excluded.branch_id, usage_hint = CASE WHEN excluded.usage_hint != '' THEN excluded.usage_hint ELSE tree_placements.usage_hint END, retired = 0, updated_at = excluded.updated_at`, item.UID, cleanBranch, nextOrder, trim(usageHint), nowMs),
		stmt(`UPDATE items SET asset_tier = 'asset', tier_locked = 1, updated_at = ? WHERE id = ?`, nowMs, itemDBID(item)),
	)
	mustWrap(s.db.Transaction(ctx, stmts))("精选上树失败")
	_ = s.reloadItemsFromDB()
	s.touchTree(item.ID)
	return version, nil
}
func (s *LibraryStore) CommitAssetVersion(itemIDOrUID, textContent, note string) (out model.AssetVersion, err error) {
	defer catchErr(&err)
	loc := must(s.ensureTreeWritable())
	item, ok := s.resolveTreeItem(itemIDOrUID)
	guardf(!ok, "找不到目标资产")
	guardf(s.IsCollectionBoundItem(item), "收藏帖不可直接提交资产版本")
	sha, size, contentKind, mimeType, ext, snapErr := s.captureItemSnapshot(loc, item, textContent)
	check(snapErr)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rows := mustWrap(s.db.Query(ctx, `SELECT COALESCE(MAX(version_num), 0) + 1 FROM asset_versions WHERE item_uid = ?`, item.UID))("读取当前版本号失败")
	guardf(len(rows.Values) == 0, "读取当前版本号失败")
	nextVer := max(1, int(rowInt(rows.Values[0], 0)))
	now := s.nowFn()
	nowMs, cleanNote := now.UnixMilli(), trim(note)
	mustWrap(s.db.Transaction(ctx, []sqlite.Statement{
		stmt(`INSERT INTO asset_versions(item_uid, version_num, snapshot_sha, content_kind, byte_size, note, mime_type, ext, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, item.UID, nextVer, sha, contentKind, size, cleanNote, mimeType, ext, nowMs),
		stmt(`INSERT INTO tree_placements(item_uid, branch_id, sort_order, usage_hint, pinned_version, retired, updated_at) VALUES (?, '', 0, '', NULL, 0, ?) ON CONFLICT(item_uid) DO UPDATE SET retired = 0, updated_at = excluded.updated_at`, item.UID, nowMs),
		stmt(`UPDATE items SET asset_tier = 'asset', tier_locked = 1, updated_at = ? WHERE id = ?`, nowMs, itemDBID(item)),
	}))("保存新版本失败")
	_ = s.reloadItemsFromDB()
	s.touchTree(item.ID)
	return model.AssetVersion{ItemUID: item.UID, VersionNum: nextVer, SnapshotSHA: sha, ContentKind: contentKind, ByteSize: size, Note: cleanNote, MimeType: mimeType, Ext: ext, CreatedAt: now}, nil
}
func (s *LibraryStore) SetAssetPinnedVersion(itemIDOrUID string, versionNum int) (err error) {
	defer catchErr(&err)
	must(s.ensureTreeWritable())
	item, ok := s.resolveTreeItem(itemIDOrUID)
	guardf(!ok, "找不到目标资产")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var pinArg any
	if versionNum > 0 {
		rows, qErr := s.db.Query(ctx, `SELECT 1 FROM asset_versions WHERE item_uid = ? AND version_num = ? LIMIT 1`, item.UID, versionNum)
		guardf(qErr != nil || len(rows.Values) == 0, "找不到目标版本 V%d", versionNum)
		pinArg = versionNum
	}
	res := mustWrap(s.db.Execute(ctx, `UPDATE tree_placements SET pinned_version = ?, updated_at = ? WHERE item_uid = ?`, pinArg, s.nowFn().UnixMilli(), item.UID))("更新展示版本失败")
	guardf(res.Changes == 0, "该条目尚未加入资产树")
	s.touchTree(item.ID)
	return nil
}
func (s *LibraryStore) RetireTreeAsset(itemIDOrUID string) (err error) {
	defer catchErr(&err)
	must(s.ensureTreeWritable())
	item, ok := s.resolveTreeItem(itemIDOrUID)
	guardf(!ok, "找不到目标资产")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nowMs := s.nowFn().UnixMilli()
	mustWrap(s.db.Transaction(ctx, []sqlite.Statement{
		stmt(`UPDATE tree_placements SET retired = 1, updated_at = ? WHERE item_uid = ?`, nowMs, item.UID),
		stmt(`UPDATE items SET asset_tier = 'source', tier_locked = 0, updated_at = ? WHERE id = ?`, nowMs, itemDBID(item)),
	}))("取消精选失败")
	_ = s.reloadItemsFromDB()
	s.touchTree(item.ID)
	return nil
}
func (s *LibraryStore) GetAssetVersions(itemIDOrUID string) (out []model.AssetVersion, pinned int, err error) {
	defer catchErr(&err)
	if s == nil || s.db == nil {
		return nil, 0, nil
	}
	item, ok := s.resolveTreeItem(itemIDOrUID)
	guardf(!ok, "找不到目标条目")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !s.hasAssetTreeTables(ctx) {
		return nil, 0, nil
	}
	if rows, qErr := s.db.Query(ctx, `SELECT COALESCE(pinned_version, 0) FROM tree_placements WHERE item_uid = ? LIMIT 1`, item.UID); qErr == nil && len(rows.Values) > 0 {
		pinned = int(rowInt(rows.Values[0], 0))
	}
	vRows := mustWrap(s.db.Query(ctx, `SELECT item_uid, version_num, snapshot_sha, content_kind, byte_size, note, mime_type, ext, created_at FROM asset_versions WHERE item_uid = ? ORDER BY version_num ASC`, item.UID))("读取资产版本失败")
	out = make([]model.AssetVersion, 0, len(vRows.Values))
	for _, row := range vRows.Values {
		out = append(out, scanAssetVersionRow(row, ""))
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
	targetNum := pick(versionNum > 0, versionNum, pick(pinned > 0, pinned, versions[len(versions)-1].VersionNum))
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
	if err != nil || !utf8.Valid(data) {
		return *chosen, "", err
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
	absPath, ext := s.ItemAbsPath(item), strings.ToLower(trim(item.Ext))
	if absPath != "" && !item.FileHealth.Missing {
		sha, size, err = libfs.WriteSnapshotFromFile(loc, absPath)
		mt := mime.TypeByExtension(ext)
		if item.Kind == model.AssetKindImage {
			return sha, size, "image", firstNonEmpty(mt, "image/png"), ext, err
		}
		kind := pick(item.Kind == model.AssetKindText || item.Kind == model.AssetKindNote || item.Kind == model.AssetKindCode || ext == ".md" || ext == ".txt", "text", "file")
		if mt == "" && kind == "text" {
			mt = "text/plain; charset=utf-8"
		}
		return sha, size, kind, mt, ext, err
	}
	body := firstNonEmpty(trim(item.Note), trim(item.SourceURL), trim(item.Title))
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
func (s *LibraryStore) workbenchMountWritable(mountUID string) (m model.Mount, err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("执行文件夹操作"))
	m, ok := s.MountByUID(mountUID)
	guardf(!ok, "找不到挂载文件夹: %s", mountUID)
	guardf(m.State != model.MountStateOnline || !m.Capability.CanWrite(), "文件夹「%s」离线或只读保护，无法执行文件夹操作", m.DisplayName)
	return m, nil
}
func (s *LibraryStore) checkWorkbenchItemWritable(item model.AssetItem) (err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("编辑文件"))
	guardf(item.RelativePath == "" || item.Space == model.ItemSpaceCollection, "该条目不是挂载空间内的文件，无法编辑")
	m, ok := s.MountForItem(item)
	guardf(!ok || m.State != model.MountStateOnline || !m.Capability.CanWrite(), "条目所属文件夹缺失、离线或只读保护，编辑操作已拦截")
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
	kind, title := model.AssetKindFromFileExt(ext), firstNonEmpty(trim(explicitTitle), strings.TrimSuffix(fileBase, ext), fileBase)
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
func (s *LibraryStore) createAuthoredFile(spec authoredFileSpec) (saved model.AssetItem, err error) {
	defer catchErr(&err)
	sources := make([]model.AssetItem, 0, len(spec.sourceUIDs))
	for _, uid := range spec.sourceUIDs {
		src, ok := s.ItemByUID(uid)
		guardf(!ok, "找不到来源资料（或已删除），无法记录血缘: %s", uid)
		sources = append(sources, src)
	}
	finalRelPath, absPath, cErr := libfs.CreateNewFileInMount(spec.mount.RootPath, spec.relDir, spec.fileName, []byte(spec.content))
	check(cErr)
	expectedRel := pick(trim(spec.relDir) != "", path.Join(path.Clean(spec.relDir), spec.fileName), spec.fileName)
	if spec.exactName && finalRelPath != expectedRel {
		_ = os.Remove(absPath)
		failf("目标文件已存在（同名文件占用了该路径），请刷新后重试: %s", expectedRel)
	}
	inserted := must(s.indexNewMountFile(spec.mount.ID, finalRelPath, absPath, spec.title, "", spec.mount.DefaultTier.DefaultTierForAuthoredFile(), false, true))
	for _, src := range sources {
		if rErr := s.AddItemRelation(inserted.UID, src.UID, model.RelationDerivedFrom); rErr != nil {
			ctx, cancel := dbCtx()
			rbErr := s.rollbackAuthoredFile(ctx, s.newDBStore(), inserted, absPath)
			cancel()
			if rbErr != nil {
				return model.AssetItem{}, fmt.Errorf("写入血缘关联失败: %w（回滚失败: %v）", rErr, rbErr)
			}
			return model.AssetItem{}, fmt.Errorf("写入血缘关联失败: %w", rErr)
		}
	}
	if rErr := s.reloadItemsFromDB(); rErr != nil {
		return inserted, rErr
	}
	saved, ok := s.ItemByID(inserted.ID)
	if !ok {
		return inserted, fmt.Errorf("新建文件已落库但内存索引未刷新: %s", inserted.ID)
	}
	s.touchTree(saved.ID)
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
	return s.createAuthoredFile(authoredFileSpec{m, relDir, fileName, stem, firstNonEmpty(initialContent, fmt.Sprintf("# %s\n\n", stem)), sourceUIDs, false})
}
func (s *LibraryStore) OpenOrCreateJournalToday(mountUID string, now time.Time) (out model.AssetItem, created bool, err error) {
	defer catchErr(&err)
	m, ok := s.MountByUID(mountUID)
	guardf(!ok || m.State == model.MountStateRemoved, "找不到挂载文件夹: %s", mountUID)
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
		mustWrap(s.ReconcileMount(mountUID))("索引已有日记文件失败")
		if existing, found := s.itemByMountRelPath(m.ID, relPath); found {
			return existing, false, nil
		}
		failf("已有日记文件但未能入库（可能是空文件），请手动检查: %s", relPath)
	} else if !os.IsNotExist(statErr) {
		checkf(statErr, "检查日记文件失败")
	}
	writable := must(s.workbenchMountWritable(mountUID))
	check(libfs.EnsureSubdirsInMount(writable.RootPath, dirRel))
	out = must(s.createAuthoredFile(authoredFileSpec{writable, dirRel, fileName, title, fmt.Sprintf("# %s\n\n", title), nil, true}))
	return out, true, nil
}
func (s *LibraryStore) CreateNoteFromSource(sourceItemID, targetMountUID, title, initialContent string) (out model.AssetItem, err error) {
	defer catchErr(&err)
	source, ok := s.ItemByID(sourceItemID)
	guardf(!ok, "找不到来源资料: %s", sourceItemID)
	_, okUID := identity.ParseULID(source.UID)
	guardf(!okUID, "来源资料缺少有效标识，无法记录血缘关联")
	targetUID := trim(targetMountUID)
	if targetUID == "" {
		guardf(source.Space == model.ItemSpaceCollection, "收藏夹条目不属于挂载空间，请选择一个可写文件夹作为新笔记的目标位置")
		m, hasMount := s.MountForItem(source)
		guardf(!hasMount || m.State != model.MountStateOnline || !m.Capability.CanWrite(), "来源资料所在文件夹不可写，请选择一个可写文件夹作为新笔记的目标位置")
		targetUID = m.UID
	}
	sourceTitle := firstNonEmpty(trim(source.Title), "未命名资料")
	noteTitle := firstNonEmpty(trim(title), "笔记 - "+sourceTitle)
	return s.CreateMountMarkdown(targetUID, "", noteTitle, firstNonEmpty(initialContent, fmt.Sprintf("# %s\n\n> 来源：%s\n\n", noteTitle, sourceTitle)), []string{source.UID})
}
func (s *LibraryStore) ReadEditableTextItem(itemID string) (out libfs.TextFileSnapshot, err error) {
	defer catchErr(&err)
	item, ok := s.ItemByID(itemID)
	guardf(!ok, "找不到条目: %s", itemID)
	guardf(item.RelativePath == "" || item.Space == model.ItemSpaceCollection, "该条目不是挂载空间内的文件，无法编辑")
	root, ok := s.MountRootForItem(item)
	guardf(!ok, "条目缺少有效的归属文件夹，无法读取文件")
	return libfs.ReadEditableTextFile(root, item.RelativePath)
}
func (s *LibraryStore) SaveEditableTextItem(itemID, content string, expected libfs.TextFileSnapshot) (updated model.AssetItem, snap libfs.TextFileSnapshot, err error) {
	defer catchErr(&err)
	item, ok := s.ItemByID(itemID)
	guardf(!ok, "找不到条目: %s", itemID)
	check(s.checkWorkbenchItemWritable(item))
	root, ok := s.MountRootForItem(item)
	guardf(!ok, "条目缺少有效的归属文件夹，无法保存文件")
	snap = must(libfs.SaveEditableTextFileAtomic(root, item.RelativePath, content, expected))
	checkf(s.persistEditedTextItem(item, item.RelativePath, snap, item.AssetTier, item.TierLocked), "文件已写入磁盘，但更新索引失败")
	updated, ok = s.ItemByID(item.ID)
	guardf(!ok, "文件已保存，但条目索引未能刷新: %s", item.ID)
	return updated, snap, nil
}
func (s *LibraryStore) SaveEditableTextItemAsCopy(itemID, content string) (loaded model.AssetItem, snap libfs.TextFileSnapshot, err error) {
	defer catchErr(&err)
	item, ok := s.ItemByID(itemID)
	guardf(!ok, "找不到条目: %s", itemID)
	check(s.checkWorkbenchItemWritable(item))
	root, hasRoot := s.MountRootForItem(item)
	m, hasMount := s.MountForItem(item)
	guardf(!hasRoot || !hasMount, "条目缺少有效的归属文件夹，无法另存副本")
	newRel, absPath, sc, cErr := libfs.SaveTextFileCopyAtomic(root, item.RelativePath, content)
	check(cErr)
	snap = sc
	tier := pick(item.AssetTier != "", item.AssetTier, m.DefaultTier.DefaultTierForAuthoredFile())
	saved := must(s.indexNewMountFile(item.MountID, newRel, absPath, "", snap.Sha256, tier, item.TierLocked, true))
	if rErr := s.reloadItemsFromDB(); rErr != nil {
		return saved, snap, rErr
	}
	loaded, ok = s.ItemByID(saved.ID)
	if !ok {
		return saved, snap, fmt.Errorf("副本已落库但索引未刷新: %s", saved.ID)
	}
	s.touchTree(loaded.ID)
	return loaded, snap, nil
}
func (s *LibraryStore) persistEditedTextItem(item model.AssetItem, relPath string, snap libfs.TextFileSnapshot, tier model.AssetTier, tierLocked bool) (err error) {
	defer catchErr(&err)
	id := itemDBID(item)
	guardf(id <= 0, "条目尚未落库: %s", item.ID)
	root, ok := s.MountRootForItem(item)
	guardf(!ok, "条目缺少有效的归属文件夹")
	body := must(editableBodyForKind(item.Kind, filepath.Join(root, filepath.FromSlash(relPath))))
	if snap.Size > libfs.MaxEditableTextBytes {
		body = model.TruncateUTF8Bytes([]byte(body), 256*1024)
	}
	ctx, cancel := dbCtx()
	defer cancel()
	ds := s.newDBStore()
	ocr := must(ds.reconcileOCRState(ctx, id))
	fts := must(ds.reconcileFTSStatements(ctx, reconcileRow{id: id, kind: item.Kind}, item.Title, body, ocr))
	stmts := append([]sqlite.Statement{stmt(`UPDATE items SET size = ?, mtime = ?, sha256 = ?, body = ?, asset_tier = ?, tier_locked = ?, updated_at = ? WHERE id = ?`, snap.Size, snap.MtimeNs/int64(time.Millisecond), snap.Sha256, schema.NullableString(body), nullableTier(tier), boolToInt(tierLocked), s.nowFn().UnixMilli(), id)}, fts...)
	mustWrap(ds.db.Transaction(ctx, stmts))("更新条目与搜索索引失败")
	check(s.reloadItemsFromDB())
	if loaded, ok := s.ItemByID(item.ID); ok {
		s.bumpItemRevision(loaded.ID)
	}
	s.invalidateSearchCache()
	return nil
}
func (s *LibraryStore) RenameMountItem(itemID, newFileName string) (updated model.AssetItem, err error) {
	defer catchErr(&err)
	item, ok := s.ItemByID(itemID)
	guardf(!ok, "找不到条目: %s", itemID)
	check(s.checkWorkbenchItemWritable(item))
	root, ok := s.MountRootForItem(item)
	guardf(!ok, "条目缺少有效的归属文件夹，无法重命名")
	oldRelPath, oldBase := item.RelativePath, filepath.Base(filepath.FromSlash(item.RelativePath))
	newRelPath, newAbsPath, rErr := libfs.RenameFileInMount(root, oldRelPath, newFileName)
	if rErr != nil || newRelPath == oldRelPath {
		return item, rErr
	}
	if pErr := s.persistRenamedItem(item, newRelPath, newAbsPath); pErr != nil {
		if _, _, undoErr := libfs.RenameFileInMount(root, newRelPath, oldBase); undoErr != nil {
			return model.AssetItem{}, fmt.Errorf("%w（改回原名也失败: %v）", pErr, undoErr)
		}
		return model.AssetItem{}, fmt.Errorf("%w（已把磁盘文件改回原名 %s）", pErr, oldRelPath)
	}
	updated, ok = s.ItemByID(item.ID)
	guardf(!ok, "重命名已落库但索引未刷新: %s", item.ID)
	return updated, nil
}
func (s *LibraryStore) persistRenamedItem(item model.AssetItem, newRelPath, newAbsPath string) (err error) {
	defer catchErr(&err)
	id := itemDBID(item)
	guardf(id <= 0, "条目尚未落库: %s", item.ID)
	info := mustWrap(os.Stat(newAbsPath))("读取重命名后的文件状态失败")
	_, inode, iErr := libfs.StatDirIdentity(newAbsPath)
	checkf(iErr, "读取重命名后的文件 inode 失败")
	fileBase := filepath.Base(newAbsPath)
	ext := filepath.Ext(fileBase)
	title, kind := firstNonEmpty(strings.TrimSuffix(fileBase, ext), fileBase), model.AssetKindFromFileExt(ext)
	body := must(editableBodyForKind(kind, newAbsPath))
	ctx, cancel := dbCtx()
	defer cancel()
	ds := s.newDBStore()
	ocr := must(ds.reconcileOCRState(ctx, id))
	fts := must(ds.reconcileFTSStatements(ctx, reconcileRow{id: id, kind: kind}, title, body, ocr))
	stmts := append([]sqlite.Statement{stmt(`UPDATE items SET rel_path = ?, name = ?, ext = ?, kind = ?, body = ?, size = ?, mtime = ?, inode = ?, missing = 0, updated_at = ? WHERE id = ?`, newRelPath, title, ext, string(kind), schema.NullableString(body), info.Size(), info.ModTime().UnixMilli(), inode, s.nowFn().UnixMilli(), id)}, fts...)
	mustWrap(ds.db.Transaction(ctx, stmts))("更新重命名条目失败")
	check(s.reloadItemsFromDB())
	s.touchTree(item.ID)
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
	return pick[any](tier == model.AssetTierAsset || tier == model.AssetTierSource, string(tier), nil)
}
func boolToInt(v bool) int { return pick(v, 1, 0) }
