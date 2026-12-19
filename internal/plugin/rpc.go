package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// RPC 错误码全集（固定枚举，插件页据此分支）。
const (
	CodePermissionDenied = "permission_denied"
	CodeInvalidParams    = "invalid_params"
	CodeQuotaExceeded    = "quota_exceeded"
	CodeConflict         = "conflict"
	CodeNotFound         = "not_found"
	CodeRateLimited      = "rate_limited"
	CodeHostUnavailable  = "host_unavailable"
)

// ErrNotFound 宿主窄接口实现返回以映射 not_found。
var ErrNotFound = errors.New("not_found")

// ErrAssetConflict 宿主 updateText 检测到三元组基线不一致时返回以映射 conflict。
var ErrAssetConflict = errors.New("conflict")

// RPCError 结构化 RPC 错误。
type RPCError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return e.Code + ": " + e.Message }

func rpcErr(code, format string, args ...any) *RPCError {
	return &RPCError{Code: code, Message: fmt.Sprintf(format, args...)}
}

func mapBackendErr(err error) *RPCError {
	if errors.Is(err, ErrNotFound) {
		return rpcErr(CodeNotFound, "%v", err)
	}
	if errors.Is(err, ErrAssetConflict) || errors.Is(err, ErrKVConflict) {
		return rpcErr(CodeConflict, "%v", err)
	}
	if errors.Is(err, ErrKVQuotaExceeded) {
		return rpcErr(CodeQuotaExceeded, "%v", err)
	}
	// 未知后端错误脱敏：原始细节（含磁盘绝对路径等）只进服务端日志，绝不回传插件页。
	log.Printf("assetry/plugin: 后端错误（已脱敏）: %v", err)
	return rpcErr(CodeHostUnavailable, "宿主处理失败，请稍后再试")
}

// 限流红线：每插件 50 rps、突发 100（令牌桶）。
const (
	rateLimitPerSecond = 50.0
	rateLimitBurst     = 100.0
)

type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*tokenBucket
	now     func() time.Time
}

type tokenBucket struct {
	tokens float64
	last   time.Time
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{buckets: map[string]*tokenBucket{}, now: time.Now}
}

