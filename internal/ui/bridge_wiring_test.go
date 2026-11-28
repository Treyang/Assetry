package appui

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/bridge"

	"github.com/egoist/mygo/ui"
)

const (
	uiTestExtensionID = "abcdefghijklmnopabcdefghijklmnop"
	uiTestOrigin      = "chrome-extension://" + uiTestExtensionID
)

// uiTestApprover 是配对确认的测试替身：直接返回固定决定。
type uiTestApprover struct{ approve bool }

func (a *uiTestApprover) ApprovePairing(bridge.PairingRequest, time.Duration) bool {
	return a.approve
}

// TestBridgePairingCardButtons 验证配对确认卡的允许 / 拒绝按钮触发正确回调并清除待确认状态。
func TestBridgePairingCardButtons(t *testing.T) {
	for _, approved := range []bool{true, false} {
		name := "允许"
		clickLabel := "允许连接"
		if !approved {
			name = "拒绝"
			clickLabel = "拒绝"
		}
		t.Run(name, func(t *testing.T) {
			ctrl, _ := newUITestController(t)
			reply := make(chan bool, 1)
			ctrl.bridge.pairing = &bridgePairingPrompt{
				clientName:  "assetry 扩展 (Chrome)",
				extensionID: uiTestExtensionID,
				respond:     reply,
			}

			tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
			tester.Frame()
			for _, text := range []string{"浏览器扩展请求连接 assetry", "允许连接", "拒绝"} {
				if _, ok := tester.Find(text); !ok {
					t.Fatalf("配对确认卡缺少文案 %q", text)
				}
			}
			if err := tester.Click(clickLabel); err != nil {
				t.Fatalf("无法点击「%s」: %v", clickLabel, err)
			}

			select {
			case got := <-reply:
				if got != approved {
					t.Fatalf("按钮回调值不符: want %v got %v", approved, got)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("按钮没有触发配对回调")
			}
			if ctrl.bridge.pairing != nil {
				t.Fatal("点击后待确认状态必须清除")
			}
		})
	}
}

// TestBridgeStartPortBusyShowsHint 验证端口被占用时应用照常运行且主窗给出明确提示。
func TestBridgeStartPortBusyShowsHint(t *testing.T) {
	ctrl, _ := newUITestController(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port

	ctrl.bridge.port = port
	ctrl.bridge.pairingPath = filepath.Join(t.TempDir(), "bridge-pairing.json")
	ctrl.startBridgeServer()
	if ctrl.bridge.server != nil {
		ctrl.bridge.server.Stop()
		t.Fatal("端口被占用时不应启动服务")
	}
	want := fmt.Sprintf("本地桥接端口 %d 被占用，浏览器扩展暂不可用", port)
	if ctrl.store.MainBannerToast != want {
		t.Fatalf("主窗提示不符: want %q got %q", want, ctrl.store.MainBannerToast)
	}
}

// bridgeCall 发一个真实 HTTP 请求到本地桥接服务。
func bridgeCall(t *testing.T, method, url, origin, token, contentType string, body []byte) (int, []byte, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("请求 %s %s 失败: %v", method, url, err)
	}
	defer resp.Body.Close()
	data := new(bytes.Buffer)
	if _, err := data.ReadFrom(resp.Body); err != nil {
		t.Fatalf("读取响应失败: %v", err)
	}
	return resp.StatusCode, data.Bytes(), resp.Header
}

// bridgeJSON 发一个 JSON 请求并解析响应。
func bridgeJSON(t *testing.T, method, url, origin, token string, payload any, out any) int {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	status, data, _ := bridgeCall(t, method, url, origin, token, "application/json", body)
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatalf("响应不是合法 JSON（%d）: %v %s", status, err, data)
		}
	}
	return status
}

// bridgeMultipartImage 发一个 multipart 图片收容请求。
func bridgeMultipartImage(t *testing.T, url, origin, token, imageURL, title string, imageBytes []byte) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	_ = writer.WriteField("kind", "image")
	_ = writer.WriteField("name", "web.png")
	_ = writer.WriteField("url", imageURL)
	_ = writer.WriteField("source_url", "https://example.com/page")
	_ = writer.WriteField("title", title)
	_ = writer.WriteField("note", "浏览器收图")
	part, err := writer.CreateFormFile("file", "web.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(imageBytes); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	status, data, _ := bridgeCall(t, http.MethodPost, url+"/v1/items/clip", origin, token, writer.FormDataContentType(), buf.Bytes())
	return status, data
}

