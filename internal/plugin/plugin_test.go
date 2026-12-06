package plugin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"assetry/internal/facade"
)

// MARK: - 测试夹具

// samplePNG 是合法的 1x1 透明 PNG，用于媒体端点与 Prompt 同名 Markdown 探测。
var samplePNG = func() []byte {
	raw, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8AAAwAB/AF/1w1WAAAAAElFTkSuQmCC")
	if err != nil {
		panic(err)
	}
	return raw
}()

// buildPromptPNG 拼出一张带 A1111 parameters tEXt 文本块的最小合法 PNG。
func buildPromptPNG(t *testing.T, parameters string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	buffer.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], 1)
	binary.BigEndian.PutUint32(ihdr[4:8], 1)
	ihdr[8] = 8
	ihdr[9] = 6
	writeTestPNGChunk(&buffer, "IHDR", ihdr)
	text := append([]byte("parameters"), append([]byte{0}, []byte(parameters)...)...)
	writeTestPNGChunk(&buffer, "tEXt", text)
	writeTestPNGChunk(&buffer, "IEND", nil)
	return buffer.Bytes()
}

func writeTestPNGChunk(buffer *bytes.Buffer, chunkType string, data []byte) {
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(data)))
	buffer.Write(length[:])
	payload := append([]byte(chunkType), data...)
	buffer.Write(payload)
	var checksum [4]byte
	binary.BigEndian.PutUint32(checksum[:], crc32.ChecksumIEEE(payload))
	buffer.Write(checksum[:])
}

// pluginFixture 是一套真实 Hub 库 + 能力门面 + 插件宿主：
// 两个可写挂载（画册A / 画册B）各带图片与同名 Prompt Markdown，用户插件目录预置合法与畸形插件。
type pluginFixture struct {
	t            *testing.T
	baseDir      string
	hubDir       string
	mountADir    string
	mountBDir    string
	userDir      string
	bindingsPath string
	store        *core.LibraryStore
	facade       *facade.Service
	host         *Host
	mountA       string
	mountB       string
	readerDir    string
	notesDir     string
}

func writeTestFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("写入测试文件失败: %v", err)
	}
}

func writeUserPlugin(t *testing.T, root, dirName, manifest string) string {
	t.Helper()
	pluginDir := filepath.Join(root, dirName)
	writeTestFile(t, filepath.Join(pluginDir, "manifest.json"), []byte(manifest))
	writeTestFile(t, filepath.Join(pluginDir, "index.html"), []byte("<!doctype html><meta charset=\"utf-8\"><title>"+dirName+"</title><p>"+dirName+"</p>"))
	return pluginDir
}

func newPluginFixture(t *testing.T) *pluginFixture {
	t.Helper()
	base := t.TempDir()
	f := &pluginFixture{
		t:            t,
		baseDir:      base,
		hubDir:       filepath.Join(base, "hub"),
		mountADir:    filepath.Join(base, "画册A"),
		mountBDir:    filepath.Join(base, "画册B"),
		userDir:      filepath.Join(base, "user-plugins"),
		bindingsPath: filepath.Join(base, "config", "plugins-bindings.json"),
	}
	writeTestFile(t, filepath.Join(f.mountADir, "gen-a.png"), samplePNG)
	writeTestFile(t, filepath.Join(f.mountADir, "gen-a.md"), []byte("a warm paper studio, clay red accents, soft morning light"))
	writeTestFile(t, filepath.Join(f.mountADir, "gen-a2.png"), samplePNG)
	writeTestFile(t, filepath.Join(f.mountADir, "gen-a2.md"), []byte("negative space, ink wash, quiet gallery"))
	writeTestFile(t, filepath.Join(f.mountADir, "notes.md"), []byte("# 普通笔记\n\n不带走任何 Prompt。"))
	writeTestFile(t, filepath.Join(f.mountBDir, "gen-b.png"), samplePNG)
	writeTestFile(t, filepath.Join(f.mountBDir, "gen-b.md"), []byte("clay red poster, geometric shadows"))

	f.notesDir = writeUserPlugin(t, f.userDir, "paper-notes", `{
		"id": "paper-notes",
		"name": "纸笺",
		"version": "0.1.0",
		"description": "只读展示插件",
		"permissions": ["read_items"],
		"tools": [{"name": "hello_world", "description": "打个招呼", "level": "L0"}]
	}`)
	f.readerDir = writeUserPlugin(t, f.userDir, "reader-only", `{
		"id": "reader-only",
		"name": "只读插件",
		"version": "0.1.0",
		"permissions": ["read_items"]
	}`)

	store := core.NewLibraryStore()
	if err := store.OpenHub(f.hubDir); err != nil {
		t.Fatalf("打开 Hub 失败: %v", err)
	}
	t.Cleanup(store.Close)
	f.store = store
	mountA, err := store.AddMount(f.mountADir, core.AddMountOptions{DisplayName: "画册A", DefaultTier: model.MountDefaultTierAsset, Template: model.MountTemplateGallery})
	if err != nil {
		t.Fatalf("挂载画册A失败: %v", err)
	}
	mountB, err := store.AddMount(f.mountBDir, core.AddMountOptions{DisplayName: "画册B", DefaultTier: model.MountDefaultTierAsset, Template: model.MountTemplateGallery})
	if err != nil {
		t.Fatalf("挂载画册B失败: %v", err)
	}
	f.mountA, f.mountB = mountA.UID, mountB.UID
	if _, err := store.ReconcileMount(f.mountA); err != nil {
		t.Fatalf("扫描画册A失败: %v", err)
	}
	if _, err := store.ReconcileMount(f.mountB); err != nil {
		t.Fatalf("扫描画册B失败: %v", err)
	}
	f.facade = facade.NewService(facade.Options{
		Store:     store,
		RunOnMain: func(fn func()) { fn() },
	})
	f.host = f.newHost()
	return f
}

// newHost 用当前夹具配置新建一个宿主（用于验证绑定持久化重启恢复）。
func (f *pluginFixture) newHost() *Host {
	f.t.Helper()
	host, err := NewHost(HostOptions{
		Facade:         f.facade,
		UserPluginsDir: f.userDir,
		BindingsPath:   f.bindingsPath,
	})
	if err != nil {
		f.t.Fatalf("创建插件宿主失败: %v", err)
	}
	return host
}

