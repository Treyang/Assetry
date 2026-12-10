package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"
	"time"

	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

// 018 M3 待整理分诊与 Rediscover 重温：全部状态只写 hub.sqlite 的 item_triage 派生表（V6），
// 绝不往用户挂载目录写任何文件。读写均在主线程调用（Facade 经 dispatchMain 串行）。
const (
	TriageQueueDefaultLimit = 100
	TriageQueueMaxLimit     = 500
	RediscoverDefaultLimit  = 3
	RediscoverMaxLimit      = 10
	TriageDefaultSnoozeDays = 3
)

type triageRowState struct {
	snoozeUntil    int64
	rediscoveredAt int64
}

func (s *LibraryStore) triageNow() time.Time {
	if s != nil && s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

func normalizeTriageLimit(limit, def, maxLimit int) int {
	if limit <= 0 {
		return def
	}
	if limit > maxLimit {
		return maxLimit
	}
	return limit
}

// triageTableReady 判断 V6 派生表是否可用（旧 V5 只读库无表时返回 false，绝不报错）。
func (s *LibraryStore) triageTableReady(ctx context.Context) bool {
	if s == nil || s.db == nil {
		return false
	}
	cols, err := schema.TableColumns(ctx, s.db, "item_triage")
	if err != nil {
		return false
	}
	return cols["snooze_until"] && cols["rediscovered_at"] && cols["item_id"]
}

func (s *LibraryStore) readTriageStates(ctx context.Context, dbIDs []int64) map[int64]triageRowState {
	out := make(map[int64]triageRowState, len(dbIDs))
	if s == nil || s.db == nil || len(dbIDs) == 0 {
		return out
	}
	ph, args := inPlaceholdersArgs(dbIDs)
	rows, err := s.db.Query(ctx, `SELECT item_id, COALESCE(snooze_until, 0), COALESCE(rediscovered_at, 0) FROM item_triage WHERE item_id IN (`+ph+`)`, args...)
	if err != nil {
		return out
	}
	for _, row := range rows.Values {
		if len(row) < 3 {
			continue
		}
		dbID, ok := row[0].(int64)
		if !ok || dbID <= 0 {
			continue
		}
		out[dbID] = triageRowState{snoozeUntil: rowInt(row, 1), rediscoveredAt: rowInt(row, 2)}
	}
	return out
}

func (s *LibraryStore) readDeletedDBIDs(ctx context.Context) map[int64]bool {
	out := make(map[int64]bool)
	if s == nil || s.db == nil {
		return out
	}
	rows, err := s.db.Query(ctx, `SELECT id FROM items WHERE deleted_at IS NOT NULL AND deleted_at <> 0`)
	if err != nil {
		return out
	}
	for _, row := range rows.Values {
		if id, ok := row[0].(int64); ok && id > 0 {
			out[id] = true
		}
	}
	return out
}

// TriageQueue 返回待整理队列：空间非 collection、层级为 source 且未锁定、未删除未缺失、
// 且延后到期（snooze_until <= now）的条目，按创建时间倒序。旧库无 item_triage 表时按内存状态返回（不报错）。
func (s *LibraryStore) TriageQueue(now time.Time, limit int) []model.AssetItem {
	if s == nil || len(s.baseItems) == 0 {
		return nil
	}
	if now.IsZero() {
		now = s.triageNow()
	}
	nowMs := now.UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	hasDB := s.db != nil
	tableReady := hasDB && s.triageTableReady(ctx)
	var dbIDs []int64
	if hasDB {
		dbIDs = make([]int64, 0, len(s.baseItems))
		for _, item := range s.baseItems {
			if id := itemDBID(item); id > 0 {
				dbIDs = append(dbIDs, id)
			}
		}
	}
	var states map[int64]triageRowState
	var deleted map[int64]bool
	if tableReady {
		states = s.readTriageStates(ctx, dbIDs)
	}
	if hasDB {
		deleted = s.readDeletedDBIDs(ctx)
	}
	out := make([]model.AssetItem, 0)
	for _, item := range s.baseItems {
		space := item.Space
		if space == model.ItemSpaceCollection {
			continue
		}
		if item.AssetTier != model.AssetTierSource || item.TierLocked {
			continue
		}
		if item.FileHealth.Missing {
			continue
		}
		dbID := itemDBID(item)
		if deleted[dbID] {
			continue
		}
		if st, ok := states[dbID]; ok && st.snoozeUntil > nowMs {
			continue
		}
		out = append(out, cloneItem(item))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return parseDBID(out[i].ID) > parseDBID(out[j].ID)
	})
	lim := normalizeTriageLimit(limit, TriageQueueDefaultLimit, TriageQueueMaxLimit)
	if len(out) > lim {
		out = out[:lim]
	}
	return out
}

