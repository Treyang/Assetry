package model

import (
	"sort"
	"strings"
)

type ItemGroup struct {
	Key              string
	Cover            AssetItem
	Members          []AssetItem
	HasVideo, HasOCR bool
}

func hasPrefixFoldASCII(s, lower string) bool {
	if len(s) < len(lower) {
		return false
	}
	for i := 0; i < len(lower); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}
func parseXStatusID(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 20 {
		return "", false
	}
	switch {
	case hasPrefixFoldASCII(s, "https://"):
		s = s[8:]
	case hasPrefixFoldASCII(s, "http://"):
		s = s[7:]
	default:
		return "", false
	}
	if hasPrefixFoldASCII(s, "www.") {
		s = s[4:]
	} else if hasPrefixFoldASCII(s, "mobile.") {
		s = s[7:]
	}
	switch {
	case hasPrefixFoldASCII(s, "x.com/"):
		s = s[6:]
	case hasPrefixFoldASCII(s, "twitter.com/"):
		s = s[12:]
	default:
		return "", false
	}
	slash := strings.IndexByte(s, '/')
	if slash <= 0 {
		return "", false
	}
	for i := 0; i < slash; i++ {
		if c := s[i]; c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v' {
			return "", false
		}
	}
	s = s[slash+1:]
	if !hasPrefixFoldASCII(s, "status/") {
		return "", false
	}
	s = s[7:]
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end == 0 || (end < len(s) && s[end] != '/' && s[end] != '?' && s[end] != '#') {
		return "", false
	}
	return s[:end], true
}
func GroupKeyForItem(item AssetItem) string { return groupKeyForItemPtr(&item) }

func groupKeyForItemPtr(item *AssetItem) string {
	if isBrowserAsset(item) || (item.Space == ItemSpaceMount && (item.MountID > 0 || item.MountUID != "")) {
		return ""
	}
	if item.SourceURL != "" {
		if id, ok := parseXStatusID(item.SourceURL); ok {
			return "x:" + id
		}
	}
	if item.ExternalSource == ExternalSourceXBookmark {
		if head, _, _ := strings.Cut(strings.TrimSpace(item.ExternalID), "#"); head != "" {
			allDigits := true
			for i := 0; i < len(head); i++ {
				if head[i] < '0' || head[i] > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				return "x:" + head
			}
		}
	}
	return ""
}
func GroupItems(items []AssetItem) []ItemGroup {
	n := len(items)
	if n == 0 {
		return []ItemGroup{}
	}
	groups, singlePool := make([]ItemGroup, 0, n), make([]AssetItem, n)
	var idxByKey map[string]int
	for i := range items {
		item := &items[i]
		key := groupKeyForItemPtr(item)
		if key == "" {
			singlePool[i] = *item
			groups = append(groups, ItemGroup{Key: item.ID, Cover: *item, Members: singlePool[i : i+1 : i+1], HasVideo: item.HasExternalVideo, HasOCR: item.OCR.ExtractedText() != ""})
			continue
		}
		if idxByKey == nil {
			idxByKey = make(map[string]int, 32)
		}
		if idx, ok := idxByKey[key]; ok {
			groups[idx].Members = append(groups[idx].Members, *item)
		} else {
			idxByKey[key] = len(groups)
			singlePool[i] = *item
			groups = append(groups, ItemGroup{Key: key, Members: singlePool[i : i+1 : i+1]})
		}
	}
	for _, idx := range idxByKey {
		g := &groups[idx]
		if len(g.Members) > 1 {
			sort.SliceStable(g.Members, func(a, b int) bool { return LessGroupMember(g.Members[a], g.Members[b]) })
		}
		FinishGroup(g)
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
	for i := range g.Members {
		m := &g.Members[i]
		g.HasVideo = g.HasVideo || m.HasExternalVideo
		g.HasOCR = g.HasOCR || m.OCR.ExtractedText() != ""
	}
}
