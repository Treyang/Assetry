package facade

import (
	"assetry/internal/core"
	"context"
	"fmt"
)

func (s *Service) duplicateItemDTO(st *core.LibraryStore, item core.DedupItem) DuplicateItemDTO {
	sum := s.buildSummary(st, item.Item)
	return DuplicateItemDTO{
		ID: item.Item.ID, UID: item.Item.UID, Title: item.Item.Title, Ext: item.Item.Ext, Storage: item.Item.Storage,
		MountUID: item.Item.MountUID, MountName: item.MountName, RelPath: item.Item.RelativePath, SizeBytes: item.Item.SizeBytes,
		CreatedAt: formatTime(item.Item.CreatedAt), InPlace: item.InPlace, Protected: item.Protected, ProtectedReason: item.ProtectedReason,
		TreePinned: item.TreePinned, HasRelations: item.HasRelations, TagCount: item.TagCount, HasNote: item.NoteRunes > 0,
		OCRReady: item.OCRReady, NeedsInPlaceConfirm: item.NeedsInPlaceConfirm, ThumbURL: sum.ThumbURL, MediaURL: sum.MediaURL,
	}
}
func (s *Service) ScanDuplicates(ctx context.Context) (DuplicateScanDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (DuplicateScanDTO, error) {
		scan, err := st.ScanExactDuplicates()
		if err != nil {
			return DuplicateScanDTO{}, err
		}
		out := DuplicateScanDTO{Groups: make([]DuplicateGroupDTO, 0, len(scan.Groups)), GroupCount: len(scan.Groups), Scanned: scan.Scanned, Hashed: scan.Hashed, Skipped: scan.Skipped, CanScan: !st.IsLibraryReadOnly}
		for _, g := range scan.Groups {
			items := mapSlice(g.Items, func(it core.DedupItem) DuplicateItemDTO { return s.duplicateItemDTO(st, it) })
			out.Groups = append(out.Groups, DuplicateGroupDTO{
				SHA256: g.SHA256, SizeBytes: g.SizeBytes, Items: items, RecommendedKeepUID: g.RecommendedKeepUID,
				KeepLockedUID: g.KeepLockedUID, ProtectedOnly: g.ProtectedOnly, SafeToBulkMerge: g.SafeToBulkMerge,
				RemovableCount: g.RemovableCount, RemovableBytes: g.RemovableBytes,
			})
			out.RemovableCount += g.RemovableCount
			out.RemovableBytes += g.RemovableBytes
			when(g.SafeToBulkMerge, func() { out.SafeGroupCount++ })
		}
		return out, nil
	})
}
func (s *Service) DuplicatesBadge(ctx context.Context) (DuplicateBadgeDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (DuplicateBadgeDTO, error) {
		return DuplicateBadgeDTO{Groups: st.CountTotalDuplicateGroups()}, nil
	})
}
func previewDedupMerge(s *Service, ctx context.Context, req DuplicateMergePreviewRequest, fn func(*core.LibraryStore, string, []string) (core.DuplicateMergePlan, error)) (DuplicateMergePreviewDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (DuplicateMergePreviewDTO, error) {
		plan, err := fn(st, req.KeepID, req.RemoveIDs)
		if err != nil {
			return DuplicateMergePreviewDTO{}, err
		}
		removeIDs := mapSlice(plan.Remove, func(it core.DedupItem) string { return it.Item.ID })
		return DuplicateMergePreviewDTO{
			KeepID: plan.Keep.Item.ID, KeepUID: plan.Keep.Item.UID, KeepTitle: plan.Keep.Item.Title,
			RemoveIDs: removeIDs, RemoveCount: len(removeIDs), RemoveBytes: plan.RemoveBytes,
			MergedTags: plan.MergedTags, AddedTags: plan.AddedTags, MergedNote: plan.MergedNote, NoteChanged: plan.NoteChanged,
			AppendedSources: plan.AppendedSources, Relations: plan.Relations, RequiresInPlaceConfirm: plan.RequiresInPlaceConfirm,
			CanMerge: plan.CanMerge, Problem: plan.Problem,
		}, nil
	})
}
func mergeDedupGroup(s *Service, ctx context.Context, reason string, req DuplicateMergeRequest, fn func(*core.LibraryStore, core.DuplicateMergeRequest) (core.DuplicateMergeResult, error)) (DuplicateMergeResultDTO, error) {
	return mutateStoreVal(s, ctx, reason, func(st *core.LibraryStore) (DuplicateMergeResultDTO, error) {
		res, err := fn(st, core.DuplicateMergeRequest{KeepID: req.KeepID, RemoveIDs: req.RemoveIDs, ConfirmInPlace: req.ConfirmInPlace, NoteOverride: req.NoteOverride})
		if err != nil {
			return DuplicateMergeResultDTO{}, err
		}
		return DuplicateMergeResultDTO{Status: res.Status, Message: res.Message, KeepID: res.KeepID, Removed: res.Removed, CanUndo: res.CanUndo, MergedTags: res.MergedTags, MergedNote: res.MergedNote}, nil
	})
}
func (s *Service) PreviewDuplicateMerge(ctx context.Context, req DuplicateMergePreviewRequest) (DuplicateMergePreviewDTO, error) {
	return previewDedupMerge(s, ctx, req, (*core.LibraryStore).PreviewDuplicateMerge)
}
func (s *Service) MergeDuplicateGroup(ctx context.Context, req DuplicateMergeRequest) (DuplicateMergeResultDTO, error) {
	return mergeDedupGroup(s, ctx, "dedup:merge", req, (*core.LibraryStore).MergeDuplicateGroup)
}
func (s *Service) BatchMergeSafeDuplicates(ctx context.Context) (BatchMergeDuplicatesResultDTO, error) {
	return mutateStoreVal(s, ctx, "dedup:batch-merge", func(st *core.LibraryStore) (BatchMergeDuplicatesResultDTO, error) {
		r, err := st.MergeSafeDuplicates()
		if err != nil {
			return BatchMergeDuplicatesResultDTO{}, err
		}
		return BatchMergeDuplicatesResultDTO{Groups: r.Groups, Removed: r.Removed, Bytes: r.Bytes, Skipped: r.Skipped, CanUndo: r.CanUndo, Message: r.Message}, nil
	})
}
func (s *Service) AIMergeDuplicateNotes(ctx context.Context, req DuplicateAINoteRequest) (DuplicateAINoteDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (DuplicateAINoteDTO, error) {
		r, err := st.AIMergeDuplicateNotes(ctx, req.KeepID, req.RemoveIDs)
		if err != nil {
			return DuplicateAINoteDTO{}, fmt.Errorf("AI 整理重复意思失败：%w", err)
		}
		return DuplicateAINoteDTO{Note: r.Note, Model: r.Model}, nil
	})
}
func (s *Service) visualDuplicateGroupsDTO(st *core.LibraryStore, groups []core.VisualDedupGroup) []VisualDuplicateGroupDTO {
	return mapSlice(groups, func(g core.VisualDedupGroup) VisualDuplicateGroupDTO {
		items := mapSlice(g.Items, func(it core.VisualDedupItem) VisualDuplicateItemDTO {
			sum := s.buildSummary(st, it.Item)
			return VisualDuplicateItemDTO{
				ID: it.Item.ID, UID: it.Item.UID, Title: it.Item.Title, Ext: it.Item.Ext, Storage: it.Item.Storage,
				MountUID: it.Item.MountUID, MountName: it.MountName, RelPath: it.Item.RelativePath, SizeBytes: it.Item.SizeBytes,
				CreatedAt: formatTime(it.Item.CreatedAt), PixelWidth: it.PixelWidth, PixelHeight: it.PixelHeight,
				ThumbURL: sum.ThumbURL, MediaURL: sum.MediaURL, InPlace: it.InPlace, Protected: it.Protected,
				ProtectedReason: it.ProtectedReason, TreePinned: it.TreePinned, HasRelations: it.HasRelations,
				TagCount: it.TagCount, HasNote: it.NoteRunes > 0, OCRReady: it.OCRReady,
				NeedsInPlaceConfirm: it.NeedsInPlaceConfirm, Similarity: it.Similarity,
			}
		})
		return VisualDuplicateGroupDTO{Key: g.Key, Items: items, RecommendedKeepUID: g.RecommendedKeepUID, KeepLockedUID: g.KeepLockedUID, ProtectedOnly: g.ProtectedOnly, MinSimilarity: g.MinSimilarity}
	})
}
func (s *Service) ScanVisualDuplicates(ctx context.Context, req VisualDuplicateScanRequest) (VisualDuplicateScanDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (VisualDuplicateScanDTO, error) {
		scan, err := st.ScanVisualDuplicates(req.Threshold)
		if err != nil {
			return VisualDuplicateScanDTO{}, err
		}
		return VisualDuplicateScanDTO{
			ImageGroups: s.visualDuplicateGroupsDTO(st, scan.ImageGroups), ModelGroups: s.visualDuplicateGroupsDTO(st, scan.ModelGroups),
			Indexed: scan.Indexed, Total: scan.Total, Threshold: scan.Threshold, Running: scan.Running, CanIndex: scan.CanIndex,
		}, nil
	})
}
func (s *Service) PreviewVisualDuplicateMerge(ctx context.Context, req DuplicateMergePreviewRequest) (DuplicateMergePreviewDTO, error) {
	return previewDedupMerge(s, ctx, req, (*core.LibraryStore).PreviewVisualDuplicateMerge)
}
func (s *Service) MergeVisualDuplicateGroup(ctx context.Context, req DuplicateMergeRequest) (DuplicateMergeResultDTO, error) {
	return mergeDedupGroup(s, ctx, "dedup:visual-merge", req, (*core.LibraryStore).MergeVisualDuplicateGroup)
}
func (s *Service) IgnoreVisualPair(ctx context.Context, req VisualPairRequest) (VisualPairResultDTO, error) {
	return mutateStoreVal(s, ctx, "dedup:visual-ignore", func(st *core.LibraryStore) (VisualPairResultDTO, error) {
		return VisualPairResultDTO{Status: "ignored", Message: "已记为不是重复并按对永久忽略"}, st.IgnoreDuplicatePair(req.UIDA, req.UIDB)
	})
}
func (s *Service) UnignoreVisualPair(ctx context.Context, req VisualPairRequest) (VisualPairResultDTO, error) {
	return mutateStoreVal(s, ctx, "dedup:visual-unignore", func(st *core.LibraryStore) (VisualPairResultDTO, error) {
		return VisualPairResultDTO{Status: "unignored", Message: "已撤销忽略，重新扫描会重新检出这一对"}, st.UnignoreDuplicatePair(req.UIDA, req.UIDB)
	})
}
func (s *Service) ListIgnoredDuplicatePairs(ctx context.Context) (IgnoredDuplicatePairsDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (IgnoredDuplicatePairsDTO, error) {
		pairs, err := st.ListIgnoredDuplicatePairs()
		if err != nil {
			return IgnoredDuplicatePairsDTO{}, err
		}
		return IgnoredDuplicatePairsDTO{
			Count: len(pairs),
			Pairs: mapSlice(pairs, func(p core.IgnoredDuplicatePair) IgnoredDuplicatePairDTO {
				return IgnoredDuplicatePairDTO{Key: p.Key, AUID: p.AUID, BUID: p.BUID, ATitle: p.ATitle, BTitle: p.BTitle, AExists: p.AExists, BExists: p.BExists}
			}),
		}, nil
	})
}
func (s *Service) LinkVisualPairAsRelated(ctx context.Context, req VisualPairLinkRequest) (VisualPairResultDTO, error) {
	return mutateStoreVal(s, ctx, "dedup:visual-link", func(st *core.LibraryStore) (VisualPairResultDTO, error) {
		r, err := st.LinkVisualPairAsRelated(req.KeepID, req.OtherID)
		if err != nil {
			return VisualPairResultDTO{}, err
		}
		return VisualPairResultDTO{Status: r.Status, Message: r.Message, FromUID: r.FromUID, ToUID: r.ToUID, Ignored: r.Ignored}, nil
	})
}
func (s *Service) TriggerVisualEmbeddingIndex(ctx context.Context) (VisualIndexTriggerDTO, error) {
	out, err := callStore(s, ctx, func(st *core.LibraryStore) (VisualIndexTriggerDTO, error) {
		n, perr := st.RequestVisualEmbeddingIndex()
		if perr != nil {
			return VisualIndexTriggerDTO{}, perr
		}
		return VisualIndexTriggerDTO{Pending: n, Message: pick(n > 0, fmt.Sprintf("已请求后台补充视觉索引 %d 张，队列按系统节流领取", n), "资产库图片已全部建立视觉索引")}, nil
	})
	when(err == nil, s.triggerEmbeddingsNow)
	return out, err
}
