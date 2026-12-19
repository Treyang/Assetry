package appui

import (
	"math"
	"sort"
	"strings"

	"assetry/internal/plugin"
)

// 挂线样式标准化（024 Tendedero 形态重做）：
// 尺寸档对齐 Tendedero Layout.Size（S=0.8× / M=1.0× / L=1.35×）；
// TileSkin 保留既有枚举与偏好字段以维持 preferences.json 向后兼容，视觉统一采用 Tendedero 磨砂玻璃衣夹卡。
type TileSize string

const (
	TileSizeS TileSize = "S" // 0.8× 小号挂卡（对齐 Tendedero small）
	TileSizeM TileSize = "M" // 1.0× 标准挂卡（对齐 Tendedero medium）
	TileSizeL TileSize = "L" // 1.35× 大号挂卡（对齐 Tendedero large）
)

type TileSkin string

const (
	TileSkinMinimal  TileSkin = "minimal"  // 历史兼容键：现统一渲染为磨砂玻璃衣夹卡
	TileSkinCapsule  TileSkin = "capsule"  // 历史兼容键
	TileSkinClipTag  TileSkin = "clip-tag" // 默认键：Tendedero 磨砂玻璃衣夹卡
	TileSkinCharcoal TileSkin = "charcoal" // 历史兼容键
)

// 内置居中常驻入口键（与外观描述符 Key 一一对应）。
const (
	BuiltinEntryMain      = "builtin:main"      // 主窗
	BuiltinEntryJournal   = "builtin:journal"   // 今日日记（受信迷你浮窗）
	BuiltinEntryQuickNote = "builtin:quicknote" // 快捷记录（受信迷你浮窗）
	BuiltinEntrySearch    = "builtin:search"    // 迷你快搜（受信迷你浮窗）
)

// TileStyle 挂线单卡外观（accent 合法形态为 #RRGGBB，空串=跟随主题强调色）。
type TileStyle struct {
	Size   TileSize `json:"size,omitempty"`
	Skin   TileSkin `json:"skin,omitempty"`
	Accent string   `json:"accent,omitempty"`
}

// Scale 返回 Tendedero 尺寸档比例系数：S=0.8 / M=1.0 / L=1.35。
func (s TileSize) Scale() float32 {
	switch s {
	case TileSizeS:
		return 0.8
	case TileSizeL:
		return 1.35
	default:
		return 1.0
	}
}

// PhotoMaxHeight 返回 Tendedero 图片区最大高度：round(104 * scale)。
func (s TileSize) PhotoMaxHeight() float32 {
	return float32(math.Round(104 * float64(s.Scale())))
}

// SlotWidth 返回 Tendedero 单卡槽位最大宽度：round(150 * scale)。
func (s TileSize) SlotWidth() float32 {
	return float32(math.Round(150 * float64(s.Scale())))
}

// PanelHeight 返回该尺寸档对应的 Tendedero 面板总高度：photoMaxHeight + 106。
func (s TileSize) PanelHeight() float32 {
	return s.PhotoMaxHeight() + 106
}

// EntryWidth / EntryHeight 返回中轴常驻入口玻璃卡的尺寸，与同档照片/便签卡视觉比例协调。
func (s TileSize) EntryWidth() float32 {
	switch s {
	case TileSizeS:
		return 64
	case TileSizeL:
		return 172
	default:
		return 104
	}
}

func (s TileSize) EntryHeight() float32 {
	switch s {
	case TileSizeS:
		return 64
	case TileSizeL:
		return 92
	default:
		return 80
	}
}

// Width / Height 返回标准条目卡默认外框尺寸（用于未知原始比例或纯布局估算）。
func (s TileSize) Width() float32 {
	return s.SlotWidth() - 14 + LineFrameInset*2
}

func (s TileSize) Height() float32 {
	return s.PhotoMaxHeight() + LineFrameInset*2
}

func ValidTileSize(s TileSize) bool {
	switch s {
	case TileSizeS, TileSizeM, TileSizeL:
		return true
	}
	return false
}

func ValidTileSkin(s TileSkin) bool {
	switch s {
	case TileSkinMinimal, TileSkinCapsule, TileSkinClipTag, TileSkinCharcoal:
		return true
	}
	return false
}

// NormalizeTileSizeSkin 清洗为合法值，空 / 非法返回空串（表示“继承上一级”）。
func NormalizeTileSizeSkin(size TileSize, skin TileSkin) (TileSize, TileSkin) {
	if !ValidTileSize(size) {
		size = ""
	}
	if !ValidTileSkin(skin) {
		skin = ""
	}
	return size, skin
}

// defaultTileSize / defaultTileSkin 为挂线右区流动项与无声明入口的兜底默认。
func defaultTileSize() TileSize { return TileSizeM }
func defaultTileSkin() TileSkin { return TileSkinClipTag }

