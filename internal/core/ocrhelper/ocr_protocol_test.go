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
