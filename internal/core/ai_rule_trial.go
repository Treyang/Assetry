package core

import (
	"assetry/internal/core/ai"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/egoist/mygo/plugins/sqlite"
	"strings"
	"time"
	"unicode/utf8"
)

func (s *LibraryStore) PrepareAIRuleTrial(in ai.AIRuleTrialInput) (ai.AIRuleTrialJob, error) {
	if err := s.requireDBReadable("准备规则试跑"); err != nil {
		return ai.AIRuleTrialJob{}, err
	}
	ai.NormalizeAIRule(&in.Rule)
	if err := ai.ValidateAIRule(in.Rule); err != nil {
		return ai.AIRuleTrialJob{}, err
	}
	group, ok := s.GroupForItem(strings.TrimSpace(in.ItemID))
	if !ok {
		return ai.AIRuleTrialJob{}, fmt.Errorf("找不到条目 %s 所在的组卡，无法试跑", in.ItemID)
	}
	if strings.TrimSpace(s.aiConfigPath) == "" {
		return ai.AIRuleTrialJob{}, errAIConfigPathUnset
	}
	settings, err := ai.LoadAISettings(s.aiConfigPath)
	if err != nil {
		return ai.AIRuleTrialJob{}, err
	}
	cfg, providerID, err := settings.ResolveRuleConfig(in.Rule)
	if err != nil {
		return ai.AIRuleTrialJob{}, err
	}
	if _, err := ai.BuildChatCompletionsURL(cfg.BaseURL); err != nil {
		return ai.AIRuleTrialJob{}, err
	}
	summary, ids := buildAISummaryJob(group, cfg), groupMemberDBIDs(group)
	if len(ids) == 0 {
		return ai.AIRuleTrialJob{}, fmt.Errorf("组卡缺少已落库成员，无法试跑")
	}
	ctx, cancel := dbCtx()
	defer cancel()
	_, rawByID, err := s.readAIGroupMetas(ctx, ids)
	if err != nil {
		return ai.AIRuleTrialJob{}, err
	}
	noteByID, err := s.readItemTextColumn(ctx, "note", ids)
	if err != nil {
		return ai.AIRuleTrialJob{}, fmt.Errorf("读取组卡备注快照失败: %w", err)
	}
	raws, noteRaws := make([]string, len(summary.MemberIDs)), make([]string, len(summary.MemberIDs))
	for i, id := range summary.MemberIDs {
		dbID := parseDBID(id)
		raws[i], noteRaws[i] = rawByID[dbID], noteByID[dbID]
	}
	ocrText, err := s.readAIRuleOCRText(ctx, ids)
	if err != nil {
		return ai.AIRuleTrialJob{}, err
	}
	root, _ := s.MountRootForItem(group.Cover)
	return ai.AIRuleTrialJob{Rule: in.Rule, ItemID: summary.ItemID, GroupKey: group.Key, MemberIDs: summary.MemberIDs, MetaRaw: raws, ProviderID: providerID, Model: cfg.Model, InScope: ai.MatchAIRule(in.Rule, group, root), Generation: s.aiSummaryGeneration(), Input: summary.Input, OCRText: ocrText, NoteRaw: noteByID[itemDBID(group.Cover)], NoteRaws: noteRaws}, nil
}
func (s *LibraryStore) readAIRuleOCRText(ctx context.Context, ids []int64) (string, error) {
	ph, args := inPlaceholdersArgs(ids)
	rows, err := s.db.Query(ctx, `SELECT text FROM ocr_text WHERE item_id IN (`+ph+`) ORDER BY item_id`, args...)
	if err != nil {
		return "", fmt.Errorf("读取条目 OCR 正文失败: %w", err)
	}
	parts := make([]string, 0, len(rows.Values))
	for _, row := range rows.Values {
		if t := strings.TrimSpace(rowStr(row, 0)); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}
func (s *LibraryStore) RunAIRuleTrial(ctx context.Context, job ai.AIRuleTrialJob) (ai.AIRuleTrialResult, error) {
	result := ai.AIRuleTrialResult{RuleID: job.Rule.ID, RuleName: job.Rule.Name, ItemID: job.ItemID, GroupKey: job.GroupKey, Model: job.Model, Target: job.Rule.Output.Target, Format: job.Rule.Output.Format, InScope: job.InScope, MemberIDs: append([]string(nil), job.MemberIDs...), MetaRaw: append([]string(nil), job.MetaRaw...), Generation: job.Generation, NoteRaw: job.NoteRaw, NoteRaws: append([]string(nil), job.NoteRaws...)}
	if err := ai.ValidateAIRule(job.Rule); err != nil {
		return result, err
	}
	if strings.TrimSpace(job.ProviderID) == "" {
		return result, fmt.Errorf("规则试跑缺少模型提供方")
	}
	cfg, err := s.resolveProviderConfig(job.ProviderID, job.Model)
	if err != nil {
		return result, err
	}
	completer, ok := s.aiClientOrDefault().(ai.AIChatCompleter)
	if !ok {
		return result, fmt.Errorf("当前 AI 客户端不支持规则试跑，请使用支持通用对话的客户端")
	}
	fmtHint := map[string]string{ai.AIRuleOutputFormatBullets: "请用要点列表输出，每行一个要点。", ai.AIRuleOutputFormatMarkdown: "请使用简洁 Markdown 输出。"}[job.Rule.Output.Format]
	if fmtHint == "" {
		fmtHint = "请使用纯文本输出，不要添加 Markdown 标记。"
	}
	systemPrompt := fmt.Sprintf("%s\n\n%s\n输出最多 %d 个字符，不要输出规则之外的解释。", job.Rule.Prompt, fmtHint, job.Rule.Output.MaxChars)
	input := job.Input
	if strings.TrimSpace(job.OCRText) != "" {
		input.OCRText = job.OCRText
	}
	output, err := completer.CompleteChat(ctx, cfg, systemPrompt, ai.BuildAISummaryUserPrompt(input, ai.PromptRuneBudget(cfg.ContextWindow)), job.Rule.Output.MaxChars*2)
	if err != nil {
		return result, err
	}
	output = strings.TrimSpace(output)
	if runes := []rune(output); len(runes) > job.Rule.Output.MaxChars {
		output = string(runes[:job.Rule.Output.MaxChars])
	}
	if output == "" {
		return result, fmt.Errorf("AI 返回了空内容，未生成可写入的试跑结果")
	}
	result.Output = output
	return result, nil
}
func (s *LibraryStore) ApplyAIRuleTrial(result ai.AIRuleTrialResult) error {
	if err := s.requireDBWritable("写入规则试跑结果"); err != nil {
		return err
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
	case ai.AIRuleOutputTargetMeta:
		return s.applyAIRuleMeta(group, result)
	case ai.AIRuleOutputTargetNoteAppend:
		return s.applyAIRuleNote(group, result)
	default:
		return fmt.Errorf("产出位置不合法，规则试跑结果未写入")
	}
}
func groupMemberMap(group model.ItemGroup) map[string]model.AssetItem {
	m := make(map[string]model.AssetItem, len(group.Members))
	for _, it := range group.Members {
		m[it.ID] = it
	}
	return m
}
func (s *LibraryStore) applyAIRuleMeta(group model.ItemGroup, result ai.AIRuleTrialResult) error {
	if len(result.MemberIDs) != len(result.MetaRaw) || len(result.MemberIDs) != len(group.Members) {
		return fmt.Errorf("试跑快照与当前组卡成员不一致，请重新试跑")
	}
	memberByID, ids, expectedRaw := groupMemberMap(group), make([]int64, 0, len(group.Members)), make(map[int64]string, len(group.Members))
	for i, itemID := range result.MemberIDs {
		if _, ok := memberByID[itemID]; !ok {
			return fmt.Errorf("试跑快照与当前组卡成员不一致，请重新试跑")
		}
		dbID := parseDBID(itemID)
		ids, expectedRaw[dbID] = append(ids, dbID), result.MetaRaw[i]
	}
	now := s.nowFn().Format(time.RFC3339)
	return s.mutateGroupAIMeta(ids, memberByID, "写入 AI 规则产出", func(id int64, raw string, meta map[string]any) (string, bool, error) {
		if raw != expectedRaw[id] {
			return "", false, fmt.Errorf("条目 %s 的外部元信息已变化，请重新试跑", dbItemID(id))
		}
		outputs, _ := meta["ai_outputs"].(map[string]any)
		if outputs == nil {
			outputs = map[string]any{}
		}
		outputs[result.RuleID] = map[string]any{"rule_name": result.RuleName, "text": result.Output, "model": result.Model, "format": result.Format, "updated_at": now}
		meta["ai_outputs"] = outputs
		data, err := json.Marshal(meta)
		if err != nil {
			return "", false, fmt.Errorf("生成 AI 规则元信息失败: %w", err)
		}
		if len(data) > model.ExternalMetaMaxBytes {
			return "", false, fmt.Errorf("%w：条目 %s", ai.ErrAIRuleOutputTooLarge, dbItemID(id))
		}
		return string(data), true, nil
	})
}
func (s *LibraryStore) DeleteRuleOutputForGroup(itemID, ruleID string) error {
	if err := s.requireDBWritable("删除规则产出"); err != nil {
		return err
	}
	if ruleID = strings.TrimSpace(ruleID); ruleID == "" {
		return fmt.Errorf("缺少规则 ID")
	}
	group, ok := s.GroupForItem(strings.TrimSpace(itemID))
	if !ok {
		return fmt.Errorf("条目不存在")
	}
	ids := groupMemberDBIDs(group)
	if len(ids) == 0 {
		return nil
	}
	return s.mutateGroupAIMeta(ids, groupMemberMap(group), "删除规则产出", func(id int64, _ string, meta map[string]any) (string, bool, error) {
		outputs, _ := meta["ai_outputs"].(map[string]any)
		if _, exists := outputs[ruleID]; !exists {
			return "", false, nil
		}
		delete(outputs, ruleID)
		if len(outputs) == 0 {
			delete(meta, "ai_outputs")
		} else {
			meta["ai_outputs"] = outputs
		}
		encoded, err := model.EncodeExternalMeta(meta)
		return encoded, err == nil, err
	})
}
func (s *LibraryStore) mutateGroupAIMeta(ids []int64, memberByID map[string]model.AssetItem, opLabel string, mutate func(int64, string, map[string]any) (string, bool, error)) error {
	ctx, cancel := dbCtx()
	defer cancel()
	metas, raws, err := s.readAIGroupMetas(ctx, ids)
	if err != nil {
		return err
	}
	bodies, _ := s.readItemTextColumn(ctx, "body", ids)
	stmts, guardIndexes, encodedByID := make([]sqlite.Statement, 0, len(ids)*4), make(map[int]int64, len(ids)), make(map[string]string, len(ids))
	for _, id := range ids {
		meta := metas[id]
		if meta == nil {
			meta = map[string]any{}
		}
		encoded, changed, err := mutate(id, raws[id], meta)
		if err != nil {
			return err
		}
		if !changed {
			continue
		}
		key := dbItemID(id)
		encodedByID[key] = encoded
		updated := memberByID[key]
		model.AttachExternalMetaFacts(&updated, encoded)
		stmts = append(appendMetaCAS(stmts, guardIndexes, id, casMetaStatement(id, encoded, raws[id]), raws[id]), sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}}, sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{id, schema.BuildItemFTSBody(updated, bodies[id])}})
	}
	if len(stmts) == 0 {
		return nil
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		if casErr, ok := translateMetaCASError(err, guardIndexes); ok {
			return casErr
		}
		return fmt.Errorf("%s失败: %w", opLabel, err)
	}
	for i := range s.baseItems {
		if enc, ok := encodedByID[s.baseItems[i].ID]; ok {
			model.AttachExternalMetaFacts(&s.baseItems[i], enc)
		}
	}
	s.invalidateSearchCache()
	return nil
}