// itemByRel 按挂载内相对路径取真实条目。
func (f *pluginFixture) itemByRel(mountUID, relative string) model.AssetItem {
	f.t.Helper()
	for _, item := range f.store.Items() {
		if item.MountUID == mountUID && item.RelativePath == relative {
			return item
		}
	}
	f.t.Fatalf("找不到条目 %s/%s", mountUID, relative)
	return model.AssetItem{}
}

// sdkRequest 构造一个自定义协议 SDK 请求并返回响应记录器。
func sdkRequest(t *testing.T, host *Host, method, target string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	var body *bytes.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("序列化请求体失败: %v", err)
		}
		body = bytes.NewReader(encoded)
	} else {
		body = bytes.NewReader(nil)
	}
	request := httptest.NewRequest(method, target, body)
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	host.Handler().ServeHTTP(recorder, request)
	return recorder
}

func decodeResponse[T any](t *testing.T, recorder *httptest.ResponseRecorder) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(recorder.Body.Bytes(), &value); err != nil {
		t.Fatalf("解析响应 JSON 失败: %v（body=%s）", err, recorder.Body.String())
	}
	return value
}

// snapshotTree 返回目录下全部相对路径，用于检查挂载目录零污染。
func snapshotTree(t *testing.T, root string) []string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		relative, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		paths = append(paths, filepath.ToSlash(relative))
		return nil
	})
	if err != nil {
		t.Fatalf("遍历目录失败 %s: %v", root, err)
	}
	return paths
}

// MARK: - 清单与注册发现

func TestManifestValidationRules(t *testing.T) {
	cases := []struct {
		name      string
		manifest  Manifest
		wantError bool
	}{
		{"合法内置形态", Manifest{ID: "image-gen-gallery", Name: "生图画廊", Version: "1.0.0", Permissions: []string{"read_items", "write_tags"}, Tools: []ToolManifest{{Name: "list_prompts", Description: "列出", Level: "L0"}}}, false},
		{"入口默认 index.html", Manifest{ID: "my-plugin", Name: "我的插件"}, false},
		{"嵌套入口合法", Manifest{ID: "my-plugin", Name: "我的插件", Entry: "pages/app.html"}, false},
		{"入口穿越", Manifest{ID: "my-plugin", Name: "我的插件", Entry: "../evil.html"}, true},
		{"入口中间穿越", Manifest{ID: "my-plugin", Name: "我的插件", Entry: "pages/../../evil.html"}, true},
		{"入口绝对路径", Manifest{ID: "my-plugin", Name: "我的插件", Entry: "/tmp/index.html"}, true},
		{"入口反斜杠", Manifest{ID: "my-plugin", Name: "我的插件", Entry: `pages\\app.html`}, true},
		{"ID 大写", Manifest{ID: "Bad-ID", Name: "坏 ID"}, true},
		{"ID 太短", Manifest{ID: "a", Name: "太短"}, true},
		{"ID 太怪", Manifest{ID: "my_plugin", Name: "下划线"}, true},
		{"缺少名称", Manifest{ID: "my-plugin"}, true},
		{"未知权限", Manifest{ID: "my-plugin", Name: "我的插件", Permissions: []string{"root_access"}}, true},
		{"工具非 L0", Manifest{ID: "my-plugin", Name: "我的插件", Tools: []ToolManifest{{Name: "write", Description: "写", Level: "L1"}}}, true},
		{"工具名非法", Manifest{ID: "my-plugin", Name: "我的插件", Tools: []ToolManifest{{Name: "bad tool", Description: "空格", Level: "L0"}}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := normalizeManifest(tc.manifest)
			if tc.wantError && err == nil {
				t.Fatalf("期望清单被拒绝，实际通过")
			}
			if !tc.wantError && err != nil {
				t.Fatalf("期望清单通过，实际报错: %v", err)
			}
		})
	}
}

func TestLoadBuiltinAndUserPluginsRejectsInvalid(t *testing.T) {
	fixture := newPluginFixture(t)
	plugins := fixture.host.ListPlugins()
	byID := make(map[string]PluginInfo, len(plugins))
	for _, info := range plugins {
		byID[info.Manifest.ID] = info
	}

	builtin, ok := byID["image-gen-gallery"]
	if !ok {
		t.Fatalf("内置插件 image-gen-gallery 未加载: %+v", plugins)
	}
	if !builtin.Builtin || builtin.DirPath != "" {
		t.Fatalf("内置插件标记异常: %+v", builtin)
	}
	if builtin.Manifest.Name != "生图画廊" || len(builtin.Manifest.Permissions) != 4 {
		t.Fatalf("内置插件清单不符: %+v", builtin.Manifest)
	}
	if len(builtin.Manifest.Tools) != 1 || builtin.Manifest.Tools[0].Name != "list_prompts" || builtin.Manifest.Tools[0].Level != "L0" {
		t.Fatalf("内置插件工具声明不符: %+v", builtin.Manifest.Tools)
	}
	if len(builtin.BoundMounts) != 0 {
		t.Fatalf("初始绑定应为空: %+v", builtin.BoundMounts)
	}

	notes, ok := byID["paper-notes"]
	if !ok {
		t.Fatalf("用户插件 paper-notes 未加载")
	}
	if notes.Builtin || notes.DirPath != fixture.notesDir {
		t.Fatalf("用户插件目录标记异常: %+v", notes)
	}
	if _, ok := byID["reader-only"]; !ok {
		t.Fatalf("用户插件 reader-only 未加载")
	}

	for _, invalidID := range []string{"Bad_ID", "bad-id", "escape-entry", "absolute-entry", "unknown-permission", "l1-tool", "broken-json", "missing-index"} {
		if _, exists := byID[invalidID]; exists {
			t.Fatalf("畸形插件 %s 不应被加载", invalidID)
		}
	}

	// 单独的畸形插件目录：宿主跳过坏插件但保留其它插件与内置插件。
	badDir := filepath.Join(fixture.baseDir, "bad-plugins")
	writeUserPlugin(t, badDir, "bad-id", `{"id":"Bad_ID","name":"坏 ID","permissions":[]}`)
	writeUserPlugin(t, badDir, "escape-entry", `{"id":"escape-entry","name":"越界入口","entry":"../outside.html","permissions":[]}`)
	writeUserPlugin(t, badDir, "absolute-entry", `{"id":"absolute-entry","name":"绝对入口","entry":"/tmp/index.html","permissions":[]}`)
	writeUserPlugin(t, badDir, "unknown-permission", `{"id":"unknown-permission","name":"越权权限","permissions":["root_access"]}`)
	writeUserPlugin(t, badDir, "l1-tool", `{"id":"l1-tool","name":"越级工具","permissions":[],"tools":[{"name":"write_all","description":"写全部","level":"L1"}]}`)
	writeTestFile(t, filepath.Join(badDir, "broken-json", "manifest.json"), []byte("{not json"))
	writeTestFile(t, filepath.Join(badDir, "broken-json", "index.html"), []byte("<p>broken</p>"))
	writeTestFile(t, filepath.Join(badDir, "missing-index", "manifest.json"), []byte(`{"id":"missing-index","name":"缺入口","permissions":[]}`))
	badHost, err := NewHost(HostOptions{Facade: fixture.facade, UserPluginsDir: badDir, BindingsPath: filepath.Join(fixture.baseDir, "bad-bindings.json")})
	if err != nil {
		t.Fatalf("含畸形用户插件的宿主应正常启动: %v", err)
	}
	for _, info := range badHost.ListPlugins() {
		if info.Manifest.ID != "image-gen-gallery" {
			t.Fatalf("畸形插件目录不应加载出其它插件: %+v", info)
		}
	}

	if _, err := fixture.host.PluginURL("image-gen-gallery", fixture.mountA); !errors.Is(err, ErrMountNotBound) {
		t.Fatalf("未绑定插件应拒绝生成 URL，实际: %v", err)
	}
	if _, err := fixture.host.PluginURL("not-installed", fixture.mountA); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("未知插件应返回 ErrPluginNotFound，实际: %v", err)
	}

	tools := fixture.host.ListDeclaredTools()
	toolNames := make(map[string]bool, len(tools))
	for _, spec := range tools {
		toolNames[spec.Name] = true
	}
	if !toolNames["plugin_image_gen_gallery_list_prompts"] {
		t.Fatalf("缺少内置 list_prompts 工具: %+v", tools)
	}
	if !toolNames["plugin_paper_notes_hello_world"] {
		t.Fatalf("缺少用户插件 L0 工具: %+v", tools)
	}
	for name := range toolNames {
		if strings.Contains(name, "l1_tool") || strings.Contains(name, "write_all") {
			t.Fatalf("非 L0 工具不应出现: %s", name)
		}
	}
}

