package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"assetry/internal/core/ai"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

// ErrAIActionNoteConflict 表示备注 CAS 比对失败：当前备注已不是前端看到的基线，写回被拒绝（绝不覆盖）。
var ErrAIActionNoteConflict = errors.New("备注已在别处修改（CAS 冲突）")

// AIActionInput 是 PrepareAIActionInput 在主线程抓取的一次性输入快照（文本 + 备注基线），
// 供随后在非主线程协程发起的 AI 网络请求使用，绝不持有可变内存状态引用。
type AIActionInput struct {
	ItemID      string
	Title       string
	Text        string
	CurrentNote string
}

// resolveAIActionItem 按条目 ID 或 UID 定位条目（仍要求主线程调用）。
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

// PrepareAIActionInput（主线程）提取目标条目/组卡的文本输入作为 AI 动作快照：
// 传入 selection 时优先用选区；否则综合组卡成员的标题、帖子正文、文档文本正文、OCR 文字与备注。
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
	group, grouped := s.GroupForItem(item.ID)
	members := []model.AssetItem{item}
	if grouped && len(group.Members) > 0 {
		members = group.Members
	}
	var blocks []string
	for _, member := range members {
		var parts []string
		if title := strings.TrimSpace(member.Title); title != "" {
			parts = append(parts, "标题："+title)
		}
		if post := strings.TrimSpace(member.ExternalPostText); post != "" {
			parts = append(parts, "正文："+post)
		}
		if s.db != nil {
			if dbID := itemDBID(member); dbID > 0 {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				body, bodyErr := (&dbStore{db: s.db}).queryItemBody(ctx, dbID)
				cancel()
				if bodyErr == nil {
					if body = strings.TrimSpace(body); body != "" && body != strings.TrimSpace(member.ExternalPostText) {
						parts = append(parts, "文档正文："+body)
					}
				}
			}
		}
		if ocr := strings.TrimSpace(member.OCR.ExtractedText()); ocr != "" {
			parts = append(parts, "图片文字："+ocr)
		}
		if note := strings.TrimSpace(member.Note); note != "" {
			parts = append(parts, "备注："+note)
		}
		if len(parts) > 0 {
			blocks = append(blocks, strings.Join(parts, "\n"))
		}
	}
	out.Text = strings.Join(blocks, "\n\n")
	return out, nil
}

// AIActionConfig（主线程）按动作解析模型配置：读当前 AI 设置走 ResolveActionConfig 回落链。
func (s *LibraryStore) AIActionConfig(action string) (ai.AIConfig, error) {
	if s == nil {
		return ai.DefaultAIConfig(), fmt.Errorf("资产库尚未初始化，无法解析 AI 模型配置")
	}
	return s.AISettings().ResolveActionConfig(action)
}

// RunAIActionWithConfig 在非主线程执行一次基础 AI 动作（只做网络调用，不碰 SQLite 与内存状态）。
func (s *LibraryStore) RunAIActionWithConfig(ctx context.Context, cfg ai.AIConfig, action, text, targetLang string) (ai.AIActionResult, error) {
	var completer ai.AIChatCompleter = ai.OpenAICompatClient{}
	if s != nil {
		if c, ok := s.aiClientOrDefault().(ai.AIChatCompleter); ok {
			completer = c
		}
	}
	return ai.RunAIAction(ctx, completer, cfg, ai.AIActionRequest{Action: action, Input: text, TargetLang: targetLang})
}

// RunAIAction 一步完成「解析配置 → 执行动作」（网络在调用协程执行，调用方必须不在主线程调用）。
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