// resolveTriageItemIDs 把外部传入的条目 ID（可为组卡封面 ID / UID）展开为实际成员条目 ID 并去重。
func (s *LibraryStore) resolveTriageItemIDs(itemIDs []string) []string {
	if s == nil || len(itemIDs) == 0 {
		return nil
	}
	out := make([]string, 0, len(itemIDs))
	seen := make(map[string]bool)
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, id := range s.expandBatchItemIDs(itemIDs) {
		add(id)
	}
	for _, raw := range itemIDs {
		key := strings.TrimSpace(raw)
		if key == "" {
			continue
		}
		if item, ok := s.ItemByUID(key); ok {
			add(item.ID)
		}
	}
	return out
}

func (s *LibraryStore) triageDBIDsFor(itemIDs []string) []int64 {
	resolved := s.resolveTriageItemIDs(itemIDs)
	dbIDs := make([]int64, 0, len(resolved))
	seen := make(map[int64]bool)
	for _, id := range resolved {
		item, ok := s.ItemByID(id)
		if !ok {
			continue
		}
		if dbID := itemDBID(item); dbID > 0 && !seen[dbID] {
			seen[dbID] = true
			dbIDs = append(dbIDs, dbID)
		}
	}
	return dbIDs
}

func (s *LibraryStore) writeTriageStates(dbIDs []int64, snoozeUntil int64, rediscoveredAt int64, preserveSnooze bool) error {
	nowMs := s.triageNow().UnixMilli()
	stmts := make([]sqlite.Statement, 0, len(dbIDs))
	for _, dbID := range dbIDs {
		if preserveSnooze {
			stmts = append(stmts, sqlite.Statement{
				SQL: `INSERT INTO item_triage (item_id, snooze_until, rediscovered_at, updated_at) VALUES (?, 0, ?, ?)
ON CONFLICT(item_id) DO UPDATE SET rediscovered_at = excluded.rediscovered_at, updated_at = excluded.updated_at`,
				Args: []any{dbID, rediscoveredAt, nowMs},
			})
		} else {
			stmts = append(stmts, sqlite.Statement{
				SQL: `INSERT INTO item_triage (item_id, snooze_until, rediscovered_at, updated_at) VALUES (?, ?, 0, ?)
ON CONFLICT(item_id) DO UPDATE SET snooze_until = excluded.snooze_until, updated_at = excluded.updated_at`,
				Args: []any{dbID, snoozeUntil, nowMs},
			})
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("写入分诊状态失败: %w", err)
	}
	for _, dbID := range dbIDs {
		s.bumpItemRevision(dbItemID(dbID))
	}
	if len(dbIDs) > 0 {
		s.invalidateSearchCache()
	}
	return nil
}

func (s *LibraryStore) requireTriageWritable(action string) error {
	if err := s.requireDBWritable(action); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !s.triageTableReady(ctx) {
		return fmt.Errorf("当前数据库尚未建立分诊表（item_triage），无法%s；请先升级到 SQLite V6 指标库后重试", action)
	}
	return nil
}

// SnoozeItems 把条目延后 days 天（默认 3，允许 1..365）：单事务写入后推进修订号，返回实际写入数。
func (s *LibraryStore) SnoozeItems(itemIDs []string, days int) (int, error) {
	if days == 0 {
		days = TriageDefaultSnoozeDays
	}
	if days < 1 || days > 365 {
		return 0, fmt.Errorf("延后天数必须在 1 到 365 之间（当前 %d）", days)
	}
	if err := s.requireTriageWritable("延后条目"); err != nil {
		return 0, err
	}
	dbIDs := s.triageDBIDsFor(itemIDs)
	if len(dbIDs) == 0 {
		return 0, nil
	}
	snoozeUntil := s.triageNow().Add(time.Duration(days) * 24 * time.Hour).UnixMilli()
	if err := s.writeTriageStates(dbIDs, snoozeUntil, 0, false); err != nil {
		return 0, err
	}
	return len(dbIDs), nil
}

// UnsnoozeItems 清零整批条目的延后时间（供前端 Cmd+Z 一次撤回整批延后）：单事务写入，返回实际写入数。
func (s *LibraryStore) UnsnoozeItems(itemIDs []string) (int, error) {
	if err := s.requireTriageWritable("撤销延后"); err != nil {
		return 0, err
	}
	dbIDs := s.triageDBIDsFor(itemIDs)
	if len(dbIDs) == 0 {
		return 0, nil
	}
	if err := s.writeTriageStates(dbIDs, 0, 0, false); err != nil {
		return 0, err
	}
	return len(dbIDs), nil
}

// RediscoverItems 基于「日期 + library_uid」确定性种子，从 30 天前的正式资产里确定性抽取重温条目：
// 同一天内多次调用结果与顺序完全一致；近 30 天内已被关闭（rediscovered_at）的条目不会重复出现。
func (s *LibraryStore) RediscoverItems(now time.Time, limit int) []model.AssetItem {
	if s == nil || len(s.baseItems) == 0 {
		return nil
	}
	if now.IsZero() {
		now = s.triageNow()
	}
	cutoff := now.AddDate(0, 0, -30)
	rediscoverCutoffMs := now.AddDate(0, 0, -30).UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	hasDB := s.db != nil
	tableReady := hasDB && s.triageTableReady(ctx)
	var dbIDs []int64
	if hasDB {
		dbIDs = make([]int64, 0, len(s.baseItems))
		for _, item := range s.baseItems {
			if id := itemDBID(item); id > 0 {
				dbIDs = append(dbIDs, id)
			}
		}
	}
	var states map[int64]triageRowState
	var deleted map[int64]bool
	if tableReady {
		states = s.readTriageStates(ctx, dbIDs)
	}
	if hasDB {
		deleted = s.readDeletedDBIDs(ctx)
	}
	type scored struct {
		item  model.AssetItem
		score [32]byte
	}
	candidates := make([]scored, 0)
	seed := now.Format("2006-01-02") + "|" + strings.TrimSpace(s.libraryUID)
	for _, item := range s.baseItems {
		if item.AssetTier != model.AssetTierAsset {
			continue
		}
		if item.FileHealth.Missing {
			continue
		}
		if item.CreatedAt.IsZero() || !item.CreatedAt.Before(cutoff) {
			continue
		}
		dbID := itemDBID(item)
		if deleted[dbID] {
			continue
		}
		if st, ok := states[dbID]; ok && st.rediscoveredAt > rediscoverCutoffMs {
			continue
		}
		key := firstNonEmpty(strings.TrimSpace(item.UID), item.ID)
		candidates = append(candidates, scored{item: cloneItem(item), score: sha256.Sum256([]byte(seed + "|" + key))})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if c := bytes.Compare(candidates[i].score[:], candidates[j].score[:]); c != 0 {
			return c < 0
		}
		if candidates[i].item.UID != candidates[j].item.UID {
			return candidates[i].item.UID < candidates[j].item.UID
		}
		return candidates[i].item.ID < candidates[j].item.ID
	})
	lim := normalizeTriageLimit(limit, RediscoverDefaultLimit, RediscoverMaxLimit)
	if len(candidates) > lim {
		candidates = candidates[:lim]
	}
	out := make([]model.AssetItem, 0, len(candidates))
	for _, c := range candidates {
		out = append(out, c.item)
	}
	return out
}

// DismissRediscover 记录一次重温关闭：写入 rediscovered_at 避免该条目在 30 天内重复出现。
func (s *LibraryStore) DismissRediscover(itemID string, now time.Time) error {
	key := strings.TrimSpace(itemID)
	if key == "" {
		return fmt.Errorf("关闭重温缺少条目标识")
	}
	item, ok := s.ItemByID(key)
	if !ok {
		item, ok = s.ItemByUID(key)
	}
	if !ok || item.ID == "" {
		return fmt.Errorf("找不到条目: %s", itemID)
	}
	if err := s.requireTriageWritable("关闭重温"); err != nil {
		return err
	}
	dbID := itemDBID(item)
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法记录重温关闭: %s", item.ID)
	}
	if now.IsZero() {
		now = s.triageNow()
	}
	return s.writeTriageStates([]int64{dbID}, 0, now.UnixMilli(), true)
}
