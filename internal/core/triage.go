package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

const (
	TriageQueueDefaultLimit = 100
	TriageQueueMaxLimit     = 500
	RediscoverDefaultLimit  = 3
	RediscoverMaxLimit      = 10
	TriageDefaultSnoozeDays = 3
)

type triageRowState struct{ snoozeUntil, rediscoveredAt int64 }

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
	return min(limit, maxLimit)
}

func (s *LibraryStore) triageTableReady(ctx context.Context) bool {
	if s == nil || s.db == nil {
		return false
	}
	cols, err := schema.TableColumns(ctx, s.db, "item_triage")
	return err == nil && cols["snooze_until"] && cols["rediscovered_at"] && cols["item_id"]
}

func (s *LibraryStore) readTriageAndDeleted(ctx context.Context) (map[int64]triageRowState, map[int64]bool) {
	states, deleted := make(map[int64]triageRowState), make(map[int64]bool)
	if s == nil || s.db == nil {
		return states, deleted
	}
	if s.triageTableReady(ctx) {
		rows, err := s.db.Query(ctx, `SELECT item_id, COALESCE(snooze_until,0), COALESCE(rediscovered_at,0) FROM item_triage`)
		if err != nil {
			log.Printf("assetry/triage: 读取分诊状态失败: %v", err)
		} else {
			for _, r := range rows.Values {
				if id := rowInt(r, 0); len(r) >= 3 && id > 0 {
					states[id] = triageRowState{rowInt(r, 1), rowInt(r, 2)}
				}
			}
		}
	}
	if rows, err := s.db.Query(ctx, `SELECT id FROM items WHERE deleted_at IS NOT NULL AND deleted_at <> 0`); err == nil {
		for _, r := range rows.Values {
			if id := rowInt(r, 0); id > 0 {
				deleted[id] = true
			}
		}
	}
	return states, deleted
}

func (s *LibraryStore) TriageQueue(now time.Time, limit int) []model.AssetItem {
	if s == nil || len(s.baseItems) == 0 {
		return nil
	}
	if now.IsZero() {
		now = s.triageNow()
	}
	nowMs := now.UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	states, deleted := s.readTriageAndDeleted(ctx)
	cancel()
	out := make([]model.AssetItem, 0)
	for _, item := range s.baseItems {
		if item.Space == model.ItemSpaceCollection || item.AssetTier != model.AssetTierSource || item.TierLocked || item.FileHealth.Missing {
			continue
		}
		dbID := itemDBID(item)
		if deleted[dbID] || states[dbID].snoozeUntil > nowMs {
			continue
		}
		out = append(out, cloneItem(item))
	}
	sortItemsBy(out, "newest")
	return out[:min(len(out), normalizeTriageLimit(limit, TriageQueueDefaultLimit, TriageQueueMaxLimit))]
}

func (s *LibraryStore) triageWritableDBIDsFor(itemIDs []string) ([]int64, error) {
	seenID, resolved := make(map[string]bool), make([]string, 0, len(itemIDs))
	add := func(id string) {
		if id != "" && !seenID[id] {
			seenID[id], resolved = true, append(resolved, id)
		}
	}
	for _, id := range s.expandBatchItemIDs(itemIDs) {
		add(id)
	}
	for _, raw := range itemIDs {
		if item, ok := s.ItemByUID(strings.TrimSpace(raw)); ok {
			add(item.ID)
		}
	}
	dbIDs, seenDB := make([]int64, 0, len(resolved)), make(map[int64]bool)
	for _, id := range resolved {
		item, ok := s.ItemByID(id)
		if !ok {
			continue
		}
		if err := s.checkItemMetadataWritable(item); err != nil {
			return nil, err
		}
		if dbID := itemDBID(item); dbID > 0 && !seenDB[dbID] {
			seenDB[dbID], dbIDs = true, append(dbIDs, dbID)
		}
	}
	return dbIDs, nil
}

func (s *LibraryStore) writeTriageStates(dbIDs []int64, snoozeUntil, rediscoveredAt int64, preserveSnooze bool) error {
	nowMs, stmts := s.triageNow().UnixMilli(), make([]sqlite.Statement, len(dbIDs))
	for i, dbID := range dbIDs {
		if preserveSnooze {
			stmts[i] = sqlite.Statement{SQL: `INSERT INTO item_triage (item_id, snooze_until, rediscovered_at, updated_at) VALUES (?, 0, ?, ?) ON CONFLICT(item_id) DO UPDATE SET rediscovered_at=excluded.rediscovered_at, updated_at=excluded.updated_at`, Args: []any{dbID, rediscoveredAt, nowMs}}
		} else {
			stmts[i] = sqlite.Statement{SQL: `INSERT INTO item_triage (item_id, snooze_until, rediscovered_at, updated_at) VALUES (?, ?, 0, ?) ON CONFLICT(item_id) DO UPDATE SET snooze_until=excluded.snooze_until, updated_at=excluded.updated_at`, Args: []any{dbID, snoozeUntil, nowMs}}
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
	dbIDs, err := s.triageWritableDBIDsFor(itemIDs)
	if err != nil || len(dbIDs) == 0 {
		return 0, err
	}
	if err := s.writeTriageStates(dbIDs, s.triageNow().Add(time.Duration(days)*24*time.Hour).UnixMilli(), 0, false); err != nil {
		return 0, err
	}
	return len(dbIDs), nil
}

func (s *LibraryStore) UnsnoozeItems(itemIDs []string) (int, error) {
	if err := s.requireTriageWritable("撤销延后"); err != nil {
		return 0, err
	}
	dbIDs, err := s.triageWritableDBIDsFor(itemIDs)
	if err != nil || len(dbIDs) == 0 {
		return 0, err
	}
	if err := s.writeTriageStates(dbIDs, 0, 0, false); err != nil {
		return 0, err
	}
	return len(dbIDs), nil
}

func (s *LibraryStore) RediscoverItems(now time.Time, limit int) []model.AssetItem {
	if s == nil || len(s.baseItems) == 0 {
		return nil
	}
	if now.IsZero() {
		now = s.triageNow()
	}
	cutoff := now.AddDate(0, 0, -30)
	cutoffMs := cutoff.UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	states, deleted := s.readTriageAndDeleted(ctx)
	cancel()
	type scored struct {
		item  model.AssetItem
		score [32]byte
	}
	var candidates []scored
	seed := now.Format("2006-01-02") + "|" + strings.TrimSpace(s.libraryUID)
	for _, item := range s.baseItems {
		if item.AssetTier != model.AssetTierAsset || item.FileHealth.Missing || item.CreatedAt.IsZero() || !item.CreatedAt.Before(cutoff) {
			continue
		}
		dbID := itemDBID(item)
		if deleted[dbID] || states[dbID].rediscoveredAt > cutoffMs {
			continue
		}
		candidates = append(candidates, scored{cloneItem(item), sha256.Sum256([]byte(seed + "|" + firstNonEmpty(strings.TrimSpace(item.UID), item.ID)))})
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
	candidates = candidates[:min(len(candidates), normalizeTriageLimit(limit, RediscoverDefaultLimit, RediscoverMaxLimit))]
	out := make([]model.AssetItem, len(candidates))
	for i, c := range candidates {
		out[i] = c.item
	}
	return out
}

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
	if err := s.checkItemMetadataWritable(item); err != nil {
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