// MARK: - 绑定与持久化

func TestBindingsManyToManyPersistAndNoMountPollution(t *testing.T) {
	fixture := newPluginFixture(t)
	beforeA := snapshotTree(t, fixture.mountADir)
	beforeB := snapshotTree(t, fixture.mountBDir)

	for _, bind := range [][2]string{
		{"image-gen-gallery", fixture.mountA},
		{"image-gen-gallery", fixture.mountB},
		{"paper-notes", fixture.mountA},
		{"image-gen-gallery", fixture.mountA}, // 幂等重复绑定
	} {
		if err := fixture.host.BindMount(bind[0], bind[1]); err != nil {
			t.Fatalf("绑定 %s -> %s 失败: %v", bind[0], bind[1], err)
		}
	}

	gallery := findPluginInfo(t, fixture.host.ListPlugins(), "image-gen-gallery")
	if len(gallery.BoundMounts) != 2 || !containsString(gallery.BoundMounts, fixture.mountA) || !containsString(gallery.BoundMounts, fixture.mountB) {
		t.Fatalf("1 对多绑定结果不符: %+v", gallery.BoundMounts)
	}
	if got := fixture.host.PluginsForMount(fixture.mountA); len(got) != 2 {
		t.Fatalf("画册A应绑定 2 个插件，实际 %+v", got)
	}
	if got := fixture.host.PluginsForMount(fixture.mountB); len(got) != 1 || got[0].Manifest.ID != "image-gen-gallery" {
		t.Fatalf("画册B绑定结果不符: %+v", got)
	}
	expectedURL := "assetry-plugin://image-gen-gallery/index.html?mountUid=" + fixture.mountA
	if got, err := fixture.host.PluginURL("image-gen-gallery", fixture.mountA); err != nil || got != expectedURL {
		t.Fatalf("PluginURL 不符: got=%q err=%v want=%q", got, err, expectedURL)
	}

	afterA := snapshotTree(t, fixture.mountADir)
	afterB := snapshotTree(t, fixture.mountBDir)
	if fmt.Sprint(beforeA) != fmt.Sprint(afterA) || fmt.Sprint(beforeB) != fmt.Sprint(afterB) {
		t.Fatalf("绑定操作污染挂载目录: beforeA=%v afterA=%v beforeB=%v afterB=%v", beforeA, afterA, beforeB, afterB)
	}
	for _, path := range append(afterA, afterB...) {
		if strings.Contains(path, ".assetry") || strings.Contains(path, "plugins-bindings") {
			t.Fatalf("挂载目录出现配置污染: %s", path)
		}
	}

	data, err := os.ReadFile(fixture.bindingsPath)
	if err != nil {
		t.Fatalf("绑定文件未落盘: %v", err)
	}
	if !bytes.Contains(data, []byte("image-gen-gallery")) || !bytes.Contains(data, []byte(fixture.mountA)) || !bytes.Contains(data, []byte(fixture.mountB)) {
		t.Fatalf("绑定文件内容不完整: %s", data)
	}
	if info, statErr := os.Stat(fixture.bindingsPath); statErr != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("绑定文件权限应为 0600: info=%v err=%v", info, statErr)
	}

	restarted := fixture.newHost()
	restartedGallery := findPluginInfo(t, restarted.ListPlugins(), "image-gen-gallery")
	if len(restartedGallery.BoundMounts) != 2 || !containsString(restartedGallery.BoundMounts, fixture.mountA) || !containsString(restartedGallery.BoundMounts, fixture.mountB) {
		t.Fatalf("重启后绑定未恢复: %+v", restartedGallery.BoundMounts)
	}

	if err := restarted.UnbindMount("image-gen-gallery", fixture.mountA); err != nil {
		t.Fatalf("解绑失败: %v", err)
	}
	afterUnbind := findPluginInfo(t, fixture.newHost().ListPlugins(), "image-gen-gallery")
	if len(afterUnbind.BoundMounts) != 1 || afterUnbind.BoundMounts[0] != fixture.mountB {
		t.Fatalf("解绑未持久化: %+v", afterUnbind.BoundMounts)
	}
}

