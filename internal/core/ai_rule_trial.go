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

// PrepareAIRuleTrial 在主线程抓取完整只读快照，包括用于 CAS 的原串与当前代号。
func (s *LibraryStore) PrepareAIRuleTrial(in ai.AIRuleTrialInput) (ai.AIRuleTrialJob, error) {
	if s == nil || s.db == nil {
		return ai.AIRuleTrialJob{}, fmt.Errorf("数据库连接未建立，无法准备规则试跑")
	}
	if s.IsLibraryDisconnected {
		return ai.AIRuleTrialJob{}, fmt.Errorf("库路径已失联，无法准备规则试跑")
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
	ids := make([]int64, 0, len(group.Members))
	for _, member := range group.Members {
		if id := itemDBID(member); id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return ai.AIRuleTrialJob{}, fmt.Errorf("组卡缺少已落库成员，无法试跑")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, rawByID, err := s.readAIGroupMetas(ctx, ids)
	if err != nil {
		return ai.AIRuleTrialJob{}, err
	}
	noteByID, err := s.readAIGroupNotes(ctx, ids)
	if err != nil {
		return ai.AIRuleTrialJob{}, err
	}
	raws := make([]string, len(summary.MemberIDs))
	noteRaws := make([]string, len(summary.MemberIDs))
	for i, id := range summary.MemberIDs {
		dbID := parseDBID(id)
		raws[i] = rawByID[dbID]
		noteRaws[i] = noteByID[dbID]
	}
	ocrText, err := s.readAIRuleOCRText(ctx, ids)
	if err != nil {
		return ai.AIRuleTrialJob{}, err
	}
	root := ""
	if s.CurrentLocation != nil {
		root = s.CurrentLocation.RootPath
	}
	return ai.AIRuleTrialJob{
		Rule: in.Rule, ItemID: summary.ItemID, GroupKey: group.Key, MemberIDs: summary.MemberIDs, MetaRaw: raws,
		ProviderID: providerID, Model: cfg.Model, InScope: ai.MatchAIRule(in.Rule, group, root), Generation: s.aiSummaryGeneration(),
		Input: summary.Input, OCRText: ocrText, NoteRaw: noteByID[itemDBID(group.Cover)], NoteRaws: noteRaws,
	}, nil
}

func (s *LibraryStore) readAIGroupNotes(ctx context.Context, ids []int64) (map[int64]string, error) {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.Query(ctx, `SELECT id, COALESCE(note, '') FROM items WHERE id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("读取组卡备注快照失败: %w", err)
	}
	out := make(map[int64]string, len(rows.Values))
	for _, row := range rows.Values {
		if len(row) < 2 {
			continue
		}
		id, ok := row[0].(int64)
		if !ok || id <= 0 {
			continue
		}
		note, _ := row[1].(string)
		out[id] = note
	}
	return out, nil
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
func (s *LibraryStore) RunAIRuleTrial(ctx context.Context, job ai.AIRuleTrialJob) (ai.AIRuleTrialResult, error) {
	result := ai.AIRuleTrialResult{
		RuleID: job.Rule.ID, RuleName: job.Rule.Name, ItemID: job.ItemID, GroupKey: job.GroupKey, Model: job.Model,
		Target: job.Rule.Output.Target, Format: job.Rule.Output.Format, InScope: job.InScope,
		MemberIDs: append([]string(nil), job.MemberIDs...), MetaRaw: append([]string(nil), job.MetaRaw...), Generation: job.Generation, NoteRaw: job.NoteRaw, NoteRaws: append([]string(nil), job.NoteRaws...),
	}
	if err := ai.ValidateAIRule(job.Rule); err != nil {
		return result, err
	}
	if strings.TrimSpace(job.ProviderID) == "" {
		return result, fmt.Errorf("规则试跑缺少模型提供方")
	}
	settings, err := ai.LoadAISettings(s.aiConfigPath)
	if err != nil {
		return result, err
	}
	provider, ok := settings.ResolveProvider(job.ProviderID)
	if !ok {
		return result, fmt.Errorf("规则试跑绑定的模型提供方不存在，请重新选择")
	}
	cfg := ai.AIConfig{Enabled: true, BaseURL: provider.BaseURL, Model: job.Model, APIKey: provider.APIKey, TimeoutSec: provider.TimeoutSec}
	if em, ok := provider.FindEnabledModel(job.Model); ok {
		cfg.ContextWindow = em.ContextWindow
		cfg.MaxOutputTokens = em.MaxOutputTokens
		cfg.ReasoningEffort = em.ReasoningEffort
		cfg.Temperature = em.Temperature
	}
	cfg = ai.NormalizeAIConfig(cfg)
	completer, ok := s.aiClientOrDefault().(ai.AIChatCompleter)
	if !ok {
		return result, fmt.Errorf("当前 AI 客户端不支持规则试跑，请使用支持通用对话的客户端")
	}
	budget := ai.PromptRuneBudget(cfg.ContextWindow)
	systemPrompt := job.Rule.Prompt + "\n\n" + aiRuleFormatInstruction(job.Rule.Output.Format) + fmt.Sprintf("\n输出最多 %d 个字符，不要输出规则之外的解释。", job.Rule.Output.MaxChars)
	input := job.Input
	if strings.TrimSpace(job.OCRText) != "" {
		input.OCRText = job.OCRText
	}
	userPrompt := ai.BuildAISummaryUserPrompt(input, budget)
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
	case ai.AIRuleOutputFormatBullets:
		return "请用要点列表输出，每行一个要点。"
	case ai.AIRuleOutputFormatMarkdown:
		return "请使用简洁 Markdown 输出。"
	default:
		return "请使用纯文本输出，不要添加 Markdown 标记。"
	}
}

// ApplyAIRuleTrial 在用户确认后落库；任一 CAS 条件不满足即整笔回滚。
func (s *LibraryStore) ApplyAIRuleTrial(result ai.AIRuleTrialResult) error {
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
	bodies := make(map[int64]string, len(ids))
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	bArgs := make([]any, 0, len(ids))
	for _, id := range ids {
		bArgs = append(bArgs, id)
	}
	if bRows, bErr := s.db.Query(ctx, `SELECT id, COALESCE(body, '') FROM items WHERE id IN (`+placeholders+`)`, bArgs...); bErr == nil {
		for _, row := range bRows.Values {
			if len(row) >= 2 {
				if dbID, ok := row[0].(int64); ok {
					body, _ := row[1].(string)
					bodies[dbID] = body
				}
			}
		}
	}
	memberByID := make(map[string]model.AssetItem, len(group.Members))
	for _, m := range group.Members {
		memberByID[m.ID] = m
	}
	now := s.nowFn().Format(time.RFC3339)
	stmts := make([]sqlite.Statement, 0, len(ids)*4)
	guardIndexes := make(map[int]int64, len(ids))
	encodedByID := make(map[string]string, len(ids))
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
		if len(data) > model.ExternalMetaMaxBytes {
			return fmt.Errorf("%w：条目 %s", ai.ErrAIRuleOutputTooLarge, result.MemberIDs[i])
		}
		encoded := string(data)
		encodedByID[result.MemberIDs[i]] = encoded
		updated := memberByID[result.MemberIDs[i]]
		model.AttachExternalMetaFacts(&updated, encoded)
		stmts = appendMetaCAS(stmts, guardIndexes, id, casMetaStatement(id, encoded, raws[id]), raws[id])
		stmts = append(stmts,
			sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}},
			sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{id, schema.BuildItemFTSBody(updated, bodies[id])}},
		)
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		if casErr, ok := translateMetaCASError(err, guardIndexes); ok {
			return casErr
		}
		return fmt.Errorf("写入 AI 规则产出失败: %w", err)
	}
	for i := range s.baseItems {
		if enc, ok := encodedByID[s.baseItems[i].ID]; ok {
			model.AttachExternalMetaFacts(&s.baseItems[i], enc)
		}
	}
	s.invalidateSearchCache()
	return nil
}

// DeleteRuleOutputForGroup 删除组内全部成员上某条 AI 规则的元信息产出，并同步内存与 FTS5。
func (s *LibraryStore) DeleteRuleOutputForGroup(itemID, ruleID string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("数据库连接未建立，无法删除规则产出")
	}
	if s.IsLibraryDisconnected {
		return fmt.Errorf("当前库路径已失联，无法删除规则产出")
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前库处于只读保护模式，无法删除规则产出")
	}
	ruleID = strings.TrimSpace(ruleID)
	if ruleID == "" {
		return fmt.Errorf("缺少规则 ID")
	}
	group, ok := s.GroupForItem(strings.TrimSpace(itemID))
	if !ok {
		return fmt.Errorf("条目不存在")
	}
	ids := make([]int64, 0, len(group.Members))
	memberByID := make(map[string]model.AssetItem, len(group.Members))
	for _, m := range group.Members {
		if id := itemDBID(m); id > 0 {
			ids = append(ids, id)
			memberByID[m.ID] = m
		}
	}
	if len(ids) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	metas, raws, err := s.readAIGroupMetas(ctx, ids)
	if err != nil {
		return err
	}
	bodies := make(map[int64]string, len(ids))
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	bArgs := make([]any, 0, len(ids))
	for _, id := range ids {
		bArgs = append(bArgs, id)
	}
	if bRows, bErr := s.db.Query(ctx, `SELECT id, COALESCE(body, '') FROM items WHERE id IN (`+placeholders+`)`, bArgs...); bErr == nil {
		for _, row := range bRows.Values {
			if len(row) >= 2 {
				if dbID, ok := row[0].(int64); ok {
					body, _ := row[1].(string)
					bodies[dbID] = body
				}
			}
		}
	}
	stmts := make([]sqlite.Statement, 0, len(ids)*4)
	guardIndexes := make(map[int]int64, len(ids))
	encodedByID := make(map[string]string, len(ids))
	for _, id := range ids {
		meta := metas[id]
		if meta == nil {
			continue
		}
		outputs, _ := meta["ai_outputs"].(map[string]any)
		if outputs == nil {
			continue
		}
		if _, exists := outputs[ruleID]; !exists {
			continue
		}
		delete(outputs, ruleID)
		if len(outputs) == 0 {
			delete(meta, "ai_outputs")
		} else {
			meta["ai_outputs"] = outputs
		}
		encoded, encErr := model.EncodeExternalMeta(meta)
		if encErr != nil {
			return fmt.Errorf("更新规则产出失败: %w", encErr)
		}
		itemKey := dbItemID(id)
		encodedByID[itemKey] = encoded
		updated := memberByID[itemKey]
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
		return fmt.Errorf("删除规则产出失败: %w", err)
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
	for _, member := range group.Members {
		memberByID[member.ID] = member
	}
	ids := make([]int64, 0, len(result.MemberIDs))
	expectedNotes := make([]string, len(result.MemberIDs))
	for i, itemID := range result.MemberIDs {
		if _, exists := memberByID[itemID]; !exists {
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
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.Query(ctx, `SELECT id, COALESCE(note, ''), COALESCE(body, ''), COALESCE(external_meta, '') FROM items WHERE id IN (`+placeholders+`)`, args...)
	if err != nil || len(rows.Values) != len(ids) {
		return fmt.Errorf("读取组卡备注失败，规则试跑结果未写入")
	}
	type dbNoteRow struct {
		note string
		body string
		meta string
	}
	dbRows := make(map[int64]dbNoteRow, len(rows.Values))
	for _, row := range rows.Values {
		if len(row) < 4 {
			continue
		}
		id, ok := row[0].(int64)
		if !ok || id <= 0 {
			continue
		}
		n, _ := row[1].(string)
		b, _ := row[2].(string)
		m, _ := row[3].(string)
		dbRows[id] = dbNoteRow{note: n, body: b, meta: m}
	}

	block := "--- AI · " + strings.TrimSpace(result.RuleName) + " ---\n" + strings.TrimSpace(result.Output)
	isXGroup := model.IsXPostItem(group.Cover)
	for _, member := range group.Members {
		if model.IsXPostItem(member) {
			isXGroup = true
			break
		}
	}

	baseNote := ""
	if isXGroup {
		// R1 守卫：无配文纯图/视频 X 帖或手录 x.com 链接若无结构化正文且无法从非 AI 块脚手架恢复正文，
		// 写入 note 会被 ParseExternalPost 误认作原帖正文；直接拒绝并引导改用「写入条目元信息」。
		hasStructured := false
		for _, member := range group.Members {
			if strings.TrimSpace(member.ExternalPostText) != "" {
				hasStructured = true
				break
			}
		}
		hasRecoverableLegacy := false
		if !hasStructured {
			for _, member := range group.Members {
				row := dbRows[itemDBID(member)]
				legacySrc := strings.TrimSpace(member.Note)
				if legacySrc == "" {
					legacySrc = strings.TrimSpace(row.note)
				}
				if legacySrc == "" {
					legacySrc = strings.TrimSpace(row.body)
				}
				if legacySrc == "" || strings.HasPrefix(legacySrc, "--- AI · ") {
					continue
				}
				probe := member
				probe.Note = legacySrc
				parsed := model.ParseExternalPost(probe)
				if txt := strings.TrimSpace(parsed.Text); txt != "" && !strings.HasPrefix(txt, "--- AI · ") {
					hasRecoverableLegacy = true
					break
				}
			}
		}
		if !hasStructured && !hasRecoverableLegacy {
			return fmt.Errorf("该 X 帖子没有可保全的原帖正文，不支持「追加到备注」（避免误作原帖正文），请改用「写入条目元信息」")
		}
		// X 帖子组以纯用户个人备注为基底，绝不把原帖作者/正文脚手架拼进用户备注
		baseNote = strings.TrimSpace(model.ExtractGroupUserNote(group))
	} else {
		coverRow := dbRows[itemDBID(group.Cover)]
		baseNote = strings.TrimRight(coverRow.note, " \t\r\n")
	}
	newNote := block
	if baseNote != "" {
		newNote = baseNote + "\n\n" + block
	}

	legacyGroupPost := model.ParseGroupPost(group)
	nowMs := s.nowFn().UnixMilli()
	stmts := make([]sqlite.Statement, 0, len(ids)*5)
	updatedMembers := make([]model.AssetItem, 0, len(ids))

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
		encodedMeta := row.meta
		metaChanged := false

		// 旧库 X 帖子尚未把原帖正文写入 external_meta.text：写新备注前先保全原帖正文与引用，防永久丢失或污染
		// （图片/链接帖旧正文在 note 列，纯文字帖旧正文在 body 列并投影到 updated.Note；绝不把 AI 块当原帖正文）
		if model.IsXPostItem(updated) && strings.TrimSpace(updated.ExternalPostText) == "" &&
			(strings.TrimSpace(updated.Note) != "" || strings.TrimSpace(row.note) != "" || strings.TrimSpace(row.body) != "") {
			if strings.TrimSpace(updated.Note) == "" {
				if strings.TrimSpace(row.note) != "" {
					updated.Note = row.note
				} else {
					updated.Note = row.body
				}
			}
			if !strings.HasPrefix(strings.TrimSpace(updated.Note), "--- AI · ") {
				legacy := model.ParseExternalPost(updated)
				if strings.TrimSpace(legacy.Text) == "" {
					legacy = legacyGroupPost
				}
				if txt := strings.TrimSpace(legacy.Text); txt != "" && !strings.HasPrefix(txt, "--- AI · ") {
					updated.ExternalPostText = legacy.Text
					if updated.ExternalAuthorName == "" {
						updated.ExternalAuthorName = legacy.AuthorName
					}
					if updated.ExternalAuthorHandle == "" {
						updated.ExternalAuthorHandle = legacy.AuthorHandle
					}
					if updated.ExternalQuotedAuthor == "" {
						updated.ExternalQuotedAuthor = legacy.QuotedAuthor
					}
					if updated.ExternalQuotedText == "" {
						updated.ExternalQuotedText = legacy.QuotedText
					}
					if updated.ExternalQuotedURL == "" {
						updated.ExternalQuotedURL = legacy.QuotedURL
					}
					meta, decErr := decodeExistingExternalMeta(row.meta)
					if decErr != nil {
						return fmt.Errorf("条目 %s 的外部元信息损坏，规则试跑结果未写入: %w", itemID, decErr)
					}
					if existingText, _ := meta["text"].(string); strings.TrimSpace(existingText) == "" {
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
						rawBytes, encErr := json.Marshal(meta)
						if encErr != nil {
							return fmt.Errorf("序列化旧库 X 帖子保全元信息失败: %w", encErr)
						}
						if len(rawBytes) > model.ExternalMetaMaxBytes {
							return fmt.Errorf("%w：条目 %s", ai.ErrAIRuleOutputTooLarge, itemID)
						}
						encodedMeta = string(rawBytes)
						metaChanged = true
					}
				}
			}
		}

		updated.Note = newNote
		updated.UpdatedAt = time.UnixMilli(nowMs)
		ftsBodyInput := row.body
		if updated.Kind == model.AssetKindNote && !model.IsXPostItem(updated) {
			updated.BodyRuneCount = utf8.RuneCountInString(newNote)
			updated.BodyBytes = len(newNote)
			ftsBodyInput = newNote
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
		updatedMembers = append(updatedMembers, updated)
	}

	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("备注已变化或数据库写入失败，规则试跑结果未写入: %w", err)
	}
	updatedByID := make(map[string]model.AssetItem, len(updatedMembers))
	for _, u := range updatedMembers {
		updatedByID[u.ID] = u
	}
	for i := range s.baseItems {
		u, ok := updatedByID[s.baseItems[i].ID]
		if !ok {
			continue
		}
		s.baseItems[i].Note = u.Note
		s.baseItems[i].ExternalPostText = u.ExternalPostText
		s.baseItems[i].ExternalAuthorName = u.ExternalAuthorName
		s.baseItems[i].ExternalAuthorHandle = u.ExternalAuthorHandle
		s.baseItems[i].ExternalQuotedAuthor = u.ExternalQuotedAuthor
		s.baseItems[i].ExternalQuotedText = u.ExternalQuotedText
		s.baseItems[i].ExternalQuotedURL = u.ExternalQuotedURL
		s.baseItems[i].BodyRuneCount = u.BodyRuneCount
		s.baseItems[i].BodyBytes = u.BodyBytes
		s.baseItems[i].UpdatedAt = u.UpdatedAt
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
