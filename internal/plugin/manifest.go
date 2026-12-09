// Package plugin 实现 017 M2 标准化插件底座 v1：清单校验、双层数据契约、
// 目录发现、assetry-plugin 同源协议与 RPC 网关、Host SDK。
//
// 依赖边界（R6，由 scripts/verify.sh 守卫）：本包只允许依赖标准库、
// internal/core/model、internal/core/appconfig、internal/core/identity、
// internal/core/libfs 与 github.com/egoist/mygo 根包（CallerPage）；
// 严禁依赖 internal/core 根包、internal/facade、mygo/ui 与 sqlite 插件。
// 与资产库的全部交互经 HostBackend 窄接口由 internal/ui 接线实现。
package plugin

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"assetry/internal/core/identity"
)

// ManifestVersion 当前支持的清单协议版本。
const ManifestVersion = 1

// MaxContributesPerKind 每类扩展点单插件上限。
const MaxContributesPerKind = 4

// 权限白名单（v1 全集）。出现白名单外权限（如 net:*）即拒绝加载。
const (
	PermKVOwn       = "kv:own"
	PermAssetsRead  = "assets:read"
	PermAssetsWrite = "assets:write"
	PermNotchBadge  = "notch:badge"
)

var allowedPermissions = map[string]bool{
	PermKVOwn:       true,
	PermAssetsRead:  true,
	PermAssetsWrite: true,
	PermNotchBadge:  true,
}

// 挂线入口尺寸档位与皮肤白名单（与 M3 挂线标准化契约一致）。
var (
	allowedTileSizes = map[string]bool{"S": true, "M": true, "L": true}
	allowedTileSkins = map[string]bool{
		"minimal": true, "capsule": true, "clip-tag": true, "charcoal": true,
	}
	allowedWriteKinds = map[string]bool{"text": true, "markdown": true}
)

var (
	pluginIDPattern = regexp.MustCompile(`^[a-z0-9]+(\.[a-z0-9-]+){1,4}$`)
	entryIDPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	semVerPattern   = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
	accentPattern   = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	mountUIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	// svgEventAttrPattern 匹配空白后的 on* 事件属性名（小写文本上预检）。
	svgEventAttrPattern = regexp.MustCompile(`\son[a-z][a-z0-9_-]*\s*(?:=|>|/|\s)`)
)

// TileStyle 挂线入口默认外观（尺寸档 × 皮肤 × 强调色）。
type TileStyle struct {
	Size   string `json:"size,omitempty"`
	Skin   string `json:"skin,omitempty"`
	Accent string `json:"accent,omitempty"`
}

