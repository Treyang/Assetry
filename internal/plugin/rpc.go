package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	CodePermissionDenied = "permission_denied"
	CodeInvalidParams    = "invalid_params"
	CodeQuotaExceeded    = "quota_exceeded"
	CodeConflict         = "conflict"
	CodeNotFound         = "not_found"
	CodeRateLimited      = "rate_limited"
	CodeHostUnavailable  = "host_unavailable"
	rateLimitPerSecond   = 50.0
	rateLimitBurst       = 100.0
)

var (
	ErrNotFound         = errors.New("not_found")
	ErrAssetConflict    = errors.New("conflict")
	rpcMethodPermission = map[string]string{
		"host.info": "", "ui.toast": "", "ui.openItem": "", "ui.openSidebarPage": "", "ui.close": "", "ui.resize": "",
		"kv.get": PermKVOwn, "kv.set": PermKVOwn, "kv.delete": PermKVOwn, "kv.list": PermKVOwn, "kv.transact": PermKVOwn,
		"assets.search": PermAssetsRead, "assets.get": PermAssetsRead, "assets.readText": PermAssetsRead,
		"assets.createText": PermAssetsWrite, "assets.updateText": PermAssetsWrite,
		"notch.setBadge": PermNotchBadge, "notch.setSummary": PermNotchBadge,
	}
)

type (
	RPCError struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	rateLimiter struct {
		mu      sync.Mutex
		buckets map[string]*tokenBucket
		now     func() time.Time
	}
	tokenBucket struct {
		tokens float64
		last   time.Time
	}
	rpcParams struct {
		Key, Prefix, Query, Kind, UID, Target, Name, Content, Text, PageID, Summary string
		Limit, Offset, Height                                                       int
		Value                                                                       json.RawMessage
		IfRevision                                                                  *int64
		Ops                                                                         []KVOp
		Expected                                                                    TextBaseline
		Count                                                                       *int
		Progress                                                                    *float64
	}
	kvGetResult struct {
		Found    bool            `json:"found"`
		Value    json.RawMessage `json:"value"`
		Revision int64           `json:"revision"`
	}
)

