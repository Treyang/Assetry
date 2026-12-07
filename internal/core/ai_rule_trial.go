package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"assetry/internal/core/ai"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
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
	summary := buildAISummaryJob(group, cfg)
	ids := groupMemberDBIDs(group)
	if len(ids) == 0 {
		return ai.AIRuleTrialJob{}, fmt.Errorf("组卡缺少已落库成员，无法试跑")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, rawByID, err := s.readAIGroupMetas(ctx, ids)
	if err != nil {
		return ai.AIRuleTrialJob{}, err
	}
	noteByID, err := s.readItemTextColumn(ctx, "note", ids)
	if err != nil {
		return ai.AIRuleTrialJob{}, fmt.Errorf("读取组卡备注快照失败: %w", err)
	}
	raws := make([]string, len(summary.MemberIDs))
	noteRaws := make([]string, len(summary.MemberIDs))
	for i, id := range summary.MemberIDs {
		dbID := parseDBID(id)
		raws[i], noteRaws[i] = rawByID[dbID], noteByID[dbID]
	}
	ocrText, err := s.readAIRuleOCRText(ctx, ids)
	if err != nil {
		return ai.AIRuleTrialJob{}, err
	}
	root, _ := s.MountRootForItem(group.Cover)
	return ai.AIRuleTrialJob{
		Rule: in.Rule, ItemID: summary.ItemID, GroupKey: group.Key, MemberIDs: summary.MemberIDs, MetaRaw: raws,
		ProviderID: providerID, Model: cfg.Model, InScope: ai.MatchAIRule(in.Rule, group, root), Generation: s.aiSummaryGeneration(),
		Input: summary.Input, OCRText: ocrText, NoteRaw: noteByID[itemDBID(group.Cover)], NoteRaws: noteRaws,
	}, nil
}

