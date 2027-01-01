package core

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"assetry/internal/core/ingest"
	"assetry/internal/core/model"
)

// m5OpenHubStore 在隔离临时目录打开统一数据目录（含内置收件箱与收藏夹媒体挂载）。
func m5OpenHubStore(t *testing.T) *LibraryStore {
	t.Helper()
	store := NewLibraryStore()
	t.Cleanup(func() { store.Close() })
	hubDir := filepath.Join(t.TempDir(), "assetry-hub")
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	return store
}

// m5AddWritableMount 登记一个真实的在线可写用户文件夹挂载。
func m5AddWritableMount(t *testing.T, store *LibraryStore, name string) model.Mount {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建测试挂载目录失败: %v", err)
	}
	m, err := store.AddMount(dir, AddMountOptions{
		DisplayName: name,
		DefaultTier: model.MountDefaultTierAsset,
		Template:    model.MountTemplateDocs,
	})
	if err != nil {
		t.Fatalf("登记测试挂载失败: %v", err)
	}
	return m
}

// m5AddCollectionImage 通过真实外部图片收容链路在收藏夹媒体目录落一张图片。
func m5AddCollectionImage(t *testing.T, store *LibraryStore, title, fileName, sourceURL, note string) model.AssetItem {
	t.Helper()
	ticket, err := store.BeginExternalImageTicket(context.Background())
	if err != nil {
		t.Fatalf("取外部图片票据失败: %v", err)
	}
	prepared, err := ingest.PrepareExternalImage(context.Background(), ticket, model.ExternalClipInput{
		Kind:       "image",
		URL:        "https://pbs.twimg.com/media/" + fileName,
		SourceURL:  sourceURL,
		Title:      title,
		Note:       note,
		FileName:   fileName,
		ImageBytes: m2TestPNGBytes(),
	})
	if err != nil {
		t.Fatalf("准备外部图片失败: %v", err)
	}
	saved, err := store.CommitExternalImage(context.Background(), prepared)
	if err != nil {
		t.Fatalf("提交外部图片失败: %v", err)
	}
	return saved
}

// m5MergeExternalMeta 在测试里模拟外部同步写入的帖子元信息与 AI 概要，并重载内存条目。
func m5MergeExternalMeta(t *testing.T, store *LibraryStore, uid string, patch map[string]any) {
	t.Helper()
	ctx := context.Background()
	rows, err := store.db.Query(ctx, `SELECT COALESCE(external_meta, '') FROM items WHERE uid = ?`, uid)
	if err != nil {
		t.Fatalf("读取 external_meta 失败: %v", err)
	}
	if len(rows.Values) != 1 || len(rows.Values[0]) == 0 {
		t.Fatalf("找不到待合并元信息的条目: %s", uid)
	}
	meta := map[string]any{}
	if raw := asString(rows.Values[0][0]); strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &meta); err != nil {
			t.Fatalf("解析已有 external_meta 失败: %v", err)
		}
	}
	for key, value := range patch {
		meta[key] = value
	}
	encoded, err := model.EncodeExternalMeta(meta)
	if err != nil {
		t.Fatalf("编码 external_meta 失败: %v", err)
	}
	if _, err := store.db.Execute(ctx, `UPDATE items SET external_meta = ? WHERE uid = ?`, encoded, uid); err != nil {
		t.Fatalf("写入 external_meta 失败: %v", err)
	}
	if err := store.reloadItemsFromDB(); err != nil {
		t.Fatalf("重载条目失败: %v", err)
	}
}

