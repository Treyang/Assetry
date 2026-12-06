package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"assetry/internal/core"
	"assetry/internal/facade"
	"assetry/internal/mcp"
	"assetry/internal/plugin"
)

func TestRunHeadlessMCPStdioEndToEndWithPluginProxyAndApproval(t *testing.T) {
	tmp := t.TempDir()
	hubDir := filepath.Join(tmp, "hub")
	artDir := filepath.Join(tmp, "gen-output")
	if err := os.MkdirAll(artDir, 0o755); err != nil {
		t.Fatal(err)
	}
	imgPath := filepath.Join(artDir, "hero.png")
	if err := os.WriteFile(imgPath, []byte("fake-png-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artDir, "hero.md"), []byte("warm paper studio lighting, hand-drawn fox"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 预先建 Hub、挂载生图目录并绑定内置 image-gen-gallery 插件
	bindingsPath := filepath.Join(tmp, "plugins-bindings.json")
	approvalsPath := filepath.Join(tmp, "mcp-approvals.json")
	setupStore := core.NewLibraryStore()
	if err := setupStore.OpenHub(hubDir); err != nil {
		t.Fatal(err)
	}
	m, err := setupStore.AddMount(artDir, core.AddMountOptions{DisplayName: "生图输出"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := setupStore.ReconcileMount(m.UID); err != nil {
		t.Fatal(err)
	}
	var itemID string
	for _, it := range setupStore.Items() {
		if it.Ext == ".png" {
			itemID = it.ID
		}
	}
	if itemID == "" {
		t.Fatal("未扫描到测试图片")
	}
	setupFacade := facade.NewService(facade.Options{Store: setupStore, RunOnMain: func(fn func()) { fn() }})
	setupHost, err := plugin.NewHost(plugin.HostOptions{Facade: setupFacade, BindingsPath: bindingsPath})
	if err != nil {
		t.Fatal(err)
	}
	if err := setupHost.BindMount("image-gen-gallery", m.UID); err != nil {
		t.Fatal(err)
	}
	setupStore.Close()

	// 通过 stdio JSON-RPC 2.0 连续发送：initialize → tools/list → 插件 L0 list_prompts → L2 delete_items
	lines := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"plugin_image_gen_gallery_list_prompts","arguments":{"mountUid":"` + m.UID + `"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"assetry_delete_items","arguments":{"itemIds":["` + itemID + `"]}}}`,
	}
	stdin := strings.NewReader(strings.Join(lines, "\n") + "\n")
	var stdout bytes.Buffer
	if err := runHeadlessMCP(context.Background(), headlessMCPOptions{
		HubDir:        hubDir,
		BindingsPath:  bindingsPath,
		ApprovalsPath: approvalsPath,
	}, stdin, &stdout); err != nil {
		t.Fatalf("runHeadlessMCP 失败: %v", err)
	}

	outLines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(outLines) != 4 {
		t.Fatalf("应收到 4 条 JSON-RPC 响应（通知不回包），实际 %d 条:\n%s", len(outLines), stdout.String())
	}

	// 验证 id=2 tools/list 包含插件聚合的 L0 工具
	if !strings.Contains(outLines[1], "plugin_image_gen_gallery_list_prompts") {
		t.Fatalf("tools/list 应聚合内置插件的 L0 工具: %s", outLines[1])
	}
	// 验证 id=3 插件工具返回了真实同名 .md Prompt
	if !strings.Contains(outLines[2], "hand-drawn fox") {
		t.Fatalf("插件 list_prompts 应返回真实提示词内容: %s", outLines[2])
	}
	// 验证 id=4 L2 删除进入审批箱，磁盘文件未被直接删除
	var resp4 mcp.JSONRPCResponse
	if err := json.Unmarshal([]byte(outLines[3]), &resp4); err != nil {
		t.Fatalf("解析第 4 条响应失败: %v", err)
	}
	if !strings.Contains(string(resp4.Result), "pending_approval") {
		t.Fatalf("L2 删除应进入 pending_approval 审批箱: %s", string(resp4.Result))
	}
	if _, statErr := os.Stat(imgPath); statErr != nil {
		t.Fatalf("未批准前磁盘原文件绝不能被删除: %v", statErr)
	}
}