// itemHasRecoverableXPostText 检查单条 X 帖子是否有结构化正文或可安全迁出的旧库正文。
func itemHasRecoverableXPostText(m model.AssetItem, rowNote, rowBody string) bool {
	if strings.TrimSpace(m.ExternalPostText) != "" {
		return true
	}
	legacySrc := firstNonEmpty(strings.TrimSpace(m.Note), strings.TrimSpace(rowNote), strings.TrimSpace(rowBody))
	if legacySrc == "" || strings.HasPrefix(legacySrc, "--- AI · ") {
		return false
	}
	m.Note = legacySrc
	txt := strings.TrimSpace(model.ParseExternalPost(m).Text)
	return txt != "" && !strings.HasPrefix(txt, "--- AI · ")
}

// appendNoteCASUpdateStmts 追加 note+meta CAS 守卫、三分支 items 更新与 FTS 重建语句。
func appendNoteCASUpdateStmts(stmts []sqlite.Statement, guardKey string, dbID int64, updated *model.AssetItem, newNote, encodedMeta string, metaChanged bool, rowNote, rowBody, rowMeta string, nowMs int64) []sqlite.Statement {
	ftsBody := rowBody
	isPlainNote := updated.Kind == model.AssetKindNote && !model.IsXPostItem(*updated)
	if isPlainNote {
		updated.BodyRuneCount, updated.BodyBytes, ftsBody = utf8.RuneCountInString(newNote), len(newNote), newNote
	}
	stmts = append(stmts, sqlite.Statement{SQL: `INSERT INTO meta(key, value) SELECT ?, NULL WHERE NOT EXISTS (SELECT 1 FROM items WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?)`, Args: []any{guardKey, dbID, rowNote, rowMeta}})
	switch {
	case metaChanged:
		stmts = append(stmts, sqlite.Statement{SQL: `UPDATE items SET note = ?, external_meta = ?, updated_at = ? WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?`, Args: []any{newNote, encodedMeta, nowMs, dbID, rowNote, rowMeta}})
	case isPlainNote:
		stmts = append(stmts, sqlite.Statement{SQL: `UPDATE items SET note = ?, body = ?, updated_at = ? WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?`, Args: []any{newNote, newNote, nowMs, dbID, rowNote, rowMeta}})
	default:
		stmts = append(stmts, sqlite.Statement{SQL: `UPDATE items SET note = ?, updated_at = ? WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?`, Args: []any{newNote, nowMs, dbID, rowNote, rowMeta}})
	}
	return append(stmts, sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}}, sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{dbID, schema.BuildItemFTSBody(*updated, ftsBody)}})
}
func (s *LibraryStore) applyAIRuleNote(group model.ItemGroup, result ai.AIRuleTrialResult) error {
	if len(result.MemberIDs) != len(result.MetaRaw) || len(result.MemberIDs) != len(group.Members) {
		return fmt.Errorf("试跑快照与当前组卡成员不一致，请重新试跑")
	}
	memberByID, ids, expectedNotes := groupMemberMap(group), make([]int64, 0, len(result.MemberIDs)), make([]string, len(result.MemberIDs))
	for i, itemID := range result.MemberIDs {
		if _, ok := memberByID[itemID]; !ok {
			return fmt.Errorf("试跑快照与当前组卡成员不一致，请重新试跑")
		}
		ids = append(ids, parseDBID(itemID))
		if i < len(result.NoteRaws) {
			expectedNotes[i] = result.NoteRaws[i]
		} else {
			expectedNotes[i] = result.NoteRaw
		}
	}
	ctx, cancel := dbCtx()
	defer cancel()
	ph, args := inPlaceholdersArgs(ids)
	rows, err := s.db.Query(ctx, `SELECT id, COALESCE(note, ''), COALESCE(body, ''), COALESCE(external_meta, '') FROM items WHERE id IN (`+ph+`)`, args...)
	if err != nil || len(rows.Values) != len(ids) {
		return fmt.Errorf("读取组卡备注失败，规则试跑结果未写入")
	}
	type dbNoteRow struct{ note, body, meta string }
	dbRows := make(map[int64]dbNoteRow, len(rows.Values))
	for _, row := range rows.Values {
		if id := rowInt(row, 0); len(row) >= 4 && id > 0 {
			dbRows[id] = dbNoteRow{rowStr(row, 1), rowStr(row, 2), rowStr(row, 3)}
		}
	}
	baseNote := ""
	if model.IsXPostGroup(group) {
		recoverable := false
		for _, m := range group.Members {
			if r := dbRows[itemDBID(m)]; itemHasRecoverableXPostText(m, r.note, r.body) {
				recoverable = true
				break
			}
		}
		if !recoverable {
			return fmt.Errorf("该 X 帖子没有可保全的原帖正文，不支持「追加到备注」（避免误作原帖正文），请改用「写入条目元信息」")
		}
		baseNote = strings.TrimSpace(model.ExtractGroupUserNote(group))
	} else {
		baseNote = strings.TrimRight(dbRows[itemDBID(group.Cover)].note, " \t\r\n")
	}
	newNote := appendAIActionNote(baseNote, "--- AI · "+strings.TrimSpace(result.RuleName)+" ---\n"+strings.TrimSpace(result.Output))
	legacyGroupPost, nowMs := model.ParseGroupPost(group), s.nowFn().UnixMilli()
	stmts, updatedByID := make([]sqlite.Statement, 0, len(ids)*5), make(map[string]model.AssetItem, len(ids))
	for i, itemID := range result.MemberIDs {
		id := ids[i]
		row, exists := dbRows[id]
		if !exists {
			return fmt.Errorf("条目 %s 已不存在，规则试跑结果未写入", itemID)
		}
		if row.note != expectedNotes[i] {
			return fmt.Errorf("备注在试跑期间已修改，请重新试跑后再写入")
		}
		if row.meta != result.MetaRaw[i] {
			return fmt.Errorf("条目 %s 的外部元信息已变化，请重新试跑", itemID)
		}
		updated := memberByID[itemID]
		encodedMeta, metaChanged, err := preserveLegacyXPostMeta(&updated, row.note, row.body, row.meta, legacyGroupPost)
		if err != nil {
			return err
		}
		updated.Note, updated.UpdatedAt = newNote, time.UnixMilli(nowMs)
		stmts = append(stmts, aiMetaCASGuardStatement(id, row.meta))
		stmts = appendNoteCASUpdateStmts(stmts, "assetry-ai-note-cas-guard", id, &updated, newNote, encodedMeta, metaChanged, row.note, row.body, row.meta, nowMs)
		updatedByID[updated.ID] = updated
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("备注已变化或数据库写入失败，规则试跑结果未写入: %w", err)
	}
	for i := range s.baseItems {
		if u, ok := updatedByID[s.baseItems[i].ID]; ok {
			s.baseItems[i].Note, s.baseItems[i].UpdatedAt = u.Note, u.UpdatedAt
			s.baseItems[i].ExternalPostText, s.baseItems[i].ExternalAuthorName, s.baseItems[i].ExternalAuthorHandle = u.ExternalPostText, u.ExternalAuthorName, u.ExternalAuthorHandle
			s.baseItems[i].ExternalQuotedAuthor, s.baseItems[i].ExternalQuotedText, s.baseItems[i].ExternalQuotedURL = u.ExternalQuotedAuthor, u.ExternalQuotedText, u.ExternalQuotedURL
			s.baseItems[i].BodyRuneCount, s.baseItems[i].BodyBytes = u.BodyRuneCount, u.BodyBytes
		}
	}
	s.invalidateSearchCache()
	return nil
}
func preserveLegacyXPostMeta(updated *model.AssetItem, rowNote, rowBody, rowMeta string, legacyGroupPost model.ExternalPostContent) (string, bool, error) {
	if !model.IsXPostItem(*updated) || strings.TrimSpace(updated.ExternalPostText) != "" {
		return rowMeta, false, nil
	}
	srcNote := firstNonEmpty(strings.TrimSpace(updated.Note), strings.TrimSpace(rowNote), strings.TrimSpace(rowBody))
	if srcNote == "" || strings.HasPrefix(srcNote, "--- AI · ") {
		return rowMeta, false, nil
	}
	if strings.TrimSpace(updated.Note) == "" {
		updated.Note = srcNote
	}
	legacy := model.ParseExternalPost(*updated)
	if strings.TrimSpace(legacy.Text) == "" {
		legacy = legacyGroupPost
	}
	if txt := strings.TrimSpace(legacy.Text); txt == "" || strings.HasPrefix(txt, "--- AI · ") {
		return rowMeta, false, nil
	}
	updated.ExternalPostText = legacy.Text
	updated.ExternalAuthorName, updated.ExternalAuthorHandle = firstNonEmpty(updated.ExternalAuthorName, legacy.AuthorName), firstNonEmpty(updated.ExternalAuthorHandle, legacy.AuthorHandle)
	updated.ExternalQuotedAuthor, updated.ExternalQuotedText, updated.ExternalQuotedURL = firstNonEmpty(updated.ExternalQuotedAuthor, legacy.QuotedAuthor), firstNonEmpty(updated.ExternalQuotedText, legacy.QuotedText), firstNonEmpty(updated.ExternalQuotedURL, legacy.QuotedURL)
	meta, err := decodeExistingExternalMeta(rowMeta)
	if err != nil {
		return "", false, fmt.Errorf("条目 %s 的外部元信息损坏，规则试跑结果未写入: %w", updated.ID, err)
	}
	if existingText, _ := meta["text"].(string); strings.TrimSpace(existingText) != "" {
		return rowMeta, false, nil
	}
	meta["text"] = model.TruncateUTF8Bytes([]byte(strings.TrimSpace(updated.ExternalPostText)), 8000)
	setIfMissing(meta, "author_name", updated.ExternalAuthorName)
	setIfMissing(meta, "author_handle", updated.ExternalAuthorHandle)
	if updated.ExternalQuotedText != "" || updated.ExternalQuotedAuthor != "" || updated.ExternalQuotedURL != "" {
		q, _ := meta["quoted_tweet"].(map[string]any)
		if q == nil {
			q = map[string]any{}
		}
		if existingQT, _ := q["text"].(string); strings.TrimSpace(existingQT) == "" && updated.ExternalQuotedText != "" {
			q["text"] = model.TruncateUTF8Bytes([]byte(strings.TrimSpace(updated.ExternalQuotedText)), 2000)
		}
		setIfMissing(q, "author_name", updated.ExternalQuotedAuthor)
		setIfMissing(q, "url", updated.ExternalQuotedURL)
		meta["quoted_tweet"] = q
	}
	rawBytes, err := json.Marshal(meta)
	if err != nil {
		return "", false, fmt.Errorf("序列化旧库 X 帖子保全元信息失败: %w", err)
	}
	if len(rawBytes) > model.ExternalMetaMaxBytes {
		return "", false, fmt.Errorf("%w：条目 %s", ai.ErrAIRuleOutputTooLarge, updated.ID)
	}
	return string(rawBytes), true, nil
}
func (s *LibraryStore) RuleOutputForItem(itemID, ruleID string) (text, modelName string, ok bool) {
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
	meta, err := decodeExistingExternalMeta(rowStr(rows.Values[0], 0))
	if err != nil {
		return "", "", false
	}
	outputs, _ := meta["ai_outputs"].(map[string]any)
	entry, _ := outputs[ruleID].(map[string]any)
	text, _ = entry["text"].(string)
	modelName, _ = entry["model"].(string)
	return text, modelName, text != ""
}