func (r *rateLimiter) Allow(pluginID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	b, ok := r.buckets[pluginID]
	if !ok {
		b = &tokenBucket{tokens: rateLimitBurst, last: now}
		r.buckets[pluginID] = b
	}
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * rateLimitPerSecond
		if b.tokens > rateLimitBurst {
			b.tokens = rateLimitBurst
		}
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// 方法 → 所需权限（空字符串表示不需要权限）。
var rpcMethodPermission = map[string]string{
	"host.info":          "",
	"kv.get":             PermKVOwn,
	"kv.set":             PermKVOwn,
	"kv.delete":          PermKVOwn,
	"kv.list":            PermKVOwn,
	"kv.transact":        PermKVOwn,
	"assets.search":      PermAssetsRead,
	"assets.get":         PermAssetsRead,
	"assets.readText":    PermAssetsRead,
	"assets.createText":  PermAssetsWrite,
	"assets.updateText":  PermAssetsWrite,
	"ui.toast":           "",
	"ui.openItem":        "",
	"ui.openSidebarPage": "",
	"ui.close":           "",
	"ui.resize":          "",
	"notch.setBadge":     PermNotchBadge,
	"notch.setSummary":   PermNotchBadge,
}

// dispatch 执行 RPC：步骤 3 权限 → 4 参数 → 5 限流 → 6 执行。
// （步骤 1 身份绑定、2 启用状态由协议层先行校验。）
func (h *Handler) dispatch(ctx context.Context, pluginID string, pageCtx PageContext, method string, rawParams json.RawMessage) (any, *RPCError) {
	required, known := rpcMethodPermission[method]
	if !known {
		return nil, rpcErr(CodeInvalidParams, "未知方法 %q", method)
	}
	mgr := h.manager
	if required != "" {
		if !mgr.HasGrantedPermission(pluginID, required) {
			return nil, rpcErr(CodePermissionDenied, "插件未获授权权限 %s", required)
		}
	}
	// 参数预解析（各方法自带校验入口在 exec 内先行完成，限流在其后）。
	params, perr := parseRPCParams(method, rawParams)
	if perr != nil {
		return nil, perr
	}
	if !h.limiter.Allow(pluginID) {
		return nil, rpcErr(CodeRateLimited, "调用过于频繁，请稍后再试")
	}
	return h.exec(ctx, pluginID, pageCtx, method, params)
}

type kvGetParams struct {
	Key string `json:"key"`
}

type kvSetParams struct {
	Key        string          `json:"key"`
	Value      json.RawMessage `json:"value"`
	IfRevision *int64          `json:"ifRevision,omitempty"`
}

type kvDeleteParams struct {
	Key string `json:"key"`
}

type kvListParams struct {
	Prefix string `json:"prefix,omitempty"`
}

type kvTransactParams struct {
	Ops        []KVOp `json:"ops"`
	IfRevision *int64 `json:"ifRevision,omitempty"`
}

type assetsSearchParams struct {
	Query  string `json:"query,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Kind   string `json:"kind,omitempty"`
}

type uidParams struct {
	UID string `json:"uid"`
}

type createTextParams struct {
	Target  string `json:"target"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Kind    string `json:"kind,omitempty"`
}

type updateTextParams struct {
	UID      string       `json:"uid"`
	Content  string       `json:"content"`
	Expected TextBaseline `json:"expected"`
}

type toastParams struct {
	Text string `json:"text"`
}

type resizeParams struct {
	Height int `json:"height"`
}

type openSidebarPageParams struct {
	PageID string `json:"pageId"`
}

type setBadgeParams struct {
	Key   string `json:"key"`
	Count *int   `json:"count"`
}

type setSummaryParams struct {
	Key      string   `json:"key"`
	Summary  string   `json:"summary"`
	Progress *float64 `json:"progress,omitempty"`
}

func parseRPCParams(method string, raw json.RawMessage) (any, *RPCError) {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	bad := func(format string, args ...any) *RPCError {
		return rpcErr(CodeInvalidParams, format, args...)
	}
	decode := func(dst any) error {
		if err := json.Unmarshal(raw, dst); err != nil {
			return err
		}
		return nil
	}
	switch method {
	case "host.info", "ui.close":
		return nil, nil
	case "kv.get":
		var p kvGetParams
		if err := decode(&p); err != nil {
			return nil, bad("kv.get 参数解析失败: %v", err)
		}
		if err := validateKVKey(p.Key); err != nil {
			return nil, bad("%v", err)
		}
		return p, nil
	case "kv.set":
		var p kvSetParams
		if err := decode(&p); err != nil {
			return nil, bad("kv.set 参数解析失败: %v", err)
		}
		if err := validateKVKey(p.Key); err != nil {
			return nil, bad("%v", err)
		}
		if len(p.Value) == 0 {
			return nil, bad("kv.set.value 必填")
		}
		if err := validateKVValue(p.Value); err != nil {
			if errors.Is(err, ErrKVQuotaExceeded) {
				return nil, rpcErr(CodeQuotaExceeded, "%v", err)
			}
			return nil, bad("%v", err)
		}
		return p, nil
	case "kv.delete":
		var p kvDeleteParams
		if err := decode(&p); err != nil {
			return nil, bad("kv.delete 参数解析失败: %v", err)
		}
		if err := validateKVKey(p.Key); err != nil {
			return nil, bad("%v", err)
		}
		return p, nil
	case "kv.list":
		var p kvListParams
		if err := decode(&p); err != nil {
			return nil, bad("kv.list 参数解析失败: %v", err)
		}
		return p, nil
	case "kv.transact":
		var p kvTransactParams
		if err := decode(&p); err != nil {
			return nil, bad("kv.transact 参数解析失败: %v", err)
		}
		if len(p.Ops) == 0 {
			return nil, bad("kv.transact.ops 非空必填")
		}
		for _, op := range p.Ops {
			if op.Op != "set" && op.Op != "delete" {
				return nil, bad("kv.transact.ops.op 仅允许 set/delete")
			}
			if err := validateKVKey(op.Key); err != nil {
				return nil, bad("%v", err)
			}
			if op.Op == "set" {
				if err := validateKVValue(op.Value); err != nil {
					if errors.Is(err, ErrKVQuotaExceeded) {
						return nil, rpcErr(CodeQuotaExceeded, "%v", err)
					}
					return nil, bad("%v", err)
				}
			}
		}
		return p, nil
	case "assets.search":
		var p assetsSearchParams
		if err := decode(&p); err != nil {
			return nil, bad("assets.search 参数解析失败: %v", err)
		}
		if p.Limit < 0 || p.Offset < 0 {
			return nil, bad("assets.search.limit/offset 不能为负")
		}
		if p.Limit == 0 {
			p.Limit = 50
		}
		if p.Limit > 100 {
			p.Limit = 100
		}
		return p, nil
	case "assets.get", "assets.readText":
		var p uidParams
		if err := decode(&p); err != nil {
			return nil, bad("%s 参数解析失败: %v", method, err)
		}
		if strings.TrimSpace(p.UID) == "" {
			return nil, bad("%s.uid 必填", method)
		}
		return p, nil
	case "assets.createText":
		var p createTextParams
		if err := decode(&p); err != nil {
			return nil, bad("assets.createText 参数解析失败: %v", err)
		}
		if strings.TrimSpace(p.Target) == "" || strings.TrimSpace(p.Name) == "" {
			return nil, bad("assets.createText.target/name 必填")
		}
		if err := validatePlainFileName(p.Name); err != nil {
			return nil, bad("%v", err)
		}
		if len(p.Content) > (1 << 20) {
			return nil, bad("assets.createText.content 超过 1 MiB 上限")
		}
		return p, nil
	case "assets.updateText":
		var p updateTextParams
		if err := decode(&p); err != nil {
			return nil, bad("assets.updateText 参数解析失败: %v", err)
		}
		if strings.TrimSpace(p.UID) == "" {
			return nil, bad("assets.updateText.uid 必填")
		}
		if p.Expected.Sha256 == "" && p.Expected.MtimeNs == "" && p.Expected.Size == 0 {
			return nil, bad("assets.updateText.expected 三元组基线必填")
		}
		if len(p.Content) > (1 << 20) {
			return nil, bad("assets.updateText.content 超过 1 MiB 上限")
		}
		return p, nil
	case "ui.toast":
		var p toastParams
		if err := decode(&p); err != nil {
			return nil, bad("ui.toast 参数解析失败: %v", err)
		}
		if strings.TrimSpace(p.Text) == "" || utf8.RuneCountInString(p.Text) > 200 {
			return nil, bad("ui.toast.text 必填且不超过 200 字")
		}
		return p, nil
	case "ui.openItem":
		var p uidParams
		if err := decode(&p); err != nil {
			return nil, bad("ui.openItem 参数解析失败: %v", err)
		}
		if strings.TrimSpace(p.UID) == "" {
			return nil, bad("ui.openItem.uid 必填")
		}
		return p, nil
	case "ui.openSidebarPage":
		var p openSidebarPageParams
		if err := decode(&p); err != nil {
			return nil, bad("ui.openSidebarPage 参数解析失败: %v", err)
		}
		if strings.TrimSpace(p.PageID) == "" {
			return nil, bad("ui.openSidebarPage.pageId 必填")
		}
		return p, nil
	case "ui.resize":
		var p resizeParams
		if err := decode(&p); err != nil {
			return nil, bad("ui.resize 参数解析失败: %v", err)
		}
		if p.Height <= 0 || p.Height > 2000 {
			return nil, bad("ui.resize.height 须在 1–2000 之间")
		}
		return p, nil
	case "notch.setBadge":
		var p setBadgeParams
		if err := decode(&p); err != nil {
			return nil, bad("notch.setBadge 参数解析失败: %v", err)
		}
		if strings.TrimSpace(p.Key) == "" {
			return nil, bad("notch.setBadge.key 必填")
		}
		if p.Count != nil && *p.Count < 0 {
			return nil, bad("notch.setBadge.count 不能为负")
		}
		return p, nil
	case "notch.setSummary":
		var p setSummaryParams
		if err := decode(&p); err != nil {
			return nil, bad("notch.setSummary 参数解析失败: %v", err)
		}
		if strings.TrimSpace(p.Key) == "" {
			return nil, bad("notch.setSummary.key 必填")
		}
		if utf8.RuneCountInString(p.Summary) > 120 {
			return nil, bad("notch.setSummary.summary 不超过 120 字")
		}
		if p.Progress != nil && (*p.Progress < 0 || *p.Progress > 1) {
			return nil, bad("notch.setSummary.progress 须在 0–1 之间")
		}
		return p, nil
	}
	return nil, bad("未知方法 %q", method)
}

func validatePlainFileName(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("invalid_params: assets.createText.name 不合法")
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return fmt.Errorf("invalid_params: assets.createText.name 必须是纯文件名，不含路径")
	}
	if utf8.RuneCountInString(name) > 200 {
		return fmt.Errorf("invalid_params: assets.createText.name 过长")
	}
	return nil
}

