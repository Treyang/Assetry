package core

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

type recordingRuleChatClient struct {
	AIClient
	system string
	user   string
	model  string
	output string
	calls  int
}

func (c *recordingRuleChatClient) CompleteChat(_ context.Context, cfg AIConfig, system, user string, _ int) (string, error) {
	c.calls++
	c.system, c.user, c.model = system, user, cfg.Model
	return c.output, nil
}

type titleOnlyAIClient struct{}

func (titleOnlyAIClient) TestConnection(context.Context, AIConfig) (string, error) { return "", nil }
func (titleOnlyAIClient) SummarizeTitle(context.Context, AIConfig, AISummaryInput) (string, error) {
	return "", nil
}

func prepareRuleTrialFixture(t *testing.T, target, output string) (*LibraryStore, AssetItem, *recordingRuleChatClient) {
	t.Helper()
	store := newTestLibraryStore(t)
	item := syncNoteTweetForTest(t, store, "3111", "用于规则试跑的本地检索正文")
	store.SetAIConfigPath(filepath.Join(t.TempDir(), "ai-config.json"))
	settings := DefaultAISettings()
	settings.Providers = []AIProvider{{ID: "p_rule", Name: "规则接口", BaseURL: "https://api.example.com/v1", TimeoutSec: 20}}
	if err := SaveAISettings(store.aiConfigPath, settings); err != nil {
		t.Fatal(err)
	}
	client := &recordingRuleChatClient{output: output}
	store.SetAIClient(client)
	return store, item, client
}

