package model

import (
	"net/url"
	"strings"
)

// 外部内容平台标识（写入筛选条件与「收藏夹」子分类，不落库、不改表结构）。
const (
	PlatformX        = "x"
	PlatformDouyin   = "douyin"
	PlatformBilibili = "bilibili"
	PlatformYouTube  = "youtube"
	PlatformZhihu    = "zhihu"
)

// PlatformSpec 描述一个外部内容平台的展示名与归属主机表。
// Hosts 同时参与「精确匹配」与「.host 子域匹配」，新增平台只需在 allPlatformSpecs 里追加一项。
type PlatformSpec struct {
	ID          string
	DisplayName string
	ShortLabel  string
	Hosts       []string
}

// PlatformCount 是某个平台在当前结果集里的数量（供侧栏「收藏夹」子项展示）。
type PlatformCount struct {
	Platform    string
	DisplayName string
	Count       int
}

// allPlatformSpecs 是平台识别表的唯一定义处，顺序即界面展示顺序。
var allPlatformSpecs = []PlatformSpec{
	{ID: PlatformX, DisplayName: "X", ShortLabel: "X 帖子", Hosts: []string{"x.com", "twitter.com"}},
	{ID: PlatformDouyin, DisplayName: "抖音", ShortLabel: "抖音", Hosts: []string{"douyin.com", "iesdouyin.com"}},
	{ID: PlatformBilibili, DisplayName: "B站", ShortLabel: "B站", Hosts: []string{"bilibili.com", "b23.tv"}},
	{ID: PlatformYouTube, DisplayName: "YouTube", ShortLabel: "YouTube", Hosts: []string{"youtube.com", "youtu.be"}},
	{ID: PlatformZhihu, DisplayName: "知乎", ShortLabel: "知乎", Hosts: []string{"zhihu.com", "zhuanlan.zhihu.com"}},
}

// AllPlatforms 返回平台表副本（保持展示顺序）；调用方修改返回的切片不会影响内部表。
func AllPlatforms() []PlatformSpec {
	out := make([]PlatformSpec, len(allPlatformSpecs))
	for i, spec := range allPlatformSpecs {
		hosts := make([]string, len(spec.Hosts))
		copy(hosts, spec.Hosts)
		spec.Hosts = hosts
		out[i] = spec
	}
	return out
}

// PlatformInfo 按平台标识查表；未知标识返回 false。
func PlatformInfo(id string) (PlatformSpec, bool) {
	trimmed := strings.TrimSpace(id)
	for _, spec := range allPlatformSpecs {
		if spec.ID == trimmed {
			hosts := make([]string, len(spec.Hosts))
			copy(hosts, spec.Hosts)
			spec.Hosts = hosts
			return spec, true
		}
	}
	return PlatformSpec{}, false
}

// PlatformForURL 按主机名识别平台：命中精确 host 或其 .host 子域时返回平台标识，否则返回空串。
// 解析失败、带空白或缺少主机名的地址一律归入素材库（返回空串），绝不做模糊猜测。
func PlatformForURL(rawURL string) string {
	host := urlHostname(rawURL)
	if host == "" {
		return ""
	}
	for _, spec := range allPlatformSpecs {
		for _, candidate := range spec.Hosts {
			lower := strings.ToLower(strings.TrimSpace(candidate))
			if lower == "" {
				continue
			}
			if host == lower || strings.HasSuffix(host, "."+lower) {
				return spec.ID
			}
		}
	}
	return ""
}

// urlHostname 从原始地址里取出小写主机名：先按完整 URL 解析，失败时补 https:// 再解析，
// 仍然取不到主机名就返回空串（宁可归素材库，也不猜）。
func urlHostname(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return ""
	}
	for _, candidate := range []string{trimmed, "https://" + trimmed} {
		parsed, err := url.Parse(candidate)
		if err != nil || parsed.Hostname() == "" {
			continue
		}
		host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
		if host != "" {
			return host
		}
	}
	return ""
}

// PlatformForItem 判定条目归属哪个外部平台（空串表示属于素材库）：
//   - X 书签同步条目恒归 PlatformX；
//   - 地址命中平台主机表，且来自外部插件导入（ExternalSource 非空）或本来就是不落文件的链接/片段
//     （Storage 为空）时归对应平台；
//   - 本机拖入/索引的文件（managed / in_place）与普通网站剪藏一律归素材库。
func PlatformForItem(item AssetItem) string {
	if item.ExternalSource == ExternalSourceXBookmark {
		return PlatformX
	}
	platform := PlatformForURL(item.SourceURL)
	if platform == "" {
		return ""
	}
	if item.ExternalSource != "" || item.Storage == "" {
		return platform
	}
	return ""
}

// IsCollectionItem 判断条目是否属于「收藏夹」（来自外部内容平台），反之属于「素材库」。
func IsCollectionItem(item AssetItem) bool {
	return PlatformForItem(item) != ""
}

// PlatformForGroup 返回组卡所属平台：先看封面，再按成员顺序兜底（同组成员平台一致）。
func PlatformForGroup(group ItemGroup) string {
	if platform := PlatformForItem(group.Cover); platform != "" {
		return platform
	}
	for _, member := range group.Members {
		if platform := PlatformForItem(member); platform != "" {
			return platform
		}
	}
	return ""
}

// IsCollectionGroup 判断组卡是否属于「收藏夹」。
func IsCollectionGroup(group ItemGroup) bool {
	return PlatformForGroup(group) != ""
}

// PlatformCounts 统计一组条目里各平台的条目数（只返回有数据的平台，保持平台表顺序）。
// 侧栏「收藏夹」子项按条目计数时用它；按组卡计数请先 GroupItems 再调用 GroupPlatformCounts。
func PlatformCounts(items []AssetItem) []PlatformCount {
	counts := make(map[string]int, len(allPlatformSpecs))
	for _, item := range items {
		if platform := PlatformForItem(item); platform != "" {
			counts[platform]++
		}
	}
	return platformCountsFromMap(counts)
}

// GroupPlatformCounts 统计一组组卡里各平台的组卡数量（只返回有数据的平台，保持平台表顺序）。
func GroupPlatformCounts(groups []ItemGroup) []PlatformCount {
	counts := make(map[string]int, len(allPlatformSpecs))
	for _, group := range groups {
		if platform := PlatformForGroup(group); platform != "" {
			counts[platform]++
		}
	}
	return platformCountsFromMap(counts)
}

// platformCountsFromMap 把平台计数表按平台定义顺序展开成展示用切片（跳过 0 条平台）。
func platformCountsFromMap(counts map[string]int) []PlatformCount {
	out := make([]PlatformCount, 0, len(counts))
	for _, spec := range allPlatformSpecs {
		if counts[spec.ID] <= 0 {
			continue
		}
		out = append(out, PlatformCount{Platform: spec.ID, DisplayName: spec.DisplayName, Count: counts[spec.ID]})
	}
	return out
}
