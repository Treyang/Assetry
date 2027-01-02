package ai

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAISettingsV1MigrationBackupAndCompatibility(t *testing.T) {
	path := filepath.Join(t.TempDir(), "assetry", "ai-config.json")
	v1 := []byte(`{"enabled":true,"base_url":"https://api.example.com/v1/","model":"old-model","api_key":"test-v1-key","timeout_sec":9}`)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, v1, 0o600); err != nil {
		t.Fatal(err)
	}
	settings, err := LoadAISettings(path)
	if err != nil || len(settings.Providers) != 1 {
		t.Fatalf("v1 内存迁移失败: %+v err=%v", settings, err)
	}
	if settings.Providers[0].Name != "默认接口" || settings.Providers[0].DefaultModel != "old-model" || settings.Features[AIFeatureTitleSummary].Model != "old-model" || settings.Providers[0].TimeoutSec != 9 {
		t.Fatalf("v1 字段迁移不符: %+v", settings)
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != string(v1) {
		t.Fatal("读取 v1 不应改写磁盘")
	}
	settings.Providers = append(settings.Providers, AIProvider{ID: "p_other", Name: "其他", BaseURL: "https://other.example.com/v1", TimeoutSec: 20})
	if err := SaveAISettings(path, settings); err != nil {
		t.Fatalf("保存 v2 失败: %v", err)
	}
	backup := filepath.Join(filepath.Dir(path), "ai-config.v1.bak.json")
	backupRaw, err := os.ReadFile(backup)
	if err != nil || string(backupRaw) != string(v1) {
		t.Fatalf("v1 备份内容不符: %q err=%v", backupRaw, err)
	}
	if info, _ := os.Stat(backup); info.Mode().Perm() != 0o600 {
		t.Fatalf("备份权限应为 0600: %04o", info.Mode().Perm())
	}
	legacy, err := LoadAIConfig(path)
	if err != nil || legacy.BaseURL != "https://api.example.com/v1" || legacy.Model != "old-model" || !legacy.Enabled {
		t.Fatalf("v2 兼容读取失败: %+v err=%v", legacy, err)
	}
	legacy.Model = "new-model"
	if err := SaveAIConfig(path, legacy); err != nil {
		t.Fatalf("旧接口保存 v2 失败: %v", err)
	}
	after, err := LoadAISettings(path)
	if err != nil || len(after.Providers) != 2 || after.Features[AIFeatureTitleSummary].Model != "new-model" {
		t.Fatalf("旧接口保存不得丢失其他配置: %+v err=%v", after, err)
	}
}

