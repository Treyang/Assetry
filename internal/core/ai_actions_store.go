package core

import (
	"assetry/internal/core/ai"
	"assetry/internal/core/model"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