func findPluginInfo(t *testing.T, plugins []PluginInfo, pluginID string) PluginInfo {
	t.Helper()
	for _, info := range plugins {
		if info.Manifest.ID == pluginID {
			return info
		}
	}
	t.Fatalf("插件 %s 不在注册表中", pluginID)
	return PluginInfo{}
}

func TestUnbindAndUninstallKeepAssetsAndCoreItems(t *testing.T) {
	fixture := newPluginFixture(t)
	item := fixture.itemByRel(fixture.mountA, "gen-a.png")
	itemPath := filepath.Join(fixture.mountADir, "gen-a.png")

	if err := fixture.host.BindMount("paper-notes", fixture.mountA); err != nil {
		t.Fatalf("绑定用户插件失败: %v", err)
	}
	if err := fixture.host.UnbindMount("paper-notes", fixture.mountA); err != nil {
		t.Fatalf("解绑用户插件失败: %v", err)
	}
	if _, err := os.Stat(itemPath); err != nil {
		t.Fatalf("解绑后资产文件不应消失: %v", err)
	}
	if _, err := fixture.facade.GetItem(context.Background(), item.ID); err != nil {
		t.Fatalf("解绑后 Core 条目不应消失: %v", err)
	}

	if err := fixture.host.BindMount("paper-notes", fixture.mountA); err != nil {
		t.Fatalf("重新绑定用户插件失败: %v", err)
	}
	if err := fixture.host.UninstallUserPlugin("paper-notes"); err != nil {
		t.Fatalf("卸载用户插件失败: %v", err)
	}
	if _, exists := findPlugin(fixture.host.ListPlugins(), "paper-notes"); exists {
		t.Fatalf("卸载后插件仍在注册表")
	}
	if _, err := os.Stat(itemPath); err != nil {
		t.Fatalf("卸载插件后挂载资产不应消失: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fixture.notesDir, "index.html")); err != nil {
		t.Fatalf("卸载只清理注册表与绑定，不应删除插件目录: %v", err)
	}
	if _, err := fixture.facade.GetItem(context.Background(), item.ID); err != nil {
		t.Fatalf("卸载插件后 Core 条目不应消失: %v", err)
	}
	if err := fixture.host.UninstallUserPlugin("image-gen-gallery"); !errors.Is(err, ErrBuiltinPlugin) {
		t.Fatalf("卸载内置插件应被拒绝，实际: %v", err)
	}
	if err := fixture.host.UnbindMount("image-gen-gallery", fixture.mountA); err != nil {
		t.Fatalf("内置插件解绑应允许: %v", err)
	}
}

func findPlugin(plugins []PluginInfo, pluginID string) (PluginInfo, bool) {
	for _, info := range plugins {
		if info.Manifest.ID == pluginID {
			return info, true
		}
	}
	return PluginInfo{}, false
}

func TestBrokenBindingsFileIsPreserved(t *testing.T) {
	fixture := newPluginFixture(t)
	broken := []byte(`{"version":1,"bindings":`)
	if err := os.MkdirAll(filepath.Dir(fixture.bindingsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fixture.bindingsPath, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewHost(HostOptions{Facade: fixture.facade, UserPluginsDir: fixture.userDir, BindingsPath: fixture.bindingsPath}); err == nil {
		t.Fatalf("损坏的绑定文件应报错")
	}
	after, err := os.ReadFile(fixture.bindingsPath)
	if err != nil {
		t.Fatalf("读取原绑定文件失败: %v", err)
	}
	if !bytes.Equal(after, broken) {
		t.Fatalf("损坏文件被覆盖: before=%q after=%q", broken, after)
	}
}

// MARK: - Host SDK 完整验收链

func TestSDKAcceptanceChain(t *testing.T) {
	fixture := newPluginFixture(t)
	if err := fixture.host.BindMount("image-gen-gallery", fixture.mountA); err != nil {
		t.Fatalf("绑定生图画廊失败: %v", err)
	}
	itemA := fixture.itemByRel(fixture.mountA, "gen-a.png")
	itemB := fixture.itemByRel(fixture.mountB, "gen-b.png")

	// 1) 查询：只返回绑定文件夹 A 的条目，且带 Prompt 元数据。
	query := sdkRequest(t, fixture.host, http.MethodPost,
		"assetry-plugin://image-gen-gallery/_sdk/query",
		map[string]any{"mountUid": fixture.mountA, "limit": 100})
	if query.Code != http.StatusOK {
		t.Fatalf("query 状态码 = %d，body=%s", query.Code, query.Body.String())
	}
	var queryResult sdkQueryResponse
	if err := json.Unmarshal(query.Body.Bytes(), &queryResult); err != nil {
		t.Fatalf("解析 query 响应失败: %v", err)
	}
	var found *sdkGalleryItem
	for index := range queryResult.Items {
		item := &queryResult.Items[index]
		if item.MountUID != fixture.mountA {
			t.Fatalf("query 返回了非绑定挂载条目: %+v", item)
		}
		if item.UID == itemB.UID {
			t.Fatalf("query 泄漏了未绑定挂载的条目")
		}
		if item.UID == itemA.UID {
			found = item
		}
	}
	if found == nil {
		t.Fatalf("query 未返回 gen-a.png，items=%+v", queryResult.Items)
	}
	if found.PromptMeta == nil || found.PromptMeta.Prompt != "a warm paper studio, clay red accents, soft morning light" {
		t.Fatalf("Prompt 元数据不符: %+v", found.PromptMeta)
	}
	if found.PromptMeta.Source != "sibling_md" {
		t.Fatalf("Prompt 来源应为 sibling_md: %+v", found.PromptMeta)
	}
	if found.MediaURL != "/_sdk/media/"+itemA.UID+"?mountUid="+fixture.mountA {
		t.Fatalf("同源媒体地址不符: %s", found.MediaURL)
	}

	// 2) 媒体：复用门面媒体处理器输出绑定目录内的真实文件。
	mediaTarget := "assetry-plugin://image-gen-gallery" + found.MediaURL
	media := sdkRequest(t, fixture.host, http.MethodGet, mediaTarget, nil)
	if media.Code != http.StatusOK {
		t.Fatalf("media 状态码 = %d，body=%s", media.Code, media.Body.String())
	}
	if !bytes.Equal(media.Body.Bytes(), samplePNG) {
		t.Fatalf("media 输出字节与源文件不一致，got=%d bytes", media.Body.Len())
	}

	// 3) 打标、精选、存笔记：全部经门面写入 Core。
	tag := sdkRequest(t, fixture.host, http.MethodPost,
		"assetry-plugin://image-gen-gallery/_sdk/tag",
		map[string]any{"mountUid": fixture.mountA, "itemId": itemA.ID, "tag": "画廊精选"})
	if tag.Code != http.StatusOK {
		t.Fatalf("tag 状态码 = %d，body=%s", tag.Code, tag.Body.String())
	}
	tagDetail, err := fixture.facade.GetItem(context.Background(), itemA.ID)
	if err != nil || !containsString(tagDetail.Tags, "画廊精选") {
		t.Fatalf("标签未写入 Core: tags=%v err=%v", tagDetail.Tags, err)
	}

	tier := sdkRequest(t, fixture.host, http.MethodPost,
		"assetry-plugin://image-gen-gallery/_sdk/tier",
		map[string]any{"mountUid": fixture.mountA, "itemId": itemA.UID, "tier": "asset"})
	if tier.Code != http.StatusOK {
		t.Fatalf("tier 状态码 = %d，body=%s", tier.Code, tier.Body.String())
	}
	tierDetail, err := fixture.facade.GetItem(context.Background(), itemA.ID)
	if err != nil || tierDetail.AssetTier != "asset" {
		t.Fatalf("精选未写入 Core: tier=%s err=%v", tierDetail.AssetTier, err)
	}

	note := sdkRequest(t, fixture.host, http.MethodPost,
		"assetry-plugin://image-gen-gallery/_sdk/create-note",
		map[string]any{"mountUid": fixture.mountA, "title": "Prompt 手记", "body": "正向 Prompt：暖纸陶土红", "tags": []string{"生图", "prompt"}})
	if note.Code != http.StatusOK {
		t.Fatalf("create-note 状态码 = %d，body=%s", note.Code, note.Body.String())
	}
	var noteResult map[string]any
	if err := json.Unmarshal(note.Body.Bytes(), &noteResult); err != nil {
		t.Fatalf("解析 create-note 响应失败: %v", err)
	}
	noteID, _ := noteResult["id"].(string)
	noteDetail, err := fixture.facade.GetItem(context.Background(), noteID)
	if err != nil {
		t.Fatalf("笔记未进入 Core: %v", err)
	}
	if noteDetail.MountUID != fixture.mountA || !strings.HasSuffix(noteDetail.LocalFilePath, ".md") {
		t.Fatalf("笔记归属或路径异常: %+v", noteDetail)
	}
	if data, readErr := os.ReadFile(noteDetail.LocalFilePath); readErr != nil || !bytes.Contains(data, []byte("暖纸陶土红")) {
		t.Fatalf("笔记正文未落盘: err=%v content=%s", readErr, data)
	}
	if !containsString(noteDetail.Tags, "生图") {
		t.Fatalf("笔记标签未写入: %v", noteDetail.Tags)
	}

	// 4) 越权：跨挂载查询、跨挂载条目、未绑定挂载一律 403。
	if got := sdkRequest(t, fixture.host, http.MethodPost, "assetry-plugin://image-gen-gallery/_sdk/query", map[string]any{"mountUid": fixture.mountB}); got.Code != http.StatusForbidden {
		t.Fatalf("未绑定挂载 query 应 403，实际 %d", got.Code)
	}
	if got := sdkRequest(t, fixture.host, http.MethodPost, "assetry-plugin://image-gen-gallery/_sdk/tag", map[string]any{"mountUid": fixture.mountA, "itemId": itemB.ID, "tag": "越权"}); got.Code != http.StatusForbidden {
		t.Fatalf("跨挂载 tag 应 403，实际 %d", got.Code)
	}
	if got := sdkRequest(t, fixture.host, http.MethodGet, "assetry-plugin://image-gen-gallery/_sdk/media/"+itemB.UID+"?mountUid="+fixture.mountB, nil); got.Code != http.StatusForbidden {
		t.Fatalf("未绑定挂载 media 应 403，实际 %d", got.Code)
	}
	if got := sdkRequest(t, fixture.host, http.MethodGet, "assetry-plugin://image-gen-gallery/_sdk/media/"+itemB.UID+"?mountUid="+fixture.mountA, nil); got.Code != http.StatusForbidden {
		t.Fatalf("跨挂载 media 应 403，实际 %d", got.Code)
	}

	// 5) 解绑后同一文件夹立即失去访问权，但资产与 Core 条目仍在。
	if err := fixture.host.UnbindMount("image-gen-gallery", fixture.mountA); err != nil {
		t.Fatalf("解绑失败: %v", err)
	}
	if got := sdkRequest(t, fixture.host, http.MethodPost, "assetry-plugin://image-gen-gallery/_sdk/query", map[string]any{"mountUid": fixture.mountA}); got.Code != http.StatusForbidden {
		t.Fatalf("解绑后 query 应 403，实际 %d", got.Code)
	}
	if _, err := os.Stat(filepath.Join(fixture.mountADir, "gen-a.png")); err != nil {
		t.Fatalf("解绑后资产文件不应消失: %v", err)
	}
	if _, err := fixture.facade.GetItem(context.Background(), itemA.ID); err != nil {
		t.Fatalf("解绑后 Core 条目不应消失: %v", err)
	}
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func TestSDKPermissionDeniedAndRequestLimits(t *testing.T) {
	fixture := newPluginFixture(t)
	if err := fixture.host.BindMount("reader-only", fixture.mountA); err != nil {
		t.Fatalf("绑定只读插件失败: %v", err)
	}
	item := fixture.itemByRel(fixture.mountA, "gen-a.png")

	if got := sdkRequest(t, fixture.host, http.MethodPost, "assetry-plugin://reader-only/_sdk/query", map[string]any{"mountUid": fixture.mountA}); got.Code != http.StatusOK {
		t.Fatalf("只读插件 query 应允许，实际 %d body=%s", got.Code, got.Body.String())
	}
	if got := sdkRequest(t, fixture.host, http.MethodGet, "assetry-plugin://reader-only/_sdk/media/"+item.UID+"?mountUid="+fixture.mountA, nil); got.Code != http.StatusOK {
		t.Fatalf("只读插件 media 应允许，实际 %d", got.Code)
	}
	for name, request := range map[string]struct {
		path    string
		payload map[string]any
	}{
		"tag":         {"assetry-plugin://reader-only/_sdk/tag", map[string]any{"mountUid": fixture.mountA, "itemId": item.ID, "tag": "x"}},
		"tier":        {"assetry-plugin://reader-only/_sdk/tier", map[string]any{"mountUid": fixture.mountA, "itemId": item.ID, "tier": "asset"}},
		"create-note": {"assetry-plugin://reader-only/_sdk/create-note", map[string]any{"mountUid": fixture.mountA, "title": "x", "body": "y"}},
	} {
		if got := sdkRequest(t, fixture.host, http.MethodPost, request.path, request.payload); got.Code != http.StatusForbidden {
			t.Fatalf("缺权限 %s 应 403，实际 %d body=%s", name, got.Code, got.Body.String())
		}
	}

	if got := sdkRequest(t, fixture.host, http.MethodPost, "assetry-plugin://paper-notes/_sdk/query", map[string]any{"mountUid": fixture.mountA}); got.Code != http.StatusForbidden {
		t.Fatalf("未绑定插件 query 应 403，实际 %d", got.Code)
	}
	if got := sdkRequest(t, fixture.host, http.MethodPost, "assetry-plugin://reader-only/_sdk/query", map[string]any{}); got.Code != http.StatusBadRequest {
		t.Fatalf("缺 mountUid 应 400，实际 %d", got.Code)
	}
	if got := sdkRequest(t, fixture.host, http.MethodGet, "assetry-plugin://reader-only/_sdk/query", nil); got.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET query 应 405，实际 %d", got.Code)
	}
	oversized := `{"mountUid":"` + fixture.mountA + `","query":"` + strings.Repeat("x", sdkMaxBodyBytes+64) + `"}`
	request := httptest.NewRequest(http.MethodPost, "assetry-plugin://reader-only/_sdk/query", strings.NewReader(oversized))
	recorder := httptest.NewRecorder()
	fixture.host.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超过 1MB 请求体应 413，实际 %d", recorder.Code)
	}
}

// MARK: - 静态资源沙箱

func TestStaticServingCSPTraversalAndSymlinkEscape(t *testing.T) {
	fixture := newPluginFixture(t)

	index := sdkRequest(t, fixture.host, http.MethodGet, "assetry-plugin://image-gen-gallery/", nil)
	if index.Code != http.StatusOK {
		t.Fatalf("内置插件入口状态码 = %d，body=%s", index.Code, index.Body.String())
	}
	if !strings.Contains(index.Body.String(), "生图画廊") {
		t.Fatalf("内置插件入口内容不符")
	}
	for _, marker := range []string{"正向 Prompt", "反向 Prompt", "采样参数", "PNG 元数据", "同名 .md", "标为精选", "追加标签", "存为笔记"} {
		if !strings.Contains(index.Body.String(), marker) {
			t.Fatalf("内置插件页面缺少关键交互文案 %q", marker)
		}
	}
	if strings.Contains(index.Body.String(), "https://") || strings.Contains(index.Body.String(), "http://") || strings.Contains(index.Body.String(), "<script src=") {
		t.Fatalf("内置插件页面必须自包含、零外部 CDN 依赖")
	}
	if got := index.Header().Get("Content-Security-Policy"); got != pluginCSP {
		t.Fatalf("CSP 头不符: %q", got)
	}
	if got := index.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff 头缺失: %q", got)
	}
	head := sdkRequest(t, fixture.host, http.MethodHead, "assetry-plugin://image-gen-gallery/index.html", nil)
	if head.Code != http.StatusOK || head.Body.Len() != 0 {
		t.Fatalf("HEAD 静态资源异常: code=%d body=%d", head.Code, head.Body.Len())
	}
	if got := sdkRequest(t, fixture.host, http.MethodPost, "assetry-plugin://image-gen-gallery/index.html", nil); got.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST 静态资源应 405，实际 %d", got.Code)
	}
	if got := sdkRequest(t, fixture.host, http.MethodGet, "assetry-plugin://image-gen-gallery/.env", nil); got.Code != http.StatusNotFound {
		t.Fatalf("隐藏文件应 404，实际 %d", got.Code)
	}
	if got := sdkRequest(t, fixture.host, http.MethodGet, "assetry-plugin://image-gen-gallery/../secret.html", nil); got.Code != http.StatusNotFound {
		t.Fatalf("路径穿越应 404，实际 %d", got.Code)
	}
	if got := sdkRequest(t, fixture.host, http.MethodGet, "/image-gen-gallery/index.html", nil); got.Code != http.StatusOK {
		t.Fatalf("测试路径形式 /<plugin-id>/<path> 应兼容，实际 %d", got.Code)
	}
	if got := sdkRequest(t, fixture.host, http.MethodGet, "assetry-plugin://image-gen-gallery/%2e%2e/secret.html", nil); got.Code != http.StatusNotFound {
		t.Fatalf("编码路径穿越应 404，实际 %d", got.Code)
	}
	if got := sdkRequest(t, fixture.host, http.MethodGet, "assetry-plugin://not-installed/index.html", nil); got.Code != http.StatusNotFound {
		t.Fatalf("未知插件静态资源应 404，实际 %d", got.Code)
	}

	userIndex := sdkRequest(t, fixture.host, http.MethodGet, "assetry-plugin://paper-notes/", nil)
	if userIndex.Code != http.StatusOK {
		t.Fatalf("用户插件入口状态码 = %d", userIndex.Code)
	}

	outside := filepath.Join(fixture.baseDir, "outside-secret.html")
	writeTestFile(t, outside, []byte("<p>绝密文件</p>"))
	escapeLink := filepath.Join(fixture.notesDir, "escape.html")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatalf("创建越界符号链接失败: %v", err)
	}
	if got := sdkRequest(t, fixture.host, http.MethodGet, "assetry-plugin://paper-notes/escape.html", nil); got.Code != http.StatusNotFound {
		t.Fatalf("符号链接逃逸应 404，实际 %d body=%s", got.Code, got.Body.String())
	}
	inside := filepath.Join(fixture.notesDir, "inside.html")
	writeTestFile(t, inside, []byte("<p>内部文件</p>"))
	insideLink := filepath.Join(fixture.notesDir, "inside-link.html")
	if err := os.Symlink(inside, insideLink); err != nil {
		t.Fatalf("创建内部符号链接失败: %v", err)
	}
	if got := sdkRequest(t, fixture.host, http.MethodGet, "assetry-plugin://paper-notes/inside-link.html", nil); got.Code != http.StatusOK {
		t.Fatalf("目录内符号链接应允许，实际 %d", got.Code)
	}
}

