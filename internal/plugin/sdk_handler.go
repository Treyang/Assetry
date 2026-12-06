package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"

	"assetry/internal/core/libfs"
	"assetry/internal/facade"
)

const (
	// pluginCSP 严格限制插件页面：只允许同源资源与内联样式/脚本，显式禁止外连、iframe 嵌套、表单提交与插件对象。
	pluginCSP = "default-src 'self' 'unsafe-inline' data: blob:; connect-src 'self'; img-src 'self' data: blob:; frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	// sdkMaxBodyBytes 是 Host SDK JSON 请求体上限。
	sdkMaxBodyBytes = 1 << 20
	// maxStaticFileBytes 是非 Seeker 文件回退读入内存的上限（插件静态资源本应很小）。
	maxStaticFileBytes = 64 << 20
)

var (
	// errSDKPermissionDenied 表示插件清单没有声明该 SDK 能力。
	errSDKPermissionDenied = errors.New("插件未声明该权限")
	// errSDKItemNotInMount 表示条目不存在或不属于请求的挂载文件夹（统一按越权拒绝）。
	errSDKItemNotInMount = errors.New("条目不属于该文件夹")
)

// Handler 返回挂到 mygo.Protocol.Handle("assetry-plugin", ...) 的处理器。
// 同时兼容 assetry-plugin://<plugin-id>/<path> 与单元测试里的 /<plugin-id>/<path>。
func (h *Host) Handler() http.Handler {
	return http.HandlerFunc(h.serveHTTP)
}

// serveHTTP 是插件协议的唯一入口：先定位插件，再分流静态资源与同源 Host SDK。
func (h *Host) serveHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	pluginID, rest, ok := parsePluginRequestPath(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	entry := h.plugin(pluginID)
	if entry == nil {
		http.NotFound(w, r)
		return
	}
	if len(rest) > 0 && rest[0] == "_sdk" {
		h.serveSDK(w, r, entry, rest[1:])
		return
	}
	h.serveStatic(w, r, entry, rest)
}

// parsePluginRequestPath 解析插件 ID 与剩余路径段：
//   - 自定义协议：host 是插件 ID，path 是剩余路径；
//   - 测试请求：/<plugin-id>/<path>。
func parsePluginRequestPath(r *http.Request) (string, []string, bool) {
	if r == nil || r.URL == nil {
		return "", nil, false
	}
	if host := strings.ToLower(r.URL.Hostname()); host != "" {
		return host, splitURLPath(r.URL.Path), true
	}
	segments := splitURLPath(r.URL.Path)
	if len(segments) == 0 {
		return "", nil, false
	}
	return strings.ToLower(segments[0]), segments[1:], true
}

// splitURLPath 把 URL 路径拆成非空段；空段直接丢弃，便于识别 index 与 SDK 路由。
func splitURLPath(rawPath string) []string {
	trimmed := strings.Trim(rawPath, "/")
	if trimmed == "" {
		return nil
	}
	parts := strings.Split(trimmed, "/")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// serveStatic 服务插件静态资源：只允许 GET/HEAD，拒绝隐藏文件、路径穿越与符号链接逃逸。
func (h *Host) serveStatic(w http.ResponseWriter, r *http.Request, entry *pluginEntry, segments []string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "插件静态资源只支持 GET / HEAD", http.StatusMethodNotAllowed)
		return
	}
	for _, segment := range segments {
		if !validStaticSegment(segment) {
			http.NotFound(w, r)
			return
		}
	}
	relative := strings.Join(segments, "/")
	if relative == "" {
		relative = entry.manifest.Entry
	}
	clean := path.Clean(relative)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		http.NotFound(w, r)
		return
	}
	for _, segment := range strings.Split(clean, "/") {
		if !validStaticSegment(segment) {
			http.NotFound(w, r)
			return
		}
	}
	if !entry.builtin {
		absolute := filepath.Join(entry.dirPath, filepath.FromSlash(clean))
		within, err := libfs.RealPathWithin(entry.dirPath, absolute)
		if err != nil || !within {
			http.NotFound(w, r)
			return
		}
	}
	file, err := entry.fsys.Open(clean)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.IsDir() || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	seeker, ok := file.(io.ReadSeeker)
	if !ok {
		data, readErr := io.ReadAll(io.LimitReader(file, maxStaticFileBytes+1))
		if readErr != nil || len(data) > maxStaticFileBytes {
			http.NotFound(w, r)
			return
		}
		seeker = bytes.NewReader(data)
	}
	w.Header().Set("Content-Security-Policy", pluginCSP)
	w.Header().Set("Cache-Control", "private, max-age=60")
	http.ServeContent(w, r, path.Base(clean), info.ModTime(), seeker)
}

