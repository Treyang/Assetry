// Package plugin 实现标准化插件底座 v1：清单校验、双层数据契约、目录发现、assetry-plugin 协议与 RPC 网关、Host SDK。
package plugin

import (
	"assetry/internal/core/identity"
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	ManifestVersion       = 1
	MaxContributesPerKind = 4
	PermKVOwn             = "kv:own"
	PermAssetsRead        = "assets:read"
	PermAssetsWrite       = "assets:write"
	PermNotchBadge        = "notch:badge"
)

var (
	allowedPermissions     = map[string]bool{PermKVOwn: true, PermAssetsRead: true, PermAssetsWrite: true, PermNotchBadge: true}
	allowedTileSizes       = map[string]bool{"S": true, "M": true, "L": true}
	allowedTileSkins       = map[string]bool{"minimal": true, "capsule": true, "clip-tag": true, "charcoal": true}
	allowedWriteKinds      = map[string]bool{"text": true, "markdown": true}
	knownManifestFields    = map[string]bool{"manifestVersion": true, "id": true, "name": true, "version": true, "minHostVersion": true, "description": true, "author": true, "icon": true, "permissions": true, "assetsWrite": true, "contributes": true}
	knownContributesFields = map[string]bool{"notchEntries": true, "sidebarPages": true, "mountViews": true, "inspectorSections": true}
	pluginIDPattern        = regexp.MustCompile(`^[a-z0-9]+(\.[a-z0-9-]+){1,4}$`)
	entryIDPattern         = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	semVerPattern          = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
	accentPattern          = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	mountUIDPattern        = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	svgEventAttrPattern    = regexp.MustCompile(`\son[a-z][a-z0-9_-]*\s*(?:=|>|/|\s)`)
)

type (
	Permission string
	TileStyle  struct {
		Size   string `json:"size,omitempty"`
		Skin   string `json:"skin,omitempty"`
		Accent string `json:"accent,omitempty"`
	}
	EntryAction struct {
		Type   string `json:"type"`
		Page   string `json:"page,omitempty"`
		Route  string `json:"route,omitempty"`
		Width  int    `json:"width,omitempty"`
		Height int    `json:"height,omitempty"`
	}
	NotchEntryContrib struct {
		ID           string      `json:"id"`
		Title        string      `json:"title"`
		Icon         string      `json:"icon"`
		Action       EntryAction `json:"action"`
		DefaultStyle TileStyle   `json:"defaultStyle,omitempty"`
		Badge        bool        `json:"badge,omitempty"`
	}
	SidebarPageContrib struct {
		IconData string `json:"-"`
		ID       string `json:"id"`
		Title    string `json:"title"`
		Icon     string `json:"icon"`
		Page     string `json:"page"`
	}
	MountViewMatch struct {
		Templates []string `json:"templates,omitempty"`
		Kinds     []string `json:"kinds,omitempty"`
	}
	MountViewContrib struct {
		ID    string         `json:"id"`
		Title string         `json:"title"`
		Page  string         `json:"page"`
		Match MountViewMatch `json:"match,omitempty"`
	}
	InspectorMatch struct {
		Kinds []string `json:"kinds,omitempty"`
		Exts  []string `json:"exts,omitempty"`
	}
	InspectorHeight struct {
		Min int `json:"min,omitempty"`
		Max int `json:"max,omitempty"`
	}
	InspectorSectionContrib struct {
		ID     string          `json:"id"`
		Title  string          `json:"title"`
		Page   string          `json:"page"`
		Match  InspectorMatch  `json:"match,omitempty"`
		Height InspectorHeight `json:"height,omitempty"`
	}
	Contributes struct {
		NotchEntries      []NotchEntryContrib       `json:"notchEntries,omitempty"`
		SidebarPages      []SidebarPageContrib      `json:"sidebarPages,omitempty"`
		MountViews        []MountViewContrib        `json:"mountViews,omitempty"`
		InspectorSections []InspectorSectionContrib `json:"inspectorSections,omitempty"`
	}
	Author struct {
		Name string `json:"name,omitempty"`
		URL  string `json:"url,omitempty"`
	}
	AssetsWriteSpec struct {
		Targets []string `json:"targets"`
		Kinds   []string `json:"kinds"`
	}
	Manifest struct {
		ManifestVersion int              `json:"manifestVersion"`
		ID              string           `json:"id"`
		Name            string           `json:"name"`
		Version         string           `json:"version"`
		MinHostVersion  string           `json:"minHostVersion"`
		Description     string           `json:"description,omitempty"`
		Author          *Author          `json:"author,omitempty"`
		Icon            string           `json:"icon,omitempty"`
		Permissions     []Permission     `json:"permissions"`
		AssetsWrite     *AssetsWriteSpec `json:"assetsWrite,omitempty"`
		Contributes     Contributes      `json:"contributes,omitempty"`
		Warnings        []string         `json:"-"`
	}
	NotchEntryDescriptor struct {
		Key          string      `json:"key"`
		Source       string      `json:"source"`
		PluginID     string      `json:"pluginId,omitempty"`
		EntryID      string      `json:"entryId"`
		Title        string      `json:"title"`
		IconPath     string      `json:"iconPath,omitempty"`
		IconName     string      `json:"iconName,omitempty"`
		Action       EntryAction `json:"action"`
		DefaultStyle TileStyle   `json:"defaultStyle"`
		BadgeEnabled bool        `json:"badgeEnabled"`
	}
	rule struct {
		bad bool
		msg string
	}
)

