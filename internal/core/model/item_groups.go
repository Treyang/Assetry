package model

import (
	"regexp"
	"sort"
	"strings"
)

// xStatusURLPattern 匹配 X / Twitter 帖子地址，忽略 handle、query、fragment 与 /photo/N 后缀。
var xStatusURLPattern = regexp.MustCompile(`(?i)^https?://(?:www\.|mobile\.)?(?:x|twitter)\.com/[^/\s]+/status/(\d+)(?:$|[/?#])`)

// ItemGroup 是画廊上的一张组卡：同一推文的多张图、同推文的右键收集与书签卡聚合在同一组。
// Key 为分组键（"x:<tweetID>"，不分组条目为条目 ID），Cover 为封面成员，Members 为组内全部成员。
type ItemGroup struct {
	Key      string
	Cover    AssetItem
	Members  []AssetItem
	HasVideo bool
	HasOCR   bool
}

// GroupKeyForItem 返回条目的分组键；非 X 帖子（不分组）返回空串。
// 优先看 SourceURL（覆盖右键收集与旧库 URL），兜底看 x_bookmark 的 external_id 推文 ID。
// 跨空间隔离红线：Hub 挂载盘内的正式资产（Space == ItemSpaceMount 且归属具体挂载）绝不与收藏夹原帖按 URL 合并同组，
// 防止删收藏帖或跑 AI 队列误伤已转存的用户挂载资产。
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

// xTweetIDFromExternalID 从 <tid> 或 <tid>#<n> 形式的 external_id 取纯数字推文 ID。
func xTweetIDFromExternalID(externalID string) string {
	head, _, _ := strings.Cut(strings.TrimSpace(externalID), "#")
	if head == "" {
		return ""
	}
	for _, r := range head {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return head
}

// GroupItems 把条目按 GroupKey 聚合成组卡：外层保持首次出现顺序，
// GroupKey 为空的条目各自独立成 1 成员组（Key = 条目 ID）。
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
		group := &groups[i]
		sortGroupMembers(group.Members)
		group.Cover = group.Members[0]
		for _, member := range group.Members {
			// 视频角标：图片卡与 X 视频 / GIF 推文的链接卡都由 external_meta 推出该字段
			if member.HasExternalVideo {
				group.HasVideo = true
			}
			if member.OCR.ExtractedText() != "" {
				group.HasOCR = true
			}
		}
	}
	return groups
}

// sortGroupMembers 按「图片优先 → 媒体序号升序 → 创建时间 → ID」排序，保证封面优先取序号最小的图。
func sortGroupMembers(members []AssetItem) {
	sort.SliceStable(members, func(i, j int) bool {
		a, b := members[i], members[j]
		if (a.Kind == AssetKindImage) != (b.Kind == AssetKindImage) {
			return a.Kind == AssetKindImage
		}
		aHasIndex, bHasIndex := a.MediaIndex >= 0, b.MediaIndex >= 0
		if aHasIndex != bHasIndex {
			return aHasIndex
		}
		if aHasIndex && a.MediaIndex != b.MediaIndex {
			return a.MediaIndex < b.MediaIndex
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
}
