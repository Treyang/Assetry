package model

import (
	"net/url"
	"strings"
	"sync/atomic"
)

const (
	PlatformX, PlatformDouyin, PlatformBilibili, PlatformYouTube, PlatformZhihu = "x", "douyin", "bilibili", "youtube", "zhihu"
)

type PlatformSpec struct {
	ID, DisplayName, ShortLabel string
	Hosts                       []string
	BookmarkURL                 string
}

type BuiltinPlatformOption struct {
	Spec           PlatformSpec
	DefaultEnabled bool
}

type PlatformCount struct {
	Platform, DisplayName string
	Count                 int
}

var defaultPlatformSpecs = []PlatformSpec{
	{ID: PlatformX, DisplayName: "X", ShortLabel: "X 帖子", Hosts: []string{"x.com", "twitter.com"}},
	{ID: PlatformDouyin, DisplayName: "抖音", ShortLabel: "抖音", Hosts: []string{"douyin.com", "iesdouyin.com"}},
	{ID: PlatformBilibili, DisplayName: "B站", ShortLabel: "B站", Hosts: []string{"bilibili.com", "b23.tv"}},
	{ID: PlatformYouTube, DisplayName: "YouTube", ShortLabel: "YouTube", Hosts: []string{"youtube.com", "youtu.be"}},
	{ID: PlatformZhihu, DisplayName: "知乎", ShortLabel: "知乎", Hosts: []string{"zhihu.com", "zhuanlan.zhihu.com"}},
}

var builtinCatalog = []BuiltinPlatformOption{
	{Spec: PlatformSpec{ID: PlatformX, DisplayName: "X", ShortLabel: "X 帖子", Hosts: []string{"x.com", "twitter.com"}, BookmarkURL: "https://x.com/i/bookmarks"}, DefaultEnabled: true},
	{Spec: PlatformSpec{ID: PlatformZhihu, DisplayName: "知乎", ShortLabel: "知乎", Hosts: []string{"zhihu.com", "zhuanlan.zhihu.com"}, BookmarkURL: "https://www.zhihu.com/collections"}, DefaultEnabled: true},
	{Spec: PlatformSpec{ID: PlatformBilibili, DisplayName: "B站", ShortLabel: "B站", Hosts: []string{"bilibili.com", "b23.tv"}, BookmarkURL: "https://space.bilibili.com"}, DefaultEnabled: true},
	{Spec: PlatformSpec{ID: PlatformYouTube, DisplayName: "YouTube", ShortLabel: "YouTube", Hosts: []string{"youtube.com", "youtu.be"}, BookmarkURL: "https://www.youtube.com/feed/playlists"}, DefaultEnabled: true},
	{Spec: PlatformSpec{ID: PlatformDouyin, DisplayName: "抖音", ShortLabel: "抖音", Hosts: []string{"douyin.com", "iesdouyin.com"}, BookmarkURL: "https://www.douyin.com/user/self?showTab=favorite_collection"}, DefaultEnabled: true},
	{Spec: PlatformSpec{ID: "xiaohongshu", DisplayName: "小红书", ShortLabel: "小红书", Hosts: []string{"xiaohongshu.com", "xhslink.com"}, BookmarkURL: "https://www.xiaohongshu.com"}, DefaultEnabled: false},
	{Spec: PlatformSpec{ID: "github", DisplayName: "GitHub", ShortLabel: "GitHub", Hosts: []string{"github.com", "gist.github.com"}, BookmarkURL: "https://github.com/stars"}, DefaultEnabled: false},
	{Spec: PlatformSpec{ID: "reddit", DisplayName: "Reddit", ShortLabel: "Reddit", Hosts: []string{"reddit.com"}, BookmarkURL: "https://www.reddit.com"}, DefaultEnabled: false},
	{Spec: PlatformSpec{ID: "weibo", DisplayName: "微博", ShortLabel: "微博", Hosts: []string{"weibo.com", "weibo.cn"}, BookmarkURL: "https://weibo.com/fav"}, DefaultEnabled: false},
	{Spec: PlatformSpec{ID: "douban", DisplayName: "豆瓣", ShortLabel: "豆瓣", Hosts: []string{"douban.com"}, BookmarkURL: "https://www.douban.com"}, DefaultEnabled: false},
}

var customActiveSpecs atomic.Pointer[[]PlatformSpec]