// MARK: - 插件工具代理

func TestListDeclaredToolsAndCallListPrompts(t *testing.T) {
	fixture := newPluginFixture(t)
	if err := fixture.host.BindMount("image-gen-gallery", fixture.mountA); err != nil {
		t.Fatalf("绑定失败: %v", err)
	}

	specs := fixture.host.ListDeclaredTools()
	var target *ToolSpec
	for index := range specs {
		if specs[index].Name == "plugin_image_gen_gallery_list_prompts" {
			target = &specs[index]
		}
	}
	if target == nil {
		t.Fatalf("未声明 plugin_image_gen_gallery_list_prompts: %+v", specs)
	}
	if target.PluginID != "image-gen-gallery" || target.ToolName != "list_prompts" || target.Level != "L0" {
		t.Fatalf("ToolSpec 字段不符: %+v", target)
	}

	resultAny, err := fixture.host.CallDeclaredTool(context.Background(), "plugin_image_gen_gallery_list_prompts", map[string]any{"mountUid": fixture.mountA})
	if err != nil {
		t.Fatalf("调用 list_prompts 失败: %v", err)
	}
	result, ok := resultAny.(PromptListResult)
	if !ok {
		t.Fatalf("list_prompts 返回类型不符: %T", resultAny)
	}
	if result.Total != 2 || len(result.Items) != 2 {
		t.Fatalf("画册A应有 2 张带 Prompt 的成图，实际 %+v", result)
	}
	for _, entry := range result.Items {
		if entry.MountUID != fixture.mountA || entry.PromptMeta.Prompt == "" || entry.UID == "" {
			t.Fatalf("list_prompts 条目不符: %+v", entry)
		}
		if strings.HasSuffix(entry.RelativePath, ".md") {
			t.Fatalf("list_prompts 不应返回 Markdown: %+v", entry)
		}
	}

	if _, err := fixture.host.CallDeclaredTool(context.Background(), "plugin_image_gen_gallery_list_prompts", map[string]any{"mountUid": fixture.mountB}); !errors.Is(err, ErrMountNotBound) {
		t.Fatalf("未绑定挂载调用应报 ErrMountNotBound，实际: %v", err)
	}
	if _, err := fixture.host.CallDeclaredTool(context.Background(), "plugin_image_gen_gallery_list_prompts", map[string]any{"mountUid": 42}); err == nil {
		t.Fatalf("mountUid 非字符串应报错")
	}
	if _, err := fixture.host.CallDeclaredTool(context.Background(), "plugin_unknown_tool", nil); err == nil {
		t.Fatalf("未知工具应报错")
	}
	if _, err := fixture.host.CallDeclaredTool(context.Background(), "plugin_paper_notes_hello_world", nil); err == nil || !strings.Contains(err.Error(), "尚未内置实现") {
		t.Fatalf("未实现的声明工具应如实报错，实际: %v", err)
	}

	if err := fixture.host.BindMount("image-gen-gallery", fixture.mountB); err != nil {
		t.Fatalf("绑定画册B失败: %v", err)
	}
	allAny, err := fixture.host.CallDeclaredTool(context.Background(), "plugin_image_gen_gallery_list_prompts", nil)
	if err != nil {
		t.Fatalf("无参调用 list_prompts 失败: %v", err)
	}
	all := allAny.(PromptListResult)
	if all.Total != 3 {
		t.Fatalf("全部绑定挂载应有 3 张带 Prompt 成图，实际 %+v", all)
	}
	mounts := map[string]bool{}
	for _, entry := range all.Items {
		mounts[entry.MountUID] = true
	}
	if !mounts[fixture.mountA] || !mounts[fixture.mountB] {
		t.Fatalf("无参调用应覆盖全部绑定挂载: %+v", mounts)
	}
}