func TestM5CollectionNoteCreateSpaceAndSearch(t *testing.T) {
	store := m5OpenHubStore(t)

	note, err := store.CreateCollectionNote("", "第一条收藏速记\n第二行内容", "", []string{"灵感", "灵感", "收藏"})
	if err != nil {
		t.Fatalf("创建收藏速记失败: %v", err)
	}
	if note.Space != model.ItemSpaceCollection || note.AssetTier != "" || note.MountID != 0 {
		t.Fatalf("收藏速记必须落独立收藏空间且不归资产/原始资料: space=%q tier=%q mountID=%d", note.Space, note.AssetTier, note.MountID)
	}
	if note.Kind != model.AssetKindNote {
		t.Fatalf("纯文本速记类型应为 note，实际 %q", note.Kind)
	}
	if note.Title != "第一条收藏速记" {
		t.Fatalf("未填标题时应从正文首行提炼，实际 %q", note.Title)
	}
	if len(note.Tags) != 2 || note.Tags[0] != "灵感" || note.Tags[1] != "收藏" {
		t.Fatalf("标签应去重并保持顺序，实际 %#v", note.Tags)
	}

	if got := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterAssets}}); len(got) != 0 {
		t.Fatalf("收藏速记绝不能污染资产页，实际 %d 条", len(got))
	}
	if got := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterSources}}); len(got) != 0 {
		t.Fatalf("收藏速记绝不能污染原始资料页，实际 %d 条", len(got))
	}
	if got := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterCollections}}); len(got) != 1 || got[0].UID != note.UID {
		t.Fatalf("收藏夹应包含刚创建的速记，实际 %#v", got)
	}

	hits := store.FilterItems(model.ItemQuery{Text: "第二行"})
	if len(hits) != 1 || hits[0].UID != note.UID {
		t.Fatalf("收藏速记正文应进入 FTS5 可检索，实际命中 %d 条", len(hits))
	}
	tagHits := store.FilterItems(model.ItemQuery{Text: "灵感"})
	if len(tagHits) != 1 || tagHits[0].UID != note.UID {
		t.Fatalf("收藏速记标签应进入 FTS5 可检索，实际命中 %d 条", len(tagHits))
	}

	rows, err := store.db.Query(context.Background(),
		`SELECT COALESCE(space, ''), COALESCE(asset_tier, ''), COALESCE(mount_id, 0) FROM items WHERE uid = ?`, note.UID)
	if err != nil {
		t.Fatalf("读取收藏速记落库列失败: %v", err)
	}
	if len(rows.Values) != 1 {
		t.Fatalf("收藏速记应恰好落库 1 行，实际 %d", len(rows.Values))
	}
	if space := asString(rows.Values[0][0]); space != "collection" {
		t.Fatalf("落库 space 应为 collection，实际 %q", space)
	}
	if tier := asString(rows.Values[0][1]); tier != "" {
		t.Fatalf("落库 asset_tier 应为空，实际 %q", tier)
	}
	if mountID := asInt64(rows.Values[0][2]); mountID != 0 {
		t.Fatalf("落库 mount_id 应为空，实际 %d", mountID)
	}

	ftsRows, err := store.db.Query(context.Background(),
		`SELECT COUNT(*) FROM items_fts WHERE rowid = (SELECT id FROM items WHERE uid = ?)`, note.UID)
	if err != nil {
		t.Fatalf("读取 FTS 行失败: %v", err)
	}
	if len(ftsRows.Values) != 1 || asInt64(ftsRows.Values[0][0]) != 1 {
		t.Fatalf("收藏速记必须写入 1 行 items_fts，实际 %#v", ftsRows.Values)
	}

	link, err := store.CreateCollectionNote("", "", "https://example.com/posts/hello", nil)
	if err != nil {
		t.Fatalf("创建收藏链接失败: %v", err)
	}
	if link.Kind != model.AssetKindLink || link.Space != model.ItemSpaceCollection {
		t.Fatalf("仅填来源链接时应落收藏链接，实际 kind=%q space=%q", link.Kind, link.Space)
	}
	if link.SourceURL != "https://example.com/posts/hello" || !strings.Contains(link.Title, "example.com") {
		t.Fatalf("收藏链接标题/地址不符: title=%q url=%q", link.Title, link.SourceURL)
	}
	if got := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterCollections}}); len(got) != 2 {
		t.Fatalf("收藏夹应包含速记与链接共 2 条，实际 %d", len(got))
	}

	if _, err := store.CreateCollectionNote("  ", "\n\t", " ", nil); err == nil {
		t.Fatal("标题、正文与来源链接全空时必须拒绝创建")
	}
	if _, err := store.CreateCollectionNote("标题", "", "ftp://example.com/a", nil); err == nil {
		t.Fatal("非 http/https 来源链接必须被拒绝")
	}
}