// ApplyAIActionNote（主线程）把 AI 产出追加进备注，并强制执行全套既定守卫：
// 1) checkItemMetadataWritable 拦截只读/离线挂载；
// 2) X 帖子复用 ApplyAIRuleTrial 守卫——无结构化原帖正文且无安全可恢复旧正文时拒绝追加，可恢复时先迁入 external_meta；
// 3) 内存 + SQL 级 CAS（WHERE COALESCE(note,”) = ? AND COALESCE(external_meta,”) = ?），不一致返回 ErrAIActionNoteConflict；
// 4) 同一事务同步刷新 items_fts。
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
	rowNote, _ := rows.Values[0][0].(string)
	rowBody, _ := rows.Values[0][1].(string)
	rowMeta, _ := rows.Values[0][2].(string)
	if rowNote != expectedNote {
		return fmt.Errorf("%w：条目当前备注已在数据库中变更，请重新生成并预览后再确认追加", ErrAIActionNoteConflict)
	}

	candidate := cloneItem(s.baseItems[idx])
	baseNote := rowNote
	encodedMeta, metaChanged := rowMeta, false
	if model.IsXPostItem(candidate) {
		hasStructured := strings.TrimSpace(candidate.ExternalPostText) != ""
		hasRecoverableLegacy := false
		if !hasStructured {
			legacySrc := firstNonEmpty(strings.TrimSpace(candidate.Note), strings.TrimSpace(rowNote), strings.TrimSpace(rowBody))
			if legacySrc != "" && !strings.HasPrefix(legacySrc, "--- AI · ") {
				probe := candidate
				probe.Note = legacySrc
				if txt := strings.TrimSpace(model.ParseExternalPost(probe).Text); txt != "" && !strings.HasPrefix(txt, "--- AI · ") {
					hasRecoverableLegacy = true
				}
			}
		}
		if !hasStructured && !hasRecoverableLegacy {
			return fmt.Errorf("该 X 帖子没有可保全的原帖正文，不支持「追加到备注」（避免误作原帖正文），请改用「另存为 Markdown」")
		}
		var legacyGroupPost model.ExternalPostContent
		if group, grouped := s.GroupForItem(candidate.ID); grouped {
			legacyGroupPost = model.ParseGroupPost(group)
		}
		var metaErr error
		encodedMeta, metaChanged, metaErr = preserveLegacyXPostMeta(&candidate, rowNote, rowBody, rowMeta, legacyGroupPost)
		if metaErr != nil {
			return metaErr
		}
		baseNote = strings.TrimSpace(model.ExtractUserPostNote(candidate, model.ParseExternalPost(candidate)))
	}

	newNote := appendAIActionNote(baseNote, content)
	now := s.triageNow()
	nowMs := now.UnixMilli()
	candidate.Note = newNote
	candidate.UpdatedAt = now
	ftsBodyInput := rowBody
	if candidate.Kind == model.AssetKindNote && !model.IsXPostItem(candidate) {
		candidate.BodyRuneCount = utf8.RuneCountInString(newNote)
		candidate.BodyBytes = len(newNote)
		ftsBodyInput = newNote
	}
	stmts := []sqlite.Statement{
		{
			SQL:  `INSERT INTO meta(key, value) SELECT ?, NULL WHERE NOT EXISTS (SELECT 1 FROM items WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?)`,
			Args: []any{"assetry-ai-action-note-cas-guard", dbID, rowNote, rowMeta},
		},
	}
	switch {
	case metaChanged:
		stmts = append(stmts, sqlite.Statement{
			SQL:  `UPDATE items SET note = ?, external_meta = ?, updated_at = ? WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?`,
			Args: []any{newNote, encodedMeta, nowMs, dbID, rowNote, rowMeta},
		})
	case candidate.Kind == model.AssetKindNote && !model.IsXPostItem(candidate):
		stmts = append(stmts, sqlite.Statement{
			SQL:  `UPDATE items SET note = ?, body = ?, updated_at = ? WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?`,
			Args: []any{newNote, newNote, nowMs, dbID, rowNote, rowMeta},
		})
	default:
		stmts = append(stmts, sqlite.Statement{
			SQL:  `UPDATE items SET note = ?, updated_at = ? WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?`,
			Args: []any{newNote, nowMs, dbID, rowNote, rowMeta},
		})
	}
	stmts = append(stmts,
		sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}},
		sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{dbID, schema.BuildItemFTSBody(candidate, ftsBodyInput)}},
	)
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

// SaveAIActionMarkdown（主线程）在目标挂载内另存派生 Markdown 并写双向血缘（derived_from）：
// 复用 CreateNoteFromSource/workbench 安全原语——目标须为在线可写挂载，绝不写 .assetry 或只读挂载。
func (s *LibraryStore) SaveAIActionMarkdown(itemID, title, content, targetMountUID string) (model.AssetItem, error) {
	if strings.TrimSpace(content) == "" {
		return model.AssetItem{}, fmt.Errorf("AI 产出为空，未另存 Markdown")
	}
	source, err := s.resolveAIActionItem(itemID)
	if err != nil {
		return model.AssetItem{}, err
	}
	noteTitle := strings.TrimSpace(title)
	if noteTitle == "" {
		base := firstNonEmpty(strings.TrimSpace(source.Title), "未命名资料")
		noteTitle = base + "（AI 派生）"
	}
	created, err := s.CreateNoteFromSource(source.ID, strings.TrimSpace(targetMountUID), noteTitle, content)
	if err != nil {
		return model.AssetItem{}, err
	}
	s.bumpItemRevision(created.ID)
	return created, nil
}