// MARK: - 新建文件夹到插件渲染的验收补链

func TestSDKWorkspaceMountFlow(t *testing.T) {
	fixture := newPluginFixture(t)
	mount, err := fixture.facade.CreateWorkspaceMount(context.Background(), facade.CreateWorkspaceRequest{Name: "新建生图工作区"})
	if err != nil {
		t.Fatalf("新建工作区失败: %v", err)
	}
	if info, statErr := os.Stat(mount.RootPath); statErr != nil || !info.IsDir() {
		t.Fatalf("新建工作区目录不存在: %v", statErr)
	}
	writeTestFile(t, filepath.Join(mount.RootPath, "fresh.png"), samplePNG)
	writeTestFile(t, filepath.Join(mount.RootPath, "fresh.md"), []byte("fresh clay prompt, handmade paper"))
	if _, err := fixture.store.ReconcileMount(mount.UID); err != nil {
		t.Fatalf("扫描新建工作区失败: %v", err)
	}
	if err := fixture.host.BindMount("image-gen-gallery", mount.UID); err != nil {
		t.Fatalf("绑定新建工作区失败: %v", err)
	}
	response := sdkRequest(t, fixture.host, http.MethodPost, "assetry-plugin://image-gen-gallery/_sdk/query", map[string]any{"mountUid": mount.UID})
	if response.Code != http.StatusOK {
		t.Fatalf("新建工作区 query 状态码 = %d，body=%s", response.Code, response.Body.String())
	}
	var result sdkQueryResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("解析 query 响应失败: %v", err)
	}
	var found bool
	for _, item := range result.Items {
		if item.PromptMeta != nil && item.PromptMeta.Prompt == "fresh clay prompt, handmade paper" {
			found = true
		}
	}
	if !found {
		t.Fatalf("新建工作区未渲染出带 Prompt 的成图: %+v", result.Items)
	}
	for _, relative := range snapshotTree(t, mount.RootPath) {
		if strings.Contains(relative, ".assetry") || strings.Contains(relative, "plugins-bindings") {
			t.Fatalf("新建工作区被插件配置污染: %s", relative)
		}
	}
}

