package appui

import (
	"math"
	"slices"
	"sort"
	"strings"

	"assetry/internal/plugin"
)

type TileSize string
type TileSkin string

const (
	TileSizeS, TileSizeM, TileSizeL                                                  TileSize = "S", "M", "L"
	TileSkinMinimal, TileSkinCapsule, TileSkinClipTag, TileSkinCharcoal              TileSkin = "minimal", "capsule", "clip-tag", "charcoal"
	BuiltinEntryMain, BuiltinEntryJournal, BuiltinEntryQuickNote, BuiltinEntrySearch          = "builtin:main", "builtin:journal", "builtin:quicknote", "builtin:search"
	maxLinePins, maxLineDismissed, maxLineEntries                                             = 24, 500, 32
)

type TileStyle struct {
	Size   TileSize `json:"size,omitempty"`
	Skin   TileSkin `json:"skin,omitempty"`
	Accent string   `json:"accent,omitempty"`
}
type NotchLineEntryPref struct {
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
	Order   int    `json:"order"`
}
type NotchLinePrefs struct {
	Entries         []NotchLineEntryPref `json:"entries,omitempty"`
	StyleOverrides  map[string]TileStyle `json:"style_overrides,omitempty"`
	DefaultItemSize TileSize             `json:"default_item_size"`
	DefaultItemSkin TileSkin             `json:"default_item_skin"`
	Pins            []string             `json:"pins,omitempty"`
	Dismissed       []string             `json:"dismissed,omitempty"`
	ClearedAt       int64                `json:"cleared_at,omitempty"`
}

func (s TileSize) Scale() float32 {
	return pick(s == TileSizeS, float32(0.8), pick(s == TileSizeL, float32(1.35), float32(1.0)))
}
func (s TileSize) PhotoMaxHeight() float32 { return float32(math.Round(104 * float64(s.Scale()))) }
func (s TileSize) SlotWidth() float32      { return float32(math.Round(150 * float64(s.Scale()))) }
func (s TileSize) PanelHeight() float32    { return s.PhotoMaxHeight() + 106 }
func (s TileSize) EntryWidth() float32 {
	return pick(s == TileSizeS, float32(64), pick(s == TileSizeL, float32(172), float32(104)))
}
func (s TileSize) EntryHeight() float32 {
	return pick(s == TileSizeS, float32(64), pick(s == TileSizeL, float32(92), float32(80)))
}
func (s TileSize) Width() float32   { return s.SlotWidth() - 14 + LineFrameInset*2 }
func (s TileSize) Height() float32  { return s.PhotoMaxHeight() + LineFrameInset*2 }
func ValidTileSize(s TileSize) bool { return s == TileSizeS || s == TileSizeM || s == TileSizeL }
func ValidTileSkin(s TileSkin) bool {
	return s == TileSkinMinimal || s == TileSkinCapsule || s == TileSkinClipTag || s == TileSkinCharcoal
}
func NormalizeTileSizeSkin(size TileSize, skin TileSkin) (TileSize, TileSkin) {
	return pick(ValidTileSize(size), size, TileSize("")), pick(ValidTileSkin(skin), skin, TileSkin(""))
}
func defaultTileSize() TileSize { return TileSizeM }
func defaultTileSkin() TileSkin { return TileSkinClipTag }
func defaultNotchLinePrefs() NotchLinePrefs {
	return NotchLinePrefs{DefaultItemSize: defaultTileSize(), DefaultItemSkin: defaultTileSkin()}
}
func pluginTileStyle(st plugin.TileStyle) TileStyle {
	return TileStyle{Size: TileSize(st.Size), Skin: TileSkin(st.Skin), Accent: st.Accent}
}
func normalizeStoredTileStyle(st TileStyle) TileStyle {
	st.Size, st.Skin = NormalizeTileSizeSkin(st.Size, st.Skin)
	st.Accent = normalizeHex(st.Accent)
	return st
}
func resolveTileStyle(defaults, base, override TileStyle) TileStyle {
	out := TileStyle{Size: defaultTileSize(), Skin: defaultTileSkin()}
	for _, st := range []TileStyle{defaults, base, override} {
		out.Size = pick(ValidTileSize(st.Size), st.Size, out.Size)
		out.Skin = pick(ValidTileSkin(st.Skin), st.Skin, out.Skin)
		if a := normalizeHex(st.Accent); a != "" {
			out.Accent = a
		}
	}
	return out
}

