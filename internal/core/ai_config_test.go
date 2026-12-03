package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testAIAPIKey 是单测专用的假密钥（不是任何真实凭证），用于验证掩码与脱敏。
const testAIAPIKey = "assetry-test-key-0000"

// TestAIConfigLoadSaveAndPermissions 覆盖 ai-config.json 的默认值、原子落盘权限与损坏保护。
func TestAIConfigLoadSaveAndPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "assetry", "ai-config.json")

	// 文件不存在：返回默认配置（关闭 + 超时 20 秒），不报错
	cfg, err := LoadAIConfig(path)
	if err != nil {
		t.Fatalf("配置不存在时不应报错: %v", err)
	}
	if cfg.Enabled || cfg.TimeoutSec != 20 || cfg.BaseURL != "" || cfg.Model != "" || cfg.APIKey != "" {
		t.Fatalf("默认配置不符: %+v", cfg)
	}

	// 保存：目录 0700、文件 0600，地址去尾斜杠、模型去空白、超时缺省 20
	if err := SaveAIConfig(path, AIConfig{
		Enabled: true, BaseURL: "  https://api.example.com/v1/  ", Model: "  gpt-test  ", APIKey: testAIAPIKey,
	}); err != nil {
		t.Fatalf("保存 AI 配置失败: %v", err)
	}
	configDir := filepath.Dir(path)
	dirInfo, err := os.Stat(configDir)
	if err != nil {
		t.Fatalf("读取配置目录失败: %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("配置目录权限应为 0700: got %04o", got)
	}
	fileInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("读取配置文件失败: %v", err)
	}
	if got := fileInfo.Mode().Perm(); got != 0o600 {
		t.Fatalf("配置文件权限应为 0600: got %04o", got)
	}

	saved, err := LoadAIConfig(path)
	if err != nil {
		t.Fatalf("回读 AI 配置失败: %v", err)
	}
	if !saved.Enabled || saved.BaseURL != "https://api.example.com/v1" || saved.Model != "gpt-test" || saved.APIKey != testAIAPIKey || saved.TimeoutSec != 20 {
		t.Fatalf("回读的配置不符: %+v", saved)
	}

	// 开启状态下非法地址必须拒绝保存，且不破坏已落盘的旧配置
	if err := SaveAIConfig(path, AIConfig{Enabled: true, BaseURL: "http://example.com/v1", Model: "m"}); err == nil {
		t.Fatalf("开启状态下公网 http 地址应被拒绝")
	}
	after, err := LoadAIConfig(path)
	if err != nil || after.BaseURL != "https://api.example.com/v1" {
		t.Fatalf("保存失败不应改写旧配置: %+v err=%v", after, err)
	}

	// 关闭状态允许保存半成品配置（方便边填边存）
	if err := SaveAIConfig(path, AIConfig{Enabled: false, BaseURL: "", Model: "", TimeoutSec: 999}); err != nil {
		t.Fatalf("关闭状态应允许保存不完整配置: %v", err)
	}
	disabled, err := LoadAIConfig(path)
	if err != nil || disabled.Enabled {
		t.Fatalf("关闭状态回读不符: %+v err=%v", disabled, err)
	}
	if disabled.TimeoutSec != maxAITimeoutSec {
		t.Fatalf("超时应收敛到上限 %d: got %d", maxAITimeoutSec, disabled.TimeoutSec)
	}

	// 坏 JSON：明确报错，绝不删除或改写原文件
	broken := []byte("{ 这不是合法 json")
	if err := os.WriteFile(path, broken, 0o600); err != nil {
		t.Fatalf("写入坏配置失败: %v", err)
	}
	if _, err := LoadAIConfig(path); err == nil {
		t.Fatalf("坏 JSON 必须报错")
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != string(broken) {
		t.Fatalf("坏配置文件必须原样保留: got %q err=%v", raw, err)
	}

	if _, err := LoadAIConfig(""); err == nil {
		t.Fatalf("空路径应报错")
	}
}

