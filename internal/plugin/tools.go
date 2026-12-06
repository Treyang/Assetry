package plugin

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"assetry/internal/facade"
)

// ToolSpec 是插件声明工具在 M4 MCP 聚合层的注册投影。
type ToolSpec struct {
	Name        string `json:"name"`
	PluginID    string `json:"pluginId"`
	ToolName    string `json:"toolName"`
	Description string `json:"description"`
	Level       string `json:"level"`
}

// PromptListEntry 是 list_prompts 工具输出的一条生图 Prompt 摘要。
type PromptListEntry struct {
	ItemID       string               `json:"itemId"`
	UID          string               `json:"uid"`
	Title        string               `json:"title"`
	MountUID     string               `json:"mountUid"`
	RelativePath string               `json:"relativePath"`
	MediaURL     string               `json:"mediaUrl"`
	PromptMeta   facade.PromptMetaDTO `json:"promptMeta"`
}

// PromptListResult 是 list_prompts 工具的输出。
type PromptListResult struct {
	Items []PromptListEntry `json:"items"`
	Total int               `json:"total"`
}

// ListDeclaredTools 返回全部 L0 只读插件工具，全名格式 plugin_<pluginID>_<toolName>。
func (h *Host) ListDeclaredTools() []ToolSpec {
	plugins := h.ListPlugins()
	specs := make([]ToolSpec, 0)
	for _, info := range plugins {
		for _, tool := range info.Manifest.Tools {
			if tool.Level != "L0" {
				continue
			}
			specs = append(specs, ToolSpec{
				Name:        declaredToolFullName(info.Manifest.ID, tool.Name),
				PluginID:    info.Manifest.ID,
				ToolName:    tool.Name,
				Description: tool.Description,
				Level:       tool.Level,
			})
		}
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })
	return specs
}

// declaredToolFullName 把插件 ID 与工具名拼成 MCP 兼容的全名（连字符替换为下划线）。
func declaredToolFullName(pluginID, toolName string) string {
	normalize := func(value string) string {
		return strings.ReplaceAll(strings.TrimSpace(value), "-", "_")
	}
	return "plugin_" + normalize(pluginID) + "_" + normalize(toolName)
}

// CallDeclaredTool 调用一个已声明的 L0 插件工具。
// M3 只内置实现 image-gen-gallery/list_prompts；其余声明工具如实返回「暂未实现」，绝不伪造结果。
func (h *Host) CallDeclaredTool(ctx context.Context, fullName string, args map[string]any) (any, error) {
	name := strings.TrimSpace(fullName)
	spec, ok := h.findDeclaredTool(name)
	if !ok {
		return nil, fmt.Errorf("未找到插件工具: %s", name)
	}
	if spec.Level != "L0" {
		return nil, fmt.Errorf("工具 %s 不是 L0 只读工具，M3 不允许调用", name)
	}
	switch {
	case spec.PluginID == "image-gen-gallery" && spec.ToolName == "list_prompts":
		return h.callListPrompts(ctx, spec, args)
	default:
		return nil, fmt.Errorf("插件工具 %s 尚未内置实现", name)
	}
}

// findDeclaredTool 在注册表的 L0 工具中查找全名。
func (h *Host) findDeclaredTool(fullName string) (ToolSpec, bool) {
	for _, spec := range h.ListDeclaredTools() {
		if spec.Name == fullName {
			return spec, true
		}
	}
	return ToolSpec{}, false
}

// callListPrompts 实现 image-gen-gallery/list_prompts：
// 读取 args["mountUid"] 指定文件夹或该插件全部已绑定文件夹，返回所有带生图 Prompt 元数据的图片。
func (h *Host) callListPrompts(ctx context.Context, spec ToolSpec, args map[string]any) (any, error) {
	entry := h.plugin(spec.PluginID)
	if entry == nil {
		return nil, fmt.Errorf("%w: %s", ErrPluginNotFound, spec.PluginID)
	}
	if !hasPermission(entry.manifest, PermissionReadItems) {
		return nil, fmt.Errorf("%w: %s", errSDKPermissionDenied, PermissionReadItems)
	}
	mountUIDs, err := h.listPromptMounts(spec.PluginID, args)
	if err != nil {
		return nil, err
	}
	result := PromptListResult{Items: make([]PromptListEntry, 0)}
	seen := make(map[string]struct{})
	for _, mountUID := range mountUIDs {
		response, searchErr := h.facade.Search(ctx, facade.SearchRequest{
			Scope:       "mount",
			MountUID:    mountUID,
			ScopePinned: true,
			Limit:       500,
		})
		if searchErr != nil {
			return nil, fmt.Errorf("检索文件夹 %s 失败: %w", mountUID, searchErr)
		}
		details, expandErr := h.expandSearchGroups(ctx, response.Groups, mountUID)
		if expandErr != nil {
			return nil, fmt.Errorf("读取文件夹 %s 的条目详情失败: %w", mountUID, expandErr)
		}
		for _, detail := range details {
			if detail.Kind != "image" {
				continue
			}
			if _, exists := seen[detail.ID]; exists {
				continue
			}
			if detail.MountUID != mountUID || detail.PromptMeta == nil {
				continue
			}
			if strings.TrimSpace(detail.PromptMeta.Prompt) == "" {
				continue
			}
			seen[detail.ID] = struct{}{}
			result.Items = append(result.Items, PromptListEntry{
				ItemID:       detail.ID,
				UID:          detail.UID,
				Title:        detail.Title,
				MountUID:     detail.MountUID,
				RelativePath: detail.RelativePath,
				MediaURL:     "/_sdk/media/" + detail.UID + "?mountUid=" + mountUID,
				PromptMeta:   *detail.PromptMeta,
			})
		}
	}
	result.Total = len(result.Items)
	return result, nil
}

// listPromptMounts 解析 list_prompts 的目标文件夹：
//   - args["mountUid"] 非空：必须已绑定给该插件；
//   - 未提供：返回该插件全部已绑定文件夹（排序稳定）。
func (h *Host) listPromptMounts(pluginID string, args map[string]any) ([]string, error) {
	raw, provided := args["mountUid"]
	if provided && raw != nil {
		mountUID, ok := raw.(string)
		if !ok {
			return nil, errors.New("args.mountUid 必须是字符串")
		}
		trimmed := strings.TrimSpace(mountUID)
		if trimmed != "" {
			if !h.isBound(pluginID, trimmed) {
				return nil, fmt.Errorf("%w: %s", ErrMountNotBound, trimmed)
			}
			return []string{trimmed}, nil
		}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return sortedStringSet(h.bindings[pluginID]), nil
}
