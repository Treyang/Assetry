package facade

import (
	"assetry/internal/core"
	"context"
	"fmt"
)

// 031 精确去重（M1）门面：扫描、预览、合并、一键去重与可选 AI 同义整理。
// 所有写操作统一走 mutateStoreVal，成功后通知前端刷新；未配置 AI 模型时零网络请求。

func (s *Service) duplicateItemDTO(st *core.LibraryStore, item core.DedupItem) DuplicateItemDTO {
	sum := s.buildSummary(st, item.Item)
	return DuplicateItemDTO{
		ID: item.Item.ID, UID: item.Item.UID, Title: item.Item.Title, Ext: item.Item.Ext,
		Storage: item.Item.Storage, MountUID: item.Item.MountUID, MountName: item.MountName,
		RelPath: item.Item.RelativePath, SizeBytes: item.Item.SizeBytes, CreatedAt: formatTime(item.Item.CreatedAt),
		InPlace: item.InPlace, Protected: item.Protected, ProtectedReason: item.ProtectedReason,
		TreePinned: item.TreePinned, HasRelations: item.HasRelations, TagCount: item.TagCount,
		HasNote: item.NoteRunes > 0, OCRReady: item.OCRReady, NeedsInPlaceConfirm: item.NeedsInPlaceConfirm,
		ThumbURL: sum.ThumbURL, MediaURL: sum.MediaURL,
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
				dto.Items = append(dto.Items, s.duplicateItemDTO(st, item))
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

// DuplicatesBadge 汇总已知精确重复组 + 默认阈值视觉相似图组数，供侧栏角标与可点击态使用。
func (s *Service) DuplicatesBadge(ctx context.Context) (DuplicateBadgeDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (DuplicateBadgeDTO, error) {
		return DuplicateBadgeDTO{Groups: st.CountTotalDuplicateGroups()}, nil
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

// ---- 032 视觉相似图去重与 3D 建模弱提示（M2）门面 ----

func (s *Service) visualDuplicateItemDTO(st *core.LibraryStore, item core.VisualDedupItem) VisualDuplicateItemDTO {
	summary := s.buildSummary(st, item.Item)
	return VisualDuplicateItemDTO{
		ID: item.Item.ID, UID: item.Item.UID, Title: item.Item.Title, Ext: item.Item.Ext,
		Storage: item.Item.Storage, MountUID: item.Item.MountUID, MountName: item.MountName,
		RelPath: item.Item.RelativePath, SizeBytes: item.Item.SizeBytes, CreatedAt: formatTime(item.Item.CreatedAt),
		PixelWidth: item.PixelWidth, PixelHeight: item.PixelHeight,
		ThumbURL: summary.ThumbURL, MediaURL: summary.MediaURL,
		InPlace: item.InPlace, Protected: item.Protected, ProtectedReason: item.ProtectedReason,
		TreePinned: item.TreePinned, HasRelations: item.HasRelations, TagCount: item.TagCount,
		HasNote: item.NoteRunes > 0, OCRReady: item.OCRReady, NeedsInPlaceConfirm: item.NeedsInPlaceConfirm,
		Similarity: item.Similarity,
	}
}

func (s *Service) visualDuplicateGroupsDTO(st *core.LibraryStore, groups []core.VisualDedupGroup) []VisualDuplicateGroupDTO {
	out := make([]VisualDuplicateGroupDTO, 0, len(groups))
	for _, group := range groups {
		dto := VisualDuplicateGroupDTO{
			Key: group.Key, Items: make([]VisualDuplicateItemDTO, 0, len(group.Items)),
			RecommendedKeepUID: group.RecommendedKeepUID, KeepLockedUID: group.KeepLockedUID,
			ProtectedOnly: group.ProtectedOnly, MinSimilarity: group.MinSimilarity,
		}
		for _, item := range group.Items {
			dto.Items = append(dto.Items, s.visualDuplicateItemDTO(st, item))
		}
		out = append(out, dto)
	}
	return out
}

// ScanVisualDuplicates 扫描资产库视觉相似图与 3D 建模外观近似组（收藏夹与截屏永不进入）。
func (s *Service) ScanVisualDuplicates(ctx context.Context, req VisualDuplicateScanRequest) (VisualDuplicateScanDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (VisualDuplicateScanDTO, error) {
		scan, err := st.ScanVisualDuplicates(req.Threshold)
		if err != nil {
			return VisualDuplicateScanDTO{}, err
		}
		return VisualDuplicateScanDTO{
			ImageGroups: s.visualDuplicateGroupsDTO(st, scan.ImageGroups),
			ModelGroups: s.visualDuplicateGroupsDTO(st, scan.ModelGroups),
			Indexed:     scan.Indexed, Total: scan.Total, Threshold: scan.Threshold,
			Running: scan.Running, CanIndex: scan.CanIndex,
		}, nil
	})
}

// PreviewVisualDuplicateMerge 预览一次视觉相似合并：跳过同字节硬校验，其余保护/并集规则与 031 一致。
func (s *Service) PreviewVisualDuplicateMerge(ctx context.Context, req DuplicateMergePreviewRequest) (DuplicateMergePreviewDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (DuplicateMergePreviewDTO, error) {
		plan, err := st.PreviewVisualDuplicateMerge(req.KeepID, req.RemoveIDs)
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

// MergeVisualDuplicateGroup 执行一次视觉相似合并（副本进系统废纸篓，可 ⌘Z 撤回）。
func (s *Service) MergeVisualDuplicateGroup(ctx context.Context, req DuplicateMergeRequest) (DuplicateMergeResultDTO, error) {
	return mutateStoreVal(s, ctx, "dedup:visual-merge", func(st *core.LibraryStore) (DuplicateMergeResultDTO, error) {
		result, err := st.MergeVisualDuplicateGroup(core.DuplicateMergeRequest{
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

// IgnoreVisualPair 把这一对记为「不是重复」永久忽略。
func (s *Service) IgnoreVisualPair(ctx context.Context, req VisualPairRequest) (VisualPairResultDTO, error) {
	return mutateStoreVal(s, ctx, "dedup:visual-ignore", func(st *core.LibraryStore) (VisualPairResultDTO, error) {
		if err := st.IgnoreDuplicatePair(req.UIDA, req.UIDB); err != nil {
			return VisualPairResultDTO{}, err
		}
		return VisualPairResultDTO{Status: "ignored", Message: "已记为不是重复并按对永久忽略"}, nil
	})
}

// UnignoreVisualPair 撤销一对已忽略相似对，重新扫描后会重新检出。
func (s *Service) UnignoreVisualPair(ctx context.Context, req VisualPairRequest) (VisualPairResultDTO, error) {
	return mutateStoreVal(s, ctx, "dedup:visual-unignore", func(st *core.LibraryStore) (VisualPairResultDTO, error) {
		if err := st.UnignoreDuplicatePair(req.UIDA, req.UIDB); err != nil {
			return VisualPairResultDTO{}, err
		}
		return VisualPairResultDTO{Status: "unignored", Message: "已撤销忽略，重新扫描会重新检出这一对"}, nil
	})
}

// ListIgnoredDuplicatePairs 列出已忽略相似对供界面查看并撤销。
func (s *Service) ListIgnoredDuplicatePairs(ctx context.Context) (IgnoredDuplicatePairsDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (IgnoredDuplicatePairsDTO, error) {
		pairs, err := st.ListIgnoredDuplicatePairs()
		if err != nil {
			return IgnoredDuplicatePairsDTO{}, err
		}
		out := IgnoredDuplicatePairsDTO{Pairs: make([]IgnoredDuplicatePairDTO, 0, len(pairs)), Count: len(pairs)}
		for _, pair := range pairs {
			out.Pairs = append(out.Pairs, IgnoredDuplicatePairDTO{
				Key: pair.Key, AUID: pair.AUID, BUID: pair.BUID,
				ATitle: pair.ATitle, BTitle: pair.BTitle, AExists: pair.AExists, BExists: pair.BExists,
			})
		}
		return out, nil
	})
}

// LinkVisualPairAsRelated 是「留作关联（改版参考）」：不删文件，写衍生关系并加入忽略列表。
func (s *Service) LinkVisualPairAsRelated(ctx context.Context, req VisualPairLinkRequest) (VisualPairResultDTO, error) {
	return mutateStoreVal(s, ctx, "dedup:visual-link", func(st *core.LibraryStore) (VisualPairResultDTO, error) {
		result, err := st.LinkVisualPairAsRelated(req.KeepID, req.OtherID)
		if err != nil {
			return VisualPairResultDTO{}, err
		}
		return VisualPairResultDTO{
			Status: result.Status, Message: result.Message,
			FromUID: result.FromUID, ToUID: result.ToUID, Ignored: result.Ignored,
		}, nil
	})
}

// TriggerVisualEmbeddingIndex 请求后台嵌入队列补充尚未建立图片向量的资产库图片（遵守 pace 节流）。
func (s *Service) TriggerVisualEmbeddingIndex(ctx context.Context) (VisualIndexTriggerDTO, error) {
	out, err := callStore(s, ctx, func(st *core.LibraryStore) (VisualIndexTriggerDTO, error) {
		pending, perr := st.RequestVisualEmbeddingIndex()
		if perr != nil {
			return VisualIndexTriggerDTO{}, perr
		}
		message := pick(pending > 0, fmt.Sprintf("已请求后台补充视觉索引 %d 张，队列按系统节流领取", pending), "资产库图片已全部建立视觉索引")
		return VisualIndexTriggerDTO{Pending: pending, Message: message}, nil
	})
	if err == nil {
		s.triggerEmbeddingsNow()
	}
	return out, err
}
