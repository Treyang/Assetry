package facade

import (
	"assetry/internal/core"
	"context"
	"fmt"
	"time"
)

func (s *Service) PreviewExpiredScreenshots(ctx context.Context, req ScreenshotCleanupPreviewRequest) (ScreenshotCleanupPreviewDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (ScreenshotCleanupPreviewDTO, error) {
		plan, err := pick(req.CutoffMs > 0, func() (core.ScreenshotCleanupPlan, error) {
			return st.PreviewExpiredScreenshotsBefore(time.UnixMilli(req.CutoffMs), req.MonthsAgo)
		}, func() (core.ScreenshotCleanupPlan, error) { return st.PreviewExpiredScreenshots(req.MonthsAgo) })()
		if err != nil {
			return ScreenshotCleanupPreviewDTO{}, err
		}
		items := make([]ScreenshotItemDTO, len(plan.Items))
		for i, it := range plan.Items {
			items[i] = ScreenshotItemDTO{ID: it.ID, UID: it.UID, Title: it.Title, Ext: it.Ext, SizeBytes: it.SizeBytes, CreatedAt: formatTime(it.CreatedAt)}
		}
		return ScreenshotCleanupPreviewDTO{MonthsAgo: plan.MonthsAgo, Cutoff: formatTime(plan.Cutoff), Count: len(items), Skipped: plan.Skipped, SizeBytes: plan.SizeBytes, Items: items, CanCleanup: !st.IsLibraryReadOnly && len(items) > 0}, nil
	})
}
func (s *Service) CleanupExpiredScreenshots(ctx context.Context, req ScreenshotCleanupPreviewRequest) (ScreenshotCleanupResultDTO, error) {
	return mutateStoreVal(s, ctx, "screenshot:cleanup", func(st *core.LibraryStore) (ScreenshotCleanupResultDTO, error) {
		r, err := pick(req.CutoffMs > 0, func() (core.ScreenshotCleanupResult, error) {
			return st.CleanupExpiredScreenshotsBefore(time.UnixMilli(req.CutoffMs), req.MonthsAgo)
		}, func() (core.ScreenshotCleanupResult, error) { return st.CleanupExpiredScreenshots(req.MonthsAgo) })()
		return ScreenshotCleanupResultDTO{Deleted: r.Deleted, Skipped: r.Skipped, SizeBytes: r.SizeBytes, CanUndo: r.CanUndo, Message: r.Message}, err
	})
}
func (s *Service) MoveScreenshotsToLibrary(ctx context.Context, req MoveScreenshotsRequest) (MoveScreenshotsResultDTO, error) {
	return mutateStoreVal(s, ctx, "screenshot:move-to-library", func(st *core.LibraryStore) (MoveScreenshotsResultDTO, error) {
		if len(req.ItemIDs) == 0 {
			return MoveScreenshotsResultDTO{}, fmt.Errorf("请选择要移入「全部」的截屏")
		}
		moved, err := st.MoveScreenshotsToLibrary(req.ItemIDs)
		if err != nil {
			return pick(moved > 0, MoveScreenshotsResultDTO{Moved: moved, Message: err.Error()}, MoveScreenshotsResultDTO{}), pick(moved > 0, error(nil), err)
		}
		return MoveScreenshotsResultDTO{Moved: moved, Message: fmt.Sprintf("已把 %d 张截屏移入「全部」", moved)}, nil
	})
}