func (h *Handler) exec(ctx context.Context, pluginID string, pageCtx PageContext, method string, params any) (any, *RPCError) {
	mgr := h.manager
	backend := mgr.Backend()
	switch method {
	case "host.info":
		if backend == nil {
			return nil, rpcErr(CodeHostUnavailable, "宿主尚未接线")
		}
		return backend.HostInfo(), nil
	case "kv.get", "kv.set", "kv.delete", "kv.list", "kv.transact":
		return h.execKV(pluginID, method, params)
	case "assets.search":
		if backend == nil {
			return nil, rpcErr(CodeHostUnavailable, "宿主尚未接线")
		}
		p := params.(assetsSearchParams)
		res, err := backend.SearchAssets(ctx, AssetSearchRequest{Query: p.Query, Limit: p.Limit, Offset: p.Offset, Kind: p.Kind})
		if err != nil {
			return nil, mapBackendErr(err)
		}
		if res.Items == nil {
			res.Items = []AssetSummary{}
		}
		return res, nil
	case "assets.get":
		if backend == nil {
			return nil, rpcErr(CodeHostUnavailable, "宿主尚未接线")
		}
		p := params.(uidParams)
		res, err := backend.GetAsset(ctx, p.UID)
		if err != nil {
			return nil, mapBackendErr(err)
		}
		return res, nil
	case "assets.readText":
		if backend == nil {
			return nil, rpcErr(CodeHostUnavailable, "宿主尚未接线")
		}
		p := params.(uidParams)
		res, err := backend.ReadAssetText(ctx, p.UID)
		if err != nil {
			return nil, mapBackendErr(err)
		}
		if len(res.Content) > (1 << 20) {
			return nil, rpcErr(CodeHostUnavailable, "文本超过 1 MiB 上限，未返回")
		}
		return res, nil
	case "assets.createText":
		if backend == nil {
			return nil, rpcErr(CodeHostUnavailable, "宿主尚未接线")
		}
		p := params.(createTextParams)
		manifest := mgr.ManifestOf(pluginID)
		if manifest == nil || !manifest.AllowsWriteTarget(p.Target) {
			return nil, rpcErr(CodePermissionDenied, "写入目标 %q 不在 assetsWrite.targets 白名单内", p.Target)
		}
		kind := p.Kind
		if kind == "" {
			kind = inferWriteKind(p.Name)
		}
		if kind == "" || !manifest.AllowsWriteKind(kind) {
			return nil, rpcErr(CodePermissionDenied, "写入类型 %q 不在 assetsWrite.kinds 白名单内", kind)
		}
		res, err := backend.CreateTextAsset(ctx, CreateTextAssetRequest{
			PluginID: pluginID, Target: p.Target, Name: p.Name, Content: p.Content, Kind: kind,
		})
		if err != nil {
			return nil, mapBackendErr(err)
		}
		// 成功回主线程提交后在宿主侧登记归属（无跨层事务，先建资产再登记）。
		if err := mgr.RecordOwned(pluginID, res.UID); err != nil {
			return nil, mapBackendErr(err)
		}
		return res, nil
	case "assets.updateText":
		if backend == nil {
			return nil, rpcErr(CodeHostUnavailable, "宿主尚未接线")
		}
		p := params.(updateTextParams)
		if !mgr.Owns(pluginID, p.UID) {
			return nil, rpcErr(CodePermissionDenied, "条目 %s 不在插件归属登记（owned.json）内，拒绝更新", p.UID)
		}
		res, err := backend.UpdateTextAsset(ctx, UpdateTextAssetRequest{UID: p.UID, Content: p.Content, Expected: p.Expected})
		if err != nil {
			return nil, mapBackendErr(err)
		}
		return res, nil
	case "ui.toast":
		if backend == nil {
			return nil, rpcErr(CodeHostUnavailable, "宿主尚未接线")
		}
		backend.ShowToast(params.(toastParams).Text)
		return map[string]any{"ok": true}, nil
	case "ui.openItem":
		if backend == nil {
			return nil, rpcErr(CodeHostUnavailable, "宿主尚未接线")
		}
		backend.OpenItem(params.(uidParams).UID)
		return map[string]any{"ok": true}, nil
	case "ui.openSidebarPage":
		if backend == nil {
			return nil, rpcErr(CodeHostUnavailable, "宿主尚未接线")
		}
		pageID := strings.TrimSpace(params.(openSidebarPageParams).PageID)
		// pageID 必须命中本插件清单声明的侧栏页，防越权打开任意页面标识。
		manifest := mgr.ManifestOf(pluginID)
		found := false
		if manifest != nil {
			for _, page := range manifest.Contributes.SidebarPages {
				if page.ID == pageID {
					found = true
					break
				}
			}
		}
		if !found {
			return nil, rpcErr(CodeInvalidParams, "pageId %q 不是本插件声明的侧栏页", pageID)
		}
		backend.OpenSidebarPage(pluginID, pageID)
		return map[string]any{"ok": true}, nil
	case "ui.close":
		if backend == nil {
			return nil, rpcErr(CodeHostUnavailable, "宿主尚未接线")
		}
		backend.NotifyPluginPageClose(pluginID)
		return map[string]any{"ok": true}, nil
	case "ui.resize":
		if backend == nil {
			return nil, rpcErr(CodeHostUnavailable, "宿主尚未接线")
		}
		backend.NotifyPluginPageResize(pluginID, params.(resizeParams).Height)
		return map[string]any{"ok": true}, nil
	case "notch.setBadge":
		p := params.(setBadgeParams)
		key, rerr := h.resolveEntryKey(pluginID, p.Key)
		if rerr != nil {
			return nil, rerr
		}
		mgr.SetEntryBadge(key, p.Count)
		return map[string]any{"key": key, "count": p.Count}, nil
	case "notch.setSummary":
		p := params.(setSummaryParams)
		key, rerr := h.resolveEntryKey(pluginID, p.Key)
		if rerr != nil {
			return nil, rerr
		}
		mgr.SetEntrySummary(key, p.Summary, p.Progress)
		return map[string]any{"key": key}, nil
	}
	return nil, rpcErr(CodeInvalidParams, "未知方法 %q", method)
}