// normalizeStoredTileStyle 清洗持久化字段：非法尺寸/皮肤置空（解析时继承），强调色非合法 Hex 置空。
func normalizeStoredTileStyle(st TileStyle) TileStyle {
	st.Size, st.Skin = NormalizeTileSizeSkin(st.Size, st.Skin)
	st.Accent = normalizeHex(st.Accent)
	return st
}

// resolveTileStyle 按优先级逐字段合并：defaults（偏好默认）→ base（描述符默认）→ override（逐项覆写）。
func resolveTileStyle(defaults, base, override TileStyle) TileStyle {
	out := TileStyle{Size: defaultTileSize(), Skin: defaultTileSkin()}
	apply := func(st TileStyle) {
		if ValidTileSize(st.Size) {
			out.Size = st.Size
		}
		if ValidTileSkin(st.Skin) {
			out.Skin = st.Skin
		}
		if a := normalizeHex(st.Accent); a != "" {
			out.Accent = a
		}
	}
	apply(defaults)
	apply(base)
	apply(override)
	return out
}

// pluginTileStyle 把插件包 TileStyle（字符串字段）转成本包强类型。
func pluginTileStyle(st plugin.TileStyle) TileStyle {
	return TileStyle{Size: TileSize(st.Size), Skin: TileSkin(st.Skin), Accent: st.Accent}
}

// builtinNotchEntries 返回内置居中常驻入口描述符，与插件 NotchEntryDescriptors 完全同构。
// builtin:main 点击唤起主窗；journal / quicknote / search 为受信迷你浮窗（Action.Page 为迷你路由段）。
func builtinNotchEntries() []plugin.NotchEntryDescriptor {
	mini := func(entryID, title, segment string, size TileSize, skin TileSkin) plugin.NotchEntryDescriptor {
		return plugin.NotchEntryDescriptor{
			Key: plugin.EntryKey("builtin", "", entryID), Source: "builtin",
			EntryID: entryID, Title: title, IconName: entryID,
			Action:       plugin.EntryAction{Type: "mini", Page: segment},
			DefaultStyle: plugin.TileStyle{Size: string(size), Skin: string(skin)},
		}
	}
	return []plugin.NotchEntryDescriptor{
		{
			Key: plugin.EntryKey("builtin", "", "main"), Source: "builtin",
			EntryID: "main", Title: "主窗", IconName: "main",
			Action:       plugin.EntryAction{Type: "main", Route: "home"},
			DefaultStyle: plugin.TileStyle{Size: string(TileSizeM), Skin: string(TileSkinClipTag)},
		},
		mini("journal", "今日日记", "journal", TileSizeM, TileSkinClipTag),
		mini("quicknote", "快捷记录", "quicknote", TileSizeM, TileSkinClipTag),
		mini("search", "搜索", "search", TileSizeS, TileSkinClipTag),
	}
}

// NotchLineEntryPref 居中入口的显隐与排序偏好（按 Order 升序，缺省启用）。
type NotchLineEntryPref struct {
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
	Order   int    `json:"order"`
}

// NotchLinePrefs 挂线展示状态（纯 UI 偏好，存 preferences.json 的 notch.line）：
// Pins 为左区固定项 UID（≤24），Dismissed 为已点「×」移出挂线的 UID（≤500，FIFO 修剪），
// ClearedAt 为右区一键清空时间戳（Unix 纳秒；0=从未清空）。
type NotchLinePrefs struct {
	Entries         []NotchLineEntryPref `json:"entries,omitempty"`
	StyleOverrides  map[string]TileStyle `json:"style_overrides,omitempty"`
	DefaultItemSize TileSize             `json:"default_item_size"`
	DefaultItemSkin TileSkin             `json:"default_item_skin"`
	Pins            []string             `json:"pins,omitempty"`
	Dismissed       []string             `json:"dismissed,omitempty"`
	ClearedAt       int64                `json:"cleared_at,omitempty"`
}

const (
	maxLinePins      = 24
	maxLineDismissed = 500
	maxLineEntries   = 32
)

// 默认挂线偏好：右区流动项 M 档，居中入口缺省全部启用（由描述符合并逻辑给默认顺序）。
func defaultNotchLinePrefs() NotchLinePrefs {
	return NotchLinePrefs{DefaultItemSize: defaultTileSize(), DefaultItemSkin: defaultTileSkin()}
}