// TestSDKQueryReadsPNGPromptMetadata 验证真实 PNG tEXt 文本块能经门面进入 SDK 响应：
// 正向 / 反向 Prompt、采样参数与来源 png_meta 全部原样透出。
func TestSDKQueryReadsPNGPromptMetadata(t *testing.T) {
	fixture := newPluginFixture(t)
	parameters := "masterpiece, clay studio, morning light\nNegative prompt: lowres, blurry\nSteps: 28, Sampler: DPM++ 2M, CFG scale: 7, Seed: 42"
	writeTestFile(t, filepath.Join(fixture.mountADir, "gen-meta.png"), buildPromptPNG(t, parameters))
	if _, err := fixture.store.ReconcileMount(fixture.mountA); err != nil {
		t.Fatalf("扫描新增 PNG 失败: %v", err)
	}
	if err := fixture.host.BindMount("image-gen-gallery", fixture.mountA); err != nil {
		t.Fatalf("绑定失败: %v", err)
	}
	item := fixture.itemByRel(fixture.mountA, "gen-meta.png")
	response := sdkRequest(t, fixture.host, http.MethodPost, "assetry-plugin://image-gen-gallery/_sdk/query", map[string]any{"mountUid": fixture.mountA, "limit": 100})
	if response.Code != http.StatusOK {
		t.Fatalf("query 状态码 = %d，body=%s", response.Code, response.Body.String())
	}
	var result sdkQueryResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("解析 query 响应失败: %v", err)
	}
	for _, entry := range result.Items {
		if entry.UID != item.UID {
			continue
		}
		if entry.PromptMeta == nil {
			t.Fatalf("PNG 元数据未透出: %+v", entry)
		}
		if entry.PromptMeta.Source != "png_meta" {
			t.Fatalf("来源应为 png_meta: %+v", entry.PromptMeta)
		}
		if entry.PromptMeta.Prompt != "masterpiece, clay studio, morning light" {
			t.Fatalf("正向 Prompt 不符: %q", entry.PromptMeta.Prompt)
		}
		if entry.PromptMeta.NegativePrompt != "lowres, blurry" {
			t.Fatalf("反向 Prompt 不符: %q", entry.PromptMeta.NegativePrompt)
		}
		if !strings.Contains(entry.PromptMeta.Parameters, "Steps: 28") {
			t.Fatalf("采样参数不符: %q", entry.PromptMeta.Parameters)
		}
		return
	}
	t.Fatalf("query 未返回带 PNG 元数据的条目: %+v", result.Items)
}

