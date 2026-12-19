package capture

import (
	"encoding/hex"
	"testing"
)

func TestParseScreenCaptureGlobalRect_MacOSBplist00Golden(t *testing.T) {
	// 真实 macOS screencapture -R 200,150,480,320 写入的 bplist00 原始字节流。
	rawHex := "62706c6973743030a401020304234069000000000000234062c0000000000023407e000000000000234074000000000000080d161f280000000000000101000000000000000500000000000000000000000000000031"
	data, err := hex.DecodeString(rawHex)
	if err != nil {
		t.Fatalf("decode golden hex: %v", err)
	}
	got, ok := ParseScreenCaptureGlobalRect(data)
	if !ok {
		t.Fatal("应成功解析 macOS bplist00 黄金样例")
	}
	if got.X != 200 || got.Y != 150 || got.W != 480 || got.H != 320 {
		t.Fatalf("解析矩形不符: got %+v, want {200 150 480 320}", got)
	}
}

func TestParseScreenCaptureGlobalRect_XMLFallbackAndRejectsInvalid(t *testing.T) {
	xmlData := []byte(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><array><real>-120.5</real><integer>40</integer><real>640</real><real>360</real></array></plist>`)
	got, ok := ParseScreenCaptureGlobalRect(xmlData)
	if !ok {
		t.Fatal("应支持 XML plist 4 元数组回退")
	}
	if got.X != -120.5 || got.Y != 40 || got.W != 640 || got.H != 360 {
		t.Fatalf("XML 解析结果不符: got %+v", got)
	}

	// 过小矩形（<=2pt）或损坏字节应拒绝。
	tooSmall := []byte(`<plist><array><real>10</real><real>10</real><real>2</real><real>20</real></array></plist>`)
	if _, ok := ParseScreenCaptureGlobalRect(tooSmall); ok {
		t.Fatal("宽 <= 2pt 的无效矩形应被拒绝")
	}
	if _, ok := ParseScreenCaptureGlobalRect([]byte("bplist00truncated")); ok {
		t.Fatal("截断的 bplist00 应安全拒绝")
	}
	if _, ok := ParseScreenCaptureGlobalRect(nil); ok {
		t.Fatal("空数据应返回 false")
	}
}