func normalizeNotchLinePrefs(in NotchLinePrefs) NotchLinePrefs {
	out := in
	if !ValidTileSize(out.DefaultItemSize) {
		out.DefaultItemSize = defaultTileSize()
	}
	if !ValidTileSkin(out.DefaultItemSkin) {
		out.DefaultItemSkin = defaultTileSkin()
	}
	// 条目偏好：去重、按 Order 稳定排序后重排为连续序号。
	type indexed struct {
		pref NotchLineEntryPref
		idx  int
	}
	var list []indexed
	seenEntry := map[string]bool{}
	for i, e := range in.Entries {
		key := strings.TrimSpace(e.Key)
		if key == "" || seenEntry[key] {
			continue
		}
		seenEntry[key] = true
		list = append(list, indexed{NotchLineEntryPref{Key: key, Enabled: e.Enabled, Order: e.Order}, i})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].pref.Order < list[j].pref.Order })
	out.Entries = make([]NotchLineEntryPref, 0, len(list))
	for i, it := range list {
		if len(out.Entries) >= maxLineEntries {
			break
		}
		it.pref.Order = i
		out.Entries = append(out.Entries, it.pref)
	}
	// 逐项样式覆写：仅接受 entry:<key> / pin:<uid> 键，值逐字段清洗。
	out.StyleOverrides = nil
	for key, st := range in.StyleOverrides {
		key = strings.TrimSpace(key)
		kind, rest, ok := strings.Cut(key, ":")
		if !ok || strings.TrimSpace(rest) == "" || (kind != "entry" && kind != "pin") {
			continue
		}
		if out.StyleOverrides == nil {
			out.StyleOverrides = map[string]TileStyle{}
		}
		out.StyleOverrides[key] = normalizeStoredTileStyle(st)
	}
	out.Pins = dedupeTrimmed(in.Pins, maxLinePins)
	out.Dismissed = dedupeKeepLast(in.Dismissed, maxLineDismissed)
	if out.ClearedAt < 0 {
		out.ClearedAt = 0
	}
	return out
}

func dedupeTrimmed(in []string, limit int) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range in {
		v := strings.TrimSpace(s)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// dedupeKeepLast 保留最后一次出现位置（FIFO：再次移出视为最新），超限从最旧端修剪。
func dedupeKeepLast(in []string, limit int) []string {
	var out []string
	pos := map[string]int{}
	for _, s := range in {
		v := strings.TrimSpace(s)
		if v == "" {
			continue
		}
		if idx, ok := pos[v]; ok {
			out = append(out[:idx], out[idx+1:]...)
			for k, x := range pos {
				if x > idx {
					pos[k] = x - 1
				}
			}
		}
		pos[v] = len(out)
		out = append(out, v)
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

// EntryEnabled 返回某居中入口是否启用（无条目偏好时缺省启用）。
func (p NotchLinePrefs) EntryEnabled(key string) bool {
	for _, e := range p.Entries {
		if e.Key == key {
			return e.Enabled
		}
	}
	return true
}

// EntryOrder 返回条目偏好序号（无偏好时返回大数，按描述符原序排后）。
func (p NotchLinePrefs) EntryOrder(key string) int {
	for _, e := range p.Entries {
		if e.Key == key {
			return e.Order
		}
	}
	return 1 << 30
}

// IsPinned / IsDismissed 为 UID 集合查询（小列表线性扫描即可，Pins≤24、Dismissed≤500）。
func (p NotchLinePrefs) IsPinned(uid string) bool    { return containsString(p.Pins, uid) }
func (p NotchLinePrefs) IsDismissed(uid string) bool { return containsString(p.Dismissed, uid) }

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// DismissedSet 构建布局引擎用的快速集合。
func (p NotchLinePrefs) DismissedSet() map[string]bool {
	set := make(map[string]bool, len(p.Dismissed))
	for _, uid := range p.Dismissed {
		set[uid] = true
	}
	return set
}

// PinSet 构建 UID 集合。
func (p NotchLinePrefs) PinSet() map[string]bool {
	set := make(map[string]bool, len(p.Pins))
	for _, uid := range p.Pins {
		set[uid] = true
	}
	return set
}

// EntryStyle 解析居中入口最终样式（偏好默认 < 描述符默认 < entry:<key> 覆写）。
func (p NotchLinePrefs) EntryStyle(key string, descriptorDefault TileStyle) TileStyle {
	defaults := TileStyle{Size: p.DefaultItemSize, Skin: p.DefaultItemSkin}
	var override TileStyle
	if p.StyleOverrides != nil {
		override = p.StyleOverrides["entry:"+key]
	}
	return resolveTileStyle(defaults, descriptorDefault, override)
}

// ItemStyle 解析条目卡最终样式（偏好默认 < pin:<uid> 覆写；流动项无覆写时走类型默认）。
func (p NotchLinePrefs) ItemStyle(uid string) TileStyle {
	defaults := TileStyle{Size: p.DefaultItemSize, Skin: p.DefaultItemSkin}
	var override TileStyle
	if p.StyleOverrides != nil {
		override = p.StyleOverrides["pin:"+uid]
	}
	return resolveTileStyle(defaults, TileStyle{}, override)
}
