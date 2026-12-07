package model

import (
	"net/url"
	"strings"
)

const (
	PlatformX        = "x"
	PlatformDouyin   = "douyin"
	PlatformBilibili = "bilibili"
	PlatformYouTube  = "youtube"
	PlatformZhihu    = "zhihu"
)

type PlatformSpec struct {
	ID          string
	DisplayName string
	ShortLabel  string
	Hosts       []string
}

type PlatformCount struct {
	Platform    string
	DisplayName string
	Count       int
}

var allPlatformSpecs = []PlatformSpec{
	{ID: PlatformX, DisplayName: "X", ShortLabel: "X 帖子", Hosts: []string{"x.com", "twitter.com"}},
	{ID: PlatformDouyin, DisplayName: "抖音", ShortLabel: "抖音", Hosts: []string{"douyin.com", "iesdouyin.com"}},
	{ID: PlatformBilibili, DisplayName: "B站", ShortLabel: "B站", Hosts: []string{"bilibili.com", "b23.tv"}},
	{ID: PlatformYouTube, DisplayName: "YouTube", ShortLabel: "YouTube", Hosts: []string{"youtube.com", "youtu.be"}},
	{ID: PlatformZhihu, DisplayName: "知乎", ShortLabel: "知乎", Hosts: []string{"zhihu.com", "zhuanlan.zhihu.com"}},
}

func clonePlatformSpec(spec PlatformSpec) PlatformSpec {
	spec.Hosts = append([]string(nil), spec.Hosts...)
	return spec
}

func AllPlatforms() []PlatformSpec {
	out := make([]PlatformSpec, len(allPlatformSpecs))
	for i, spec := range allPlatformSpecs {
		out[i] = clonePlatformSpec(spec)
	}
	return out
}

func PlatformInfo(id string) (PlatformSpec, bool) {
	trimmed := strings.TrimSpace(id)
	for _, spec := range allPlatformSpecs {
		if spec.ID == trimmed {
			return clonePlatformSpec(spec), true
		}
	}
	return PlatformSpec{}, false
}

func PlatformForURL(rawURL string) string {
	host := urlHostname(rawURL)
	if host == "" {
		return ""
	}
	for _, spec := range allPlatformSpecs {
		for _, candidate := range spec.Hosts {
			if lower := strings.ToLower(strings.TrimSpace(candidate)); lower != "" && (host == lower || strings.HasSuffix(host, "."+lower)) {
				return spec.ID
			}
		}
	}
	return ""
}

func urlHostname(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return ""
	}
	for _, candidate := range []string{trimmed, "https://" + trimmed} {
		if parsed, err := url.Parse(candidate); err == nil {
			if host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), ".")); host != "" {
				return host
			}
		}
	}
	return ""
}

func PlatformForItem(item AssetItem) string {
	if item.ExternalSource == ExternalSourceXBookmark {
		return PlatformX
	}
	if item.ExternalSource == "" && item.Storage != "" {
		return ""
	}
	return PlatformForURL(item.SourceURL)
}

func IsCollectionItem(item AssetItem) bool { return PlatformForItem(item) != "" }

func PlatformForGroup(group ItemGroup) string {
	if p := PlatformForItem(group.Cover); p != "" {
		return p
	}
	for _, m := range group.Members {
		if p := PlatformForItem(m); p != "" {
			return p
		}
	}
	return ""
}

func IsCollectionGroup(group ItemGroup) bool { return PlatformForGroup(group) != "" }

func PlatformCounts(items []AssetItem) []PlatformCount {
	counts := make(map[string]int, len(allPlatformSpecs))
	for _, item := range items {
		if p := PlatformForItem(item); p != "" {
			counts[p]++
		}
	}
	return platformCountsFromMap(counts)
}

func GroupPlatformCounts(groups []ItemGroup) []PlatformCount {
	counts := make(map[string]int, len(allPlatformSpecs))
	for _, g := range groups {
		if p := PlatformForGroup(g); p != "" {
			counts[p]++
		}
	}
	return platformCountsFromMap(counts)
}

func platformCountsFromMap(counts map[string]int) []PlatformCount {
	out := make([]PlatformCount, 0, len(counts))
	for _, spec := range allPlatformSpecs {
		if counts[spec.ID] > 0 {
			out = append(out, PlatformCount{Platform: spec.ID, DisplayName: spec.DisplayName, Count: counts[spec.ID]})
		}
	}
	return out
}
