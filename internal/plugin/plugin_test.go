package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeBackend 宿主窄接口假实现（记录调用以断言真实行为）。
type fakeBackend struct {
	lastSearchLimit int
	createdReq      *CreateTextAssetRequest
	updatedReq      *UpdateTextAssetRequest
	toasts          []string
	opened          []string
	sidebarOpened   []string
	closed          []string
	resized         []int
	badgeNotified   []string
	mediaFiles      map[string]string // route+"/"+uid -> 绝对路径
	createdUID      string
	getErr          error // 非空时 GetAsset 原样返回（脱敏断言注入）
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{mediaFiles: map[string]string{}, createdUID: "CREATEDUID000000000000001"}
}

func (f *fakeBackend) HostInfo() HostInfo {
	return HostInfo{HostVersion: "0.2.0", Theme: "light", Locale: "zh-CN"}
}

func (f *fakeBackend) SearchAssets(_ context.Context, req AssetSearchRequest) (AssetSearchResult, error) {
	f.lastSearchLimit = req.Limit
	return AssetSearchResult{
		Items: []AssetSummary{{UID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", Title: "示例", Kind: "text", RelativePath: "inbox/a.md"}},
		Total: 1,
	}, nil
}

func (f *fakeBackend) GetAsset(_ context.Context, uid string) (AssetDetail, error) {
	if f.getErr != nil {
		return AssetDetail{}, f.getErr
	}
	if uid == "missing" {
		return AssetDetail{}, fmt.Errorf("%w: 条目不存在", ErrNotFound)
	}
	return AssetDetail{UID: uid, Title: "示例", Kind: "text", RelativePath: "inbox/a.md", Tags: []string{"#便签"}}, nil
}

func (f *fakeBackend) ReadAssetText(_ context.Context, uid string) (AssetTextResult, error) {
	if uid == "missing" {
		return AssetTextResult{}, fmt.Errorf("%w: 条目不存在", ErrNotFound)
	}
	return AssetTextResult{UID: uid, Content: "正文", SizeBytes: 6, Sha256: "abc"}, nil
}

func (f *fakeBackend) ResolveMediaFile(route, uid string) (string, error) {
	if p, ok := f.mediaFiles[route+"/"+uid]; ok {
		return p, nil
	}
	return "", fmt.Errorf("%w: 媒体不存在", ErrNotFound)
}

func (f *fakeBackend) CreateTextAsset(_ context.Context, req CreateTextAssetRequest) (CreatedAssetResult, error) {
	cp := req
	f.createdReq = &cp
	return CreatedAssetResult{UID: f.createdUID, Title: req.Name, RelativePath: "inbox/" + req.Name}, nil
}

func (f *fakeBackend) UpdateTextAsset(_ context.Context, req UpdateTextAssetRequest) (UpdatedAssetResult, error) {
	cp := req
	f.updatedReq = &cp
	return UpdatedAssetResult{UID: req.UID, SizeBytes: int64(len(req.Content))}, nil
}

func (f *fakeBackend) ShowToast(text string) { f.toasts = append(f.toasts, text) }
func (f *fakeBackend) OpenItem(uid string)   { f.opened = append(f.opened, uid) }
func (f *fakeBackend) OpenSidebarPage(pluginID, pageID string) {
	f.sidebarOpened = append(f.sidebarOpened, pluginID+"/"+pageID)
}
func (f *fakeBackend) NotifyNotchBadgeChanged(key string) {
	f.badgeNotified = append(f.badgeNotified, key)
}
func (f *fakeBackend) NotifyPluginPageClose(id string)        { f.closed = append(f.closed, id) }
func (f *fakeBackend) NotifyPluginPageResize(_ string, h int) { f.resized = append(f.resized, h) }

func baseManifestMap(id string) map[string]any {
	return map[string]any{
		"manifestVersion": 1,
		"id":              id,
		"name":            "测试插件",
		"version":         "1.0.0",
		"minHostVersion":  "0.1.0",
		"description":     "测试用插件",
		"icon":            "icon.svg",
		"permissions":     []string{"kv:own"},
		"contributes": map[string]any{
			"notchEntries": []any{map[string]any{
				"id":    "open",
				"title": "打开",
				"icon":  "icon.svg",
				"action": map[string]any{
					"type": "mini", "page": "mini.html", "width": 320, "height": 400,
				},
				"defaultStyle": map[string]any{"size": "M", "skin": "minimal"},
				"badge":        true,
			}},
			"sidebarPages": []any{map[string]any{
				"id": "board", "title": "面板", "icon": "icon.svg", "page": "board.html",
			}},
			"mountViews": []any{map[string]any{
				"id": "gallery", "title": "画廊视图", "page": "board.html",
			}},
		},
	}
}

func marshalManifest(t *testing.T, m map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

const testIconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10" fill="#fff"/></svg>`

func writeExternalPlugin(t *testing.T, hub, id string, manifest map[string]any, extraFiles map[string]string) string {
	t.Helper()
	dir := filepath.Join(hub, ".assetry", "plugins", id)
	files := map[string]string{
		"manifest.json": string(marshalManifest(t, manifest)),
		"icon.svg":      testIconSVG,
		"mini.html":     "<!doctype html><title>mini</title>",
		"board.html":    "<!doctype html><title>board</title>",
	}
	for k, v := range extraFiles {
		files[k] = v
	}
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func newTestManager(t *testing.T, hub string, backend HostBackend) *Manager {
	t.Helper()
	mgr, err := NewManager(hub, "0.2.0", backend)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Scan(); err != nil {
		t.Fatal(err)
	}
	return mgr
}

func identityFor(id string) PageIdentityFunc {
	return func(_ context.Context) (string, PageContext, bool) {
		return id, PageContext{PluginID: id, EntryID: "open", Page: "mini.html"}, true
	}
}

func postRPC(t testing.TB, h *Handler, urlHost, callerID, method string, params any) (int, rpcResponseEnvelope) {
	t.Helper()
	paramsJSON, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"method":%q,"params":%s}`, method, paramsJSON)
	req := httptest.NewRequest(http.MethodPost, "assetry-plugin://"+urlHost+"/__host/v1/rpc", strings.NewReader(body))
	req.Host = urlHost
	req = req.WithContext(withCaller(req.Context(), callerID))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var env rpcResponseEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	return rec.Code, env
}

type callerCtxKey struct{ id string }

func withCaller(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, callerCtxKey{}, id)
}

// handlerIdentity 从测试上下文取 caller id 构造身份函数（模拟 CallerPage 登记表）。
func handlerIdentity(ctx context.Context) (string, PageContext, bool) {
	id, _ := ctx.Value(callerCtxKey{}).(string)
	if id == "" {
		return "", PageContext{}, false
	}
	return id, PageContext{PluginID: id, EntryID: "open", Page: "mini.html"}, true
}