// validStaticSegment 拒绝 "." / ".." / 反斜杠 / NUL 与所有隐藏文件段。
func validStaticSegment(segment string) bool {
	if segment == "" || segment == "." || segment == ".." {
		return false
	}
	if strings.HasPrefix(segment, ".") {
		return false
	}
	return !strings.ContainsAny(segment, `\`+"\x00")
}

// serveSDK 路由同源 Host SDK 端点。
func (h *Host) serveSDK(w http.ResponseWriter, r *http.Request, entry *pluginEntry, segments []string) {
	if len(segments) == 0 {
		http.NotFound(w, r)
		return
	}
	switch {
	case len(segments) == 1 && segments[0] == "query":
		h.handleSDKQuery(w, r, entry)
	case len(segments) == 1 && segments[0] == "tag":
		h.handleSDKTag(w, r, entry)
	case len(segments) == 1 && segments[0] == "tier":
		h.handleSDKTier(w, r, entry)
	case len(segments) == 1 && segments[0] == "create-note":
		h.handleSDKCreateNote(w, r, entry)
	case len(segments) == 2 && segments[0] == "media":
		h.handleSDKMedia(w, r, entry, segments[1])
	default:
		http.NotFound(w, r)
	}
}

// sdkQueryRequest 是 /_sdk/query 的请求体。
type sdkQueryRequest struct {
	MountUID string `json:"mountUid"`
	Query    string `json:"query"`
	Limit    int    `json:"limit"`
}

// sdkPromptMeta 是生图 Prompt 事实的 JSON 投影。
type sdkPromptMeta struct {
	Prompt         string `json:"prompt"`
	NegativePrompt string `json:"negativePrompt"`
	Parameters     string `json:"parameters"`
	Source         string `json:"source"`
}

// sdkGalleryItem 是画廊卡片需要的条目摘要与 Prompt。
type sdkGalleryItem struct {
	ID          string         `json:"id"`
	UID         string         `json:"uid"`
	Title       string         `json:"title"`
	Kind        string         `json:"kind"`
	Ext         string         `json:"ext"`
	MountUID    string         `json:"mountUid"`
	AssetTier   string         `json:"assetTier"`
	CreatedAt   string         `json:"createdAt"`
	PixelWidth  int            `json:"pixelWidth"`
	PixelHeight int            `json:"pixelHeight"`
	Tags        []string       `json:"tags"`
	MediaURL    string         `json:"mediaUrl"`
	ThumbURL    string         `json:"thumbUrl"`
	PromptMeta  *sdkPromptMeta `json:"promptMeta"`
	HasPrompt   bool           `json:"hasPrompt"`
}

// sdkQueryResponse 是 /_sdk/query 的响应体。
type sdkQueryResponse struct {
	Items []sdkGalleryItem `json:"items"`
	Total int              `json:"total"`
}

// handleSDKQuery 查询已绑定文件夹内的条目并附带每张图的 Prompt 元数据。
func (h *Host) handleSDKQuery(w http.ResponseWriter, r *http.Request, entry *pluginEntry) {
	var request sdkQueryRequest
	if !decodeSDKJSON(w, r, &request) {
		return
	}
	mountUID := strings.TrimSpace(request.MountUID)
	if mountUID == "" {
		writeJSONError(w, http.StatusBadRequest, "缺少 mountUid")
		return
	}
	if err := h.authorizeSDK(entry, mountUID, PermissionReadItems); err != nil {
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}
	result, err := h.facade.Search(r.Context(), facade.SearchRequest{
		Query:       strings.TrimSpace(request.Query),
		Scope:       "mount",
		MountUID:    mountUID,
		ScopePinned: true,
		Limit:       request.Limit,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "检索失败: "+err.Error())
		return
	}
	items := make([]sdkGalleryItem, 0)
	details, err := h.expandSearchGroups(r.Context(), result.Groups, mountUID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "读取条目详情失败: "+err.Error())
		return
	}
	for _, detail := range details {
		items = append(items, galleryItemFromDetail(detail, mountUID))
	}
	writeJSON(w, http.StatusOK, sdkQueryResponse{Items: items, Total: len(items)})
}

// sdkTagRequest 是 /_sdk/tag 的请求体。
type sdkTagRequest struct {
	MountUID string `json:"mountUid"`
	ItemID   string `json:"itemId"`
	Tag      string `json:"tag"`
}

// handleSDKTag 为绑定文件夹内的条目追加标签。
func (h *Host) handleSDKTag(w http.ResponseWriter, r *http.Request, entry *pluginEntry) {
	var request sdkTagRequest
	if !decodeSDKJSON(w, r, &request) {
		return
	}
	mountUID := strings.TrimSpace(request.MountUID)
	itemID := strings.TrimSpace(request.ItemID)
	tag := strings.TrimSpace(request.Tag)
	if mountUID == "" || itemID == "" || tag == "" {
		writeJSONError(w, http.StatusBadRequest, "mountUid、itemId 与 tag 均不能为空")
		return
	}
	if err := h.authorizeSDK(entry, mountUID, PermissionWriteTags); err != nil {
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}
	detail, err := h.boundItem(r.Context(), mountUID, itemID)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}
	result, err := h.facade.AddTagScopedToMount(r.Context(), mountUID, detail.ID, tag)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "追加标签失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"affected": result.Affected, "tag": tag})
}

// sdkTierRequest 是 /_sdk/tier 的请求体。
type sdkTierRequest struct {
	MountUID string `json:"mountUid"`
	ItemID   string `json:"itemId"`
	Tier     string `json:"tier"`
}

// handleSDKTier 把绑定文件夹内的条目切换为精选资产 / 原始资料。
func (h *Host) handleSDKTier(w http.ResponseWriter, r *http.Request, entry *pluginEntry) {
	var request sdkTierRequest
	if !decodeSDKJSON(w, r, &request) {
		return
	}
	mountUID := strings.TrimSpace(request.MountUID)
	itemID := strings.TrimSpace(request.ItemID)
	tier := strings.TrimSpace(request.Tier)
	if mountUID == "" || itemID == "" {
		writeJSONError(w, http.StatusBadRequest, "mountUid 与 itemId 均不能为空")
		return
	}
	if tier != "asset" && tier != "source" {
		writeJSONError(w, http.StatusBadRequest, "tier 只允许 asset / source")
		return
	}
	if err := h.authorizeSDK(entry, mountUID, PermissionSetTier); err != nil {
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}
	detail, err := h.boundItem(r.Context(), mountUID, itemID)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}
	result, err := h.facade.SetTierScopedToMount(r.Context(), mountUID, detail.ID, tier)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "切换归属失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"affected": result.Affected, "tier": tier})
}

// sdkCreateNoteRequest 是 /_sdk/create-note 的请求体。
type sdkCreateNoteRequest struct {
	MountUID string   `json:"mountUid"`
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Tags     []string `json:"tags,omitempty"`
}

// handleSDKCreateNote 在绑定文件夹内新建笔记（正式资产经门面写入 Core）。
func (h *Host) handleSDKCreateNote(w http.ResponseWriter, r *http.Request, entry *pluginEntry) {
	var request sdkCreateNoteRequest
	if !decodeSDKJSON(w, r, &request) {
		return
	}
	mountUID := strings.TrimSpace(request.MountUID)
	title := strings.TrimSpace(request.Title)
	body := strings.TrimSpace(request.Body)
	if mountUID == "" {
		writeJSONError(w, http.StatusBadRequest, "缺少 mountUid")
		return
	}
	if title == "" && body == "" {
		writeJSONError(w, http.StatusBadRequest, "title 与 body 至少填写一项")
		return
	}
	if err := h.authorizeSDK(entry, mountUID, PermissionCreateNote); err != nil {
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}
	tags := make([]string, 0, len(request.Tags))
	for _, tag := range request.Tags {
		if trimmed := strings.TrimSpace(tag); trimmed != "" {
			tags = append(tags, trimmed)
		}
	}
	detail, err := h.facade.CreateNote(r.Context(), facade.CreateNoteRequest{
		MountUID: mountUID,
		Title:    title,
		Body:     body,
		Tags:     tags,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "新建笔记失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":       detail.ID,
		"uid":      detail.UID,
		"title":    detail.Title,
		"mountUid": detail.MountUID,
		"mediaUrl": "",
		"relative": detail.RelativePath,
	})
}

// handleSDKMedia 只输出绑定文件夹内条目的媒体：
// 先校验 read_items + 绑定 + 条目归属，再复用能力门面的媒体处理器读取真实文件。
func (h *Host) handleSDKMedia(w http.ResponseWriter, r *http.Request, entry *pluginEntry, rawUID string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSONError(w, http.StatusMethodNotAllowed, "媒体端点只支持 GET / HEAD")
		return
	}
	mountUID := strings.TrimSpace(r.URL.Query().Get("mountUid"))
	if mountUID == "" {
		writeJSONError(w, http.StatusBadRequest, "缺少 mountUid")
		return
	}
	uid := strings.TrimSpace(rawUID)
	if uid == "" || uid == "." || uid == ".." || strings.ContainsAny(uid, `/\`) {
		writeJSONError(w, http.StatusBadRequest, "无效的条目 UID")
		return
	}
	if err := h.authorizeSDK(entry, mountUID, PermissionReadItems); err != nil {
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}
	detail, err := h.boundItem(r.Context(), mountUID, uid)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}
	proxy := r.Clone(r.Context())
	proxy.URL = &url.URL{Path: "/item/" + url.PathEscape(detail.UID)}
	proxy.RequestURI = proxy.URL.RequestURI()
	h.mediaHandler.ServeHTTP(w, proxy)
}

// authorizeSDK 校验插件已声明权限且目标文件夹已绑定；任一不满足都按 403 拒绝。
func (h *Host) authorizeSDK(entry *pluginEntry, mountUID, permission string) error {
	if entry == nil {
		return ErrPluginNotFound
	}
	if !hasPermission(entry.manifest, permission) {
		return fmt.Errorf("%w: %s", errSDKPermissionDenied, permission)
	}
	if !h.isBound(entry.manifest.ID, mountUID) {
		return fmt.Errorf("%w: %s", ErrMountNotBound, mountUID)
	}
	return nil
}

// boundItem 读取条目并校验其 MountUID 与请求一致，跨挂载一律按越权处理。
func (h *Host) boundItem(ctx context.Context, mountUID, itemID string) (facade.ItemDetailDTO, error) {
	detail, err := h.facade.GetItem(ctx, itemID)
	if err != nil {
		return facade.ItemDetailDTO{}, fmt.Errorf("%w: %s", errSDKItemNotInMount, itemID)
	}
	if detail.MountUID != mountUID {
		return facade.ItemDetailDTO{}, fmt.Errorf("%w: %s", errSDKItemNotInMount, itemID)
	}
	return detail, nil
}

// expandSearchGroups 把组卡展开成条目详情列表：
// Search 的组卡只带封面，完整成员与 Prompt 必须经 facade.GetItem 读取。
func (h *Host) expandSearchGroups(ctx context.Context, groups []facade.ItemGroupDTO, mountUID string) ([]facade.ItemDetailDTO, error) {
	details := make([]facade.ItemDetailDTO, 0)
	seen := make(map[string]struct{})
	for _, group := range groups {
		groupDetail, err := h.facade.GetItem(ctx, group.Cover.ID)
		if err != nil {
			return nil, err
		}
		members := groupDetail.Members
		if len(members) == 0 {
			members = []facade.ItemSummaryDTO{group.Cover}
		}
		for _, member := range members {
			if member.MountUID != mountUID {
				continue
			}
			if _, exists := seen[member.ID]; exists {
				continue
			}
			detail := groupDetail
			if member.ID != groupDetail.ID {
				detail, err = h.facade.GetItem(ctx, member.ID)
				if err != nil {
					return nil, err
				}
			}
			if detail.MountUID != mountUID {
				continue
			}
			seen[member.ID] = struct{}{}
			details = append(details, detail)
		}
	}
	return details, nil
}

// galleryItemFromDetail 把门面详情投影成插件消费的卡片数据，并把媒体地址改写为同源 SDK 路径。
func galleryItemFromDetail(detail facade.ItemDetailDTO, mountUID string) sdkGalleryItem {
	mediaURL := "/_sdk/media/" + url.PathEscape(detail.UID) + "?mountUid=" + url.QueryEscape(mountUID)
	item := sdkGalleryItem{
		ID:          detail.ID,
		UID:         detail.UID,
		Title:       detail.Title,
		Kind:        detail.Kind,
		Ext:         detail.Ext,
		MountUID:    detail.MountUID,
		AssetTier:   detail.AssetTier,
		CreatedAt:   detail.CreatedAt,
		PixelWidth:  detail.PixelWidth,
		PixelHeight: detail.PixelHeight,
		Tags:        append([]string(nil), detail.Tags...),
		MediaURL:    mediaURL,
		ThumbURL:    mediaURL,
	}
	if item.Tags == nil {
		item.Tags = []string{}
	}
	if detail.PromptMeta != nil {
		item.PromptMeta = &sdkPromptMeta{
			Prompt:         detail.PromptMeta.Prompt,
			NegativePrompt: detail.PromptMeta.NegativePrompt,
			Parameters:     detail.PromptMeta.Parameters,
			Source:         detail.PromptMeta.Source,
		}
		item.HasPrompt = strings.TrimSpace(detail.PromptMeta.Prompt) != ""
	}
	return item
}

// decodeSDKJSON 读取并解析 JSON 请求体，统一限制 1MB 上限。
func decodeSDKJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSONError(w, http.StatusMethodNotAllowed, "该 SDK 端点只支持 POST")
		return false
	}
	body := http.MaxBytesReader(w, r.Body, sdkMaxBodyBytes)
	decoder := json.NewDecoder(body)
	if err := decoder.Decode(target); err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "请求体超过 1MB 上限")
			return false
		}
		writeJSONError(w, http.StatusBadRequest, "请求体不是合法 JSON: "+err.Error())
		return false
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		writeJSONError(w, http.StatusBadRequest, "请求体只能包含一个 JSON 对象")
		return false
	}
	return true
}

// writeJSON 输出 JSON 响应。
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// writeJSONError 输出统一错误结构。
func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