type kvGetResult struct {
	Found    bool            `json:"found"`
	Value    json.RawMessage `json:"value"`
	Revision int64           `json:"revision"`
}

func (h *Handler) execKV(pluginID, method string, params any) (any, *RPCError) {
	store := h.manager.KVFor(pluginID)
	if store == nil {
		return nil, rpcErr(CodeHostUnavailable, "插件 KV 不可用")
	}
	switch method {
	case "kv.get":
		p := params.(kvGetParams)
		v, found, rev, err := store.Get(p.Key)
		if err != nil {
			return nil, mapKVErr(err)
		}
		return kvGetResult{Found: found, Value: rawValueOrNull(v, found), Revision: rev}, nil
	case "kv.set":
		p := params.(kvSetParams)
		rev, err := store.SetIfRevision(p.Key, p.Value, p.IfRevision)
		if err != nil {
			return nil, mapKVErr(err)
		}
		return map[string]any{"revision": rev}, nil
	case "kv.delete":
		p := params.(kvDeleteParams)
		rev, err := store.Delete(p.Key)
		if err != nil {
			return nil, mapKVErr(err)
		}
		return map[string]any{"revision": rev}, nil
	case "kv.list":
		p := params.(kvListParams)
		entries, rev, err := store.List(p.Prefix)
		if err != nil {
			return nil, mapKVErr(err)
		}
		out := make(map[string]json.RawMessage, len(entries))
		for _, e := range entries {
			out[e.Key] = e.Value
		}
		return map[string]any{"entries": out, "revision": rev}, nil
	case "kv.transact":
		p := params.(kvTransactParams)
		rev, err := store.Transact(p.Ops, p.IfRevision)
		if err != nil {
			return nil, mapKVErr(err)
		}
		return map[string]any{"revision": rev}, nil
	}
	return nil, rpcErr(CodeInvalidParams, "未知 KV 方法 %q", method)
}

