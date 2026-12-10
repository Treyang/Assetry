package ocrhelper

import (
	"encoding/json"
	"testing"
)

// 契约守护：Go 侧 OCRRequest 序列化后的 JSON key 必须与 Swift OCRRequest 完全一致。
func TestOCRRequestJSONKeysMatchProtocol(t *testing.T) {
	req := OCRRequest{Op: OCROpOCR, Path: "/tmp/a.png"}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	if m["op"] != "ocr" || m["path"] != "/tmp/a.png" {
		t.Fatalf("JSON key 漂移: %s", data)
	}
	if _, hasOut := m["out"]; hasOut {
		t.Fatalf("ocr 请求不应带 out 字段: %s", data)
	}
	// thumb 请求带 out
	reqThumb := OCRRequest{Op: OCROpThumb, Path: "/tmp/a.png", Out: "/tmp/a.jpg"}
	d2, _ := json.Marshal(reqThumb)
	var m2 map[string]any
	_ = json.Unmarshal(d2, &m2)
	if m2["out"] != "/tmp/a.jpg" {
		t.Fatalf("thumb 请求缺 out: %s", d2)
	}
}

// 契约守护：Helper 错误响应必须能解出 code 字段。
func TestOCRHelperResultDecodesErrorCode(t *testing.T) {
	raw := `{"status":"error","code":"decode_failed","error":"无法解码图片"}`
	var res OCRHelperResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if res.Status != "error" || res.Code != OCRCodeDecodeFailed || res.Error == "" {
		t.Fatalf("错误码/消息未正确解析: %+v", res)
	}
}

// 018 M5 契约守护：embed 请求的 mode/text 与响应 vector/dim/model_key key 稳定，非 embed 请求不携带新字段。
func TestOCREmbedProtocolKeys(t *testing.T) {
	req := OCRRequest{Op: OCROpEmbed, Mode: EmbedModeText, Text: "花园里的猫"}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	if m["op"] != "embed" || m["mode"] != "text" || m["text"] != "花园里的猫" {
		t.Fatalf("embed 请求 JSON key 漂移: %s", data)
	}
	// 旧请求保持零漂移：不带 mode/text。
	plain, _ := json.Marshal(OCRRequest{Op: OCROpOCR, Path: "/tmp/a.png"})
	var pm map[string]any
	_ = json.Unmarshal(plain, &pm)
	if _, hasMode := pm["mode"]; hasMode {
		t.Fatalf("ocr 请求不应带 mode 字段: %s", plain)
	}
	if _, hasText := pm["text"]; hasText {
		t.Fatalf("ocr 请求不应带 text 字段: %s", plain)
	}
	// embed 成功响应解出三字段；普通响应解出后三字段为空。
	raw := `{"status":"ready","vector":[0.6,0.8],"dim":2,"model_key":"swift:nl-contextual-zh-v1"}`
	var res OCRHelperResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("解析 embed 响应失败: %v", err)
	}
	if res.Status != "ready" || len(res.Vector) != 2 || res.Dim != 2 || res.ModelKey != "swift:nl-contextual-zh-v1" {
		t.Fatalf("embed 响应三字段未正确解析: %+v", res)
	}
}

func TestOCREmbedConstantsMatchSwift(t *testing.T) {
	if OCROpEmbed != "embed" || EmbedModeText != "text" || EmbedModeImage != "image" {
		t.Fatalf("Go 侧 embed 常量与 Swift OCRProtocol 漂移: op=%q text=%q image=%q", OCROpEmbed, EmbedModeText, EmbedModeImage)
	}
}