func TestAISettingsCorruptAndFutureProtection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ai-config.json")
	corrupt := []byte("{broken")
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAISettings(path); err == nil {
		t.Fatal("损坏配置应报错")
	}
	if err := SaveAISettings(path, DefaultAISettings()); err != nil {
		t.Fatalf("备份后应允许重存损坏配置: %v", err)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "ai-config.corrupt-*.json"))
	if len(matches) != 1 {
		t.Fatalf("应生成一个损坏备份: %v", matches)
	}
	if raw, _ := os.ReadFile(matches[0]); string(raw) != string(corrupt) {
		t.Fatal("损坏备份必须保留原始字节")
	}
	if info, _ := os.Stat(matches[0]); info.Mode().Perm() != 0o600 {
		t.Fatalf("损坏备份权限应为 0600: %04o", info.Mode().Perm())
	}
	future := []byte(`{"version":99,"providers":[{"id":"future"}]}`)
	if err := os.WriteFile(path, future, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveAISettings(path, DefaultAISettings()); err == nil || !strings.Contains(err.Error(), "更新版本") {
		t.Fatalf("高版本必须拒写: %v", err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != string(future) {
		t.Fatal("高版本文件不得被覆盖")
	}
}

func TestAISettingsNormalizationAndDuplicateIDs(t *testing.T) {
	settings := DefaultAISettings()
	delete(settings.Features, AIFeatureTitleSummary)
	settings.Providers = []AIProvider{{ID: "p_one", BaseURL: "https://api.example.com/v1/", TimeoutSec: 999}}
	settings.Providers[0].Kind = ""
	normalized, err := normalizeAISettings(settings)
	if err != nil {
		t.Fatal(err)
	}
	if normalized.Providers[0].TimeoutSec != 120 || normalized.Providers[0].Kind != AIProviderKindOpenAICompat {
		t.Fatalf("规范化失败: %+v", normalized)
	}
	if _, ok := normalized.Features[AIFeatureTitleSummary]; !ok {
		t.Fatal("缺少标题总结默认绑定")
	}
	settings.Providers = append(settings.Providers, settings.Providers[0])
	if _, err := normalizeAISettings(settings); err == nil || !strings.Contains(err.Error(), "ID 重复") {
		t.Fatalf("重复提供方 ID 应报错: %v", err)
	}
}

func TestAISettingsSavedAsV2(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ai-config.json")
	if err := SaveAIConfig(path, AIConfig{BaseURL: "https://api.example.com/v1", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &raw); err != nil || raw["version"] != float64(2) {
		t.Fatalf("新保存配置应为 v2: %s err=%v", data, err)
	}
}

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

func TestAIProviderPresets(t *testing.T) {
	presets := AIProviderPresets()
	if len(presets) != 3 {
		t.Fatalf("应有 3 套预设, got %d", len(presets))
	}
	byID := map[string]AIProviderPreset{}
	for _, p := range presets {
		byID[p.ID] = p
		if p.BaseURL != "" {
			if _, err := ValidateAIBaseURL(p.BaseURL); err != nil {
				t.Fatalf("预设 %s 的地址应通过安全校验: %v", p.ID, err)
			}
		}
	}
	if byID["ollama"].BaseURL != "http://127.0.0.1:11434/v1" || byID["ollama"].RequiresAPIKey {
		t.Fatalf("ollama 预设不符: %+v", byID["ollama"])
	}
	if byID["lm_studio"].BaseURL != "http://127.0.0.1:1234/v1" || byID["lm_studio"].RequiresAPIKey {
		t.Fatalf("lm_studio 预设不符: %+v", byID["lm_studio"])
	}
	if _, ok := byID["openai_compat"]; !ok {
		t.Fatalf("缺自定义 OpenAI 兼容预设: %+v", presets)
	}
	if !IsLoopbackBaseURL("http://127.0.0.1:11434/v1") || !IsLoopbackBaseURL("http://localhost:1234/v1") {
		t.Fatal("环回地址应判定为本机")
	}
	if IsLoopbackBaseURL("https://api.openai.com/v1") || IsLoopbackBaseURL("::bad") {
		t.Fatal("公网/非法地址不应判定为本机环回")
	}
}

func TestStripThinkTags(t *testing.T) {
	cases := []struct{ in, want string }{
		{"<think>想一想</think>最终答案", "最终答案"},
		{"<THINK>推理</THINK>正文", "正文"},
		{"前言<think>推理</think>后文", "前言后文"},
		{"<think>第一段</think>中间<think>第二段</think>尾巴", "中间尾巴"},
		{"<think>没写完的思考\n全部丢弃", ""},
		{"</think>截断开头的残余", "截断开头的残余"},
		{"没有思考标签的普通正文", "没有思考标签的普通正文"},
		{"  <think>\n多行\n推理\n</think>\n\n真正正文  ", "真正正文"},
		{"正文<think>未闭合", "正文"},
	}
	for _, tc := range cases {
		if got := StripThinkTags(tc.in); got != tc.want {
			t.Fatalf("StripThinkTags(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResolveDefaultChatConfigAndLegacyV2Compat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ai-config.json")
	legacyV2 := `{"version":2,"providers":[{"id":"p1","name":"旧接口","base_url":"https://api.example.com/v1","api_key":"` + testAIAPIKey + `","timeout_sec":25,"enabled_models":[{"id":"deepseek-chat"}]}],"features":{"title_summary":{"enabled":true,"provider_id":"p1","model":"deepseek-chat"},"summarize":{"enabled":true,"provider_id":"p1","model":"old-sum"}},"rules":[{"id":"r_legacy","name":"旧规则","kind":"custom","prompt":"旧提示"}]}`
	if err := os.WriteFile(path, []byte(legacyV2), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadAISettings(path)
	if err != nil {
		t.Fatalf("含历史 rules/summarize 的 v2 配置必须兼容读取: %v", err)
	}
	if len(loaded.Providers) != 1 || loaded.Providers[0].APIKey != testAIAPIKey || loaded.Providers[0].DefaultModel != "deepseek-chat" {
		t.Fatalf("兼容读取不得丢失密钥与默认模型: %+v", loaded.Providers)
	}
	cfg, err := loaded.ResolveDefaultChatConfig()
	if err != nil || cfg.Model != "deepseek-chat" || cfg.APIKey != testAIAPIKey || !cfg.Enabled {
		t.Fatalf("ResolveDefaultChatConfig 不符: cfg=%+v err=%v", cfg, err)
	}
	loaded.Features = map[string]AIFeatureBinding{}
	cfg, err = loaded.ResolveDefaultChatConfig()
	if err != nil || cfg.Model != "deepseek-chat" {
		t.Fatalf("无 title_summary 绑定时应回落 DefaultModel: cfg=%+v err=%v", cfg, err)
	}
	if _, err := (AISettings{}).ResolveDefaultChatConfig(); err == nil {
		t.Fatal("完全未配置时应明确报错")
	}
}

func TestValidateDeterministicGuards(t *testing.T) {
	forbidden := []string{"ai_summary", "ai_title_status", "ocr_status", "blurhash", "dominant_colors", "embedding", "caption", "transcript", "items.ai_summary", "AI_SUMMARY"}
	for _, f := range forbidden {
		if !IsDeterministicFieldForbidden(f) {
			t.Fatalf("%s 应被判定为禁止字段", f)
		}
		if err := ValidateDeterministicFields([]string{f}); err == nil {
			t.Fatalf("%s 应被拒绝", f)
		}
	}
	for _, ok := range []string{"title", "tag", "kind", "created_at", "ai", "color"} {
		if IsDeterministicFieldForbidden(ok) {
			t.Fatalf("%s 不应被误伤", ok)
		}
	}
	if err := ValidateDeterministicFilter("标题包含周报 且 blurhash 为空"); err == nil {
		t.Fatal("表达式内引用 blurhash 应拒绝")
	}
	if err := ValidateDeterministicFilter("sql like '%ai_summary%'"); err == nil {
		t.Fatal("表达式内引用 ai_summary 应拒绝")
	}
	if err := ValidateDeterministicFilter("周报 标题 标签"); err != nil {
		t.Fatalf("普通关键词不应误伤: %v", err)
	}
}
