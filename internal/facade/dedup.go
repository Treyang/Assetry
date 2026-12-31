package facade

import (
	"assetry/internal/core"
	"context"
	"fmt"
)

// 031 精确去重（M1）门面：扫描、预览、合并、一键去重与可选 AI 同义整理。
// 所有写操作统一走 mutateStoreVal，成功后通知前端刷新；未配置 AI 模型时零网络请求。

func duplicateItemDTO(item core.DedupItem) DuplicateItemDTO {
	return DuplicateItemDTO{
		ID: item.Item.ID, UID: item.Item.UID, Title: item.Item.Title, Ext: item.Item.Ext,
		Storage: item.Item.Storage, MountUID: item.Item.MountUID, MountName: item.MountName,
		RelPath: item.Item.RelativePath, SizeBytes: item.Item.SizeBytes, CreatedAt: formatTime(item.Item.CreatedAt),
		InPlace: item.InPlace, Protected: item.Protected, ProtectedReason: item.ProtectedReason,
		TreePinned: item.TreePinned, HasRelations: item.HasRelations, TagCount: item.TagCount,
		HasNote: item.NoteRunes > 0, OCRReady: item.OCRReady, NeedsInPlaceConfirm: item.NeedsInPlaceConfirm,
	}
}

// ScanDuplicates 两阶段扫描资产库精确重复（收藏夹与截屏永不进入）。
func (s *Service) ScanDuplicates(ctx context.Context) (DuplicateScanDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (DuplicateScanDTO, error) {
		scan, err := st.ScanExactDuplicates()
		if err != nil {
			return DuplicateScanDTO{}, err
		}
		out := DuplicateScanDTO{
			Groups: make([]DuplicateGroupDTO, 0, len(scan.Groups)), GroupCount: len(scan.Groups),
			Scanned: scan.Scanned, Hashed: scan.Hashed, Skipped: scan.Skipped, CanScan: !st.IsLibraryReadOnly,
		}
		for _, group := range scan.Groups {
			dto := DuplicateGroupDTO{
				SHA256: group.SHA256, SizeBytes: group.SizeBytes, Items: make([]DuplicateItemDTO, 0, len(group.Items)),
				RecommendedKeepUID: group.RecommendedKeepUID, KeepLockedUID: group.KeepLockedUID,
				ProtectedOnly: group.ProtectedOnly, SafeToBulkMerge: group.SafeToBulkMerge,
				RemovableCount: group.RemovableCount, RemovableBytes: group.RemovableBytes,
			}
			for _, item := range group.Items {
				dto.Items = append(dto.Items, duplicateItemDTO(item))
			}
			out.Groups = append(out.Groups, dto)
			out.RemovableCount += group.RemovableCount
			out.RemovableBytes += group.RemovableBytes
			if group.SafeToBulkMerge {
				out.SafeGroupCount++
			}
		}
		return out, nil
	})
}

// DuplicatesBadge 只统计已知 sha256 相同的组数，供侧栏角标使用（不做补算，启动零开销）。
func (s *Service) DuplicatesBadge(ctx context.Context) (DuplicateBadgeDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (DuplicateBadgeDTO, error) {
		return DuplicateBadgeDTO{Groups: st.CountKnownDuplicateGroups()}, nil
	})
}

// PreviewDuplicateMerge 预览一次合并的标签并集、备注增量合并与需二次确认项，不写库。
func (s *Service) PreviewDuplicateMerge(ctx context.Context, req DuplicateMergePreviewRequest) (DuplicateMergePreviewDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (DuplicateMergePreviewDTO, error) {
		plan, err := st.PreviewDuplicateMerge(req.KeepID, req.RemoveIDs)
		if err != nil {
			return DuplicateMergePreviewDTO{}, err
		}
		removeIDs := make([]string, 0, len(plan.Remove))
		for _, item := range plan.Remove {
			removeIDs = append(removeIDs, item.Item.ID)
		}
		return DuplicateMergePreviewDTO{
			KeepID: plan.Keep.Item.ID, KeepUID: plan.Keep.Item.UID, KeepTitle: plan.Keep.Item.Title,
			RemoveIDs: removeIDs, RemoveCount: len(removeIDs), RemoveBytes: plan.RemoveBytes,
			MergedTags: plan.MergedTags, AddedTags: plan.AddedTags, MergedNote: plan.MergedNote,
			NoteChanged: plan.NoteChanged, AppendedSources: plan.AppendedSources,
			Relations: plan.Relations, RequiresInPlaceConfirm: plan.RequiresInPlaceConfirm,
			CanMerge: plan.CanMerge, Problem: plan.Problem,
		}, nil
	})
}

// MergeDuplicateGroup 把副本移入系统废纸篓后落库标签并集、备注增量合并与血缘改挂；支持 ⌘Z 撤回。
func (s *Service) MergeDuplicateGroup(ctx context.Context, req DuplicateMergeRequest) (DuplicateMergeResultDTO, error) {
	return mutateStoreVal(s, ctx, "dedup:merge", func(st *core.LibraryStore) (DuplicateMergeResultDTO, error) {
		result, err := st.MergeDuplicateGroup(core.DuplicateMergeRequest{
			KeepID: req.KeepID, RemoveIDs: req.RemoveIDs, ConfirmInPlace: req.ConfirmInPlace, NoteOverride: req.NoteOverride,
		})
		if err != nil {
			return DuplicateMergeResultDTO{}, err
		}
		return DuplicateMergeResultDTO{
			Status: result.Status, Message: result.Message, KeepID: result.KeepID, Removed: result.Removed,
			CanUndo: result.CanUndo, MergedTags: result.MergedTags, MergedNote: result.MergedNote,
		}, nil
	})
}

// BatchMergeSafeDuplicates 一键去重（安全项）：跳过受保护组与含库内原文件的组。
func (s *Service) BatchMergeSafeDuplicates(ctx context.Context) (BatchMergeDuplicatesResultDTO, error) {
	return mutateStoreVal(s, ctx, "dedup:batch-merge", func(st *core.LibraryStore) (BatchMergeDuplicatesResultDTO, error) {
		result, err := st.MergeSafeDuplicates()
		if err != nil {
			return BatchMergeDuplicatesResultDTO{}, err
		}
		return BatchMergeDuplicatesResultDTO{
			Groups: result.Groups, Removed: result.Removed, Bytes: result.Bytes,
			Skipped: result.Skipped, CanUndo: result.CanUndo, Message: result.Message,
		}, nil
	})
}

// AIMergeDuplicateNotes 只在用户显式点击且已配置可用模型时调用，返回可预览的合并备注。
func (s *Service) AIMergeDuplicateNotes(ctx context.Context, req DuplicateAINoteRequest) (DuplicateAINoteDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (DuplicateAINoteDTO, error) {
		result, err := st.AIMergeDuplicateNotes(ctx, req.KeepID, req.RemoveIDs)
		if err != nil {
			return DuplicateAINoteDTO{}, fmt.Errorf("AI 整理重复意思失败：%w", err)
		}
		return DuplicateAINoteDTO{Note: result.Note, Model: result.Model}, nil
	})
}
