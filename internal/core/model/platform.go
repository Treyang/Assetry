package model

import (
	"net/url"
	"strings"
)

const (
	PlatformX, PlatformDouyin, PlatformBilibili, PlatformYouTube, PlatformZhihu = "x", "douyin", "bilibili", "youtube", "zhihu"
)

type PlatformSpec struct {
	ID, DisplayName, ShortLabel string
	Hosts                       []string
}
type PlatformCount struct {
	Platform, DisplayName string
	Count                 int
}

var allPlatformSpecs = []PlatformSpec{
	{ID: PlatformX, DisplayName: "X", ShortLabel: "X 帖子", Hosts: []string{"x.com", "twitter.com"}},
	{ID: PlatformDouyin, DisplayName: "抖音", ShortLabel: "抖音", Hosts: []string{"douyin.com", "iesdouyin.com"}},
	{ID: PlatformBilibili, DisplayName: "B站", ShortLabel: "B站", Hosts: []string{"bilibili.com", "b23.tv"}},
	{ID: PlatformYouTube, DisplayName: "YouTube", ShortLabel: "YouTube", Hosts: []string{"youtube.com", "youtu.be"}},
	{ID: PlatformZhihu, DisplayName: "知乎", ShortLabel: "知乎", Hosts: []string{"zhihu.com", "zhuanlan.zhihu.com"}},
}

func clonePlatformSpec(s PlatformSpec) PlatformSpec {
	s.Hosts = append([]string(nil), s.Hosts...)
	return s
}

func AllPlatforms() []PlatformSpec {
	out := make([]PlatformSpec, len(allPlatformSpecs))
	for i, s := range allPlatformSpecs {
		out[i] = clonePlatformSpec(s)
	}
	return out
}

func PlatformInfo(id string) (PlatformSpec, bool) {
	for _, s := range allPlatformSpecs {
		if s.ID == strings.TrimSpace(id) {
			return clonePlatformSpec(s), true
		}
	}
	return PlatformSpec{}, false
}

func PlatformForURL(rawURL string) string {
	host := urlHostname(rawURL)
	if host == "" {
		return ""
	}
	for _, s := range allPlatformSpecs {
		for _, c := range s.Hosts {
			if l := strings.ToLower(strings.TrimSpace(c)); l != "" && (host == l || strings.HasSuffix(host, "."+l)) {
				return s.ID
			}
		}
	}
	return ""
}

func urlHostname(rawURL string) string {
	t := strings.TrimSpace(rawURL)
	if t == "" || strings.ContainsAny(t, " \t\r\n") {
		return ""
	}
	for _, cand := range []string{t, "https://" + t} {
		if u, err := url.Parse(cand); err == nil {
			if h := strings.ToLower(strings.TrimSuffix(u.Hostname(), ".")); h != "" {
				return h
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

func PlatformForGroup(g ItemGroup) string {
	if p := PlatformForItem(g.Cover); p != "" {
		return p
	}
	for _, m := range g.Members {
		if p := PlatformForItem(m); p != "" {
			return p
		}
	}
	return ""
}

func IsCollectionGroup(g ItemGroup) bool { return PlatformForGroup(g) != "" }

func PlatformCounts(items []AssetItem) []PlatformCount {
	c := make(map[string]int, len(allPlatformSpecs))
	for _, it := range items {
		if p := PlatformForItem(it); p != "" {
			c[p]++
		}
	}
	return platformCountsFromMap(c)
}

func GroupPlatformCounts(groups []ItemGroup) []PlatformCount {
	c := make(map[string]int, len(allPlatformSpecs))
	for _, g := range groups {
		if p := PlatformForGroup(g); p != "" {
			c[p]++
		}
	}
	return platformCountsFromMap(c)
}

func platformCountsFromMap(c map[string]int) []PlatformCount {
	out := make([]PlatformCount, 0, len(c))
	for _, s := range allPlatformSpecs {
		if c[s.ID] > 0 {
			out = append(out, PlatformCount{Platform: s.ID, DisplayName: s.DisplayName, Count: c[s.ID]})
		}
	}
	return out
}
