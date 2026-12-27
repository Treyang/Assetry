package core

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"assetry/internal/core/ai"
	"assetry/internal/core/identity"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

func setupAISummary10kStore(tb testing.TB, pendingCount int) *LibraryStore {
	tb.Helper()
	hubDir := filepath.Join(tb.TempDir(), "hub-ai-10k")
	store := NewLibraryStore()
	tb.Cleanup(func() { store.Close() })
	if err := store.OpenHub(hubDir); err != nil {
		tb.Fatalf("OpenHub 失败: %v", err)
	}
	inbox, ok := store.InboxMount()
	if !ok {
		tb.Fatal("缺少内置收件箱挂载")
	}

	cfgPath := filepath.Join(tb.TempDir(), "ai-config.json")
	store.SetAIConfigPath(cfgPath)
	if err := store.UpdateAIConfig(ai.AIConfig{
		Enabled:    true,
		BaseURL:    "http://127.0.0.1:11434/v1",
		Model:      "qwen2.5:7b",
		TimeoutSec: 15,
	}); err != nil {
		tb.Fatalf("保存 AI 配置失败: %v", err)
	}

	const total = 10000
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	nowMs := time.Now().UnixMilli()
	const batchSize = 500
	pendingStart := total - pendingCount
	for start := 0; start < total; start += batchSize {
		end := min(start+batchSize, total)
		stmts := make([]sqlite.Statement, 0, (end-start)*2)
		for i := start; i < end; i++ {
			title := fmt.Sprintf("素材_%05d", i)
			uid := identity.NewULID(time.UnixMilli(nowMs + int64(i)))
			rel := fmt.Sprintf("item_%05d.md", i)
			var extMeta string
			if i >= pendingStart {
				metaBytes, _ := json.Marshal(map[string]any{
					"source":          "x",
					"url":             fmt.Sprintf("https://x.com/demo/status/%d", 100000+i),
					"external_id":     fmt.Sprintf("tweet_%05d", i),
					"ai_title_status": aiTitleStatusPending,
				})
				extMeta = string(metaBytes)
			}
			stmts = append(stmts,
				sqlite.Statement{
					SQL: "INSERT INTO items (kind, storage, rel_path, name, ext, size, created_at, updated_at, missing, ocr_status, thumb_status, uid, mount_id, space, asset_tier, tier_locked, external_source, external_id, external_meta) VALUES ('doc', 'in_place', ?, ?, '.md', 512, ?, ?, 0, 'not_applicable', 'not_applicable', ?, ?, 'mount', 'asset', 0, ?, ?, ?)",
					Args: []any{rel, title, nowMs + int64(i), nowMs + int64(i), uid, inbox.ID, func() any {
						if i >= pendingStart {
							return model.ExternalSourceXBookmark
						}
						return nil
					}(), func() any {
						if i >= pendingStart {
							return fmt.Sprintf("tweet_%05d", i)
						}
						return nil
					}(), extMeta},
				},
				sqlite.Statement{
					SQL:  "INSERT INTO items_fts(rowid, body) VALUES ((SELECT MAX(id) FROM items), ?)",
					Args: []any{schema.BuildItemFTSBody(model.AssetItem{Title: title}, "")},
				},
			)
		}
		if _, err := store.db.Transaction(ctx, stmts); err != nil {
			tb.Fatalf("灌入第 %d..%d 条失败: %v", start, end, err)
		}
	}
	if err := store.reloadItemsFromDB(); err != nil {
		tb.Fatalf("重载 10k 条目失败: %v", err)
	}
	_ = store.ReadGroupsView()
	_ = store.MediaSnapshot()
	return store
}

func TestAISummaryQueuePerf10k(t *testing.T) {
	store := setupAISummary10kStore(t, 200)
	snapBefore := store.MediaSnapshot()
	if snapBefore == nil {
		t.Fatal("MediaSnapshot 不应为空")
	}

	const rounds = 20
	start := time.Now()
	for i := 0; i < rounds; i++ {
		job, ok, err := store.NextAISummaryJob()
		if err != nil || !ok {
			t.Fatalf("第 %d 轮 NextAISummaryJob 失败: ok=%v err=%v", i, ok, err)
		}
		group, gok := store.GroupForItem(job.ItemID)
		if !gok {
			t.Fatalf("第 %d 轮找不到组卡: %s", i, job.ItemID)
		}
		wantTitle := fmt.Sprintf("十倍优化标题_%02d", i)
		if err := store.applyAIGroupTitleAndSummary(group, wantTitle, "简洁中文概要", "qwen2.5:7b", false); err != nil {
			t.Fatalf("第 %d 轮 applyAIGroupTitleAndSummary 失败: %v", i, err)
		}
		updatedGroup, ok := store.GroupForItem(job.ItemID)
		if !ok || updatedGroup.Cover.Title != wantTitle || updatedGroup.Cover.AISummary != "简洁中文概要" {
			t.Fatalf("第 %d 轮 groupedCache 未原地同步: ok=%v title=%q summary=%q", i, ok, updatedGroup.Cover.Title, updatedGroup.Cover.AISummary)
		}
	}
	avg := time.Since(start) / rounds
	if avg >= time.Millisecond {
		t.Fatalf("10k 条目下 NextAISummaryJob+applyAIGroupTitleAndSummary 均耗时应 < 1ms，实际 %v", avg)
	}
	if store.MediaSnapshot() != snapBefore {
		t.Fatal("AI 标题/概要写回不应触发 MediaSnapshot 重建")
	}
	if store.groupIndexRev != store.searchRevision {
		t.Fatalf("AI 标题/概要写回后应保持 groupIndex 有效: groupIndexRev=%d searchRevision=%d", store.groupIndexRev, store.searchRevision)
	}
}