func (e *RPCError) Error() string { return e.Code + ": " + e.Message }
func rpcErr(code, format string, args ...any) *RPCError {
	return &RPCError{Code: code, Message: fmt.Sprintf(format, args...)}
}
func newRateLimiter() *rateLimiter {
	return &rateLimiter{buckets: map[string]*tokenBucket{}, now: time.Now}
}
func mapBackendErr(err error) *RPCError { return mapRPCErr(err, "后端") }
func mapRPCErr(err error, tag string) *RPCError {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound):
		return rpcErr(CodeNotFound, "%v", err)
	case errors.Is(err, ErrAssetConflict), errors.Is(err, ErrKVConflict):
		return rpcErr(CodeConflict, "%v", err)
	case errors.Is(err, ErrKVQuotaExceeded):
		return rpcErr(CodeQuotaExceeded, "%v", err)
	case errors.Is(err, ErrKVInvalidKey), errors.Is(err, ErrKVInvalidValue), strings.HasPrefix(err.Error(), "invalid_params"):
		return rpcErr(CodeInvalidParams, "%v", err)
	}
	log.Printf("assetry/plugin: %s错误（已脱敏）: %v", tag, err)
	return rpcErr(CodeHostUnavailable, "宿主处理失败，请稍后再试")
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
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens, b.last = min(rateLimitBurst, b.tokens+elapsed*rateLimitPerSecond), now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
func (h *Handler) dispatch(ctx context.Context, pluginID string, _ PageContext, method string, rawParams json.RawMessage) (any, *RPCError) {
	required, known := rpcMethodPermission[method]
	if !known {
		return nil, rpcErr(CodeInvalidParams, "未知方法 %q", method)
	}
	if required != "" && !h.manager.HasGrantedPermission(pluginID, required) {
		return nil, rpcErr(CodePermissionDenied, "插件未获授权权限 %s", required)
	}
	p, perr := parseRPCParams(method, rawParams)
	if perr != nil {
		return nil, perr
	}
	if !h.limiter.Allow(pluginID) {
		return nil, rpcErr(CodeRateLimited, "调用过于频繁，请稍后再试")
	}
	return h.exec(ctx, pluginID, method, p)
}
func checkRPC(rs []rule) *RPCError {
	if e := checkRules(rs); e != nil {
		return rpcErr(CodeInvalidParams, "%v", e)
	}
	return nil
}
func parseRPCParams(method string, raw json.RawMessage) (rpcParams, *RPCError) {
	var p rpcParams
	if method == "host.info" || method == "ui.close" {
		return p, nil
	}
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, rpcErr(CodeInvalidParams, "%s 参数解析失败: %v", method, err)
	}
	switch method {
	case "kv.get", "kv.delete":
		return p, mapRPCErr(validateKVKey(p.Key), "KV")
	case "kv.set":
		return p, mapRPCErr(firstErr(validateKVKey(p.Key), pick(len(p.Value) == 0, fmt.Errorf("invalid_params: kv.set.value 必填"), validateKVValue(p.Value))), "KV")
	case "kv.list":
		return p, nil
	case "kv.transact":
		if len(p.Ops) == 0 {
			return p, rpcErr(CodeInvalidParams, "kv.transact.ops 非空必填")
		}
		for _, op := range p.Ops {
			if e := validateKVOp(op); e != nil {
				return p, mapRPCErr(e, "KV")
			}
		}
		return p, nil
	case "assets.search":
		if p.Limit < 0 || p.Offset < 0 {
			return p, rpcErr(CodeInvalidParams, "assets.search.limit/offset 不能为负")
		}
		p.Limit = min(pick(p.Limit == 0, 50, p.Limit), 100)
		return p, nil
	case "assets.get", "assets.readText", "ui.openItem":
		return p, checkRPC([]rule{{strings.TrimSpace(p.UID) == "", method + ".uid 必填"}})
	case "assets.createText":
		return p, checkRPC([]rule{
			{strings.TrimSpace(p.Target) == "" || strings.TrimSpace(p.Name) == "", "assets.createText.target/name 必填"},
			{p.Name == "." || p.Name == "..", "invalid_params: assets.createText.name 不合法"},
			{strings.ContainsAny(p.Name, `/\`) || strings.Contains(p.Name, ".."), "invalid_params: assets.createText.name 必须是纯文件名，不含路径"},
			{utf8.RuneCountInString(p.Name) > 200, "invalid_params: assets.createText.name 过长"}, {len(p.Content) > MaxAssetTextBytes, "assets.createText.content 超过 1 MiB 上限"},
		})
	case "assets.updateText":
		return p, checkRPC([]rule{{strings.TrimSpace(p.UID) == "", "assets.updateText.uid 必填"}, {p.Expected.Sha256 == "" && p.Expected.MtimeNs == "" && p.Expected.Size == 0, "assets.updateText.expected 三元组基线必填"}, {len(p.Content) > MaxAssetTextBytes, "assets.updateText.content 超过 1 MiB 上限"}})
	case "ui.toast":
		return p, checkRPC([]rule{{strings.TrimSpace(p.Text) == "" || utf8.RuneCountInString(p.Text) > 200, "ui.toast.text 必填且不超过 200 字"}})
	case "ui.openSidebarPage":
		return p, checkRPC([]rule{{strings.TrimSpace(p.PageID) == "", "ui.openSidebarPage.pageId 必填"}})
	case "ui.resize":
		return p, checkRPC([]rule{{p.Height <= 0 || p.Height > 2000, "ui.resize.height 须在 1–2000 之间"}})
	case "notch.setBadge":
		return p, checkRPC([]rule{{strings.TrimSpace(p.Key) == "", "notch.setBadge.key 必填"}, {p.Count != nil && *p.Count < 0, "notch.setBadge.count 不能为负"}})
	case "notch.setSummary":
		return p, checkRPC([]rule{{strings.TrimSpace(p.Key) == "", "notch.setSummary.key 必填"}, {utf8.RuneCountInString(p.Summary) > 120, "notch.setSummary.summary 不超过 120 字"}, {p.Progress != nil && (*p.Progress < 0 || *p.Progress > 1), "notch.setSummary.progress 须在 0–1 之间"}})
	default:
		return p, rpcErr(CodeInvalidParams, "未知方法 %q", method)
	}
}
func wrapBackend[T any](res T, err error) (any, *RPCError) {
	if err != nil {
		return nil, mapBackendErr(err)
	}
	return res, nil
}
func (h *Handler) exec(ctx context.Context, pluginID, method string, p rpcParams) (any, *RPCError) {
	mgr := h.manager
	switch method {
	case "kv.get", "kv.set", "kv.delete", "kv.list", "kv.transact":
		return h.execKV(pluginID, method, p)
	case "notch.setBadge", "notch.setSummary":
		key, rerr := h.resolveEntryKey(pluginID, p.Key)
		if rerr != nil {
			return nil, rerr
		}
		if method == "notch.setBadge" {
			mgr.SetEntryBadge(key, p.Count)
			return map[string]any{"key": key, "count": p.Count}, nil
		}
		mgr.SetEntrySummary(key, p.Summary, p.Progress)
		return map[string]any{"key": key}, nil
	}
	backend := mgr.Backend()
	if backend == nil {
		return nil, rpcErr(CodeHostUnavailable, "宿主尚未接线")
	}
	switch method {
	case "host.info":
		return backend.HostInfo(), nil
	case "assets.search":
		res, err := backend.SearchAssets(ctx, AssetSearchRequest{Query: p.Query, Limit: p.Limit, Offset: p.Offset, Kind: p.Kind})
		if err == nil && res.Items == nil {
			res.Items = []AssetSummary{}
		}
		return wrapBackend(res, err)
	case "assets.get":
		return wrapBackend(backend.GetAsset(ctx, p.UID))
	case "assets.readText":
		res, err := backend.ReadAssetText(ctx, p.UID)
		if err == nil && len(res.Content) > MaxAssetTextBytes {
			return nil, rpcErr(CodeHostUnavailable, "文本超过 1 MiB 上限，未返回")
		}
		return wrapBackend(res, err)
	case "assets.createText":
		mf := mgr.ManifestOf(pluginID)
		if mf == nil || !mf.AllowsWriteTarget(p.Target) {
			return nil, rpcErr(CodePermissionDenied, "写入目标 %q 不在 assetsWrite.targets 白名单内", p.Target)
		}
		kind := pick(p.Kind != "", p.Kind, inferWriteKind(p.Name))
		if kind == "" || !mf.AllowsWriteKind(kind) {
			return nil, rpcErr(CodePermissionDenied, "写入类型 %q 不在 assetsWrite.kinds 白名单内", kind)
		}
		res, err := backend.CreateTextAsset(ctx, CreateTextAssetRequest{PluginID: pluginID, Target: p.Target, Name: p.Name, Content: p.Content, Kind: kind})
		if err != nil {
			return nil, mapBackendErr(err)
		}
		return wrapBackend(res, mgr.RecordOwned(pluginID, res.UID))
	case "assets.updateText":
		if !mgr.Owns(pluginID, p.UID) {
			return nil, rpcErr(CodePermissionDenied, "条目 %s 不在插件归属登记（owned.json）内，拒绝更新", p.UID)
		}
		return wrapBackend(backend.UpdateTextAsset(ctx, UpdateTextAssetRequest{UID: p.UID, Content: p.Content, Expected: p.Expected}))
	case "ui.toast":
		backend.ShowToast(p.Text)
	case "ui.openItem":
		backend.OpenItem(p.UID)
	case "ui.openSidebarPage":
		pageID, mf := strings.TrimSpace(p.PageID), mgr.ManifestOf(pluginID)
		if mf == nil || !slices.ContainsFunc(mf.Contributes.SidebarPages, func(sp SidebarPageContrib) bool { return sp.ID == pageID }) {
			return nil, rpcErr(CodeInvalidParams, "pageId %q 不是本插件声明的侧栏页", pageID)
		}
		backend.OpenSidebarPage(pluginID, pageID)
	case "ui.close":
		backend.NotifyPluginPageClose(pluginID)
	case "ui.resize":
		backend.NotifyPluginPageResize(pluginID, p.Height)
	default:
		return nil, rpcErr(CodeInvalidParams, "未知方法 %q", method)
	}
	return map[string]any{"ok": true}, nil
}
func (h *Handler) execKV(pluginID, method string, p rpcParams) (any, *RPCError) {
	store := h.manager.KVFor(pluginID)
	if store == nil {
		return nil, rpcErr(CodeHostUnavailable, "插件 KV 不可用")
	}
	var rev int64
	var err error
	switch method {
	case "kv.get":
		v, found, r, e := store.Get(p.Key)
		return kvGetResult{Found: found, Value: pick(found, v, json.RawMessage("null")), Revision: r}, mapRPCErr(e, "KV")
	case "kv.list":
		entries, r, e := store.List(p.Prefix)
		out := make(map[string]json.RawMessage, len(entries))
		for _, item := range entries {
			out[item.Key] = item.Value
		}
		return map[string]any{"entries": out, "revision": r}, mapRPCErr(e, "KV")
	case "kv.set":
		rev, err = store.SetIfRevision(p.Key, p.Value, p.IfRevision)
	case "kv.delete":
		rev, err = store.Delete(p.Key)
	case "kv.transact":
		rev, err = store.Transact(p.Ops, p.IfRevision)
	}
	return map[string]any{"revision": rev}, mapRPCErr(err, "KV")
}
func (h *Handler) resolveEntryKey(pluginID, entryID string) (string, *RPCError) {
	entryID = strings.TrimSpace(entryID)
	if entryID == "" || strings.Contains(entryID, ":") {
		return "", rpcErr(CodeInvalidParams, "key 必须是裸条目 ID（不得包含 ':'），完整键由宿主拼接")
	}
	mf := h.manager.ManifestOf(pluginID)
	if mf == nil {
		return "", rpcErr(CodePermissionDenied, "插件未加载，拒绝设置挂线状态")
	}
	for _, e := range mf.Contributes.NotchEntries {
		if e.ID == entryID {
			if !e.Badge {
				return "", rpcErr(CodeInvalidParams, "条目 %q 未声明 badge，不能设置角标/摘要", entryID)
			}
			return EntryKey(SourcePluginKind, pluginID, entryID), nil
		}
	}
	return "", rpcErr(CodeInvalidParams, "条目 %q 不是本插件声明的挂线入口", entryID)
}
func inferWriteKind(name string) string {
	ext := strings.ToLower(path.Ext(name))
	return pick(ext == ".md" || ext == ".markdown", "markdown", pick(ext == ".txt", "text", ""))
}