func TestM5CollectionSaveTextToAssetWritesMarkdownAndRelation(t *testing.T) {
	store := m5OpenHubStore(t)
	mount := m5AddWritableMount(t, store, "日记库")

	note, err := store.CreateCollectionNote("鲸鱼观察笔记", "第一段正文\n第二段正文", "https://x.com/alice/status/1234567890", []string{"海洋", "观察"})
	if err != nil {
		t.Fatalf("创建纯文字收藏失败: %v", err)
	}
	m5MergeExternalMeta(t, store, note.UID, map[string]any{
		"text":          "第一段正文\n第二段正文",
		"author_name":   "Alice",
		"author_handle": "alice",
		"created_at":    "2026-12-05T10:00:00Z",
		"quoted_tweet": map[string]any{
			"text":        "被引用的内容",
			"author_name": "Bob",
			"url":         "https://x.com/bob/status/2",
		},
		"ai_summary": "这是 AI 生成的一句话概要",
	})
	store.UpdateNote(note.ID, "我的补充备注")
	note, ok := store.ItemByUID(note.UID)
	if !ok {
		t.Fatal("合并元信息后找不到原收藏条目")
	}

	result, err := store.SaveCollectionGroupToAsset(note.ID, mount.UID)
	if err != nil {
		t.Fatalf("纯文字收藏转存失败: %v", err)
	}
	if len(result.CreatedItems) != 1 || result.RelationCount != 1 {
		t.Fatalf("纯文字收藏应生成 1 个资产与 1 条血缘，实际 items=%d relations=%d", len(result.CreatedItems), result.RelationCount)
	}
	if result.TargetMount.UID != mount.UID {
		t.Fatalf("转存结果目标挂载不符: got=%q want=%q", result.TargetMount.UID, mount.UID)
	}
	created := result.CreatedItems[0]
	if created.Space != model.ItemSpaceMount || created.AssetTier != model.AssetTierSource || created.TierLocked {
		t.Fatalf("025 规格：转存副本必须落挂载空间、默认 source 且未锁定，需用户确认后上树: %+v", created)
	}
	if created.MountID != mount.ID || created.Storage != "in_place" {
		t.Fatalf("转存资产挂载/存储语义不符: mountID=%d storage=%q", created.MountID, created.Storage)
	}
	if created.RelativePath != "鲸鱼观察笔记.md" {
		t.Fatalf("纯文字收藏应落同名 .md 文件，实际 %q", created.RelativePath)
	}
	absPath := store.ItemAbsPath(created)
	if filepath.Dir(absPath) != mount.RootPath {
		t.Fatalf("转存文件必须落在目标文件夹根目录: %s", absPath)
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		t.Fatalf("读取转存 Markdown 失败: %v", err)
	}
	content := string(data)
	for _, want := range []string{
		"# 鲸鱼观察笔记",
		"- 来源：https://x.com/alice/status/1234567890",
		"- 作者：Alice (@alice)",
		"- 标签：海洋、观察",
		"**AI 概要**",
		"这是 AI 生成的一句话概要",
		"**正文**",
		"第一段正文",
		"第二段正文",
		"**引用**",
		"被引用的内容",
		"**备注**",
		"我的补充备注",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("转存 Markdown 缺少内容 %q，实际:\n%s", want, content)
		}
	}

	// 原收藏条目完整保留，绝不因转存被删除或改写。
	original, ok := store.ItemByUID(note.UID)
	if !ok {
		t.Fatal("转存后原收藏条目必须保留")
	}
	if original.Space != model.ItemSpaceCollection || original.Note != "我的补充备注" {
		t.Fatalf("转存不得改动原收藏条目: %+v", original)
	}

	// saved_from 双向血缘可查。
	savedUIDs, err := store.SavedAssetUIDsForSource(note.UID)
	if err != nil {
		t.Fatalf("查询已转存资产失败: %v", err)
	}
	if len(savedUIDs) != 1 || savedUIDs[0] != created.UID {
		t.Fatalf("已转存资产 UID 不符: %#v", savedUIDs)
	}
	sources, derived, err := store.RelationsForUID(created.UID)
	if err != nil {
		t.Fatalf("查询资产血缘失败: %v", err)
	}
	if len(sources) != 1 || sources[0].ToUID != note.UID || sources[0].Kind != model.RelationSavedFrom {
		t.Fatalf("资产侧应看到 saved_from 来源: %#v", sources)
	}
	if len(derived) != 0 {
		t.Fatalf("新资产不应有衍生资产: %#v", derived)
	}
	_, originalDerived, err := store.RelationsForUID(note.UID)
	if err != nil {
		t.Fatalf("查询收藏侧血缘失败: %v", err)
	}
	if len(originalDerived) != 1 || originalDerived[0].FromUID != created.UID || originalDerived[0].Kind != model.RelationSavedFrom {
		t.Fatalf("收藏侧应看到已转存资产: %#v", originalDerived)
	}

	// 再次转存必须独占落位为新文件，绝不覆盖第一次结果。
	second, err := store.SaveCollectionGroupToAsset(note.ID, mount.UID)
	if err != nil {
		t.Fatalf("二次转存失败: %v", err)
	}
	if len(second.CreatedItems) != 1 || second.CreatedItems[0].RelativePath == created.RelativePath {
		t.Fatalf("二次转存必须生成不冲突的新文件，实际 %#v", second.CreatedItems)
	}
	if !strings.Contains(second.CreatedItems[0].RelativePath, "(2)") {
		t.Fatalf("二次转存应使用冲突后缀，实际 %q", second.CreatedItems[0].RelativePath)
	}
	if _, err := os.Stat(absPath); err != nil {
		t.Fatalf("二次转存绝不能覆盖第一次文件: %v", err)
	}
	savedUIDs, err = store.SavedAssetUIDsForSource(note.UID)
	if err != nil || len(savedUIDs) != 2 {
		t.Fatalf("二次转存后应可查到 2 个已转存资产: uids=%#v err=%v", savedUIDs, err)
	}
}