// EntryAction 挂线入口点击动作：mini 为迷你浮窗槽（需 Page），main 为主窗内打开 Route。
type EntryAction struct {
	Type   string `json:"type"`
	Page   string `json:"page,omitempty"`
	Route  string `json:"route,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// NotchEntryContrib 挂线常驻入口扩展点描述。
type NotchEntryContrib struct {
	ID           string      `json:"id"`
	Title        string      `json:"title"`
	Icon         string      `json:"icon"`
	Action       EntryAction `json:"action"`
	DefaultStyle TileStyle   `json:"defaultStyle,omitempty"`
	Badge        bool        `json:"badge,omitempty"`
}

// SidebarPageContrib 主窗侧栏页扩展点描述。
type SidebarPageContrib struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Icon  string `json:"icon"`
	Page  string `json:"page"`
}

// MountViewMatch 文件夹挂载视图匹配条件。
type MountViewMatch struct {
	Templates []string `json:"templates,omitempty"`
	Kinds     []string `json:"kinds,omitempty"`
}

// MountViewContrib 文件夹 1 对多挂载视图扩展点描述。
type MountViewContrib struct {
	ID    string         `json:"id"`
	Title string         `json:"title"`
	Page  string         `json:"page"`
	Match MountViewMatch `json:"match,omitempty"`
}

// InspectorMatch 检查器区段匹配条件。
type InspectorMatch struct {
	Kinds []string `json:"kinds,omitempty"`
	Exts  []string `json:"exts,omitempty"`
}

// InspectorHeight 检查器区段高度范围（像素，0 表示不限）。
type InspectorHeight struct {
	Min int `json:"min,omitempty"`
	Max int `json:"max,omitempty"`
}

// InspectorSectionContrib 检查器底部折叠扩展卡描述。
type InspectorSectionContrib struct {
	ID     string          `json:"id"`
	Title  string          `json:"title"`
	Page   string          `json:"page"`
	Match  InspectorMatch  `json:"match,omitempty"`
	Height InspectorHeight `json:"height,omitempty"`
}

// Contributes 四类标准扩展点集合。
type Contributes struct {
	NotchEntries      []NotchEntryContrib       `json:"notchEntries,omitempty"`
	SidebarPages      []SidebarPageContrib      `json:"sidebarPages,omitempty"`
	MountViews        []MountViewContrib        `json:"mountViews,omitempty"`
	InspectorSections []InspectorSectionContrib `json:"inspectorSections,omitempty"`
}

// Author 插件作者信息（可选）。
type Author struct {
	Name string `json:"name,omitempty"`
	URL  string `json:"url,omitempty"`
}

// AssetsWriteSpec assets:write 的目标与类型白名单。
type AssetsWriteSpec struct {
	Targets []string `json:"targets"`
	Kinds   []string `json:"kinds"`
}

// HasPermission 判断清单是否声明了某权限。
func (m *Manifest) HasPermission(p string) bool {
	for _, got := range m.Permissions {
		if string(got) == p {
			return true
		}
	}
	return false
}

// AllowsWriteTarget 判断某挂载 UID（或 "inbox"）是否在写入白名单内。
func (m *Manifest) AllowsWriteTarget(target string) bool {
	if m.AssetsWrite == nil {
		return false
	}
	for _, t := range m.AssetsWrite.Targets {
		if t == target {
			return true
		}
	}
	return false
}

// AllowsWriteKind 判断写入类型是否在白名单内。
func (m *Manifest) AllowsWriteKind(kind string) bool {
	if m.AssetsWrite == nil {
		return false
	}
	for _, k := range m.AssetsWrite.Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// Manifest 插件清单（manifest.json）强类型契约。
type Manifest struct {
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

	// Warnings 未知字段告警列表（仅告警不拒绝加载），不参与序列化。
	Warnings []string `json:"-"`
}

// Permission 插件权限标识。
type Permission string

// NotchEntryDescriptor 统一挂线描述符：内置入口与外部插件完全同构，供 M3 挂线复用。
type NotchEntryDescriptor struct {
	Key          string      `json:"key"`
	Source       string      `json:"source"` // "builtin" | "plugin"
	PluginID     string      `json:"pluginId,omitempty"`
	EntryID      string      `json:"entryId"`
	Title        string      `json:"title"`
	IconPath     string      `json:"iconPath,omitempty"`
	IconName     string      `json:"iconName,omitempty"`
	Action       EntryAction `json:"action"`
	DefaultStyle TileStyle   `json:"defaultStyle"`
	BadgeEnabled bool        `json:"badgeEnabled"`
}

// EntryKey 生成挂线描述符唯一键：插件入口为 "<pluginID>:<entryID>"，内置入口为 "builtin:<id>"。
func EntryKey(source, pluginID, entryID string) string {
	if source == "builtin" {
		return "builtin:" + entryID
	}
	return pluginID + ":" + entryID
}

var knownManifestFields = map[string]bool{
	"manifestVersion": true, "id": true, "name": true, "version": true,
	"minHostVersion": true, "description": true, "author": true, "icon": true,
	"permissions": true, "assetsWrite": true, "contributes": true,
}

var knownContributesFields = map[string]bool{
	"notchEntries": true, "sidebarPages": true, "mountViews": true, "inspectorSections": true,
}

// ParseManifest 解析并强校验清单字节，仅记录未知字段告警不拒绝加载。
func ParseManifest(data []byte) (*Manifest, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("manifest.json: JSON 解析失败: %w", err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("manifest.json: JSON 解析失败: %w", err)
	}
	for key := range raw {
		if !knownManifestFields[key] {
			m.Warnings = append(m.Warnings, fmt.Sprintf("manifest.%s: 未知字段，已忽略", key))
		}
	}
	if contribRaw, ok := raw["contributes"]; ok {
		var contribKeys map[string]json.RawMessage
		if err := json.Unmarshal(contribRaw, &contribKeys); err == nil {
			for key := range contribKeys {
				if !knownContributesFields[key] {
					m.Warnings = append(m.Warnings, fmt.Sprintf("manifest.contributes.%s: 未知字段，已忽略", key))
				}
			}
		}
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// Validate 校验清单全部字段合法性（页面文件存在性由管理器另行核查）。
func (m *Manifest) Validate() error {
	if m.ManifestVersion != ManifestVersion {
		return fmt.Errorf("manifest.manifestVersion: 必须为 %d，得到 %d", ManifestVersion, m.ManifestVersion)
	}
	if m.ID == "" {
		return fmt.Errorf("manifest.id: 必填")
	}
	if len(m.ID) > 64 {
		return fmt.Errorf("manifest.id: 长度超过 64 字符")
	}
	if !pluginIDPattern.MatchString(m.ID) {
		return fmt.Errorf("manifest.id: %q 不符合 ^[a-z0-9]+(\\.[a-z0-9-]+){1,4}$", m.ID)
	}
	if strings.TrimSpace(m.Name) == "" {
		return fmt.Errorf("manifest.name: 必填")
	}
	if utf8.RuneCountInString(m.Name) > 24 {
		return fmt.Errorf("manifest.name: 超过 24 个字符")
	}
	if !semVerPattern.MatchString(m.Version) {
		return fmt.Errorf("manifest.version: %q 不是合法 SemVer", m.Version)
	}
	if strings.TrimSpace(m.MinHostVersion) == "" {
		return fmt.Errorf("manifest.minHostVersion: 必填")
	}
	if !semVerPattern.MatchString(m.MinHostVersion) {
		return fmt.Errorf("manifest.minHostVersion: %q 不是合法 SemVer", m.MinHostVersion)
	}
	if utf8.RuneCountInString(m.Description) > 120 {
		return fmt.Errorf("manifest.description: 超过 120 个字符")
	}
	if m.Author != nil && strings.TrimSpace(m.Author.URL) != "" {
		u, err := url.Parse(m.Author.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("manifest.author.url: %q 必须是 http/https 链接", m.Author.URL)
		}
	}
	if m.Icon != "" {
		if err := validateRelativeAsset(m.Icon, "icon"); err != nil {
			return err
		}
		ext := strings.ToLower(path.Ext(m.Icon))
		if ext != ".svg" && ext != ".png" {
			return fmt.Errorf("manifest.icon: 仅支持 .svg / .png，得到 %q", m.Icon)
		}
	}
	seenPerms := map[string]bool{}
	for i, p := range m.Permissions {
		if !allowedPermissions[string(p)] {
			return fmt.Errorf("manifest.permissions[%d]: 未开放的权限 %q（v1 仅允许 kv:own / assets:read / assets:write / notch:badge）", i, string(p))
		}
		if seenPerms[string(p)] {
			return fmt.Errorf("manifest.permissions[%d]: 权限 %q 重复声明", i, string(p))
		}
		seenPerms[string(p)] = true
	}
	if m.HasPermission(PermAssetsWrite) {
		if m.AssetsWrite == nil {
			return fmt.Errorf("manifest.assetsWrite: 声明 assets:write 时必填")
		}
		if len(m.AssetsWrite.Targets) == 0 {
			return fmt.Errorf("manifest.assetsWrite.targets: 声明 assets:write 时至少一个目标")
		}
		for i, t := range m.AssetsWrite.Targets {
			if t == "inbox" {
				continue
			}
			if _, ok := identity.ParseULID(t); !ok && !mountUIDPattern.MatchString(t) {
				return fmt.Errorf("manifest.assetsWrite.targets[%d]: %q 必须是 \"inbox\" 或合法挂载 UID", i, t)
			}
		}
		if len(m.AssetsWrite.Kinds) == 0 {
			return fmt.Errorf("manifest.assetsWrite.kinds: 声明 assets:write 时至少一个类型")
		}
		seenKinds := map[string]bool{}
		for i, k := range m.AssetsWrite.Kinds {
			if !allowedWriteKinds[k] {
				return fmt.Errorf("manifest.assetsWrite.kinds[%d]: %q 仅允许 text / markdown", i, k)
			}
			if seenKinds[k] {
				return fmt.Errorf("manifest.assetsWrite.kinds[%d]: 类型 %q 重复声明", i, k)
			}
			seenKinds[k] = true
		}
	}
	c := m.Contributes
	if len(c.NotchEntries) > MaxContributesPerKind {
		return fmt.Errorf("manifest.contributes.notchEntries: 超过上限 %d 个", MaxContributesPerKind)
	}
	if len(c.SidebarPages) > MaxContributesPerKind {
		return fmt.Errorf("manifest.contributes.sidebarPages: 超过上限 %d 个", MaxContributesPerKind)
	}
	if len(c.MountViews) > MaxContributesPerKind {
		return fmt.Errorf("manifest.contributes.mountViews: 超过上限 %d 个", MaxContributesPerKind)
	}
	if len(c.InspectorSections) > MaxContributesPerKind {
		return fmt.Errorf("manifest.contributes.inspectorSections: 超过上限 %d 个", MaxContributesPerKind)
	}
	seenEntries := map[string]bool{}
	for i, e := range c.NotchEntries {
		prefix := fmt.Sprintf("manifest.contributes.notchEntries[%d]", i)
		if err := validateEntryID(e.ID, prefix+".id"); err != nil {
			return err
		}
		if seenEntries[e.ID] {
			return fmt.Errorf("%s.id: 入口 %q 重复声明", prefix, e.ID)
		}
		seenEntries[e.ID] = true
		if err := validateTitle(e.Title, prefix+".title"); err != nil {
			return err
		}
		if e.Icon != "" {
			if err := validateRelativeAsset(e.Icon, prefix+".icon"); err != nil {
				return err
			}
		}
		if e.Action.Type != "mini" && e.Action.Type != "main" {
			return fmt.Errorf("%s.action.type: 必须为 \"mini\" 或 \"main\"，得到 %q", prefix, e.Action.Type)
		}
		if e.Action.Type == "mini" {
			if e.Action.Page == "" {
				return fmt.Errorf("%s.action.page: mini 动作必填页面路径", prefix)
			}
			if err := validatePagePath(e.Action.Page, prefix+".action.page"); err != nil {
				return err
			}
		} else if e.Action.Page != "" {
			if err := validatePagePath(e.Action.Page, prefix+".action.page"); err != nil {
				return err
			}
		}
		if e.Action.Width != 0 && (e.Action.Width < 160 || e.Action.Width > 1200) {
			return fmt.Errorf("%s.action.width: 必须在 160–1200 之间或不填，得到 %d", prefix, e.Action.Width)
		}
		if e.Action.Height != 0 && (e.Action.Height < 120 || e.Action.Height > 900) {
			return fmt.Errorf("%s.action.height: 必须在 120–900 之间或不填，得到 %d", prefix, e.Action.Height)
		}
		if e.DefaultStyle.Size != "" && !allowedTileSizes[e.DefaultStyle.Size] {
			return fmt.Errorf("%s.defaultStyle.size: 仅允许 S / M / L，得到 %q", prefix, e.DefaultStyle.Size)
		}
		if e.DefaultStyle.Skin != "" && !allowedTileSkins[e.DefaultStyle.Skin] {
			return fmt.Errorf("%s.defaultStyle.skin: 皮肤不在白名单内，得到 %q", prefix, e.DefaultStyle.Skin)
		}
		if e.DefaultStyle.Accent != "" && !accentPattern.MatchString(e.DefaultStyle.Accent) {
			return fmt.Errorf("%s.defaultStyle.accent: %q 必须是 #RRGGBB 格式", prefix, e.DefaultStyle.Accent)
		}
	}
	for i, p := range c.SidebarPages {
		prefix := fmt.Sprintf("manifest.contributes.sidebarPages[%d]", i)
		if err := validateEntryID(p.ID, prefix+".id"); err != nil {
			return err
		}
		if err := validateTitle(p.Title, prefix+".title"); err != nil {
			return err
		}
		if err := validatePagePath(p.Page, prefix+".page"); err != nil {
			return err
		}
	}
	for i, v := range c.MountViews {
		prefix := fmt.Sprintf("manifest.contributes.mountViews[%d]", i)
		if err := validateEntryID(v.ID, prefix+".id"); err != nil {
			return err
		}
		if err := validateTitle(v.Title, prefix+".title"); err != nil {
			return err
		}
		if err := validatePagePath(v.Page, prefix+".page"); err != nil {
			return err
		}
	}
	for i, s := range c.InspectorSections {
		prefix := fmt.Sprintf("manifest.contributes.inspectorSections[%d]", i)
		if err := validateEntryID(s.ID, prefix+".id"); err != nil {
			return err
		}
		if err := validateTitle(s.Title, prefix+".title"); err != nil {
			return err
		}
		if err := validatePagePath(s.Page, prefix+".page"); err != nil {
			return err
		}
		if s.Height.Min < 0 || s.Height.Max < 0 || (s.Height.Min > 0 && s.Height.Max > 0 && s.Height.Min > s.Height.Max) {
			return fmt.Errorf("%s.height: min/max 不合法（min=%d max=%d）", prefix, s.Height.Min, s.Height.Max)
		}
	}
	return nil
}

func validateEntryID(id, field string) error {
	if id == "" {
		return fmt.Errorf("manifest.%s: 必填", field)
	}
	if len(id) > 48 || !entryIDPattern.MatchString(id) {
		return fmt.Errorf("manifest.%s: %q 不符合 ^[a-z0-9][a-z0-9-]*$ 或超过 48 字符", field, id)
	}
	return nil
}

func validateTitle(title, field string) error {
	if strings.TrimSpace(title) == "" {
		return fmt.Errorf("manifest.%s: 必填", field)
	}
	if utf8.RuneCountInString(title) > 24 {
		return fmt.Errorf("manifest.%s: 超过 24 个字符", field)
	}
	return nil
}

// validateRelativeAsset 校验插件目录内相对资产路径（禁绝对路径与 .. 逃逸）。
func validateRelativeAsset(p, field string) error {
	if p == "" {
		return fmt.Errorf("manifest.%s: 必填", field)
	}
	if strings.Contains(p, "\\") || strings.HasPrefix(p, "/") || path.IsAbs(p) {
		return fmt.Errorf("manifest.%s: %q 必须是插件目录内相对路径", field, p)
	}
	cleaned := path.Clean(p)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return fmt.Errorf("manifest.%s: %q 包含越界路径", field, p)
	}
	return nil
}

// ValidatePagePath 导出给管理器与接线层复用：Page 必须是插件内 .html 相对路径。
func ValidatePagePath(p, field string) error { return validatePagePath(p, field) }

func validatePagePath(p, field string) error {
	if err := validateRelativeAsset(p, field); err != nil {
		return err
	}
	if strings.ToLower(path.Ext(p)) != ".html" {
		return fmt.Errorf("manifest.%s: 页面必须是 .html 文件，得到 %q", field, p)
	}
	return nil
}

// CompareSemVer 比较两个 SemVer 版本：a < b 返回 -1，相等 0，大于 1。
// 构建元数据（+...）不参与比较，预发布版本小于正式版（简化近似：有预发布即视为更小）。
func CompareSemVer(a, b string) int {
	pa, oka := parseSemVer(a)
	pb, okb := parseSemVer(b)
	if !oka || !okb {
		return strings.Compare(a, b)
	}
	for i := 0; i < 3; i++ {
		if pa.nums[i] != pb.nums[i] {
			if pa.nums[i] < pb.nums[i] {
				return -1
			}
			return 1
		}
	}
	if pa.pre != pb.pre {
		if pa.pre {
			return -1
		}
		return 1
	}
	return 0
}

type semVerParts struct {
	nums [3]int
	pre  bool
}

func parseSemVer(v string) (semVerParts, bool) {
	if !semVerPattern.MatchString(v) {
		return semVerParts{}, false
	}
	core := v
	if idx := strings.Index(core, "+"); idx >= 0 {
		core = core[:idx]
	}
	pre := ""
	if idx := strings.Index(core, "-"); idx >= 0 {
		pre = core[idx+1:]
		core = core[:idx]
	}
	parts := strings.Split(core, ".")
	var out semVerParts
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(parts[i])
		if err != nil {
			return semVerParts{}, false
		}
		out.nums[i] = n
	}
	out.pre = pre != ""
	return out, true
}

// SanitizeSVG 对插件 SVG 图标做白名单清洗校验：拒绝 <script>、on* 事件属性、
// javascript: 链接与 <foreignObject>，返回清洗失败原因；通过时原样返回。
// 调用方负责以静态协议输出并强制 nosniff（见 protocol.go）。
func SanitizeSVG(data []byte) ([]byte, error) {
	text := string(data)
	lower := strings.ToLower(text)
	if strings.Contains(lower, "<script") {
		return nil, fmt.Errorf("SVG 图标包含 <script> 标签，已拒绝")
	}
	if strings.Contains(lower, "<foreignobject") {
		return nil, fmt.Errorf("SVG 图标包含 <foreignObject> 标签，已拒绝")
	}
	// 事件属性 on*：空白后跟 on + 字母的属性名（onload= / onclick=' / onfocus 等）。
	if loc := svgEventAttrPattern.FindString(lower); loc != "" {
		return nil, fmt.Errorf("SVG 图标包含事件属性 %s，已拒绝", strings.TrimSpace(loc))
	}
	if strings.Contains(lower, "javascript:") {
		return nil, fmt.Errorf("SVG 图标包含 javascript: 链接，已拒绝")
	}
	if !strings.Contains(lower, "<svg") {
		return nil, fmt.Errorf("SVG 图标缺少 <svg> 根元素，已拒绝")
	}
	return data, nil
}
