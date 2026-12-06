package plugin

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// ToolManifest 描述插件对外声明的一个工具（M4 MCP 聚合只消费 L0 只读工具）。
type ToolManifest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Level       string `json:"level"` // 仅允许 "L0"（只读）
}

// Manifest 是轻 Web 插件唯一的清单格式（manifest.json + index.html）。
// 插件运行在 ui.WebView（Untrusted: true）中，权限只允许 Host SDK 的白名单能力。
type Manifest struct {
	ID          string         `json:"id"` // 仅允许 [a-z0-9-]，长度 2..48
	Name        string         `json:"name"`
	Version     string         `json:"version"`
	Description string         `json:"description"`
	Entry       string         `json:"entry"`       // 默认 "index.html"，禁止 ".." 或绝对路径
	Permissions []string       `json:"permissions"` // 白名单: read_items, write_tags, set_tier, create_note
	Tools       []ToolManifest `json:"tools,omitempty"`
}

// PluginInfo 是插件注册表对外的 JSON 投影，可直接挂到前端或桥接。
type PluginInfo struct {
	Manifest    Manifest `json:"manifest"`
	Builtin     bool     `json:"builtin"`
	DirPath     string   `json:"dirPath,omitempty"` // 仅外部用户目录插件有值，内置插件为空
	BoundMounts []string `json:"boundMounts"`
}

// 插件权限白名单：每一项都对应一个 Host SDK 端点，未声明即 403。
const (
	PermissionReadItems  = "read_items"
	PermissionWriteTags  = "write_tags"
	PermissionSetTier    = "set_tier"
	PermissionCreateNote = "create_note"
)

var allowedPluginPermissions = map[string]struct{}{
	PermissionReadItems:  {},
	PermissionWriteTags:  {},
	PermissionSetTier:    {},
	PermissionCreateNote: {},
}

// pluginIDPattern 只接受小写字母、数字与连字符，长度 2..48。
var pluginIDPattern = regexp.MustCompile(`^[a-z0-9-]{2,48}$`)

// toolNamePattern 约束工具名与 MCP tool name 规范兼容。
var toolNamePattern = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

// normalizeManifest 校验并规范化清单：
//   - ID 严格匹配 [a-z0-9-]{2,48}；
//   - Entry 缺省 index.html，拒绝绝对路径、反斜杠与任何 ".." 片段；
//   - 权限与工具级别只接受白名单值；
//   - 返回的切片均为独立副本，避免调用方修改注册表内部状态。
func normalizeManifest(raw Manifest) (Manifest, error) {
	manifest := raw
	manifest.ID = strings.TrimSpace(raw.ID)
	manifest.Name = strings.TrimSpace(raw.Name)
	manifest.Version = strings.TrimSpace(raw.Version)
	manifest.Description = strings.TrimSpace(raw.Description)
	if !pluginIDPattern.MatchString(manifest.ID) {
		return Manifest{}, fmt.Errorf("插件 ID %q 无效：只允许小写字母、数字与连字符，长度 2..48", raw.ID)
	}
	if manifest.Name == "" {
		return Manifest{}, fmt.Errorf("插件 %q 缺少名称", manifest.ID)
	}

	entry := strings.TrimSpace(raw.Entry)
	if entry == "" {
		entry = "index.html"
	}
	if strings.Contains(entry, "..") {
		return Manifest{}, fmt.Errorf("插件 %q 的入口 %q 含非法路径片段", manifest.ID, entry)
	}
	if strings.HasPrefix(entry, "/") || strings.HasPrefix(entry, `\`) || strings.Contains(entry, `\`) || path.IsAbs(entry) {
		return Manifest{}, fmt.Errorf("插件 %q 的入口 %q 必须是相对路径", manifest.ID, entry)
	}
	cleanEntry := path.Clean(entry)
	if cleanEntry == "." || cleanEntry == ".." || strings.HasPrefix(cleanEntry, "../") {
		return Manifest{}, fmt.Errorf("插件 %q 的入口 %q 越界", manifest.ID, entry)
	}
	manifest.Entry = cleanEntry

	permissions := make([]string, 0, len(raw.Permissions))
	seenPermission := make(map[string]struct{}, len(raw.Permissions))
	for _, permission := range raw.Permissions {
		normalized := strings.TrimSpace(permission)
		if _, ok := allowedPluginPermissions[normalized]; !ok {
			return Manifest{}, fmt.Errorf("插件 %q 声明了未知权限 %q", manifest.ID, permission)
		}
		if _, exists := seenPermission[normalized]; exists {
			continue
		}
		seenPermission[normalized] = struct{}{}
		permissions = append(permissions, normalized)
	}
	manifest.Permissions = permissions

	tools := make([]ToolManifest, 0, len(raw.Tools))
	seenTool := make(map[string]struct{}, len(raw.Tools))
	for _, tool := range raw.Tools {
		normalized := ToolManifest{
			Name:        strings.TrimSpace(tool.Name),
			Description: strings.TrimSpace(tool.Description),
			Level:       strings.TrimSpace(tool.Level),
		}
		if !toolNamePattern.MatchString(normalized.Name) {
			return Manifest{}, fmt.Errorf("插件 %q 的工具名 %q 无效", manifest.ID, tool.Name)
		}
		if normalized.Level != "L0" {
			return Manifest{}, fmt.Errorf("插件 %q 的工具 %q 级别 %q 不受支持（M3 只允许 L0）", manifest.ID, tool.Name, tool.Level)
		}
		if _, exists := seenTool[normalized.Name]; exists {
			return Manifest{}, fmt.Errorf("插件 %q 重复声明工具 %q", manifest.ID, normalized.Name)
		}
		seenTool[normalized.Name] = struct{}{}
		tools = append(tools, normalized)
	}
	manifest.Tools = tools
	return manifest, nil
}

// hasPermission 判断清单是否声明了指定权限。
func hasPermission(manifest Manifest, permission string) bool {
	for _, declared := range manifest.Permissions {
		if declared == permission {
			return true
		}
	}
	return false
}

// cloneManifest 返回清单的深拷贝，防止外部修改注册表内存状态。
func cloneManifest(manifest Manifest) Manifest {
	cloned := manifest
	cloned.Permissions = append([]string(nil), manifest.Permissions...)
	cloned.Tools = append([]ToolManifest(nil), manifest.Tools...)
	return cloned
}
