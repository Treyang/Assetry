package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/model"
)

func triageItemIDs(items []model.AssetItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

func containsID(ids []string, id string) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

// setItemCreatedAtForTest 直接改 DB 创建时间并重载内存视图（分诊/重温按 CreatedAt 筛选）。
func setItemCreatedAtForTest(t *testing.T, store *LibraryStore, item model.AssetItem, at time.Time) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := store.db.Execute(ctx, `UPDATE items SET created_at = ? WHERE id = ?`, at.UnixMilli(), itemDBID(item)); err != nil {
		t.Fatalf("改 created_at 失败: %v", err)
	}
	if err := store.reloadItemsFromDB(); err != nil {
		t.Fatalf("重载条目失败: %v", err)
	}
}

func TestRediscoverDeterministicAndDismiss(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.Local)
	store.SetClock(func() time.Time { return now })

	var oldIDs []string
	for i := 0; i < 5; i++ {
		it, err := store.CreateMountMarkdown(f.research.UID, "", "旧资产", "# 旧\n", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetItemAssetTier(it.ID, model.AssetTierAsset); err != nil {
			t.Fatal(err)
		}
		setItemCreatedAtForTest(t, store, it, now.AddDate(0, 0, -40))
		oldIDs = append(oldIDs, it.ID)
	}
	recent, err := store.CreateMountMarkdown(f.research.UID, "", "新资产", "# 新\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetItemAssetTier(recent.ID, model.AssetTierAsset); err != nil {
		t.Fatal(err)
	}
	setItemCreatedAtForTest(t, store, recent, now.AddDate(0, 0, -10))

	first := triageItemIDs(store.RediscoverItems(now, 0))
	if len(first) != RediscoverDefaultLimit {
		t.Fatalf("默认应抽 3 条, got %v", first)
	}
	for _, id := range first {
		if !containsID(oldIDs, id) {
			t.Fatalf("重温应只抽 30 天前的资产, got %s", id)
		}
	}
	if containsID(first, recent.ID) {
		t.Fatal("10 天前的资产不应被重温")
	}
	// 同日确定性：重复调用顺序与成员完全一致。
	second := triageItemIDs(store.RediscoverItems(now, 0))
	if strings.Join(first, ",") != strings.Join(second, ",") {
		t.Fatalf("同日应确定性一致: %v vs %v", first, second)
	}
	// 关闭一条后它在 30 天内不再出现，其余补位。
	if err := store.DismissRediscover(first[0], now); err != nil {
		t.Fatal(err)
	}
	third := triageItemIDs(store.RediscoverItems(now, 10))
	if containsID(third, first[0]) {
		t.Fatal("已关闭的重温条目不应短期重现")
	}
	if len(third) != 4 {
		t.Fatalf("关闭后应剩 4 条候选, got %v", third)
	}
	// 上限钳制：limit=99 只按上限 10 取（现有候选 4 条）。
	if got := store.RediscoverItems(now, 99); len(got) != RediscoverMaxLimit && len(got) != 4 {
		t.Fatalf("limit 钳制异常: %d", len(got))
	}
}

func TestRediscoverWithoutTableReturnsEmptySafe(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.Local)
	store.SetClock(func() time.Time { return now })
	it, err := store.CreateMountMarkdown(f.research.UID, "", "无表旧资产", "# x\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	setItemCreatedAtForTest(t, store, it, now.AddDate(0, 0, -40))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := store.db.Execute(ctx, `DROP TABLE item_triage`); err != nil {
		t.Fatal(err)
	}
	if got := store.RediscoverItems(now, 3); got == nil {
		t.Fatal("无表时重温应安全返回空切片而非 nil")
	}
	if err := store.DismissRediscover(it.ID, now); err == nil || !strings.Contains(err.Error(), "item_triage") {
		t.Fatalf("无表关闭重温应明确报错: %v", err)
	}
}