func clonePlatformSpec(s PlatformSpec) PlatformSpec {
	s.Hosts = append([]string(nil), s.Hosts...)
	return s
}
func BuiltinPlatformCatalog() []BuiltinPlatformOption {
	out := make([]BuiltinPlatformOption, len(builtinCatalog))
	for i, item := range builtinCatalog {
		out[i] = BuiltinPlatformOption{Spec: clonePlatformSpec(item.Spec), DefaultEnabled: item.DefaultEnabled}
	}
	return out
}

// NormalizePlatformHost 将用户输入的域名或完整 URL 清洗为标准小写主机名（去除 www. 前缀）。
func NormalizePlatformHost(raw string) string {
	h := urlHostname(raw)
	h = strings.TrimPrefix(h, "www.")
	if h == "" || !strings.Contains(h, ".") || strings.ContainsAny(h, "/:\\ ") {
		return ""
	}
	return h
}

// SetActivePlatforms 原子替换当前生效的收藏夹平台识别表；传入 nil 时恢复默认 5 大内置平台。
func SetActivePlatforms(specs []PlatformSpec) {
	if specs == nil {
		customActiveSpecs.Store(nil)
		return
	}
	cleaned := make([]PlatformSpec, 0, len(specs))
	seen := make(map[string]bool, len(specs))
	for _, s := range specs {
		id := strings.ToLower(strings.TrimSpace(s.ID))
		name := strings.TrimSpace(s.DisplayName)
		if id == "" || name == "" || seen[id] {
			continue
		}
		hosts := make([]string, 0, len(s.Hosts))
		hostSeen := make(map[string]bool, len(s.Hosts))
		for _, rawH := range s.Hosts {
			if h := NormalizePlatformHost(rawH); h != "" && !hostSeen[h] {
				hostSeen[h] = true
				hosts = append(hosts, h)
			}
		}
		if len(hosts) == 0 {
			continue
		}
		seen[id] = true
		short := strings.TrimSpace(s.ShortLabel)
		if short == "" {
			short = name
		}
		cleaned = append(cleaned, PlatformSpec{
			ID:          id,
			DisplayName: name,
			ShortLabel:  short,
			Hosts:       hosts,
			BookmarkURL: strings.TrimSpace(s.BookmarkURL),
		})
	}
	customActiveSpecs.Store(&cleaned)
}
func ResetActivePlatforms() {
	customActiveSpecs.Store(nil)
}
func activePlatformSpecs() []PlatformSpec {
	if p := customActiveSpecs.Load(); p != nil {
		return *p
	}
	return defaultPlatformSpecs
}
func AllPlatforms() []PlatformSpec {
	src := activePlatformSpecs()
	out := make([]PlatformSpec, len(src))
	for i, s := range src {
		out[i] = clonePlatformSpec(s)
	}
	return out
}
func PlatformInfo(id string) (PlatformSpec, bool) {
	target := strings.TrimSpace(id)
	for _, s := range activePlatformSpecs() {
		if s.ID == target {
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
	for _, s := range activePlatformSpecs() {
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

// 普通摘录没有挂载，仍须与同帖书签隔离。旧单库未分区的链接和无标识图片保留原平台归组。
func isBrowserAsset(item *AssetItem) bool {
	return item.ExternalSource == ExternalSourceBrowserClip && item.Space == ItemSpaceMount &&
		(item.Kind == AssetKindNote || item.MountID > 0 || item.MountUID != "" || strings.HasPrefix(item.ExternalID, "web:"))
}

func PlatformForItem(item AssetItem) string {
	if isBrowserAsset(&item) {
		return ""
	}
	if item.ExternalSource == ExternalSourceXBookmark {
		if _, ok := PlatformInfo(PlatformX); ok {
			return PlatformX
		}
		if customActiveSpecs.Load() == nil {
			return PlatformX
		}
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
	specs := activePlatformSpecs()
	c := make(map[string]int, len(specs))
	for _, it := range items {
		if p := PlatformForItem(it); p != "" {
			c[p]++
		}
	}
	return platformCountsFromMap(specs, c)
}
func GroupPlatformCounts(groups []ItemGroup) []PlatformCount {
	specs := activePlatformSpecs()
	c := make(map[string]int, len(specs))
	for _, g := range groups {
		if p := PlatformForGroup(g); p != "" {
			c[p]++
		}
	}
	return platformCountsFromMap(specs, c)
}
func platformCountsFromMap(specs []PlatformSpec, c map[string]int) []PlatformCount {
	out := make([]PlatformCount, 0, len(c))
	for _, s := range specs {
		if c[s.ID] > 0 {
			out = append(out, PlatformCount{Platform: s.ID, DisplayName: s.DisplayName, Count: c[s.ID]})
		}
	}
	return out
}
