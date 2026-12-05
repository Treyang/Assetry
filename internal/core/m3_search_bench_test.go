package core

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"assetry/internal/core/identity"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

// TestM3Search10kItemsUnder50ms 验证 spec 014 M3 验收标准：
// 10,000 条真实 SQLite V4 + FTS5 条目下，两字中文关键词 + 6 大类 + 扩展名组合检索耗时 < 50 ms。
func TestM3Search10kItemsUnder50ms(t *testing.T) {
	hubDir := filepath.Join(t.TempDir(), "hub-10k")
	store := NewLibraryStore()
	t.Cleanup(func() { store.Close() })
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	inbox, ok := store.InboxMount()
	if !ok {
		t.Fatal("缺少内置收件箱挂载")
	}

	// 批量单事务灌入 10,000 条真实条目与 FTS5 索引（多种大类、扩展名与中文标题）
	const total = 10000
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	exts := []struct {
		kind model.AssetKind
		ext  string
	}{
		{model.AssetKindDoc, ".md"},
		{model.AssetKindPDF, ".pdf"},
		{model.AssetKindImage, ".png"},
		{model.AssetKindCode, ".go"},
		{model.AssetKindText, ".txt"},
	}

	nowMs := time.Now().UnixMilli()
	const batchSize = 500
	for start := 0; start < total; start += batchSize {
		end := min(start+batchSize, total)
		stmts := make([]sqlite.Statement, 0, (end-start)*2)
		for i := start; i < end; i++ {
			spec := exts[i%len(exts)]
			title := fmt.Sprintf("日常记录_%05d", i)
			if i%50 == 0 {
				title = fmt.Sprintf("设计系统规范_%05d", i)
			}
			uid := identity.NewULID(time.UnixMilli(nowMs + int64(i)))
			rel := fmt.Sprintf("item_%05d%s", i, spec.ext)
			stmts = append(stmts,
				sqlite.Statement{
					SQL: `INSERT INTO items (kind, storage, rel_path, name, ext, size, created_at, updated_at, missing, ocr_status, thumb_status, uid, mount_id, space, asset_tier, tier_locked)
VALUES (?, 'in_place', ?, ?, ?, 1024, ?, ?, 0, 'not_applicable', 'not_applicable', ?, ?, 'mount', 'asset', 0)`,
					Args: []any{string(spec.kind), rel, title, spec.ext, nowMs + int64(i), nowMs + int64(i), uid, inbox.ID},
				},
				sqlite.Statement{
					SQL:  `INSERT INTO items_fts(rowid, body) VALUES ((SELECT MAX(id) FROM items), ?)`,
					Args: []any{schema.BuildItemFTSBody(model.AssetItem{Title: title}, "")},
				},
			)
		}
		if _, err := store.db.Transaction(ctx, stmts); err != nil {
			t.Fatalf("灌入第 %d..%d 条失败: %v", start, end, err)
		}
	}
	if err := store.reloadItemsFromDB(); err != nil {
		t.Fatalf("重载 10k 条目失败: %v", err)
	}
	if len(store.Items()) != total {
		t.Fatalf("期望 10000 条条目，got=%d", len(store.Items()))
	}

	// 冷查询（清空缓存）：两字中文「设计」+ 大类「文档」+ 格式「.md」
	store.invalidateSearchCache()
	start := time.Now()
	hits := store.FilterItems(model.ItemQuery{
		Text:      "设计",
		Filter:    model.SidebarFilter{Kind: model.FilterAssets},
		KindGroup: model.KindGroupDocument,
		Exts:      []string{".md"},
	})
	elapsed := time.Since(start)
	t.Logf("10k 条目冷查询（两字中文 + 文档大类 + .md 格式）命中 %d 条，耗时 %v", len(hits), elapsed)

	if len(hits) != 200 {
		t.Fatalf("期望命中 200 条（每 50 条命中且 i%%5==0 均落 .md），实际=%d", len(hits))
	}
	if elapsed >= 50*time.Millisecond {
		t.Fatalf("10k 条目组合检索耗时 %v 超过 50ms 验收线", elapsed)
	}
}