func mapKVErr(err error) *RPCError {
	if errors.Is(err, ErrKVQuotaExceeded) {
		return rpcErr(CodeQuotaExceeded, "%v", err)
	}
	if errors.Is(err, ErrKVConflict) {
		return rpcErr(CodeConflict, "%v", err)
	}
	if errors.Is(err, ErrKVInvalidKey) || errors.Is(err, ErrKVInvalidValue) {
		return rpcErr(CodeInvalidParams, "%v", err)
	}
	if strings.HasPrefix(err.Error(), "invalid_params") {
		return rpcErr(CodeInvalidParams, "%v", err)
	}
	log.Printf("assetry/plugin: KV 错误（已脱敏）: %v", err)
	return rpcErr(CodeHostUnavailable, "宿主处理失败，请稍后再试")
}

func rawValueOrNull(v json.RawMessage, found bool) json.RawMessage {
	if !found {
		return json.RawMessage("null")
	}
	return v
}

// resolveEntryKey 校验并规范化挂线条目键（防跨插件伪造角标/摘要）：
// 入参只能是裸 entryID——任何含 ":" 的完整键（builtin:* 或他家 plugin:entry）一律拒绝；
// entryID 必须命中本插件 manifest 声明且声明了 badge，再由宿主拼接唯一规范键。
func (h *Handler) resolveEntryKey(pluginID, entryID string) (string, *RPCError) {
	entryID = strings.TrimSpace(entryID)
	if entryID == "" || strings.Contains(entryID, ":") {
		return "", rpcErr(CodeInvalidParams, "key 必须是裸条目 ID（不得包含 ':'），完整键由宿主拼接")
	}
	manifest := h.manager.ManifestOf(pluginID)
	if manifest == nil {
		return "", rpcErr(CodePermissionDenied, "插件未加载，拒绝设置挂线状态")
	}
	for _, e := range manifest.Contributes.NotchEntries {
		if e.ID != entryID {
			continue
		}
		if !e.Badge {
			return "", rpcErr(CodeInvalidParams, "条目 %q 未声明 badge，不能设置角标/摘要", entryID)
		}
		return EntryKey(SourcePluginKind, pluginID, entryID), nil
	}
	return "", rpcErr(CodeInvalidParams, "条目 %q 不是本插件声明的挂线入口", entryID)
}

func inferWriteKind(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".markdown":
		return "markdown"
	case ".txt":
		return "text"
	default:
		return ""
	}
}