func TestM5CollectionSaveXGroupImagesToAssetCopiesFiles(t *testing.T) {
	store := m5OpenHubStore(t)
	mount := m5AddWritableMount(t, store, "设计参考")

	tweetURL := "https://x.com/artist/status/9876543210"
	first := m5AddCollectionImage(t, store, "组图一", "m5-x-a.png", tweetURL, "组图备注")
	second := m5AddCollectionImage(t, store, "组图二", "m5-x-b.png", tweetURL, "")
	for _, id := range []string{first.ID, second.ID} {
		store.AddTag(id, "插画")
		store.AddTag(id, "参考")
	}
	m5MergeExternalMeta(t, store, first.UID, map[string]any{
		"text":          "这是一条多图推文的正文",
		"author_name":   "Artist",
		"author_handle": "artist",
		"ai_summary":    "多图推文的 AI 概要",
	})
	if err := store.SetItemOCR(first.ID, model.OCRStatus{Kind: model.OCRStatusReady, Text: "图一识别文字"}); err != nil {
		t.Fatalf("写入图片 OCR 失败: %v", err)
	}

	group, ok := store.GroupForItem(first.ID)
	if !ok || len(group.Members) != 2 {
		t.Fatalf("两张同推文图片应聚合成 2 成员组卡，实际 %+v", group)
	}
	firstReloaded, ok := store.ItemByUID(first.UID)
	if !ok {
		t.Fatal("找不到第一张原收藏图片")
	}
	firstPath := store.ItemAbsPath(firstReloaded)
	firstBytes, err := os.ReadFile(firstPath)
	if err != nil {
		t.Fatalf("读取原收藏图片失败: %v", err)
	}

	result, err := store.SaveCollectionGroupToAsset(first.ID, mount.UID)
	if err != nil {
		t.Fatalf("多图整组转存失败: %v", err)
	}
	// B2 语义：带正文的 2 图推文整组转存应生成 2 张复制图片 + 1 份保留正文的帖子 Markdown（共 3 项，4 条血缘）
	if len(result.CreatedItems) != 3 || result.RelationCount != 4 {
		t.Fatalf("带正文多图整组应生成 3 个资产（2 图 + 1 帖子 MD）与 4 条血缘，实际 items=%d relations=%d", len(result.CreatedItems), result.RelationCount)
	}
	for _, created := range result.CreatedItems {
		if created.Space != model.ItemSpaceMount || created.AssetTier != model.AssetTierSource || created.TierLocked {
			t.Fatalf("025 规格：转存副本必须落挂载空间、默认 source 且未锁定，需用户确认后上树: %+v", created)
		}
		if created.Storage != "in_place" || created.MountID != mount.ID {
			t.Fatalf("转存资产挂载/存储语义不符: %+v", created)
		}
		absPath := store.ItemAbsPath(created)
		if filepath.Dir(absPath) != mount.RootPath {
			t.Fatalf("转存文件必须落在目标文件夹根目录: %s", absPath)
		}
		if _, err := os.Stat(absPath); err != nil {
			t.Fatalf("转存文件不存在: %v", err)
		}
		if len(created.Tags) != 2 {
			t.Fatalf("转存资产必须保留原标签，实际 %#v", created.Tags)
		}
	}

	var copiedFirst model.AssetItem
	var postMD model.AssetItem
	for _, created := range result.CreatedItems {
		if created.Title == "组图一" && created.Kind == model.AssetKindImage {
			copiedFirst = created
		}
		if strings.HasSuffix(created.RelativePath, ".md") {
			postMD = created
		}
	}
	if copiedFirst.UID == "" {
		t.Fatalf("未找到第一张图片对应的复制资产: %#v", result.CreatedItems)
	}
	if postMD.UID == "" {
		t.Fatalf("带正文的 X 多图整组转存必须同步生成保留正文的 Markdown: %#v", result.CreatedItems)
	}
	mdBytes, err := os.ReadFile(store.ItemAbsPath(postMD))
	if err != nil || !strings.Contains(string(mdBytes), "这是一条多图推文的正文") || !strings.Contains(string(mdBytes), "多图推文的 AI 概要") {
		t.Fatalf("转存的帖子 Markdown 未保留正文与 AI 概要: err=%v content=%q", err, string(mdBytes))
	}
	if copiedFirst.OCR.ExtractedText() != "图一识别文字" {
		t.Fatalf("复制资产必须保留 OCR 正文，实际 %q", copiedFirst.OCR.ExtractedText())
	}
	copiedBytes, err := os.ReadFile(store.ItemAbsPath(copiedFirst))
	if err != nil {
		t.Fatalf("读取复制图片失败: %v", err)
	}
	if !bytes.Equal(copiedBytes, firstBytes) {
		t.Fatal("复制图片内容必须与原收藏图片一致")
	}

	for _, original := range []model.AssetItem{first, second} {
		reloaded, ok := store.ItemByUID(original.UID)
		if !ok {
			t.Fatalf("转存后原收藏条目必须保留: %s", original.UID)
		}
		if _, err := os.Stat(store.ItemAbsPath(reloaded)); err != nil {
			t.Fatalf("转存后原收藏文件必须保留: %v", err)
		}
		savedUIDs, err := store.SavedAssetUIDsForSource(original.UID)
		if err != nil {
			t.Fatalf("查询原图已转存资产失败: %v", err)
		}
		if len(savedUIDs) != 2 {
			t.Fatalf("每张原图应同时关联自身复制图与伴随帖子 Markdown（共 2 个资产），实际 %#v", savedUIDs)
		}
	}

	if got := len(store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterAssets}})); got != 0 {
		t.Fatalf("025 规格：未经确认精选前，资产页应为 0 项，实际 %d", got)
	}
	if got := len(store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterSources}})); got != 3 {
		t.Fatalf("025 规格：原始资料页应出现 3 个转存副本（2 图 + 1 MD），实际 %d", got)
	}
	if got := len(store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterCollections}})); got != 2 {
		t.Fatalf("收藏夹应保留 2 张原图，实际 %d", got)
	}

	// B1 回归：刚转存出来的正式资产（space='mount'）即使保留着 x.com 来源 URL，也绝不允许再次被当成收藏夹条目转存
	if _, err := store.SaveCollectionGroupToAsset(copiedFirst.ID, mount.UID); err == nil {
		t.Fatal("B1 回归失败：space='mount' 的正式资产（即使带 X URL）必须拒绝转存")
	}

	// B3 回归：多图收藏组若其中一张原图丢失，整组转存必须失败关闭，绝不静默跳过漏转
	if err := os.Remove(store.ItemAbsPath(second)); err != nil {
		t.Fatalf("删除第二张测试原图失败: %v", err)
	}
	if _, err := store.SaveCollectionGroupToAsset(first.ID, mount.UID); err == nil {
		t.Fatal("B3 回归失败：组内存在缺失媒体文件时必须失败关闭，绝不能静默丢弃组成员")
	}
}