func TestPrepareAIActionInputBatchBodies(t *testing.T) {
	hubDir := filepath.Join(t.TempDir(), "hub-ai-batch")
	store := NewLibraryStore()
	t.Cleanup(func() { store.Close() })
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	inbox, ok := store.InboxMount()
	if !ok {
		t.Fatal("缺少收件箱挂载")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	nowMs := time.Now().UnixMilli()
	var ids []int64
	for i := 0; i < 3; i++ {
		uid := identity.NewULID(time.UnixMilli(nowMs + int64(i)))
		metaJSON, _ := json.Marshal(map[string]any{"url": "https://x.com/demo/status/888888", "tweet_id": "888888"})
		res, err := store.db.Execute(ctx,
			"INSERT INTO items (kind, storage, rel_path, name, ext, size, created_at, updated_at, missing, ocr_status, thumb_status, uid, mount_id, space, asset_tier, tier_locked, external_source, external_id, body, external_meta) VALUES ('doc', 'in_place', ?, ?, '.md', 128, ?, ?, 0, 'not_applicable', 'not_applicable', ?, ?, 'collections', 'asset', 0, ?, ?, ?, ?)",
			fmt.Sprintf("m%d.md", i), fmt.Sprintf("成员_%d", i), nowMs+int64(i), nowMs+int64(i), uid, inbox.ID, model.ExternalSourceXBookmark, fmt.Sprintf("888888#%d", i), fmt.Sprintf("批量正文内容_%d", i), string(metaJSON),
		)
		if err != nil {
			t.Fatalf("插入成员 %d 失败: %v", i, err)
		}
		ids = append(ids, res.LastInsertID)
	}
	if err := store.reloadItemsFromDB(); err != nil {
		t.Fatalf("重载失败: %v", err)
	}
	input, err := store.PrepareAIActionInput(dbItemID(ids[0]), "")
	if err != nil {
		t.Fatalf("PrepareAIActionInput 失败: %v", err)
	}
	for i := 0; i < 3; i++ {
		want := fmt.Sprintf("批量正文内容_%d", i)
		if !containsString(input.Text, want) {
			t.Fatalf("PrepareAIActionInput 缺少成员 %d 正文 %q，实际: %q", i, want, input.Text)
		}
	}
}

func containsString(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOfString(s, sub) >= 0)
}

func indexOfString(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func BenchmarkAISummary10k(b *testing.B) {
	store := setupAISummary10kStore(b, 500)
	b.ReportAllocs()
	b.ResetTimer()

	var pendingGroups []model.ItemGroup
	for _, g := range store.ReadGroupsView() {
		if model.IsCollectionGroup(g) {
			pendingGroups = append(pendingGroups, g)
		}
	}
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		job, ok, err := store.NextAISummaryJob()
		if err != nil {
			b.Fatalf("NextAISummaryJob 失败: %v", err)
		}
		if !ok {
			b.StopTimer()
			for _, g := range pendingGroups {
				if cur, found := store.GroupForItem(g.Cover.ID); found {
					_ = store.writeAIGroupMetaForce(cur, aiTitleStatusPending, "", "", false)
				}
			}
			b.StartTimer()
			job, ok, err = store.NextAISummaryJob()
			if err != nil || !ok {
				b.Fatalf("重置后 NextAISummaryJob 失败: ok=%v err=%v", ok, err)
			}
		}
		group, gok := store.GroupForItem(job.ItemID)
		if !gok {
			b.Fatalf("找不到组卡: %s", job.ItemID)
		}
		if err := store.applyAIGroupTitleAndSummary(group, fmt.Sprintf("AI 标题 %d", i), "简洁中文概要", "qwen2.5:7b", false); err != nil {
			b.Fatalf("applyAIGroupTitleAndSummary 失败: %v", err)
		}
	}
}
