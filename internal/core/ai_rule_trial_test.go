package core

import (
	"assetry/internal/core/ai"
	"assetry/internal/core/model"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

type recordingRuleChatClient struct {
	ai.AIClient
	system string
	user   string
	model  string
	output string
	calls  int
}

func (c *recordingRuleChatClient) CompleteChat(_ context.Context, cfg ai.AIConfig, system, user string, _ int) (string, error) {
	c.calls++
	c.system, c.user, c.model = system, user, cfg.Model
	return c.output, nil
}

type titleOnlyAIClient struct{}

func (titleOnlyAIClient) TestConnection(context.Context, ai.AIConfig) (string, error) { return "", nil }
func (titleOnlyAIClient) SummarizeTitle(context.Context, ai.AIConfig, ai.AISummaryInput) (string, error) {
	return "", nil
}

func prepareRuleTrialFixture(t *testing.T, target, output string) (*LibraryStore, model.AssetItem, *recordingRuleChatClient) {
	t.Helper()
	store := newTestLibraryStore(t)
	item := syncNoteTweetForTest(t, store, "3111", "用于规则试跑的本地检索正文")
	store.SetAIConfigPath(filepath.Join(t.TempDir(), "ai-config.json"))
	settings := ai.DefaultAISettings()
	settings.Providers = []ai.AIProvider{{ID: "p_rule", Name: "规则接口", BaseURL: "https://api.example.com/v1", TimeoutSec: 20}}
	if err := ai.SaveAISettings(store.aiConfigPath, settings); err != nil {
		t.Fatal(err)
	}
	client := &recordingRuleChatClient{output: output}
	store.SetAIClient(client)
	return store, item, client
}

func TestAIRuleTrialPrepareRunAndApplyMeta(t *testing.T) {
	store, item, client := prepareRuleTrialFixture(t, ai.AIRuleOutputTargetMeta, "  核心结论：先测后改。  ")
	job, err := store.PrepareAIRuleTrial(ai.AIRuleTrialInput{Rule: func() ai.AIFeatureRule {
		r := validTestRule()
		r.ProviderID = "p_rule"
		r.Model = "rule-model"
		return r
	}(), ItemID: item.ID})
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
	if entry["rule_name"] != job.Rule.Name || entry["format"] != ai.AIRuleOutputFormatPlain || entry["updated_at"] == "" {
		t.Fatalf("规则元信息字段不全: %+v", entry)
	}
}

func TestAIRuleTrialIncludesOCRText(t *testing.T) {
	store, item, client := prepareRuleTrialFixture(t, ai.AIRuleOutputTargetMeta, "识别到 OCR")
	s5ExecSQL(t, store, `INSERT INTO ocr_text(item_id, text) VALUES (?, ?)`, parseDBID(item.ID), "图片里的 OCR 关键事实")
	job, err := store.PrepareAIRuleTrial(ai.AIRuleTrialInput{Rule: func() ai.AIFeatureRule {
		r := validTestRule()
		r.ProviderID = "p_rule"
		r.Model = "rule-model"
		return r
	}(), ItemID: item.ID})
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
	store, item, _ := prepareRuleTrialFixture(t, ai.AIRuleOutputTargetNoteAppend, "追加后的 AI 要点")
	job, err := store.PrepareAIRuleTrial(ai.AIRuleTrialInput{Rule: func() ai.AIFeatureRule {
		r := validTestRule()
		r.ProviderID = "p_rule"
		r.Model = "rule-model"
		r.Output.Target = ai.AIRuleOutputTargetNoteAppend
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
	if hits := store.FilterItems(model.ItemQuery{Text: "追加后的"}); len(hits) != 1 {
		t.Fatalf("追加备注应同步 FTS: %v", idsOf(hits))
	}
}

func TestAIRuleTrialProtections(t *testing.T) {
	store, item, _ := prepareRuleTrialFixture(t, ai.AIRuleOutputTargetMeta, "不能覆盖新修改")
	job, _ := store.PrepareAIRuleTrial(ai.AIRuleTrialInput{Rule: func() ai.AIFeatureRule {
		r := validTestRule()
		r.ProviderID = "p_rule"
		r.Model = "rule-model"
		return r
	}(), ItemID: item.ID})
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
	store, item, client := prepareRuleTrialFixture(t, ai.AIRuleOutputTargetMeta, strings.Repeat("界", 100))
	job, _ := store.PrepareAIRuleTrial(ai.AIRuleTrialInput{Rule: func() ai.AIFeatureRule {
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
	huge := strings.Repeat("x", model.ExternalMetaMaxBytes)
	s5ExecSQL(t, store, `UPDATE items SET external_meta = ? WHERE id = ?`, fmt.Sprintf(`{"padding":%q}`, huge), parseDBID(item.ID))
	job.MetaRaw = []string{queryText(t, store, `SELECT external_meta FROM items WHERE id = ?`, parseDBID(item.ID))}
	result.MetaRaw = job.MetaRaw
	if err := store.ApplyAIRuleTrial(result); err == nil || !strings.Contains(err.Error(), "16KB") {
		t.Fatalf("超 16KB 应明确拒绝: %v", err)
	}
}

func TestAIRuleTrialMissingItemAndUnsupportedClient(t *testing.T) {
	store := newTestLibraryStore(t)
	if _, err := store.PrepareAIRuleTrial(ai.AIRuleTrialInput{Rule: validTestRule(), ItemID: "missing"}); err == nil || !strings.Contains(err.Error(), "找不到") {
		t.Fatalf("条目不存在应明确报错: %v", err)
	}
	store.SetAIConfigPath(filepath.Join(t.TempDir(), "ai-config.json"))
	settings := ai.DefaultAISettings()
	settings.Providers = []ai.AIProvider{{ID: "p", BaseURL: "https://api.example.com/v1"}}
	if err := ai.SaveAISettings(store.aiConfigPath, settings); err != nil {
		t.Fatal(err)
	}
	job := ai.AIRuleTrialJob{Rule: validTestRule(), ProviderID: "p", Model: "m"}
	store.SetAIClient(titleOnlyAIClient{})
	if _, err := store.RunAIRuleTrial(context.Background(), job); err == nil || !strings.Contains(err.Error(), "不支持") {
		t.Fatalf("无通用对话能力应明确报错: %v", err)
	}
}

// TestAIRuleTrialAppendNoteStructuredAndLegacyXPost 覆盖审查 B2：
//  1. 结构化多图 X 帖子追加备注时以 ExtractGroupUserNote 为基底（不含原帖脚手架），并同步写全组成员；
//  2. 旧库无 ExternalPostText 的 X 帖子追加备注前必须先把原帖正文保全到 external_meta.text，AI 块绝不污染原帖正文。
func TestAIRuleTrialAppendNoteStructuredAndLegacyXPost(t *testing.T) {
	store := newTestLibraryStore(t)
	store.SetAIConfigPath(filepath.Join(t.TempDir(), "ai-config.json"))
	settings := ai.DefaultAISettings()
	settings.Providers = []ai.AIProvider{{ID: "p_rule", Name: "规则接口", BaseURL: "https://api.example.com/v1", TimeoutSec: 10}}
	if err := ai.SaveAISettings(store.aiConfigPath, settings); err != nil {
		t.Fatal(err)
	}
	store.SetAIClient(&recordingRuleChatClient{output: "蒸馏要点 A 与要点 B"})

	// 用例 1：结构化多图 X 帖子（2 张图同组，note 为 formatTweetNote 脚手架）
	report, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{
			{
				ExternalID:   "8801#0",
				TweetID:      "8801",
				Kind:         "image",
				Name:         "X-multi-8801-0.png",
				Text:         "结构化原帖真实正文内容",
				Note:         "Author (@author)\n\n结构化原帖真实正文内容",
				URL:          "https://x.com/author/status/8801",
				AuthorName:   "Author",
				AuthorHandle: "author",
				MediaIndex:   intPtr(0),
				MediaTotal:   2,
				Image:        &model.ExternalImageInput{URL: "https://pbs.twimg.com/media/8801-0.png", FileName: "8801-0.png", Bytes: s4PNGBytes()},
			},
			{
				ExternalID:   "8801#1",
				TweetID:      "8801",
				Kind:         "image",
				Name:         "X-multi-8801-1.png",
				Text:         "结构化原帖真实正文内容",
				Note:         "Author (@author)\n\n结构化原帖真实正文内容",
				URL:          "https://x.com/author/status/8801",
				AuthorName:   "Author",
				AuthorHandle: "author",
				MediaIndex:   intPtr(1),
				MediaTotal:   2,
				Image:        &model.ExternalImageInput{URL: "https://pbs.twimg.com/media/8801-1.png", FileName: "8801-1.png", Bytes: s4PNGBytes()},
			},
		},
	})
	if err != nil || report.Inserted != 2 {
		t.Fatalf("同步多图 X 帖失败: report=%+v err=%v", report, err)
	}
	cover := findItemByExternalID(t, store, "8801#0")
	second := findItemByExternalID(t, store, "8801#1")

	rule := validTestRule()
	rule.ProviderID = "p_rule"
	rule.Model = "rule-model"
	rule.Output.Target = ai.AIRuleOutputTargetNoteAppend
	job, err := store.PrepareAIRuleTrial(ai.AIRuleTrialInput{Rule: rule, ItemID: cover.ID})
	if err != nil {
		t.Fatalf("结构化 X 帖准备试跑失败: %v", err)
	}
	res, err := store.RunAIRuleTrial(context.Background(), job)
	if err != nil {
		t.Fatalf("结构化 X 帖试跑失败: %v", err)
	}
	if err := store.ApplyAIRuleTrial(res); err != nil {
		t.Fatalf("结构化 X 帖写入备注失败: %v", err)
	}
	wantBlock := "--- AI · " + rule.Name + " ---\n蒸馏要点 A 与要点 B"
	grp, ok := store.GroupForItem(cover.ID)
	if !ok {
		t.Fatal("写入后应能查到结构化 X 帖组卡")
	}
	if got := model.ExtractGroupUserNote(grp); got != wantBlock {
		t.Fatalf("结构化 X 帖用户备注应只有 AI 块（不得拼入原帖脚手架）: got=%q want=%q", got, wantBlock)
	}
	if got := model.ParseGroupPost(grp).Text; got != "结构化原帖真实正文内容" {
		t.Fatalf("结构化 X 帖原帖正文必须保持不变: got=%q", got)
	}
	if got0, got1 := s4FindItem(t, store, cover.ID).Note, s4FindItem(t, store, second.ID).Note; got0 != wantBlock || got1 != wantBlock {
		t.Fatalf("多成员 X 帖组全部成员都应同步写入备注: m0=%q m1=%q", got0, got1)
	}

	// 用例 2：旧库 X 帖子（external_meta 无 text，原帖正文仅存在 note 脚手架里）
	legacyItem := syncNoteTweetForTest(t, store, "8802", "旧库原帖唯一正文")
	// 模拟旧库：抹掉数据库与内存中的 ExternalPostText / meta.text，只保留 note 里的 formatTweetNote 脚手架
	s5ExecSQL(t, store, `UPDATE items SET external_meta = ? WHERE id = ?`, `{"tweet_id":"8802"}`, parseDBID(legacyItem.ID))
	for i := range store.baseItems {
		if store.baseItems[i].ID == legacyItem.ID {
			store.baseItems[i].ExternalPostText = ""
			store.baseItems[i].ExternalAuthorName = ""
			store.baseItems[i].ExternalAuthorHandle = ""
		}
	}

	legacyJob, err := store.PrepareAIRuleTrial(ai.AIRuleTrialInput{Rule: rule, ItemID: legacyItem.ID})
	if err != nil {
		t.Fatalf("旧库 X 帖准备试跑失败: %v", err)
	}
	legacyRes, err := store.RunAIRuleTrial(context.Background(), legacyJob)
	if err != nil {
		t.Fatalf("旧库 X 帖试跑失败: %v", err)
	}
	if err := store.ApplyAIRuleTrial(legacyRes); err != nil {
		t.Fatalf("旧库 X 帖写入备注失败: %v", err)
	}
	legacyGrp, ok := store.GroupForItem(legacyItem.ID)
	if !ok {
		t.Fatal("写入后应能查到旧库 X 帖组卡")
	}
	if got := model.ExtractGroupUserNote(legacyGrp); got != wantBlock {
		t.Fatalf("旧库 X 帖用户备注应只有 AI 块: got=%q want=%q", got, wantBlock)
	}
	if got := model.ParseGroupPost(legacyGrp).Text; got != "旧库原帖唯一正文" {
		t.Fatalf("旧库 X 帖原帖正文绝不能被 AI 块污染或丢失: got=%q", got)
	}
	if metaText := readItemMetaMap(t, store, legacyItem.ID)["text"]; metaText != "旧库原帖唯一正文" {
		t.Fatalf("旧库 X 帖写入备注时应把原帖正文保全回 external_meta.text: got=%v", metaText)
	}
}

// TestAIRuleTrialAppendNoteRejectsTextlessXPostAndAppendsTwice 覆盖第 2 轮复审 R1：
//  1. 无配文纯图 X 帖（ExternalPostText 为空且 note 仅有作者行）执行 note_append 必须明确拒绝并引导改用写入元信息，绝不污染原帖正文；
//  2. 有正文 X 帖在已有用户备注基础上连续追加两次 note_append，均保留原用户备注与前一次 AI 块、绝不覆盖，且原帖正文保持不变。
func TestAIRuleTrialAppendNoteRejectsTextlessXPostAndAppendsTwice(t *testing.T) {
	store := newTestLibraryStore(t)
	store.SetAIConfigPath(filepath.Join(t.TempDir(), "ai-config.json"))
	settings := ai.DefaultAISettings()
	settings.Providers = []ai.AIProvider{{ID: "p_rule", Name: "规则接口", BaseURL: "https://api.example.com/v1", TimeoutSec: 10}}
	if err := ai.SaveAISettings(store.aiConfigPath, settings); err != nil {
		t.Fatal(err)
	}
	stub := &recordingRuleChatClient{output: "第一轮蒸馏结论"}
	store.SetAIClient(stub)

	// 1. 无配文纯图 X 帖：Text 为空、note 仅有 "PhotoOnly (@photoonly)"
	report, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{{
			ExternalID:   "8803#0",
			TweetID:      "8803",
			Kind:         "image",
			Name:         "X-photo-8803.png",
			Text:         "",
			Note:         "PhotoOnly (@photoonly)",
			URL:          "https://x.com/photoonly/status/8803",
			AuthorName:   "PhotoOnly",
			AuthorHandle: "photoonly",
			MediaIndex:   intPtr(0),
			MediaTotal:   1,
			Image:        &model.ExternalImageInput{URL: "https://pbs.twimg.com/media/8803.png", FileName: "8803.png", Bytes: s4PNGBytes()},
		}},
	})
	if err != nil || report.Inserted != 1 {
		t.Fatalf("同步无配文纯图 X 帖失败: report=%+v err=%v", report, err)
	}
	textless := findItemByExternalID(t, store, "8803#0")

	rule := validTestRule()
	rule.ProviderID = "p_rule"
	rule.Model = "rule-model"
	rule.Output.Target = ai.AIRuleOutputTargetNoteAppend

	job, err := store.PrepareAIRuleTrial(ai.AIRuleTrialInput{Rule: rule, ItemID: textless.ID})
	if err != nil {
		t.Fatalf("无配文纯图 X 帖准备试跑失败: %v", err)
	}
	res, err := store.RunAIRuleTrial(context.Background(), job)
	if err != nil {
		t.Fatalf("无配文纯图 X 帖试跑失败: %v", err)
	}
	if err := store.ApplyAIRuleTrial(res); err == nil || !strings.Contains(err.Error(), "写入条目元信息") {
		t.Fatalf("无配文纯图 X 帖追加备注必须明确拒绝并引导改用写入条目元信息: err=%v", err)
	}
	if got := s4FindItem(t, store, textless.ID); got.Note != "PhotoOnly (@photoonly)" || got.ExternalPostText != "" {
		t.Fatalf("被拒绝后无配文纯图 X 帖不得被写入任何 AI 内容: %+v", got)
	}

	// 2. 有正文 X 帖：先写一条用户手动备注，再连续两次 note_append，均必须追加不覆盖且不改原帖正文
	normal := syncNoteTweetForTest(t, store, "8804", "有正文的推文内容")
	store.UpdateGroupNote(normal.ID, "我自己的手工笔记")

	job1, err := store.PrepareAIRuleTrial(ai.AIRuleTrialInput{Rule: rule, ItemID: normal.ID})
	if err != nil {
		t.Fatalf("第一次准备试跑失败: %v", err)
	}
	res1, err := store.RunAIRuleTrial(context.Background(), job1)
	if err != nil {
		t.Fatalf("第一次试跑失败: %v", err)
	}
	if err := store.ApplyAIRuleTrial(res1); err != nil {
		t.Fatalf("第一次写入备注失败: %v", err)
	}

	stub.output = "第二轮补充结论"
	job2, err := store.PrepareAIRuleTrial(ai.AIRuleTrialInput{Rule: rule, ItemID: normal.ID})
	if err != nil {
		t.Fatalf("第二次准备试跑失败: %v", err)
	}
	res2, err := store.RunAIRuleTrial(context.Background(), job2)
	if err != nil {
		t.Fatalf("第二次试跑失败: %v", err)
	}
	if err := store.ApplyAIRuleTrial(res2); err != nil {
		t.Fatalf("第二次写入备注失败: %v", err)
	}

	grp, ok := store.GroupForItem(normal.ID)
	if !ok {
		t.Fatal("二次写入后应能定位组卡")
	}
	userNote := model.ExtractGroupUserNote(grp)
	wantNote := "我自己的手工笔记\n\n--- AI · " + rule.Name + " ---\n第一轮蒸馏结论\n\n--- AI · " + rule.Name + " ---\n第二轮补充结论"
	if userNote != wantNote {
		t.Fatalf("连续两次追加备注必须保留原手工备注与两段 AI 块:\ngot =%q\nwant=%q", userNote, wantNote)
	}
	if got := model.ParseGroupPost(grp).Text; got != "有正文的推文内容" {
		t.Fatalf("连续两次追加备注后原帖正文绝不能变化: got=%q", got)
	}
}