func TestAIRuleTrialPrepareRunAndApplyMeta(t *testing.T) {
	store, item, client := prepareRuleTrialFixture(t, AIRuleOutputTargetMeta, "  核心结论：先测后改。  ")
	job, err := store.PrepareAIRuleTrial(AIRuleTrialInput{Rule: func() AIFeatureRule { r := validTestRule(); r.ProviderID = "p_rule"; r.Model = "rule-model"; return r }(), ItemID: item.ID})
	if err != nil {
		t.Fatal(err)
	}
	if job.ProviderID != "p_rule" || job.Model != "rule-model" || !job.InScope || len(job.MetaRaw) != 1 || !strings.Contains(job.Input.Text, "本地检索") {
		t.Fatalf("试跑快照不符: %+v", job)
	}
	result, err := store.RunAIRuleTrial(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	if result.Output != "核心结论：先测后改。" || client.calls != 1 || client.model != "rule-model" || !strings.Contains(client.system, "600") || !strings.Contains(client.user, "本地检索") {
		t.Fatalf("联网试跑不符: result=%+v client=%+v", result, client)
	}
	if text, _, ok := store.RuleOutputForItem(item.ID, job.Rule.ID); ok || text != "" {
		t.Fatal("Run 阶段不得写库")
	}
	if err := store.ApplyAIRuleTrial(result); err != nil {
		t.Fatal(err)
	}
	text, model, ok := store.RuleOutputForItem(item.ID, job.Rule.ID)
	if !ok || text != result.Output || model != "rule-model" {
		t.Fatalf("规则产出读取失败: %q %q %v", text, model, ok)
	}
	meta := readItemMetaMap(t, store, item.ID)
	outputs := meta["ai_outputs"].(map[string]any)
	entry := outputs[job.Rule.ID].(map[string]any)
	if entry["rule_name"] != job.Rule.Name || entry["format"] != AIRuleOutputFormatPlain || entry["updated_at"] == "" {
		t.Fatalf("规则元信息字段不全: %+v", entry)
	}
}

func TestAIRuleTrialIncludesOCRText(t *testing.T) {
	store, item, client := prepareRuleTrialFixture(t, AIRuleOutputTargetMeta, "识别到 OCR")
	s5ExecSQL(t, store, `INSERT INTO ocr_text(item_id, text) VALUES (?, ?)`, parseDBID(item.ID), "图片里的 OCR 关键事实")
	job, err := store.PrepareAIRuleTrial(AIRuleTrialInput{Rule: func() AIFeatureRule { r := validTestRule(); r.ProviderID = "p_rule"; r.Model = "rule-model"; return r }(), ItemID: item.ID})
	if err != nil || job.OCRText != "图片里的 OCR 关键事实" {
		t.Fatalf("OCR 快照不符: %q err=%v", job.OCRText, err)
	}
	if _, err := store.RunAIRuleTrial(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(client.user, "图片里的 OCR 关键事实") {
		t.Fatalf("用户提示词缺少 OCR: %q", client.user)
	}
}

func TestAIRuleTrialAppendNoteAndFTS(t *testing.T) {
	store, item, _ := prepareRuleTrialFixture(t, AIRuleOutputTargetNoteAppend, "追加后的 AI 要点")
	job, err := store.PrepareAIRuleTrial(AIRuleTrialInput{Rule: func() AIFeatureRule {
		r := validTestRule()
		r.ProviderID = "p_rule"
		r.Model = "rule-model"
		r.Output.Target = AIRuleOutputTargetNoteAppend
		return r
	}(), ItemID: item.ID})
	if err != nil {
		t.Fatal(err)
	}
	result, err := store.RunAIRuleTrial(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	before := s4FindItem(t, store, item.ID)
	if err := store.ApplyAIRuleTrial(result); err != nil {
		t.Fatal(err)
	}
	after := s4FindItem(t, store, item.ID)
	if !strings.Contains(after.Note, "--- AI · 测试规则 ---\n追加后的 AI 要点") || after.Title != before.Title || after.TitleLocked != before.TitleLocked {
		t.Fatalf("备注追加不得触碰标题: before=%+v after=%+v", before, after)
	}
	if hits := store.FilterItems(ItemQuery{Text: "追加后的"}); len(hits) != 1 {
		t.Fatalf("追加备注应同步 FTS: %v", idsOf(hits))
	}
}

func TestAIRuleTrialProtections(t *testing.T) {
	store, item, _ := prepareRuleTrialFixture(t, AIRuleOutputTargetMeta, "不能覆盖新修改")
	job, _ := store.PrepareAIRuleTrial(AIRuleTrialInput{Rule: func() AIFeatureRule { r := validTestRule(); r.ProviderID = "p_rule"; r.Model = "rule-model"; return r }(), ItemID: item.ID})
	result, err := store.RunAIRuleTrial(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	originalMeta := queryText(t, store, `SELECT external_meta FROM items WHERE id = ?`, parseDBID(item.ID))
	s5ExecSQL(t, store, `UPDATE items SET external_meta = ? WHERE id = ?`, `{"title_locked":true}`, parseDBID(item.ID))
	if err := store.ApplyAIRuleTrial(result); err == nil {
		t.Fatal("CAS 原串变化应拒绝写入")
	}
	if got := queryText(t, store, `SELECT external_meta FROM items WHERE id = ?`, parseDBID(item.ID)); got == originalMeta || !strings.Contains(got, "title_locked") {
		t.Fatalf("CAS 失败不得覆盖新元信息: %q", got)
	}
	result.Generation = s_aiGenerationForTest(store)
	job.MetaRaw = []string{`{"title_locked":true}`}
	result.MetaRaw = job.MetaRaw
	store.IsLibraryReadOnly = true
	if err := store.ApplyAIRuleTrial(result); err == nil || !strings.Contains(err.Error(), "只读") {
		t.Fatalf("只读保护应拒绝: %v", err)
	}
	store.IsLibraryReadOnly = false
	store.IsLibraryDisconnected = true
	if err := store.ApplyAIRuleTrial(result); err == nil || !strings.Contains(err.Error(), "失联") {
		t.Fatalf("失联保护应拒绝: %v", err)
	}
	store.IsLibraryDisconnected = false
	result.Generation = 0
	if err := store.ApplyAIRuleTrial(result); err == nil || !strings.Contains(err.Error(), "过期") {
		t.Fatalf("过期代号应拒绝: %v", err)
	}
}

func s_aiGenerationForTest(store *LibraryStore) int64 { return store.aiSummaryGeneration() }

func TestAIRuleTrialSizeLimitAndTruncation(t *testing.T) {
	store, item, client := prepareRuleTrialFixture(t, AIRuleOutputTargetMeta, strings.Repeat("界", 100))
	job, _ := store.PrepareAIRuleTrial(AIRuleTrialInput{Rule: func() AIFeatureRule {
		r := validTestRule()
		r.ProviderID = "p_rule"
		r.Model = "rule-model"
		r.Output.MaxChars = 80
		return r
	}(), ItemID: item.ID})
	result, err := store.RunAIRuleTrial(context.Background(), job)
	if err != nil || utf8.RuneCountInString(result.Output) != 80 || client.calls != 1 {
		t.Fatalf("输出应按 rune 截断: %d err=%v", utf8.RuneCountInString(result.Output), err)
	}
	huge := strings.Repeat("x", ExternalMetaMaxBytes)
	s5ExecSQL(t, store, `UPDATE items SET external_meta = ? WHERE id = ?`, fmt.Sprintf(`{"padding":%q}`, huge), parseDBID(item.ID))
	job.MetaRaw = []string{queryText(t, store, `SELECT external_meta FROM items WHERE id = ?`, parseDBID(item.ID))}
	result.MetaRaw = job.MetaRaw
	if err := store.ApplyAIRuleTrial(result); err == nil || !strings.Contains(err.Error(), "16KB") {
		t.Fatalf("超 16KB 应明确拒绝: %v", err)
	}
}

func TestAIRuleTrialMissingItemAndUnsupportedClient(t *testing.T) {
	store := newTestLibraryStore(t)
	if _, err := store.PrepareAIRuleTrial(AIRuleTrialInput{Rule: validTestRule(), ItemID: "missing"}); err == nil || !strings.Contains(err.Error(), "找不到") {
		t.Fatalf("条目不存在应明确报错: %v", err)
	}
	store.SetAIConfigPath(filepath.Join(t.TempDir(), "ai-config.json"))
	settings := DefaultAISettings()
	settings.Providers = []AIProvider{{ID: "p", BaseURL: "https://api.example.com/v1"}}
	if err := SaveAISettings(store.aiConfigPath, settings); err != nil {
		t.Fatal(err)
	}
	job := AIRuleTrialJob{Rule: validTestRule(), ProviderID: "p", Model: "m"}
	store.SetAIClient(titleOnlyAIClient{})
	if _, err := store.RunAIRuleTrial(context.Background(), job); err == nil || !strings.Contains(err.Error(), "不支持") {
		t.Fatalf("无通用对话能力应明确报错: %v", err)
	}
}