// TestValidateAIBaseURL 覆盖本机 http、公网 https、内网与非法输入的边界。
func TestValidateAIBaseURL(t *testing.T) {
	allowed := map[string]string{
		"http://127.0.0.1:11434/v1":                   "http://127.0.0.1:11434/v1",
		"http://localhost:1234/v1/":                   "http://localhost:1234/v1",
		"http://[::1]:11434/v1":                       "http://[::1]:11434/v1",
		"https://127.0.0.1:8443/v1":                   "https://127.0.0.1:8443/v1",
		"https://[::1]/v1/":                           "https://[::1]/v1",
		"https://api.deepseek.com/v1/":                "https://api.deepseek.com/v1",
		"https://dashscope.aliyuncs.com/v1":           "https://dashscope.aliyuncs.com/v1",
		"  https://api.example.com/v1  ":              "https://api.example.com/v1",
		"https://api.example.com/v1/chat/completions": "https://api.example.com/v1/chat/completions",
	}
	for raw, want := range allowed {
		got, err := ValidateAIBaseURL(raw)
		if err != nil {
			t.Fatalf("ValidateAIBaseURL(%q) 应通过: %v", raw, err)
		}
		if got != want {
			t.Fatalf("ValidateAIBaseURL(%q) 规范化不符: got %q want %q", raw, got, want)
		}
	}

	rejected := []struct {
		raw      string
		contains string
	}{
		{"", "接口地址为空"},
		{"ftp://api.example.com/v1", "http://"},
		{"api.example.com/v1", "接口地址不合法"},
		{"http://api.example.com/v1", "只有本机地址可以用 http://"},
		{"http://192.168.1.9:11434/v1", "只有本机地址可以用 http://"},
		{"https://192.168.1.9/v1", "内网保留网段"},
		{"https://10.0.0.5/v1", "内网保留网段"},
		{"https://ollama.local/v1", "本机或局域网域名"},
		{"https://0x7f.1/v1", "非标准 IP"},
		{"https://user:hunter2@api.example.com/v1", "账号密码"},
		{"https://api.example.com/v1?token=1", "查询参数"},
		{"https://api.example.com/v1#frag", "查询参数"},
	}
	for _, tc := range rejected {
		_, err := ValidateAIBaseURL(tc.raw)
		if err == nil {
			t.Fatalf("ValidateAIBaseURL(%q) 应被拒绝", tc.raw)
		}
		if !strings.Contains(err.Error(), tc.contains) {
			t.Fatalf("ValidateAIBaseURL(%q) 报错文案不符: got %q want 含 %q", tc.raw, err.Error(), tc.contains)
		}
	}
}

// TestBuildChatCompletionsURL 覆盖 /chat/completions 的规范化拼接（不重复拼接）。
func TestBuildChatCompletionsURL(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:11434/v1":                    "http://127.0.0.1:11434/v1/chat/completions",
		"http://127.0.0.1:11434/v1/":                   "http://127.0.0.1:11434/v1/chat/completions",
		"http://localhost:1234":                        "http://localhost:1234/chat/completions",
		"https://api.deepseek.com/v1/chat/completions": "https://api.deepseek.com/v1/chat/completions",
	}
	for base, want := range cases {
		got, err := BuildChatCompletionsURL(base)
		if err != nil {
			t.Fatalf("BuildChatCompletionsURL(%q) 报错: %v", base, err)
		}
		if got != want {
			t.Fatalf("BuildChatCompletionsURL(%q) = %q, want %q", base, got, want)
		}
	}
	if _, err := BuildChatCompletionsURL("http://example.com/v1"); err == nil {
		t.Fatalf("非法地址应报错")
	}
}

// TestMaskAPIKey 覆盖密钥掩码：只露前 4 位，绝不回显其余部分。
func TestMaskAPIKey(t *testing.T) {
	if got := MaskAPIKey(""); got != "" {
		t.Fatalf("空密钥掩码应为空串: %q", got)
	}
	if got := MaskAPIKey("abc"); got != "***" {
		t.Fatalf("过短密钥应整体掩码: %q", got)
	}
	masked := MaskAPIKey(testAIAPIKey)
	if masked != "asse***" {
		t.Fatalf("掩码规则不符: %q", masked)
	}
	if strings.Contains(masked, "try-test-key-0000") {
		t.Fatalf("掩码不得回显密钥尾部: %q", masked)
	}
}
