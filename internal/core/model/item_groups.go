package model

import (
	"regexp"
	"sort"
	"strings"
)

var xStatusURLPattern = regexp.MustCompile(`(?i)^https?://(?:www\.|mobile\.)?(?:x|twitter)\.com/[^/\s]+/status/(\d+)(?:$|[/?#])`)

type ItemGroup struct {
	Key              string
	Cover            AssetItem
	Members          []AssetItem
	HasVideo, HasOCR bool
}

func GroupKeyForItem(item AssetItem) string {
	if item.Space == ItemSpaceMount && (item.MountID > 0 || item.MountUID != "") {
		return ""
	}
	if m := xStatusURLPattern.FindStringSubmatch(strings.TrimSpace(item.SourceURL)); len(m) == 2 {
		return "x:" + m[1]
	}
	if item.ExternalSource == ExternalSourceXBookmark {
		if head, _, _ := strings.Cut(strings.TrimSpace(item.ExternalID), "#"); head != "" && strings.Trim(head, "0123456789") == "" {
			return "x:" + head
		}
	}
	return ""
}

func GroupItems(items []AssetItem) []ItemGroup {
	groups, idxByKey := make([]ItemGroup, 0, len(items)), make(map[string]int, len(items))
	for _, item := range items {
		key := GroupKeyForItem(item)
		if key == "" {
			groups = append(groups, ItemGroup{Key: item.ID, Members: []AssetItem{item}})
		} else if idx, ok := idxByKey[key]; ok {
			groups[idx].Members = append(groups[idx].Members, item)
		} else {
			idxByKey[key] = len(groups)
			groups = append(groups, ItemGroup{Key: key, Members: []AssetItem{item}})
		}
	}
	for i := range groups {
		sort.SliceStable(groups[i].Members, func(a, b int) bool { return LessGroupMember(groups[i].Members[a], groups[i].Members[b]) })
		FinishGroup(&groups[i])
	}
	return groups
}

func LessGroupMember(a, b AssetItem) bool {
	if (a.Kind == AssetKindImage) != (b.Kind == AssetKindImage) {
		return a.Kind == AssetKindImage
	}
	if (a.MediaIndex >= 0) != (b.MediaIndex >= 0) {
		return a.MediaIndex >= 0
	}
	if a.MediaIndex >= 0 && a.MediaIndex != b.MediaIndex {
		return a.MediaIndex < b.MediaIndex
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.ID < b.ID
}

func FinishGroup(g *ItemGroup) {
	if g == nil || len(g.Members) == 0 {
		return
	}
	g.Cover, g.HasVideo, g.HasOCR = g.Members[0], false, false
	for _, m := range g.Members {
		g.HasVideo = g.HasVideo || m.HasExternalVideo
		g.HasOCR = g.HasOCR || m.OCR.ExtractedText() != ""
	}
}