func (m *Manifest) HasPermission(p string) bool { return slices.Contains(m.Permissions, Permission(p)) }
func (m *Manifest) AllowsWriteTarget(t string) bool {
	return m.AssetsWrite != nil && slices.Contains(m.AssetsWrite.Targets, t)
}
func (m *Manifest) AllowsWriteKind(k string) bool {
	return m.AssetsWrite != nil && slices.Contains(m.AssetsWrite.Kinds, k)
}
func ValidatePagePath(p, field string) error { return validatePagePath(p, field) }
func EntryKey(source, pluginID, entryID string) string {
	return pick(source == "builtin", "builtin:"+entryID, pluginID+":"+entryID)
}
func pick[T any](cond bool, a, b T) T {
	if cond {
		return a
	}
	return b
}
func checkRules(rs []rule) error {
	for _, r := range rs {
		if r.bad {
			return fmt.Errorf("%s", r.msg)
		}
	}
	return nil
}
func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
func ParseManifest(data []byte) (*Manifest, error) {
	var raw map[string]json.RawMessage
	var m Manifest
	if err := firstErr(json.Unmarshal(data, &raw), json.Unmarshal(data, &m)); err != nil {
		return nil, fmt.Errorf("manifest.json: JSON 解析失败: %w", err)
	}
	warn := func(keys map[string]json.RawMessage, known map[string]bool, pfx string) {
		for k := range keys {
			if !known[k] {
				m.Warnings = append(m.Warnings, fmt.Sprintf("%s.%s: 未知字段，已忽略", pfx, k))
			}
		}
	}
	warn(raw, knownManifestFields, "manifest")
	if cr, ok := raw["contributes"]; ok {
		var ck map[string]json.RawMessage
		if json.Unmarshal(cr, &ck) == nil {
			warn(ck, knownContributesFields, "manifest.contributes")
		}
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}
func (m *Manifest) Validate() error {
	authorURL, badURL := "", false
	if m.Author != nil && strings.TrimSpace(m.Author.URL) != "" {
		authorURL = m.Author.URL
		u, err := url.Parse(authorURL)
		badURL = err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == ""
	}
	iconExt := strings.ToLower(path.Ext(m.Icon))
	return firstErr(checkRules([]rule{{m.ManifestVersion != ManifestVersion, fmt.Sprintf("manifest.manifestVersion: 必须为 %d，得到 %d", ManifestVersion, m.ManifestVersion)}, {m.ID == "", "manifest.id: 必填"}, {len(m.ID) > 64, "manifest.id: 长度超过 64 字符"}, {!pluginIDPattern.MatchString(m.ID), fmt.Sprintf("manifest.id: %q 不符合 ^[a-z0-9]+(\\.[a-z0-9-]+){1,4}$", m.ID)}, {strings.TrimSpace(m.Name) == "", "manifest.name: 必填"}, {utf8.RuneCountInString(m.Name) > 24, "manifest.name: 超过 24 个字符"}, {!semVerPattern.MatchString(m.Version), fmt.Sprintf("manifest.version: %q 不是合法 SemVer", m.Version)}, {strings.TrimSpace(m.MinHostVersion) == "", "manifest.minHostVersion: 必填"}, {!semVerPattern.MatchString(m.MinHostVersion), fmt.Sprintf("manifest.minHostVersion: %q 不是合法 SemVer", m.MinHostVersion)}, {utf8.RuneCountInString(m.Description) > 120, "manifest.description: 超过 120 个字符"}, {badURL, fmt.Sprintf("manifest.author.url: %q 必须是 http/https 链接", authorURL)}, {m.Icon != "" && iconExt != ".svg" && iconExt != ".png", fmt.Sprintf("manifest.icon: 仅支持 .svg / .png，得到 %q", m.Icon)}}), pick(m.Icon != "", validateRelativeAsset(m.Icon, "icon"), nil), m.validatePermissions(), m.validateContributes())
}
func checkUniqueAllowed[S ~string](items []S, allowed map[string]bool, pfx, badFmt, dupFmt string) error {
	seen := map[string]bool{}
	for i, it := range items {
		s := string(it)
		if !allowed[s] {
			return fmt.Errorf(badFmt, pfx, i, s)
		}
		if seen[s] {
			return fmt.Errorf(dupFmt, pfx, i, s)
		}
		seen[s] = true
	}
	return nil
}
func (m *Manifest) validatePermissions() error {
	if err := checkUniqueAllowed(m.Permissions, allowedPermissions, "manifest.permissions", "%s[%d]: 未开放的权限 %q（v1 仅允许 kv:own / assets:read / assets:write / notch:badge）", "%s[%d]: 权限 %q 重复声明"); err != nil {
		return err
	}
	if !m.HasPermission(PermAssetsWrite) {
		return nil
	}
	if err := checkRules([]rule{{m.AssetsWrite == nil, "manifest.assetsWrite: 声明 assets:write 时必填"}, {m.AssetsWrite != nil && len(m.AssetsWrite.Targets) == 0, "manifest.assetsWrite.targets: 声明 assets:write 时至少一个目标"}, {m.AssetsWrite != nil && len(m.AssetsWrite.Kinds) == 0, "manifest.assetsWrite.kinds: 声明 assets:write 时至少一个类型"}}); err != nil {
		return err
	}
	for i, t := range m.AssetsWrite.Targets {
		if _, ok := identity.ParseULID(t); t != "inbox" && !ok && !mountUIDPattern.MatchString(t) {
			return fmt.Errorf("manifest.assetsWrite.targets[%d]: %q 必须是 \"inbox\" 或合法挂载 UID", i, t)
		}
	}
	return checkUniqueAllowed(m.AssetsWrite.Kinds, allowedWriteKinds, "manifest.assetsWrite.kinds", "%s[%d]: %q 仅允许 text / markdown", "%s[%d]: 类型 %q 重复声明")
}
func (m *Manifest) validateContributes() error {
	c := m.Contributes
	if err := checkRules([]rule{{len(c.NotchEntries) > MaxContributesPerKind, fmt.Sprintf("manifest.contributes.notchEntries: 超过上限 %d 个", MaxContributesPerKind)}, {len(c.SidebarPages) > MaxContributesPerKind, fmt.Sprintf("manifest.contributes.sidebarPages: 超过上限 %d 个", MaxContributesPerKind)}, {len(c.MountViews) > MaxContributesPerKind, fmt.Sprintf("manifest.contributes.mountViews: 超过上限 %d 个", MaxContributesPerKind)}, {len(c.InspectorSections) > MaxContributesPerKind, fmt.Sprintf("manifest.contributes.inspectorSections: 超过上限 %d 个", MaxContributesPerKind)}}); err != nil {
		return err
	}
	seenEntries := map[string]bool{}
	for i, e := range c.NotchEntries {
		pfx := fmt.Sprintf("manifest.contributes.notchEntries[%d]", i)
		if err := firstErr(validateIDTitle(e.ID, e.Title, pfx), checkRules([]rule{{seenEntries[e.ID], fmt.Sprintf("%s.id: 入口 %q 重复声明", pfx, e.ID)}, {e.Action.Type != "mini" && e.Action.Type != "main", fmt.Sprintf("%s.action.type: 必须为 \"mini\" 或 \"main\"，得到 %q", pfx, e.Action.Type)}, {e.Action.Type == "mini" && e.Action.Page == "", fmt.Sprintf("%s.action.page: mini 动作必填页面路径", pfx)}, {e.Action.Width != 0 && (e.Action.Width < 160 || e.Action.Width > 1200), fmt.Sprintf("%s.action.width: 必须在 160–1200 之间或不填，得到 %d", pfx, e.Action.Width)}, {e.Action.Height != 0 && (e.Action.Height < 120 || e.Action.Height > 900), fmt.Sprintf("%s.action.height: 必须在 120–900 之间或不填，得到 %d", pfx, e.Action.Height)}, {e.DefaultStyle.Size != "" && !allowedTileSizes[e.DefaultStyle.Size], fmt.Sprintf("%s.defaultStyle.size: 仅允许 S / M / L，得到 %q", pfx, e.DefaultStyle.Size)}, {e.DefaultStyle.Skin != "" && !allowedTileSkins[e.DefaultStyle.Skin], fmt.Sprintf("%s.defaultStyle.skin: 皮肤不在白名单内，得到 %q", pfx, e.DefaultStyle.Skin)}, {e.DefaultStyle.Accent != "" && !accentPattern.MatchString(e.DefaultStyle.Accent), fmt.Sprintf("%s.defaultStyle.accent: %q 必须是 #RRGGBB 格式", pfx, e.DefaultStyle.Accent)}}), pick(e.Icon != "", validateRelativeAsset(e.Icon, pfx+".icon"), nil), pick(e.Action.Page != "", validatePagePath(e.Action.Page, pfx+".action.page"), nil)); err != nil {
			return err
		}
		seenEntries[e.ID] = true
	}
	checkPage := func(kind string, i int, id, title, page string) error {
		pfx := fmt.Sprintf("manifest.contributes.%s[%d]", kind, i)
		return firstErr(validateIDTitle(id, title, pfx), validatePagePath(page, pfx+".page"))
	}
	for i, p := range c.SidebarPages {
		if p.Icon != "" {
			if err := validateRelativeAsset(p.Icon, fmt.Sprintf("contributes.sidebarPages[%d].icon", i)); err != nil {
				return err
			}
		}
		if err := checkPage("sidebarPages", i, p.ID, p.Title, p.Page); err != nil {
			return err
		}
	}
	for i, v := range c.MountViews {
		if err := checkPage("mountViews", i, v.ID, v.Title, v.Page); err != nil {
			return err
		}
	}
	for i, s := range c.InspectorSections {
		if err := firstErr(checkPage("inspectorSections", i, s.ID, s.Title, s.Page), checkRules([]rule{{s.Height.Min < 0 || s.Height.Max < 0 || (s.Height.Min > 0 && s.Height.Max > 0 && s.Height.Min > s.Height.Max), fmt.Sprintf("manifest.contributes.inspectorSections[%d].height: min/max 不合法（min=%d max=%d）", i, s.Height.Min, s.Height.Max)}})); err != nil {
			return err
		}
	}
	return nil
}
func validateIDTitle(id, title, pfx string) error {
	return checkRules([]rule{{id == "", fmt.Sprintf("manifest.%s.id: 必填", pfx)}, {len(id) > 48 || !entryIDPattern.MatchString(id), fmt.Sprintf("manifest.%s.id: %q 不符合 ^[a-z0-9][a-z0-9-]*$ 或超过 48 字符", pfx, id)}, {strings.TrimSpace(title) == "", fmt.Sprintf("manifest.%s.title: 必填", pfx)}, {utf8.RuneCountInString(title) > 24, fmt.Sprintf("manifest.%s.title: 超过 24 个字符", pfx)}})
}
func validateRelativeAsset(p, field string) error {
	c := path.Clean(p)
	return checkRules([]rule{{p == "", fmt.Sprintf("manifest.%s: 必填", field)}, {strings.Contains(p, "\\") || strings.HasPrefix(p, "/") || path.IsAbs(p), fmt.Sprintf("manifest.%s: %q 必须是插件目录内相对路径", field, p)}, {c == ".." || strings.HasPrefix(c, "../"), fmt.Sprintf("manifest.%s: %q 包含越界路径", field, p)}})
}
func validatePagePath(p, field string) error {
	return firstErr(validateRelativeAsset(p, field), checkRules([]rule{{strings.ToLower(path.Ext(p)) != ".html", fmt.Sprintf("manifest.%s: 页面必须是 .html 文件，得到 %q", field, p)}}))
}
func CompareSemVer(a, b string) int {
	parse := func(v string) (out [4]int, ok bool) {
		if !semVerPattern.MatchString(v) {
			return out, false
		}
		core, _, _ := strings.Cut(v, "+")
		core, pre, hasPre := strings.Cut(core, "-")
		for i, s := range strings.Split(core, ".") {
			n, err := strconv.Atoi(s)
			if err != nil {
				return out, false
			}
			out[i] = n
		}
		out[3] = pick(hasPre && pre != "", 0, 1)
		return out, true
	}
	pa, oka := parse(a)
	pb, okb := parse(b)
	if !oka || !okb {
		return strings.Compare(a, b)
	}
	for i := range 4 {
		if d := cmp.Compare(pa[i], pb[i]); d != 0 {
			return d
		}
	}
	return 0
}
func SanitizeSVG(data []byte) ([]byte, error) {
	lower := strings.ToLower(string(data))
	loc := svgEventAttrPattern.FindString(lower)
	if err := checkRules([]rule{{strings.Contains(lower, "<script"), "SVG 图标包含 <script> 标签，已拒绝"}, {strings.Contains(lower, "<foreignobject"), "SVG 图标包含 <foreignObject> 标签，已拒绝"}, {loc != "", fmt.Sprintf("SVG 图标包含事件属性 %s，已拒绝", strings.TrimSpace(loc))}, {strings.Contains(lower, "javascript:"), "SVG 图标包含 javascript: 链接，已拒绝"}, {!strings.Contains(lower, "<svg"), "SVG 图标缺少 <svg> 根元素，已拒绝"}}); err != nil {
		return nil, err
	}
	return data, nil
}
