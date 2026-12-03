package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/sqlite"
)

// PrepareAIRuleTrial 在主线程抓取完整只读快照，包括用于 CAS 的原串与当前代号。
func (s *LibraryStore) PrepareAIRuleTrial(in AIRuleTrialInput) (AIRuleTrialJob, error) {
	if s == nil || s.db == nil {
		return AIRuleTrialJob{}, fmt.Errorf("数据库连接未建立，无法准备规则试跑")
	}
	if s.IsLibraryDisconnected {
		return AIRuleTrialJob{}, fmt.Errorf("库路径已失联，无法准备规则试跑")
	}
	normalizeAIRule(&in.Rule)
	if err := ValidateAIRule(in.Rule); err != nil {
		return AIRuleTrialJob{}, err
	}
	group, ok := s.GroupForItem(strings.TrimSpace(in.ItemID))
	if !ok {
		return AIRuleTrialJob{}, fmt.Errorf("找不到条目 %s 所在的组卡，无法试跑", in.ItemID)
	}
	if strings.TrimSpace(s.aiConfigPath) == "" {
		return AIRuleTrialJob{}, errAIConfigPathUnset
	}
	settings, err := LoadAISettings(s.aiConfigPath)
	if err != nil {
		return AIRuleTrialJob{}, err
	}
	cfg, providerID, err := settings.ResolveRuleConfig(in.Rule)
	if err != nil {
		return AIRuleTrialJob{}, err
	}
	if _, err := BuildChatCompletionsURL(cfg.BaseURL); err != nil {
		return AIRuleTrialJob{}, err
	}
	summary := buildAISummaryJob(group, cfg)
	ids := make([]int64, 0, len(group.Members))
	for _, member := range group.Members {
		if id := itemDBID(member); id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return AIRuleTrialJob{}, fmt.Errorf("组卡缺少已落库成员，无法试跑")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, rawByID, err := s.readAIGroupMetas(ctx, ids)
	if err != nil {
		return AIRuleTrialJob{}, err
	}
	raws := make([]string, len(summary.MemberIDs))
	for i, id := range summary.MemberIDs {
		raws[i] = rawByID[parseDBID(id)]
	}
	ocrText, err := s.readAIRuleOCRText(ctx, ids)
	if err != nil {
		return AIRuleTrialJob{}, err
	}
	root := ""
	if s.CurrentLocation != nil {
		root = s.CurrentLocation.RootPath
	}
	return AIRuleTrialJob{
		Rule: in.Rule, ItemID: summary.ItemID, GroupKey: group.Key, MemberIDs: summary.MemberIDs, MetaRaw: raws,
		ProviderID: providerID, Model: cfg.Model, InScope: MatchAIRule(in.Rule, group, root), Generation: s.aiSummaryGeneration(),
		Input: summary.Input, OCRText: ocrText, NoteRaw: group.Cover.Note,
	}, nil
}

func (s *LibraryStore) readAIRuleOCRText(ctx context.Context, ids []int64) (string, error) {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.Query(ctx, `SELECT text FROM ocr_text WHERE item_id IN (`+placeholders+`) ORDER BY item_id`, args...)
	if err != nil {
		return "", fmt.Errorf("读取条目 OCR 正文失败: %w", err)
	}
	parts := make([]string, 0, len(rows.Values))
	for _, row := range rows.Values {
		if len(row) > 0 {
			if text, ok := row[0].(string); ok && strings.TrimSpace(text) != "" {
				parts = append(parts, strings.TrimSpace(text))
			}
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

// RunAIRuleTrial 只构造提示词并调用模型，不读写数据库。
func (s *LibraryStore) RunAIRuleTrial(ctx context.Context, job AIRuleTrialJob) (AIRuleTrialResult, error) {
	result := AIRuleTrialResult{
		RuleID: job.Rule.ID, RuleName: job.Rule.Name, ItemID: job.ItemID, GroupKey: job.GroupKey, Model: job.Model,
		Target: job.Rule.Output.Target, Format: job.Rule.Output.Format, InScope: job.InScope,
		MemberIDs: append([]string(nil), job.MemberIDs...), MetaRaw: append([]string(nil), job.MetaRaw...), Generation: job.Generation, NoteRaw: job.NoteRaw,
	}
	if err := ValidateAIRule(job.Rule); err != nil {
		return result, err
	}
	if strings.TrimSpace(job.ProviderID) == "" {
		return result, fmt.Errorf("规则试跑缺少模型提供方")
	}
	settings, err := LoadAISettings(s.aiConfigPath)
	if err != nil {
		return result, err
	}
	provider, ok := settings.ResolveProvider(job.ProviderID)
	if !ok {
		return result, fmt.Errorf("规则试跑绑定的模型提供方不存在，请重新选择")
	}
	cfg := normalizeAIConfig(AIConfig{Enabled: true, BaseURL: provider.BaseURL, Model: job.Model, APIKey: provider.APIKey, TimeoutSec: provider.TimeoutSec})
	completer, ok := s.aiClientOrDefault().(AIChatCompleter)
	if !ok {
		return result, fmt.Errorf("当前 AI 客户端不支持规则试跑，请使用支持通用对话的客户端")
	}
	systemPrompt := job.Rule.Prompt + "\n\n" + aiRuleFormatInstruction(job.Rule.Output.Format) + fmt.Sprintf("\n输出最多 %d 个字符，不要输出规则之外的解释。", job.Rule.Output.MaxChars)
	userPrompt := buildAITitleUserPrompt(job.Input)
	if text := limitAIPromptText(job.OCRText); text != "" {
		userPrompt += "\n素材 OCR 识别文本：\n" + text
	}
	output, err := completer.CompleteChat(ctx, cfg, systemPrompt, userPrompt, job.Rule.Output.MaxChars*2)
	if err != nil {
		return result, err
	}
	output = strings.TrimSpace(output)
	if utf8.RuneCountInString(output) > job.Rule.Output.MaxChars {
		output = string([]rune(output)[:job.Rule.Output.MaxChars])
	}
	if output == "" {
		return result, fmt.Errorf("AI 返回了空内容，未生成可写入的试跑结果")
	}
	result.Output = output
	return result, nil
}

func aiRuleFormatInstruction(format string) string {
	switch format {
	case AIRuleOutputFormatBullets:
		return "请用要点列表输出，每行一个要点。"
	case AIRuleOutputFormatMarkdown:
		return "请使用简洁 Markdown 输出。"
	default:
		return "请使用纯文本输出，不要添加 Markdown 标记。"
	}
}

// ApplyAIRuleTrial 在用户确认后落库；任一 CAS 条件不满足即整笔回滚。
func (s *LibraryStore) ApplyAIRuleTrial(result AIRuleTrialResult) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("数据库连接未建立，规则试跑结果未写入")
	}
	if s.IsLibraryDisconnected {
		return fmt.Errorf("库路径已失联，规则试跑结果未写入")
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前库处于只读保护模式，规则试跑结果未写入")
	}
	if result.Generation == 0 || result.Generation != s.aiSummaryGeneration() {
		return fmt.Errorf("配置或资产库已变化，本次试跑结果已过期，请重新试跑")
	}
	if strings.TrimSpace(result.Output) == "" || strings.TrimSpace(result.RuleID) == "" {
		return fmt.Errorf("试跑结果为空或缺少规则 ID，未写入")
	}
	group, ok := s.GroupForItem(result.ItemID)
	if !ok || group.Key != result.GroupKey {
		return fmt.Errorf("条目所在组卡已不存在或发生变化，请重新试跑")
	}
	switch result.Target {
	case AIRuleOutputTargetMeta:
		return s.applyAIRuleMeta(group, result)
	case AIRuleOutputTargetNoteAppend:
		return s.applyAIRuleNote(group, result)
	default:
		return fmt.Errorf("产出位置不合法，规则试跑结果未写入")
	}
}

func (s *LibraryStore) applyAIRuleMeta(group ItemGroup, result AIRuleTrialResult) error {
	if len(result.MemberIDs) != len(result.MetaRaw) || len(result.MemberIDs) != len(group.Members) {
		return fmt.Errorf("试跑快照与当前组卡成员不一致，请重新试跑")
	}
	ids := make([]int64, 0, len(group.Members))
	currentIDs := make(map[string]bool, len(group.Members))
	for _, member := range group.Members {
		currentIDs[member.ID] = true
	}
	for _, itemID := range result.MemberIDs {
		if !currentIDs[itemID] {
			return fmt.Errorf("试跑快照与当前组卡成员不一致，请重新试跑")
		}
		ids = append(ids, parseDBID(itemID))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	metas, raws, err := s.readAIGroupMetas(ctx, ids)
	if err != nil {
		return err
	}
	now := s.nowFn().Format(time.RFC3339)
	stmts := make([]sqlite.Statement, 0, len(ids)*2)
	guardIndexes := make(map[int]int64, len(ids))
	for i, id := range ids {
		if raws[id] != result.MetaRaw[i] {
			return fmt.Errorf("条目 %s 的外部元信息已变化，请重新试跑", result.MemberIDs[i])
		}
		meta := metas[id]
		if meta == nil {
			meta = map[string]any{}
		}
		outputs, _ := meta["ai_outputs"].(map[string]any)
		if outputs == nil {
			outputs = map[string]any{}
		}
		outputs[result.RuleID] = map[string]any{"rule_name": result.RuleName, "text": result.Output, "model": result.Model, "format": result.Format, "updated_at": now}
		meta["ai_outputs"] = outputs
		data, encodeErr := json.Marshal(meta)
		if encodeErr != nil {
			return fmt.Errorf("生成 AI 规则元信息失败: %w", encodeErr)
		}
		if len(data) > ExternalMetaMaxBytes {
			return fmt.Errorf("%w：条目 %s", errAIRuleOutputTooLarge, result.MemberIDs[i])
		}
		encoded := string(data)
		stmts = appendMetaCAS(stmts, guardIndexes, id, casMetaStatement(id, encoded, raws[id]), raws[id])
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		if casErr, ok := translateMetaCASError(err, guardIndexes); ok {
			return casErr
		}
		return fmt.Errorf("写入 AI 规则产出失败: %w", err)
	}
	return nil
}

func (s *LibraryStore) applyAIRuleNote(group ItemGroup, result AIRuleTrialResult) error {
	id := itemDBID(group.Cover)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT COALESCE(note, ''), COALESCE(body, ''), COALESCE(external_meta, '') FROM items WHERE id = ?`, id)
	if err != nil || len(rows.Values) == 0 {
		return fmt.Errorf("读取组卡备注失败，规则试跑结果未写入")
	}
	row := rows.Values[0]
	rawNote, _ := row[0].(string)
	body, _ := row[1].(string)
	rawMeta, _ := row[2].(string)
	if rawNote != result.NoteRaw {
		return fmt.Errorf("备注在试跑期间已修改，请重新试跑后再写入")
	}
	block := "--- AI · " + strings.TrimSpace(result.RuleName) + " ---\n" + strings.TrimSpace(result.Output)
	newNote := block
	if strings.TrimSpace(rawNote) != "" {
		newNote = strings.TrimRight(rawNote, " \t\r\n") + "\n\n" + block
	}
	updated := group.Cover
	updated.Note = newNote
	if updated.Kind == AssetKindNote && !IsXPostItem(updated) {
		updated.BodyRuneCount = utf8.RuneCountInString(newNote)
		updated.BodyBytes = len(newNote)
	}
	nowMs := s.nowFn().UnixMilli()
	stmts := []sqlite.Statement{aiMetaCASGuardStatement(id, rawMeta), {SQL: `INSERT INTO meta(key, value) SELECT ?, NULL WHERE NOT EXISTS (SELECT 1 FROM items WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?)`, Args: []any{"assetry-ai-note-cas-guard", id, rawNote, rawMeta}}, {
		SQL:  `UPDATE items SET note = ?, updated_at = ? WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?`,
		Args: []any{newNote, nowMs, id, rawNote, rawMeta},
	}}
	if updated.Kind == AssetKindNote && !IsXPostItem(updated) {
		stmts[2] = sqlite.Statement{SQL: `UPDATE items SET note = ?, body = ?, updated_at = ? WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?`, Args: []any{newNote, newNote, nowMs, id, rawNote, rawMeta}}
	}
	stmts = append(stmts,
		sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}},
		sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{id, buildItemFTSBody(updated, body)}},
	)
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("备注已变化或数据库写入失败，规则试跑结果未写入: %w", err)
	}
	for i := range s.baseItems {
		if s.baseItems[i].ID == updated.ID {
			s.baseItems[i].Note = newNote
			s.baseItems[i].BodyRuneCount = updated.BodyRuneCount
			s.baseItems[i].BodyBytes = updated.BodyBytes
			s.baseItems[i].UpdatedAt = time.UnixMilli(nowMs)
			break
		}
	}
	s.invalidateSearchCache()
	return nil
}

// RuleOutputForItem 从数据库读取已确认写入的规则产出，内存草稿不会冒充落库结果。
func (s *LibraryStore) RuleOutputForItem(itemID, ruleID string) (text, model string, ok bool) {
	if s == nil || s.db == nil || strings.TrimSpace(itemID) == "" || strings.TrimSpace(ruleID) == "" {
		return "", "", false
	}
	group, found := s.GroupForItem(itemID)
	if !found {
		return "", "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT COALESCE(external_meta, '') FROM items WHERE id = ?`, itemDBID(group.Cover))
	if err != nil || len(rows.Values) == 0 {
		return "", "", false
	}
	raw, _ := rows.Values[0][0].(string)
	meta, err := decodeExistingExternalMeta(raw)
	if err != nil {
		return "", "", false
	}
	outputs, _ := meta["ai_outputs"].(map[string]any)
	entry, _ := outputs[ruleID].(map[string]any)
	text, _ = entry["text"].(string)
	model, _ = entry["model"].(string)
	return text, model, text != ""
}