// MARK: - 宿主构造边界

func TestNewHostRequiresFacade(t *testing.T) {
	if _, err := NewHost(HostOptions{}); err == nil {
		t.Fatalf("缺少能力门面时 NewHost 必须报错")
	}
}

func TestNewHostDefaultBindingsPath(t *testing.T) {
	fixture := newPluginFixture(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	host, err := NewHost(HostOptions{Facade: fixture.facade})
	if err != nil {
		t.Fatalf("默认配置目录下创建宿主失败: %v", err)
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatalf("读取用户配置目录失败: %v", err)
	}
	want := filepath.Join(configDir, "assetry", "plugins-bindings.json")
	if host.bindingsPath != want {
		t.Fatalf("默认绑定路径不符: got=%s want=%s", host.bindingsPath, want)
	}
}

func TestBindMountRejectsUnknownPluginAndEmptyMount(t *testing.T) {
	fixture := newPluginFixture(t)
	if err := fixture.host.BindMount("not-installed", fixture.mountA); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("未知插件绑定应报 ErrPluginNotFound，实际: %v", err)
	}
	if err := fixture.host.BindMount("image-gen-gallery", "  "); err == nil {
		t.Fatalf("空文件夹 UID 应报错")
	}
	if err := fixture.host.UnbindMount("not-installed", fixture.mountA); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("未知插件解绑应报 ErrPluginNotFound，实际: %v", err)
	}
}

// TestSDKTagAndTierNeverCrossMountOrCollectionGroup 回归 B3：
// 即使挂载 A 中的转存条目与收藏夹原帖共享同一个 X SourceURL 分组键，
// 绑定 A 的插件调用 /_sdk/tag 或 /_sdk/tier 也绝不得越权修改收藏夹或未绑定文件夹内的同组成员。
func TestSDKTagAndTierNeverCrossMountOrCollectionGroup(t *testing.T) {
	fixture := newPluginFixture(t)
	if err := fixture.host.BindMount("image-gen-gallery", fixture.mountA); err != nil {
		t.Fatal(err)
	}
	// 在收藏夹建一条带 X 推文链接的笔记，再把它转存为挂载 A 的资产（两者共享同一 X 推文分组键）
	tweetURL := "https://x.com/example/status/1999888777666555444"
	collItem, err := fixture.store.CreateCollectionNote("原帖收藏", "原帖正文", tweetURL, nil)
	if err != nil {
		t.Fatalf("创建收藏夹原帖失败: %v", err)
	}
	saved, err := fixture.store.SaveCollectionGroupToAsset(collItem.ID, fixture.mountA)
	if err != nil {
		t.Fatalf("转存收藏夹条目到挂载 A 失败: %v", err)
	}
	if len(saved.CreatedItems) == 0 {
		t.Fatal("转存应生成至少 1 条挂载 A 资产")
	}
	savedID := saved.CreatedItems[0].ID

	// 确认两者确实被 GroupMemberIDs 归入同一逻辑组
	members := fixture.store.GroupMemberIDs(savedID)
	if len(members) < 2 {
		t.Fatalf("预期原帖与转存资产共享同一分组键，实际成员: %v", members)
	}

	// 插件仅绑定 mountA，对 savedID 调用 /_sdk/tag
	handler := fixture.host.Handler()
	req := httptest.NewRequest(http.MethodPost, "assetry-plugin://image-gen-gallery/_sdk/tag",
		strings.NewReader(fmt.Sprintf(`{"mountUid":%q,"itemId":%q,"tag":"仅限A目录"}`, fixture.mountA, savedID)))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("绑定目录内单条打标应成功: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 挂载 A 条目应被打上标签，而收藏夹原帖绝不得被连带修改！
	gotSaved, ok := fixture.store.ItemByID(savedID)
	if !ok || !slices.Contains(gotSaved.Tags, "仅限A目录") {
		t.Fatalf("绑定目录条目应带新标签: %+v", gotSaved.Tags)
	}
	gotColl, ok := fixture.store.ItemByID(collItem.ID)
	if !ok {
		t.Fatal("收藏夹原帖不应丢失")
	}
	if slices.Contains(gotColl.Tags, "仅限A目录") {
		t.Fatalf("插件绝不能越权把标签写入未绑定的收藏夹同组成员: %+v", gotColl.Tags)
	}
}