// testPNGBytes 返回带 PNG 文件头的最小测试图（入库按文件头嗅探即可）。
func testPNGBytes() []byte {
	return []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 'I', 'H', 'D', 'R'}
}

// TestBridgeEndToEndRealLibrary 是端到端测试：真实临时库 + 真实 core + 真实 HTTP + 同步调度。
func TestBridgeEndToEndRealLibrary(t *testing.T) {
	ctrl, _ := newUITestController(t)
	ctrl.bridge.dispatch = func(fn func()) { fn() }

	server, err := bridge.New(bridge.Options{
		Port:        -1,
		PairingPath: filepath.Join(t.TempDir(), "bridge-pairing.json"),
		Backend:     &bridgeBackend{ctrl: ctrl},
		Approver:    &uiTestApprover{approve: true},
		PairTimeout: time.Second,
		CallTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("构造桥接服务失败: %v", err)
	}
	if err := server.Start(); err != nil {
		t.Fatalf("启动桥接服务失败: %v", err)
	}
	t.Cleanup(server.Stop)
	base := "http://" + server.Addr()

	// 1. health 免鉴权
	if status, data, _ := bridgeCall(t, http.MethodGet, base+"/v1/health", "", "", "", nil); status != http.StatusOK || !strings.Contains(string(data), `"protocol":"v1"`) {
		t.Fatalf("health 不符: %d %s", status, data)
	}

	// 2. 配对 + 状态
	var pairResp struct {
		Token string `json:"token"`
	}
	if status := bridgeJSON(t, http.MethodPost, base+"/v1/pair", uiTestOrigin, "", map[string]string{
		"client_name": "assetry 扩展 (Chrome)", "extension_id": uiTestExtensionID,
	}, &pairResp); status != http.StatusOK || pairResp.Token == "" {
		t.Fatalf("配对失败: %d %+v", status, pairResp)
	}
	token := pairResp.Token

	status, data, headers := bridgeCall(t, http.MethodGet, base+"/v1/status", uiTestOrigin, token, "", nil)
	if status != http.StatusOK {
		t.Fatalf("status 失败: %d %s", status, data)
	}
	var statusPayload struct {
		LibraryStatus string `json:"library_status"`
		LibraryName   string `json:"library_name"`
	}
	if err := json.Unmarshal(data, &statusPayload); err != nil {
		t.Fatal(err)
	}
	if statusPayload.LibraryStatus != "ready" || statusPayload.LibraryName != "lib" {
		t.Fatalf("状态映射不符: %+v", statusPayload)
	}
	if got := headers.Get("Access-Control-Allow-Origin"); got != uiTestOrigin {
		t.Fatalf("已配对来源应收到精确 ACAO，实际 %q", got)
	}

	// 3. 收链接与笔记，验证真实入库与 FTS
	var clipResp struct {
		OK     bool   `json:"ok"`
		ItemID string `json:"item_id"`
	}
	if status := bridgeJSON(t, http.MethodPost, base+"/v1/items/clip", uiTestOrigin, token, map[string]string{
		"kind": "link", "url": "https://example.com/local-first", "source_url": "https://example.com/local-first",
		"title": "Local-First 设计原则", "note": "离线优先与本地真相源",
	}, &clipResp); status != http.StatusOK || !clipResp.OK || clipResp.ItemID == "" {
		t.Fatalf("链接收容失败: %d %+v", status, clipResp)
	}
	if status := bridgeJSON(t, http.MethodPost, base+"/v1/items/clip", uiTestOrigin, token, map[string]string{
		"kind": "note", "title": "摘录 · 桥接边界", "body": "浏览器扩展只做采集与转发，去重交给桌面端。",
		"url": "https://example.com/page", "source_url": "https://example.com/page",
	}, &clipResp); status != http.StatusOK {
		t.Fatalf("笔记收容失败: %d", status)
	}
	ctrl.store.SearchQuery = "去重"
	if hits := ctrl.store.FilteredItems(); len(hits) != 1 || hits[0].Kind != core.AssetKindNote {
		t.Fatalf("笔记正文未进 FTS: %+v", hits)
	}
	ctrl.store.SearchQuery = ""

	// 4. multipart 图片真实落盘
	png := testPNGBytes()
	imageStatus, imageBody := bridgeMultipartImage(t, base, uiTestOrigin, token, "https://example.com/pic.png", "网页图片", png)
	if imageStatus != http.StatusOK {
		t.Fatalf("图片收容失败: %d %s", imageStatus, imageBody)
	}
	var imageItem *core.AssetItem
	for _, item := range ctrl.store.Items() {
		if item.Title == "网页图片" {
			copy := item
			imageItem = &copy
		}
	}
	if imageItem == nil || imageItem.LocalFilePath == "" {
		t.Fatalf("图片条目未入库: %+v", ctrl.store.Items())
	}
	onDisk, err := os.ReadFile(imageItem.LocalFilePath)
	if err != nil || !bytes.Equal(onDisk, png) {
		t.Fatalf("入库图片字节不一致: err=%v", err)
	}
	if imageItem.OCR.Kind != core.OCRStatusPending {
		t.Fatalf("新图片应排队 OCR: %s", imageItem.OCR.Kind)
	}

	// 5. check 与 sync：新增 → 重发 skipped → 改备注后补标签 updated → 无字节图片 failed
	var checkResp struct {
		Existing []string `json:"existing_ids"`
	}
	if status := bridgeJSON(t, http.MethodPost, base+"/v1/x/bookmarks/check", uiTestOrigin, token, map[string]any{
		"tweet_ids": []string{"111", "222", "333"},
	}, &checkResp); status != http.StatusOK || len(checkResp.Existing) != 0 {
		t.Fatalf("初始 check 应为空: %d %v", status, checkResp.Existing)
	}

	base64PNG := base64.StdEncoding.EncodeToString(png)
	syncItem := func(tweetID, extID, kind, name, imageURL string) map[string]any {
		item := map[string]any{
			"external_source": "x_bookmark",
			"external_id":     extID,
			"tweet_id":        tweetID,
			"kind":            kind,
			"name":            name,
			"note":            "作者 (@demo)\n\n推文正文",
			"url":             "https://x.com/demo/status/" + tweetID,
			"tags":            []string{"x-bookmark", "x/设计"},
		}
		if kind == "image" {
			item["media_index"] = 0
			item["media_total"] = 1
			image := map[string]any{"url": imageURL, "filename": name + ".png"}
			if imageURL != "" {
				image["data_base64"] = base64PNG
			}
			item["image"] = image
		}
		return item
	}
	syncPayload := map[string]any{
		"source":      "x_bookmark",
		"folder_name": "设计",
		"tags":        []string{"x-bookmark"},
		"items": []map[string]any{
			syncItem("111", "111", "note", "X-demo-111", ""),
			syncItem("222", "222#0", "image", "X-demo-222-1", "https://pbs.twimg.com/media/a.png"),
			syncItem("333", "333#0", "image", "X-demo-333-1", ""), // 没有字节且非 twimg → failed
		},
	}
	var syncResp struct {
		Inserted int `json:"inserted"`
		Updated  int `json:"updated"`
		Skipped  int `json:"skipped"`
		Failed   int `json:"failed"`
		Errors   []struct {
			ExternalID string `json:"external_id"`
			Message    string `json:"message"`
		} `json:"errors"`
	}
	if status := bridgeJSON(t, http.MethodPost, base+"/v1/x/bookmarks/sync", uiTestOrigin, token, syncPayload, &syncResp); status != http.StatusOK {
		t.Fatalf("sync 失败: %d", status)
	}
	if syncResp.Inserted != 2 || syncResp.Failed != 1 || len(syncResp.Errors) != 1 || syncResp.Errors[0].ExternalID != "333#0" {
		t.Fatalf("首次同步结果不符: %+v", syncResp)
	}

	if status := bridgeJSON(t, http.MethodPost, base+"/v1/x/bookmarks/check", uiTestOrigin, token, map[string]any{
		"tweet_ids": []string{"111", "222", "333"},
	}, &checkResp); status != http.StatusOK || strings.Join(checkResp.Existing, ",") != "111,222" {
		t.Fatalf("同步后 check 不符: %d %v", status, checkResp.Existing)
	}

	var noteID string
	for _, item := range ctrl.store.Items() {
		if item.Title == "X-demo-111" {
			noteID = item.ID
		}
	}
	if noteID == "" {
		t.Fatal("纯文字推文未入库")
	}
	ctrl.store.UpdateNote(noteID, "用户改过的备注")

	// 原样重发：已存在 → skipped，不产生重复
	if status := bridgeJSON(t, http.MethodPost, base+"/v1/x/bookmarks/sync", uiTestOrigin, token, syncPayload, &syncResp); status != http.StatusOK {
		t.Fatalf("重发 sync 失败: %d", status)
	}
	if syncResp.Inserted != 0 || syncResp.Skipped != 2 || syncResp.Failed != 1 {
		t.Fatalf("重发结果应为 skipped 2 / failed 1: %+v", syncResp)
	}

	// 带新文件夹标签重发：只补标签 → updated，且用户改过的备注不变
	updatedPayload := map[string]any{
		"source":      "x_bookmark",
		"folder_name": "研究",
		"tags":        []string{"x-bookmark"},
		"items": []map[string]any{
			syncItem("111", "111", "note", "X-demo-111", ""),
		},
	}
	updatedPayload["items"].([]map[string]any)[0]["tags"] = []string{"x-bookmark", "x/研究"}
	if status := bridgeJSON(t, http.MethodPost, base+"/v1/x/bookmarks/sync", uiTestOrigin, token, updatedPayload, &syncResp); status != http.StatusOK {
		t.Fatalf("补标签 sync 失败: %d", status)
	}
	if syncResp.Updated != 1 {
		t.Fatalf("补标签应 updated 1: %+v", syncResp)
	}
	for _, item := range ctrl.store.Items() {
		if item.ID != noteID {
			continue
		}
		if item.Note != "用户改过的备注" {
			t.Fatalf("补标签覆盖了用户备注: %q", item.Note)
		}
		found := false
		for _, tag := range item.Tags {
			if tag == "x/研究" {
				found = true
			}
		}
		if !found {
			t.Fatalf("新文件夹标签未补齐: %v", item.Tags)
		}
	}

	// 6. 状态映射：只读 423 / 离线 503 / 未挂载 409（写请求走同一套映射）
	ctrl.store.IsLibraryReadOnly = true
	if status := bridgeJSON(t, http.MethodPost, base+"/v1/items/clip", uiTestOrigin, token, map[string]string{
		"kind": "link", "url": "https://example.com/x",
	}, nil); status != http.StatusLocked {
		t.Fatalf("只读库写请求应 423，实际 %d", status)
	}
	if status := bridgeJSON(t, http.MethodGet, base+"/v1/status", uiTestOrigin, token, nil, &statusPayload); status != http.StatusOK || statusPayload.LibraryStatus != "read_only" {
		t.Fatalf("只读库状态不符: %d %+v", status, statusPayload)
	}
	ctrl.store.IsLibraryReadOnly = false

	ctrl.store.IsLibraryDisconnected = true
	if status := bridgeJSON(t, http.MethodPost, base+"/v1/items/clip", uiTestOrigin, token, map[string]string{
		"kind": "link", "url": "https://example.com/x",
	}, nil); status != http.StatusServiceUnavailable {
		t.Fatalf("离线库写请求应 503，实际 %d", status)
	}
	ctrl.store.IsLibraryDisconnected = false

	savedLocation := ctrl.store.CurrentLocation
	ctrl.store.CurrentLocation = nil
	if status := bridgeJSON(t, http.MethodPost, base+"/v1/items/clip", uiTestOrigin, token, map[string]string{
		"kind": "link", "url": "https://example.com/x",
	}, nil); status != http.StatusConflict {
		t.Fatalf("未挂载库写请求应 409，实际 %d", status)
	}
	ctrl.store.CurrentLocation = savedLocation

	// 7. 无效令牌 401
	if status := bridgeJSON(t, http.MethodGet, base+"/v1/status", uiTestOrigin, "not-a-real-token", nil, nil); status != http.StatusUnauthorized {
		t.Fatalf("无效令牌应 401，实际 %d", status)
	}
}
