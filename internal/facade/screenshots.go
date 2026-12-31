package facade

import (
	"assetry/internal/core"
	"context"
	"fmt"
	"time"
)

// PreviewExpiredScreenshots 返回指定阈值下待清理的过期截屏预览（张数、逻辑大小与逐项列表），
// 已打过标签、写了备注、在资产树精选在用或有血缘引用的截屏只计入 Skipped。
func (s *Service) PreviewExpiredScreenshots(ctx context.Context, req ScreenshotCleanupPreviewRequest) (ScreenshotCleanupPreviewDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (ScreenshotCleanupPreviewDTO, error) {
		var plan core.ScreenshotCleanupPlan
		var err error
		if req.CutoffMs > 0 {
			plan, err = st.PreviewExpiredScreenshotsBefore(time.UnixMilli(req.CutoffMs), req.MonthsAgo)
		} else {
			plan, err = st.PreviewExpiredScreenshots(req.MonthsAgo)
		}
		if err != nil {
			return ScreenshotCleanupPreviewDTO{}, err
		}
		items := make([]ScreenshotItemDTO, 0, len(plan.Items))
		for _, item := range plan.Items {
			items = append(items, ScreenshotItemDTO{ID: item.ID, UID: item.UID, Title: item.Title, Ext: item.Ext, SizeBytes: item.SizeBytes, CreatedAt: formatTime(item.CreatedAt)})
		}
		return ScreenshotCleanupPreviewDTO{
			MonthsAgo: plan.MonthsAgo, Cutoff: formatTime(plan.Cutoff), Count: len(items), Skipped: plan.Skipped,
			SizeBytes: plan.SizeBytes, Items: items, CanCleanup: !st.IsLibraryReadOnly && len(items) > 0,
		}, nil
	})
}

// CleanupExpiredScreenshots 把预览里的过期截屏经既有废纸篓路径移入系统废纸篓，支持 Cmd+Z 单步撤回。
func (s *Service) CleanupExpiredScreenshots(ctx context.Context, req ScreenshotCleanupPreviewRequest) (ScreenshotCleanupResultDTO, error) {
	return mutateStoreVal(s, ctx, "screenshot:cleanup", func(st *core.LibraryStore) (ScreenshotCleanupResultDTO, error) {
		var result core.ScreenshotCleanupResult
		var err error
		if req.CutoffMs > 0 {
			result, err = st.CleanupExpiredScreenshotsBefore(time.UnixMilli(req.CutoffMs), req.MonthsAgo)
		} else {
			result, err = st.CleanupExpiredScreenshots(req.MonthsAgo)
		}
		if err != nil {
			return ScreenshotCleanupResultDTO{}, err
		}
		return ScreenshotCleanupResultDTO{Deleted: result.Deleted, Skipped: result.Skipped, SizeBytes: result.SizeBytes, CanUndo: result.CanUndo, Message: result.Message}, nil
	})
}

// MoveScreenshotsToLibrary 把单张或多选截屏正式移入「全部」（files/），保留 id、uid、标签、备注、
// OCR、缩略图与血缘关系，移入后不再出现在截屏区、也不会被过期清理命中。
func (s *Service) MoveScreenshotsToLibrary(ctx context.Context, req MoveScreenshotsRequest) (MoveScreenshotsResultDTO, error) {
	return mutateStoreVal(s, ctx, "screenshot:move-to-library", func(st *core.LibraryStore) (MoveScreenshotsResultDTO, error) {
		if len(req.ItemIDs) == 0 {
			return MoveScreenshotsResultDTO{}, fmt.Errorf("请选择要移入「全部」的截屏")
		}
		moved, err := st.MoveScreenshotsToLibrary(req.ItemIDs)
		if err != nil {
			// 部分成功时如实回报已移动张数与未完成原因，不把错误伪装成完整成功。
			if moved > 0 {
				return MoveScreenshotsResultDTO{Moved: moved, Message: err.Error()}, nil
			}
			return MoveScreenshotsResultDTO{}, err
		}
		return MoveScreenshotsResultDTO{Moved: moved, Message: fmt.Sprintf("已把 %d 张截屏移入「全部」", moved)}, nil
	})
}
