package model

import (
	"regexp"
	"sort"
	"strings"
)

var xStatusURLPattern = regexp.MustCompile(`(?i)^https?://(?:www\.|mobile\.)?(?:x|twitter)\.com/[^/\s]+/status/(\d+)(?:$|[/?#])`)

type ItemGroup struct {
	Key      string
	Cover    AssetItem
	Members  []AssetItem
	HasVideo bool
	HasOCR   bool
}

// GroupKeyForItem 返回条目分组键（Hub 挂载盘资产绝不与收藏夹按 URL 合并同组）。
func GroupKeyForItem(item AssetItem) string {
	if item.Space == ItemSpaceMount && (item.MountID > 0 || item.MountUID != "") {
		return ""
	}
	if match := xStatusURLPattern.FindStringSubmatch(strings.TrimSpace(item.SourceURL)); len(match) == 2 {
		return "x:" + match[1]
	}
	if item.ExternalSource == ExternalSourceXBookmark {
		if tweetID := xTweetIDFromExternalID(item.ExternalID); tweetID != "" {
			return "x:" + tweetID
		}
	}
	return ""
}

func xTweetIDFromExternalID(externalID string) string {
	head, _, _ := strings.Cut(strings.TrimSpace(externalID), "#")
	if head == "" || strings.Trim(head, "0123456789") != "" {
		return ""
	}
	return head
}

func GroupItems(items []AssetItem) []ItemGroup {
	groups := make([]ItemGroup, 0, len(items))
	indexByKey := make(map[string]int, len(items))
	for _, item := range items {
		key := GroupKeyForItem(item)
		if key == "" {
			groups = append(groups, ItemGroup{Key: item.ID, Members: []AssetItem{item}})
			continue
		}
		if idx, ok := indexByKey[key]; ok {
			groups[idx].Members = append(groups[idx].Members, item)
			continue
		}
		indexByKey[key] = len(groups)
		groups = append(groups, ItemGroup{Key: key, Members: []AssetItem{item}})
	}
	for i := range groups {
		g := &groups[i]
		sort.SliceStable(g.Members, func(i, j int) bool {
			return LessGroupMember(g.Members[i], g.Members[j])
		})
		FinishGroup(g)
	}
	return groups
}

// LessGroupMember 是组内成员的唯一排序规则（图片优先、媒体序号、创建时间、ID），
// GroupItems 与 LibraryStore 增量组索引共用同一实现，保证排序结论 100% 同源。
func LessGroupMember(a, b AssetItem) bool {
	if (a.Kind == AssetKindImage) != (b.Kind == AssetKindImage) {
		return a.Kind == AssetKindImage
	}
	aHas, bHas := a.MediaIndex >= 0, b.MediaIndex >= 0
	if aHas != bHas {
		return aHas
	}
	if aHas && a.MediaIndex != b.MediaIndex {
		return a.MediaIndex < b.MediaIndex
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.ID < b.ID
}

// FinishGroup 按已排序成员选定封面并计算 HasVideo/HasOCR 标记（成员须非空且已排序）。
func FinishGroup(g *ItemGroup) {
	if g == nil || len(g.Members) == 0 {
		return
	}
	g.Cover = g.Members[0]
	g.HasVideo, g.HasOCR = false, false
	for _, m := range g.Members {
		if m.HasExternalVideo {
			g.HasVideo = true
		}
		if m.OCR.ExtractedText() != "" {
			g.HasOCR = true
		}
	}
}

func sortGroupMembers(members []AssetItem) {
	sort.SliceStable(members, func(i, j int) bool {
		return LessGroupMember(members[i], members[j])
	})
}