func TestM5ReviewB4TextMultiMemberGroupWritesRelationsForAllMembers(t *testing.T) {
	store := m5OpenHubStore(t)
	mount := m5AddWritableMount(t, store, "归档目录")

	// 同推文 URL 的两条无本地媒体收藏成员（同一组卡）
	m1, err := store.CreateCollectionNote("多成员纯文帖 1", "第一段帖子正文", "https://x.com/alice/status/88887777", []string{"同步"})
	if err != nil {
		t.Fatal(err)
	}
	m2, err := store.CreateCollectionNote("多成员纯文帖 2", "第二段补充正文", "https://x.com/alice/status/88887777", []string{"同步"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := store.SaveCollectionGroupToAsset(m1.ID, mount.UID)
	if err != nil {
		t.Fatalf("纯文多成员组转存失败: %v", err)
	}
	if len(res.CreatedItems) != 1 || res.RelationCount != 2 {
		t.Fatalf("应生成 1 份 Markdown 并为全部 2 个成员写入 saved_from 血缘: items=%d rels=%d", len(res.CreatedItems), res.RelationCount)
	}
	for _, orig := range []model.AssetItem{m1, m2} {
		uids, err := store.SavedAssetUIDsForSource(orig.UID)
		if err != nil || len(uids) != 1 || uids[0] != res.CreatedItems[0].UID {
			t.Fatalf("B4 回归失败：成员 %s 未记录已转存血缘: uids=%v err=%v", orig.UID, uids, err)
		}
	}
}

func TestM5CollectionSaveRejectsReadOnlyOrSystemTarget(t *testing.T) {
	store := m5OpenHubStore(t)
	mount := m5AddWritableMount(t, store, "只读目标")

	note, err := store.CreateCollectionNote("只读拒绝", "正文内容", "", nil)
	if err != nil {
		t.Fatalf("创建收藏速记失败: %v", err)
	}
	if _, err := store.SaveCollectionGroupToAsset("a-999999", mount.UID); err == nil {
		t.Fatal("不存在的收藏条目必须拒绝转存")
	}
	if err := store.UpdateMountCapability(mount.UID, model.MountCapabilityReadOnly); err != nil {
		t.Fatalf("设置只读权限失败: %v", err)
	}
	if _, err := store.SaveCollectionGroupToAsset(note.ID, mount.UID); err == nil || !strings.Contains(err.Error(), "只读") {
		t.Fatalf("只读挂载必须拒绝转存，实际 err=%v", err)
	}
	entries, err := os.ReadDir(mount.RootPath)
	if err != nil {
		t.Fatalf("读取只读目录失败: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("只读挂载被拒绝后绝不能留下文件，实际 %d 个", len(entries))
	}
	if _, ok := store.ItemByUID(note.UID); !ok {
		t.Fatal("被拒绝的转存绝不能删除原收藏条目")
	}

	collectionsMount, ok := store.CollectionsMount()
	if !ok {
		t.Fatal("应存在内置收藏夹媒体挂载")
	}
	if _, err := store.SaveCollectionGroupToAsset(note.ID, collectionsMount.UID); err == nil {
		t.Fatal("内置收藏夹媒体目录不能作为转存目标")
	}
}

func TestM5CollectionExportMarkdownAndMetadataJSON(t *testing.T) {
	store := m5OpenHubStore(t)
	mount := m5AddWritableMount(t, store, "导出目标")

	note, err := store.CreateCollectionNote("导出笔记", "导出正文", "https://example.com/a", []string{"导出"})
	if err != nil {
		t.Fatalf("创建导出用收藏笔记失败: %v", err)
	}
	image := m5AddCollectionImage(t, store, "导出图片", "m5-export.png", "https://x.com/u/status/555", "图片备注")
	store.AddTag(image.ID, "导出图")
	m5MergeExternalMeta(t, store, image.UID, map[string]any{
		"text":          "图片推文正文",
		"author_name":   "Pic",
		"author_handle": "pic",
	})
	if _, err := store.SaveCollectionGroupToAsset(note.ID, mount.UID); err != nil {
		t.Fatalf("导出前转存收藏笔记失败: %v", err)
	}

	outDir := t.TempDir()
	mdPath := filepath.Join(outDir, "collections.md")
	mdResult, err := store.ExportCollectionsMarkdown(mdPath)
	if err != nil {
		t.Fatalf("导出收藏夹 Markdown 失败: %v", err)
	}
	if mdResult.OutputPath != mdPath {
		t.Fatalf("Markdown 导出路径不符: got=%q want=%q", mdResult.OutputPath, mdPath)
	}
	if mdResult.GroupCount != 2 || mdResult.ItemCount != 2 {
		t.Fatalf("收藏夹 Markdown 统计不符: groups=%d items=%d", mdResult.GroupCount, mdResult.ItemCount)
	}
	mdBytes, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("读取导出的 Markdown 失败: %v", err)
	}
	if mdResult.BytesWritten != int64(len(mdBytes)) {
		t.Fatalf("Markdown 写入字节数不符: got=%d want=%d", mdResult.BytesWritten, len(mdBytes))
	}
	mdContent := string(mdBytes)
	for _, want := range []string{
		"# AsseTry 收藏夹导出",
		"## 导出笔记",
		"- 来源：https://example.com/a",
		"导出正文",
		"## 导出图片",
		"- 作者：Pic (@pic)",
		"图片推文正文",
		"图片备注",
		"m5-export.png",
		"已转存",
	} {
		if !strings.Contains(mdContent, want) {
			t.Fatalf("导出的 Markdown 缺少内容 %q，实际:\n%s", want, mdContent)
		}
	}

	jsonPath := filepath.Join(outDir, "metadata.json")
	metaResult, err := store.ExportLibraryMetadataJSON(jsonPath)
	if err != nil {
		t.Fatalf("导出元数据 JSON 失败: %v", err)
	}
	if metaResult.OutputPath != jsonPath {
		t.Fatalf("元数据导出路径不符: got=%q want=%q", metaResult.OutputPath, jsonPath)
	}
	if metaResult.MountCount != len(store.Mounts()) {
		t.Fatalf("元数据挂载数不符: got=%d want=%d", metaResult.MountCount, len(store.Mounts()))
	}
	if metaResult.ItemCount != len(store.Items()) {
		t.Fatalf("元数据条目数不符: got=%d want=%d", metaResult.ItemCount, len(store.Items()))
	}
	if metaResult.RelationCount != 1 {
		t.Fatalf("元数据血缘数不符: got=%d want=1", metaResult.RelationCount)
	}
	jsonBytes, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("读取导出的元数据 JSON 失败: %v", err)
	}
	if metaResult.BytesWritten != int64(len(jsonBytes)) {
		t.Fatalf("元数据写入字节数不符: got=%d want=%d", metaResult.BytesWritten, len(jsonBytes))
	}

	var doc struct {
		ExportedAt string           `json:"exported_at"`
		LibraryUID string           `json:"library_uid"`
		HubMode    bool             `json:"hub_mode"`
		Mounts     []map[string]any `json:"mounts"`
		Items      []map[string]any `json:"items"`
		Relations  []map[string]any `json:"relations"`
	}
	if err := json.Unmarshal(jsonBytes, &doc); err != nil {
		t.Fatalf("解析元数据 JSON 失败: %v", err)
	}
	if doc.ExportedAt == "" || doc.LibraryUID != store.LibraryUID() || !doc.HubMode {
		t.Fatalf("元数据顶层字段不符: %+v", doc)
	}
	if len(doc.Mounts) != len(store.Mounts()) || len(doc.Items) != len(store.Items()) || len(doc.Relations) != 1 {
		t.Fatalf("元数据集合长度不符: mounts=%d items=%d relations=%d", len(doc.Mounts), len(doc.Items), len(doc.Relations))
	}
	if kind := doc.Relations[0]["kind"]; kind != string(model.RelationSavedFrom) {
		t.Fatalf("元数据血缘类型不符: %v", kind)
	}
	foundSavedAsset := false
	for _, item := range doc.Items {
		if item["space"] == string(model.ItemSpaceMount) && item["asset_tier"] == string(model.AssetTierSource) && item["tier_locked"] == false {
			foundSavedAsset = true
			if item["mount_uid"] != mount.UID {
				t.Fatalf("转存资产的 mount_uid 不符: %v", item["mount_uid"])
			}
		}
	}
	if !foundSavedAsset {
		t.Fatalf("元数据应包含转存资产条目: %#v", doc.Items)
	}

	loweredJSON := strings.ToLower(string(jsonBytes))
	for _, forbidden := range []string{"api_key", "apikey", "authorization", "pairing_token"} {
		if strings.Contains(loweredJSON, forbidden) {
			t.Fatalf("元数据 JSON 绝不能包含任何密钥或配对凭证字段: %s", forbidden)
		}
	}

	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatalf("读取导出目录失败: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".assetry-export-") {
			t.Fatalf("原子写入后不应残留临时文件: %s", entry.Name())
		}
	}

	if _, err := store.ExportCollectionsMarkdown(""); err == nil {
		t.Fatal("空导出路径必须被拒绝")
	}
	if _, err := store.ExportLibraryMetadataJSON(outDir); err == nil {
		t.Fatal("导出目标为文件夹时必须被拒绝")
	}
}