func builtinNotchEntries() []plugin.NotchEntryDescriptor {
	mini := func(id, title, seg string, size TileSize) plugin.NotchEntryDescriptor {
		return plugin.NotchEntryDescriptor{Key: plugin.EntryKey("builtin", "", id), Source: "builtin", EntryID: id, Title: title, IconName: id, Action: plugin.EntryAction{Type: "mini", Page: seg}, DefaultStyle: plugin.TileStyle{Size: string(size), Skin: string(TileSkinClipTag)}}
	}
	return []plugin.NotchEntryDescriptor{
		{Key: plugin.EntryKey("builtin", "", "main"), Source: "builtin", EntryID: "main", Title: "主窗", IconName: "main", Action: plugin.EntryAction{Type: "main", Route: "home"}, DefaultStyle: plugin.TileStyle{Size: string(TileSizeM), Skin: string(TileSkinClipTag)}},
		mini("journal", "今日日记", "journal", TileSizeM),
		mini("quicknote", "快捷记录", "quicknote", TileSizeM),
		mini("search", "搜索", "search", TileSizeS),
	}
}

func normalizeNotchLinePrefs(in NotchLinePrefs) NotchLinePrefs {
	out := in
	out.DefaultItemSize = pick(ValidTileSize(out.DefaultItemSize), out.DefaultItemSize, defaultTileSize())
	out.DefaultItemSkin = pick(ValidTileSkin(out.DefaultItemSkin), out.DefaultItemSkin, defaultTileSkin())
	var list []NotchLineEntryPref
	seen := map[string]bool{}
	for _, e := range in.Entries {
		if k := strings.TrimSpace(e.Key); k != "" && !seen[k] {
			seen[k] = true
			list = append(list, NotchLineEntryPref{Key: k, Enabled: e.Enabled, Order: e.Order})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Order < list[j].Order })
	if len(list) > maxLineEntries {
		list = list[:maxLineEntries]
	}
	for i := range list {
		list[i].Order = i
	}
	out.Entries, out.StyleOverrides = list, nil
	for key, st := range in.StyleOverrides {
		key = strings.TrimSpace(key)
		kind, rest, ok := strings.Cut(key, ":")
		if !ok || strings.TrimSpace(rest) == "" || (kind != "entry" && kind != "pin") {
			continue
		}
		when(out.StyleOverrides == nil, func() { out.StyleOverrides = map[string]TileStyle{} })
		out.StyleOverrides[key] = normalizeStoredTileStyle(st)
	}
	out.Pins, out.Dismissed, out.ClearedAt = dedupeTrimmed(in.Pins, maxLinePins), dedupeKeepLast(in.Dismissed, maxLineDismissed), max(int64(0), out.ClearedAt)
	return out
}

func dedupeTrimmed(in []string, limit int) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range in {
		if v := strings.TrimSpace(s); v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out
}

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
				when(x > idx, func() { pos[k] = x - 1 })
			}
		}
		pos[v], out = len(out), append(out, v)
	}
	return pick(limit > 0 && len(out) > limit, out[max(0, len(out)-limit):], out)
}

func (p NotchLinePrefs) EntryEnabled(key string) bool {
	for _, e := range p.Entries {
		if e.Key == key {
			return e.Enabled
		}
	}
	return true
}
func (p NotchLinePrefs) EntryOrder(key string) int {
	for _, e := range p.Entries {
		if e.Key == key {
			return e.Order
		}
	}
	return 1 << 30
}
func (p NotchLinePrefs) IsPinned(uid string) bool    { return slices.Contains(p.Pins, uid) }
func (p NotchLinePrefs) IsDismissed(uid string) bool { return slices.Contains(p.Dismissed, uid) }
func stringSet(in []string) map[string]bool {
	set := make(map[string]bool, len(in))
	for _, s := range in {
		set[s] = true
	}
	return set
}
func (p NotchLinePrefs) DismissedSet() map[string]bool { return stringSet(p.Dismissed) }
func (p NotchLinePrefs) PinSet() map[string]bool       { return stringSet(p.Pins) }
func (p NotchLinePrefs) EntryStyle(key string, descDef TileStyle) TileStyle {
	return resolveTileStyle(TileStyle{Size: p.DefaultItemSize, Skin: p.DefaultItemSkin}, descDef, p.StyleOverrides["entry:"+key])
}
func (p NotchLinePrefs) ItemStyle(uid string) TileStyle {
	return resolveTileStyle(TileStyle{Size: p.DefaultItemSize, Skin: p.DefaultItemSkin}, TileStyle{}, p.StyleOverrides["pin:"+uid])
}