var ErrAIActionNoteConflict = errors.New("备注已在别处修改（CAS 冲突）")

type AIActionInput struct{ ItemID, Title, Text, CurrentNote string }

func (s *LibraryStore) resolveAIActionItem(itemID string) (model.AssetItem, error) {
	key := strings.TrimSpace(itemID)
	if key == "" {
		return model.AssetItem{}, fmt.Errorf("缺少条目标识，无法执行 AI 动作")
	}
	if item, ok := s.ItemByID(key); ok {
		return item, nil
	}
	if item, ok := s.ItemByUID(key); ok {
		return item, nil
	}
	return model.AssetItem{}, fmt.Errorf("找不到条目: %s", itemID)
}
func (s *LibraryStore) PrepareAIActionInput(itemID, selection string) (AIActionInput, error) {
	if s == nil {
		return AIActionInput{}, fmt.Errorf("资产库尚未初始化，无法准备 AI 动作输入")
	}
	item, err := s.resolveAIActionItem(itemID)
	if err != nil {
		return AIActionInput{}, err
	}
	out := AIActionInput{ItemID: item.ID, Title: item.Title, CurrentNote: item.Note}
	if sel := strings.TrimSpace(selection); sel != "" {
		out.Text = sel
		return out, nil
	}
	members := []model.AssetItem{item}
	if group, grouped := s.GroupForItem(item.ID); grouped && len(group.Members) > 0 {
		members = group.Members
	}
	var bodies map[int64]string
	if s.db != nil {
		dbIDs := make([]int64, 0, len(members))
		for _, m := range members {
			if dbID := itemDBID(m); dbID > 0 {
				dbIDs = append(dbIDs, dbID)
			}
		}
		if len(dbIDs) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			if loaded, bErr := s.readItemTextColumn(ctx, "body", dbIDs); bErr == nil {
				bodies = loaded
			}
			cancel()
		}
	}
	var blocks []string
	for _, m := range members {
		var parts []string
		addPart := func(prefix, val string) {
			if t := strings.TrimSpace(val); t != "" {
				parts = append(parts, prefix+t)
			}
		}
		addPart("标题：", m.Title)
		addPart("正文：", m.ExternalPostText)
		if bodies != nil {
			if dbID := itemDBID(m); dbID > 0 {
				if body := bodies[dbID]; strings.TrimSpace(body) != strings.TrimSpace(m.ExternalPostText) {
					addPart("文档正文：", body)
				}
			}
		}
		addPart("图片文字：", m.OCR.ExtractedText())
		addPart("备注：", m.Note)
		if len(parts) > 0 {
			blocks = append(blocks, strings.Join(parts, "\n"))
		}
	}
	out.Text = strings.Join(blocks, "\n\n")
	return out, nil
}
func (s *LibraryStore) AIActionConfig(action string) (ai.AIConfig, error) {
	if s == nil {
		return ai.DefaultAIConfig(), fmt.Errorf("资产库尚未初始化，无法解析 AI 模型配置")
	}
	return s.AISettings().ResolveActionConfig(action)
}
func (s *LibraryStore) RunAIActionWithConfig(ctx context.Context, cfg ai.AIConfig, action, text, targetLang string) (ai.AIActionResult, error) {
	var completer ai.AIChatCompleter = ai.OpenAICompatClient{}
	if s != nil {
		if c, ok := s.aiClientOrDefault().(ai.AIChatCompleter); ok {
			completer = c
		}
	}
	return ai.RunAIAction(ctx, completer, cfg, ai.AIActionRequest{Action: action, Input: text, TargetLang: targetLang})
}
func (s *LibraryStore) RunAIAction(ctx context.Context, action, text, targetLang string) (ai.AIActionResult, error) {
	cfg, err := s.AIActionConfig(action)
	if err != nil {
		return ai.AIActionResult{}, err
	}
	return s.RunAIActionWithConfig(ctx, cfg, action, text, targetLang)
}
func appendAIActionNote(existing, content string) string {
	add := strings.TrimSpace(content)
	if strings.TrimSpace(existing) == "" {
		return add
	}
	return strings.TrimRight(existing, " \t\r\n") + "\n\n" + add
}
func (s *LibraryStore) ApplyAIActionNote(itemID, content, expectedNote string) error {
	if strings.TrimSpace(content) == "" {
		return fmt.Errorf("AI 产出为空，未写入备注")
	}
	if err := s.requireDBWritable("把 AI 产出追加到备注"); err != nil {
		return err
	}
	item, err := s.resolveAIActionItem(itemID)
	if err != nil {
		return err
	}
	if err := s.checkItemMetadataWritable(item); err != nil {
		return err
	}
	if item.Note != expectedNote {
		return fmt.Errorf("%w：条目当前备注已变更，请重新生成并预览后再确认追加", ErrAIActionNoteConflict)
	}
	idx := s.findItemIndex(item.ID)
	if idx < 0 {
		return fmt.Errorf("条目索引未就绪，请刷新后重试: %s", item.ID)
	}
	dbID := itemDBID(s.baseItems[idx])
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法写入备注: %s", item.ID)
	}
	ctx, cancel := dbCtx()
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT COALESCE(note, ''), COALESCE(body, ''), COALESCE(external_meta, '') FROM items WHERE id = ? AND deleted_at IS NULL`, dbID)
	if err != nil {
		return fmt.Errorf("读取条目当前备注失败: %w", err)
	}
	if len(rows.Values) == 0 || len(rows.Values[0]) < 3 {
		return fmt.Errorf("条目 %s 已不存在，AI 产出未写入备注", item.ID)
	}
	rowNote, rowBody, rowMeta := rowStr(rows.Values[0], 0), rowStr(rows.Values[0], 1), rowStr(rows.Values[0], 2)
	if rowNote != expectedNote {
		return fmt.Errorf("%w：条目当前备注已在数据库中变更，请重新生成并预览后再确认追加", ErrAIActionNoteConflict)
	}
	candidate, baseNote, encodedMeta, metaChanged := cloneItem(s.baseItems[idx]), rowNote, rowMeta, false
	if model.IsXPostItem(candidate) {
		if !itemHasRecoverableXPostText(candidate, rowNote, rowBody) {
			return fmt.Errorf("该 X 帖子没有可保全的原帖正文，不支持「追加到备注」（避免误作原帖正文），请改用「另存为 Markdown」")
		}
		var legacyGroupPost model.ExternalPostContent
		if group, grouped := s.GroupForItem(candidate.ID); grouped {
			legacyGroupPost = model.ParseGroupPost(group)
		}
		if encodedMeta, metaChanged, err = preserveLegacyXPostMeta(&candidate, rowNote, rowBody, rowMeta, legacyGroupPost); err != nil {
			return err
		}
		baseNote = strings.TrimSpace(model.ExtractUserPostNote(candidate, model.ParseExternalPost(candidate)))
	}
	newNote, now := appendAIActionNote(baseNote, content), s.triageNow()
	candidate.Note, candidate.UpdatedAt = newNote, now
	stmts := appendNoteCASUpdateStmts(nil, "assetry-ai-action-note-cas-guard", dbID, &candidate, newNote, encodedMeta, metaChanged, rowNote, rowBody, rowMeta, now.UnixMilli())
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		if strings.Contains(err.Error(), "NOT NULL") {
			return fmt.Errorf("%w：写入期间备注已变更，请重试", ErrAIActionNoteConflict)
		}
		return fmt.Errorf("写入 AI 产出到备注失败: %w", err)
	}
	s.baseItems[idx] = candidate
	s.bumpItemRevision(candidate.ID)
	s.invalidateSearchCache()
	return nil
}
func (s *LibraryStore) SaveAIActionMarkdown(itemID, title, content, targetMountUID string) (model.AssetItem, error) {
	if strings.TrimSpace(content) == "" {
		return model.AssetItem{}, fmt.Errorf("AI 产出为空，未另存 Markdown")
	}
	source, err := s.resolveAIActionItem(itemID)
	if err != nil {
		return model.AssetItem{}, err
	}
	noteTitle := firstNonEmpty(strings.TrimSpace(title), firstNonEmpty(strings.TrimSpace(source.Title), "未命名资料")+"（AI 派生）")
	created, err := s.CreateNoteFromSource(source.ID, strings.TrimSpace(targetMountUID), noteTitle, content)
	if err != nil {
		return model.AssetItem{}, err
	}
	s.bumpItemRevision(created.ID)
	return created, nil
}