func TestM5CollectionResolveWritableDropMount(t *testing.T) {
	store := m5OpenHubStore(t)
	inbox, ok := store.InboxMount()
	if !ok {
		t.Fatal("应存在内置收件箱挂载")
	}
	mount := m5AddWritableMount(t, store, "落点文件夹")

	if got, ok := store.ResolveWritableDropMount(mount.UID); !ok || got.UID != mount.UID {
		t.Fatalf("应优先返回自定义可写挂载: got=%+v ok=%v", got, ok)
	}
	if got, ok := store.ResolveWritableDropMount(""); !ok || got.UID != inbox.UID {
		t.Fatalf("未指定落点时应回落内置收件箱: got=%+v ok=%v", got, ok)
	}
	if got, ok := store.ResolveWritableDropMount("not-a-ulid"); !ok || got.UID != inbox.UID {
		t.Fatalf("非法挂载 UID 应回落内置收件箱: got=%+v ok=%v", got, ok)
	}
	collectionsMount, ok := store.CollectionsMount()
	if !ok {
		t.Fatal("应存在内置收藏夹媒体挂载")
	}
	if got, ok := store.ResolveWritableDropMount(collectionsMount.UID); !ok || got.UID != inbox.UID {
		t.Fatalf("内置收藏夹媒体目录不能作为落点，应回落收件箱: got=%+v ok=%v", got, ok)
	}

	if err := store.UpdateMountCapability(mount.UID, model.MountCapabilityReadOnly); err != nil {
		t.Fatalf("设置只读权限失败: %v", err)
	}
	if got, ok := store.ResolveWritableDropMount(mount.UID); !ok || got.UID != inbox.UID {
		t.Fatalf("只读挂载应回落内置收件箱: got=%+v ok=%v", got, ok)
	}
	if err := store.UpdateMountCapability(mount.UID, model.MountCapabilityReadWrite); err != nil {
		t.Fatalf("恢复可写权限失败: %v", err)
	}
	if err := os.RemoveAll(mount.RootPath); err != nil {
		t.Fatalf("移除测试挂载目录失败: %v", err)
	}
	store.RefreshMountOnlineStates()
	if got, ok := store.ResolveWritableDropMount(mount.UID); !ok || got.UID != inbox.UID {
		t.Fatalf("离线挂载应回落内置收件箱: got=%+v ok=%v", got, ok)
	}

	if err := store.UpdateMountCapability(inbox.UID, model.MountCapabilityReadOnly); err != nil {
		t.Fatalf("设置收件箱只读失败: %v", err)
	}
	if _, ok := store.ResolveWritableDropMount(""); ok {
		t.Fatal("内置收件箱也不可写时不得返回不可落点的挂载")
	}
}
