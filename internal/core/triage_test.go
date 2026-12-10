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

func TestTriageQueueFiltersAndSnoozeLifecycle(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	store.SetClock(func() time.Time { return now })

	srcA, err := store.CreateMountMarkdown(f.source.UID, "", "待整理甲", "# 甲\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	srcB, err := store.CreateMountMarkdown(f.source.UID, "", "待整理乙", "# 乙\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	asset, err := store.CreateMountMarkdown(f.research.UID, "", "正式资产", "# 资产\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	locked, err := store.CreateMountMarkdown(f.source.UID, "", "已锁定原始", "# 锁\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetItemAssetTier(locked.ID, model.AssetTierSource); err != nil {
		t.Fatal(err)
	}

	queue := store.TriageQueue(now, 0)
	ids := triageItemIDs(queue)
	if !containsID(ids, srcA.ID) || !containsID(ids, srcB.ID) {
		t.Fatalf("source 未锁定条目应都在队列: %v", ids)
	}
	if containsID(ids, asset.ID) {
		t.Fatal("asset 层条目不应进待整理队列")
	}
	if containsID(ids, locked.ID) {
		t.Fatal("tier_locked 条目不应进待整理队列（P 键标为正式并加锁后即出队）")
	}

	// Snooze 3 天：延后期间出队，到期后回来。
	n, err := store.SnoozeItems([]string{srcA.ID}, 3)
	if err != nil || n != 1 {
		t.Fatalf("SnoozeItems n=%d err=%v", n, err)
	}
	if containsID(triageItemIDs(store.TriageQueue(now, 0)), srcA.ID) {
		t.Fatal("延后 3 天内的条目不应出现在队列")
	}
	if !containsID(triageItemIDs(store.TriageQueue(now.Add(4*24*time.Hour), 0)), srcA.ID) {
		t.Fatal("延后到期后条目应重新出现在队列")
	}

	// 整批延后 + 整批单步撤回（Cmd+Z 语义）。
	if n, err = store.SnoozeItems([]string{srcA.ID, srcB.ID}, 7); err != nil || n != 2 {
		t.Fatalf("整批延后 n=%d err=%v", n, err)
	}
	if got := len(store.TriageQueue(now, 0)); got != 0 {
		t.Fatalf("整批延后后队列应为空, got %d", got)
	}
	if n, err = store.UnsnoozeItems([]string{srcA.ID, srcB.ID}); err != nil || n != 2 {
		t.Fatalf("整批撤回 n=%d err=%v", n, err)
	}
	queue = store.TriageQueue(now, 0)
	if len(queue) != 2 {
		t.Fatalf("撤回后两条都应回来, got %v", triageItemIDs(queue))
	}

	// days 缺省 3 天；非法天数拒绝且不写库。
	if _, err := store.SnoozeItems([]string{srcA.ID}, 366); err == nil {
		t.Fatal("366 天应拒绝")
	}
	if _, err := store.SnoozeItems([]string{srcA.ID}, -1); err == nil {
		t.Fatal("负天数应拒绝")
	}
	if n, err = store.SnoozeItems([]string{srcA.ID}, 0); err != nil || n != 1 {
		t.Fatalf("days=0 应按默认 3 天延后 n=%d err=%v", n, err)
	}
	if containsID(triageItemIDs(store.TriageQueue(now.Add(2*24*time.Hour), 0)), srcA.ID) {
		t.Fatal("默认延后 3 天未到不应出现")
	}
	if !containsID(triageItemIDs(store.TriageQueue(now.Add(3*24*time.Hour), 0)), srcA.ID) {
		t.Fatal("恰好到期（snooze_until <= now）应出现")
	}

	// limit 截断与缺失过滤。
	if got := store.TriageQueue(now.Add(4*24*time.Hour), 1); len(got) != 1 {
		t.Fatalf("limit=1 应截断为 1, got %d", len(got))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := store.db.Execute(ctx, `UPDATE items SET missing = 1 WHERE id = ?`, itemDBID(srcB)); err != nil {
		t.Fatal(err)
	}
	if err := store.reloadItemsFromDB(); err != nil {
		t.Fatal(err)
	}
	if containsID(triageItemIDs(store.TriageQueue(now.Add(4*24*time.Hour), 0)), srcB.ID) {
		t.Fatal("missing 条目不应出现在待整理队列")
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
		setItemCreatedAtForTest(t, store, it, now.AddDate(0, 0, -40))
		oldIDs = append(oldIDs, it.ID)
	}
	recent, err := store.CreateMountMarkdown(f.research.UID, "", "新资产", "# 新\n", nil)
	if err != nil {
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

func TestTriageQueueWithoutTableReturnsEmptySafe(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store
	src, err := store.CreateMountMarkdown(f.source.UID, "", "无表原始", "# x\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := store.db.Execute(ctx, `DROP TABLE item_triage`); err != nil {
		t.Fatal(err)
	}
	// 无表时队列按内存状态返回（不报错）：未延后信息时 source 条目仍在队列。
	queue := store.TriageQueue(time.Now(), 0)
	if !containsID(triageItemIDs(queue), src.ID) {
		t.Fatalf("无表时应按内存状态返回待整理条目, got %v", triageItemIDs(queue))
	}
	if _, err := store.SnoozeItems([]string{src.ID}, 3); err == nil || !strings.Contains(err.Error(), "分诊表") {
		t.Fatalf("无表写延后应明确报错: %v", err)
	}
	if got := store.RediscoverItems(time.Now(), 3); got == nil {
		t.Fatal("无表时重温应安全返回空而非 nil? got nil slice")
	}
	_ = model.AssetTierAsset
}

// TestTriageKeepAndUndoReturnsToQueue 验证分诊按 P 升为资产后撤回（unlock=true / locked=false），
// 条目恢复 tier_locked=false 并重新出现在待整理队列中（B5），同时只读挂载被后端拒绝延后（A7）。
func TestTriageKeepAndUndoReturnsToQueue(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	store.SetClock(func() time.Time { return now })

	src, err := store.CreateMountMarkdown(f.source.UID, "", "分诊撤回测试", "# x\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !containsID(triageItemIDs(store.TriageQueue(now, 0)), src.ID) {
		t.Fatal("初始未锁定 source 条目应在待整理队列")
	}
	// 按 P：升为资产并锁定归属。
	if err := store.SetItemsAssetTier([]string{src.ID}, model.AssetTierAsset); err != nil {
		t.Fatal(err)
	}
	if containsID(triageItemIDs(store.TriageQueue(now, 0)), src.ID) {
		t.Fatal("按 P 升为资产后应离开待整理队列")
	}
	// Cmd+Z 撤回：恢复 source 且解锁 tier_locked=false。
	if err := store.SetItemsAssetTierWithLock([]string{src.ID}, model.AssetTierSource, false); err != nil {
		t.Fatal(err)
	}
	after, ok := store.ItemByID(src.ID)
	if !ok || after.AssetTier != model.AssetTierSource || after.TierLocked {
		t.Fatalf("撤回后应恢复 source 且未锁定: ok=%v tier=%q locked=%v", ok, after.AssetTier, after.TierLocked)
	}
	if !containsID(triageItemIDs(store.TriageQueue(now, 0)), src.ID) {
		t.Fatal("撤回后条目必须重新回到待整理队列")
	}

	// A7：只读挂载上的条目后端必须拒绝 SnoozeItems。
	if err := store.UpdateMountCapability(f.source.UID, model.MountCapabilityReadOnly); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SnoozeItems([]string{src.ID}, 3); err == nil {
		t.Fatal("只读挂载条目应拒绝 SnoozeItems")
	}
}