func (s *LibraryStore) readAIRuleOCRText(ctx context.Context, ids []int64) (string, error) {
	ph, args := inPlaceholdersArgs(ids)
	rows, err := s.db.Query(ctx, `SELECT text FROM ocr_text WHERE item_id IN (`+ph+`) ORDER BY item_id`, args...)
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

func (s *LibraryStore) RunAIRuleTrial(ctx context.Context, job ai.AIRuleTrialJob) (ai.AIRuleTrialResult, error) {
	result := ai.AIRuleTrialResult{
		RuleID: job.Rule.ID, RuleName: job.Rule.Name, ItemID: job.ItemID, GroupKey: job.GroupKey, Model: job.Model,
		Target: job.Rule.Output.Target, Format: job.Rule.Output.Format, InScope: job.InScope,
		MemberIDs: append([]string(nil), job.MemberIDs...), MetaRaw: append([]string(nil), job.MetaRaw...),
		Generation: job.Generation, NoteRaw: job.NoteRaw, NoteRaws: append([]string(nil), job.NoteRaws...),
	}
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
	systemPrompt := job.Rule.Prompt + "\n\n" + aiRuleFormatInstruction(job.Rule.Output.Format) +
		fmt.Sprintf("\n输出最多 %d 个字符，不要输出规则之外的解释。", job.Rule.Output.MaxChars)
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

func aiRuleFormatInstruction(format string) string {
	switch format {
	case ai.AIRuleOutputFormatBullets:
		return "请用要点列表输出，每行一个要点。"
	case ai.AIRuleOutputFormatMarkdown:
		return "请使用简洁 Markdown 输出。"
	default:
		return "请使用纯文本输出，不要添加 Markdown 标记。"
	}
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

func (s *LibraryStore) applyAIRuleMeta(group model.ItemGroup, result ai.AIRuleTrialResult) error {
	if len(result.MemberIDs) != len(result.MetaRaw) || len(result.MemberIDs) != len(group.Members) {
		return fmt.Errorf("试跑快照与当前组卡成员不一致，请重新试跑")
	}
	memberByID := make(map[string]model.AssetItem, len(group.Members))
	for _, m := range group.Members {
		memberByID[m.ID] = m
	}
	ids := make([]int64, 0, len(group.Members))
	expectedRaw := make(map[int64]string, len(group.Members))
	for i, itemID := range result.MemberIDs {
		if _, ok := memberByID[itemID]; !ok {
			return fmt.Errorf("试跑快照与当前组卡成员不一致，请重新试跑")
		}
		dbID := parseDBID(itemID)
		ids = append(ids, dbID)
		expectedRaw[dbID] = result.MetaRaw[i]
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
		outputs[result.RuleID] = map[string]any{
			"rule_name": result.RuleName, "text": result.Output, "model": result.Model, "format": result.Format, "updated_at": now,
		}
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
	ruleID = strings.TrimSpace(ruleID)
	if ruleID == "" {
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
	memberByID := make(map[string]model.AssetItem, len(group.Members))
	for _, m := range group.Members {
		memberByID[m.ID] = m
	}
	return s.mutateGroupAIMeta(ids, memberByID, "删除规则产出", func(id int64, _ string, meta map[string]any) (string, bool, error) {
		outputs, _ := meta["ai_outputs"].(map[string]any)
		if outputs == nil {
			return "", false, nil
		}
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
		if err != nil {
			return "", false, fmt.Errorf("更新规则产出失败: %w", err)
		}
		return encoded, true, nil
	})
}

func (s *LibraryStore) mutateGroupAIMeta(
	ids []int64, memberByID map[string]model.AssetItem, opLabel string,
	mutate func(id int64, raw string, meta map[string]any) (encoded string, changed bool, err error),
) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	metas, raws, err := s.readAIGroupMetas(ctx, ids)
	if err != nil {
		return err
	}
	bodies, _ := s.readItemTextColumn(ctx, "body", ids)
	stmts := make([]sqlite.Statement, 0, len(ids)*4)
	guardIndexes := make(map[int]int64, len(ids))
	encodedByID := make(map[string]string, len(ids))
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
		stmts = appendMetaCAS(stmts, guardIndexes, id, casMetaStatement(id, encoded, raws[id]), raws[id])
		stmts = append(stmts,
			sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}},
			sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{id, schema.BuildItemFTSBody(updated, bodies[id])}},
		)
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

func (s *LibraryStore) applyAIRuleNote(group model.ItemGroup, result ai.AIRuleTrialResult) error {
	if len(result.MemberIDs) != len(result.MetaRaw) || len(result.MemberIDs) != len(group.Members) {
		return fmt.Errorf("试跑快照与当前组卡成员不一致，请重新试跑")
	}
	memberByID := make(map[string]model.AssetItem, len(group.Members))
	for _, m := range group.Members {
		memberByID[m.ID] = m
	}
	ids := make([]int64, 0, len(result.MemberIDs))
	expectedNotes := make([]string, len(result.MemberIDs))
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ph, args := inPlaceholdersArgs(ids)
	rows, err := s.db.Query(ctx, `SELECT id, COALESCE(note, ''), COALESCE(body, ''), COALESCE(external_meta, '') FROM items WHERE id IN (`+ph+`)`, args...)
	if err != nil || len(rows.Values) != len(ids) {
		return fmt.Errorf("读取组卡备注失败，规则试跑结果未写入")
	}
	type dbNoteRow struct{ note, body, meta string }
	dbRows := make(map[int64]dbNoteRow, len(rows.Values))
	for _, row := range rows.Values {
		if len(row) >= 4 {
			if id, ok := row[0].(int64); ok && id > 0 {
				n, _ := row[1].(string)
				b, _ := row[2].(string)
				m, _ := row[3].(string)
				dbRows[id] = dbNoteRow{n, b, m}
			}
		}
	}

	block := "--- AI · " + strings.TrimSpace(result.RuleName) + " ---\n" + strings.TrimSpace(result.Output)
	isXGroup := model.IsXPostGroup(group)
	baseNote := ""
	if isXGroup {
		hasStructured := false
		for _, m := range group.Members {
			if strings.TrimSpace(m.ExternalPostText) != "" {
				hasStructured = true
				break
			}
		}
		hasRecoverableLegacy := false
		if !hasStructured {
			for _, m := range group.Members {
				row := dbRows[itemDBID(m)]
				legacySrc := firstNonEmpty(strings.TrimSpace(m.Note), strings.TrimSpace(row.note), strings.TrimSpace(row.body))
				if legacySrc == "" || strings.HasPrefix(legacySrc, "--- AI · ") {
					continue
				}
				probe := m
				probe.Note = legacySrc
				if txt := strings.TrimSpace(model.ParseExternalPost(probe).Text); txt != "" && !strings.HasPrefix(txt, "--- AI · ") {
					hasRecoverableLegacy = true
					break
				}
			}
		}
		if !hasStructured && !hasRecoverableLegacy {
			return fmt.Errorf("该 X 帖子没有可保全的原帖正文，不支持「追加到备注」（避免误作原帖正文），请改用「写入条目元信息」")
		}
		baseNote = strings.TrimSpace(model.ExtractGroupUserNote(group))
	} else {
		baseNote = strings.TrimRight(dbRows[itemDBID(group.Cover)].note, " \t\r\n")
	}
	newNote := block
	if baseNote != "" {
		newNote = baseNote + "\n\n" + block
	}

	legacyGroupPost := model.ParseGroupPost(group)
	nowMs := s.nowFn().UnixMilli()
	stmts := make([]sqlite.Statement, 0, len(ids)*5)
	updatedByID := make(map[string]model.AssetItem, len(ids))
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
		ftsBodyInput := row.body
		if updated.Kind == model.AssetKindNote && !model.IsXPostItem(updated) {
			updated.BodyRuneCount, updated.BodyBytes, ftsBodyInput = utf8.RuneCountInString(newNote), len(newNote), newNote
		}
		stmts = append(stmts,
			aiMetaCASGuardStatement(id, row.meta),
			sqlite.Statement{
				SQL:  `INSERT INTO meta(key, value) SELECT ?, NULL WHERE NOT EXISTS (SELECT 1 FROM items WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?)`,
				Args: []any{"assetry-ai-note-cas-guard", id, row.note, row.meta},
			},
		)
		switch {
		case metaChanged:
			stmts = append(stmts, sqlite.Statement{
				SQL:  `UPDATE items SET note = ?, external_meta = ?, updated_at = ? WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?`,
				Args: []any{newNote, encodedMeta, nowMs, id, row.note, row.meta},
			})
		case updated.Kind == model.AssetKindNote && !model.IsXPostItem(updated):
			stmts = append(stmts, sqlite.Statement{
				SQL:  `UPDATE items SET note = ?, body = ?, updated_at = ? WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?`,
				Args: []any{newNote, newNote, nowMs, id, row.note, row.meta},
			})
		default:
			stmts = append(stmts, sqlite.Statement{
				SQL:  `UPDATE items SET note = ?, updated_at = ? WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?`,
				Args: []any{newNote, nowMs, id, row.note, row.meta},
			})
		}
		stmts = append(stmts,
			sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}},
			sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{id, schema.BuildItemFTSBody(updated, ftsBodyInput)}},
		)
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
	txt := strings.TrimSpace(legacy.Text)
	if txt == "" || strings.HasPrefix(txt, "--- AI · ") {
		return rowMeta, false, nil
	}
	updated.ExternalPostText = legacy.Text
	updated.ExternalAuthorName = firstNonEmpty(updated.ExternalAuthorName, legacy.AuthorName)
	updated.ExternalAuthorHandle = firstNonEmpty(updated.ExternalAuthorHandle, legacy.AuthorHandle)
	updated.ExternalQuotedAuthor = firstNonEmpty(updated.ExternalQuotedAuthor, legacy.QuotedAuthor)
	updated.ExternalQuotedText = firstNonEmpty(updated.ExternalQuotedText, legacy.QuotedText)
	updated.ExternalQuotedURL = firstNonEmpty(updated.ExternalQuotedURL, legacy.QuotedURL)
	meta, err := decodeExistingExternalMeta(rowMeta)
	if err != nil {
		return "", false, fmt.Errorf("条目 %s 的外部元信息损坏，规则试跑结果未写入: %w", updated.ID, err)
	}
	if existingText, _ := meta["text"].(string); strings.TrimSpace(existingText) != "" {
		return rowMeta, false, nil
	}
	meta["text"] = model.TruncateUTF8Bytes([]byte(strings.TrimSpace(updated.ExternalPostText)), 8000)
	if updated.ExternalAuthorName != "" {
		if _, ok := meta["author_name"]; !ok {
			meta["author_name"] = updated.ExternalAuthorName
		}
	}
	if updated.ExternalAuthorHandle != "" {
		if _, ok := meta["author_handle"]; !ok {
			meta["author_handle"] = updated.ExternalAuthorHandle
		}
	}
	if updated.ExternalQuotedText != "" || updated.ExternalQuotedAuthor != "" || updated.ExternalQuotedURL != "" {
		q, _ := meta["quoted_tweet"].(map[string]any)
		if q == nil {
			q = map[string]any{}
		}
		if existingQT, _ := q["text"].(string); strings.TrimSpace(existingQT) == "" && updated.ExternalQuotedText != "" {
			q["text"] = model.TruncateUTF8Bytes([]byte(strings.TrimSpace(updated.ExternalQuotedText)), 2000)
		}
		if _, ok := q["author_name"]; !ok && updated.ExternalQuotedAuthor != "" {
			q["author_name"] = updated.ExternalQuotedAuthor
		}
		if _, ok := q["url"]; !ok && updated.ExternalQuotedURL != "" {
			q["url"] = updated.ExternalQuotedURL
		}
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
	raw, _ := rows.Values[0][0].(string)
	meta, err := decodeExistingExternalMeta(raw)
	if err != nil {
		return "", "", false
	}
	outputs, _ := meta["ai_outputs"].(map[string]any)
	entry, _ := outputs[ruleID].(map[string]any)
	text, _ = entry["text"].(string)
	modelName, _ = entry["model"].(string)
	return text, modelName, text != ""
}
