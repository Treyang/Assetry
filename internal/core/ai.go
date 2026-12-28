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
	"maps"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	errAIConfigPathUnset    = errors.New("尚未设置 AI 配置文件路径：请先在设置页保存 AI 标题摘要配置")
	errAIGroupTitleLocked   = errors.New("组卡标题已被用户手工加锁，AI 标题未写入")
	ErrAIActionNoteConflict = errors.New("备注已在别处修改（CAS 冲突）")
)

const (
	aiTitleStatusPending    = "pending"
	aiTitleStatusProcessing = "processing"
	aiTitleStatusReady      = "ready"
	aiTitleStatusFailed     = "failed"
	aiMetaCASGuardKey       = "assetry-ai-meta-cas-guard"
)

type (
	AISummaryProgress struct {
		Running             bool
		Done, Total, Failed int
		LastError           string
	}
	AISummaryJob struct {
		GroupKey, ItemID, Model, ProviderID string
		MemberIDs                           []string
		Generation                          int64
		SummaryOnly                         bool
		Input                               ai.AISummaryInput
	}
	AIActionInput struct{ ItemID, Title, Text, CurrentNote string }
)

func (s *LibraryStore) requireDBReadable(action string) (err error) {
	defer catchErr(&err)
	guardf(s == nil || s.db == nil, "数据库连接未建立，无法%s", action)
	guardf(s.IsLibraryDisconnected, "当前库路径已失联，无法%s", action)
	return nil
}
func (s *LibraryStore) requireDBWritable(action string) (err error) {
	defer catchErr(&err)
	check(s.requireDBReadable(action))
	guardf(s.IsLibraryReadOnly, "当前库处于只读保护模式，无法%s", action)
	return nil
}
func inPlaceholdersArgs(ids []int64) (string, []any) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(ids)), ","), args
}
func groupMemberDBIDs(group model.ItemGroup) []int64 {
	ids := make([]int64, 0, len(group.Members))
	for _, m := range group.Members {
		if id := itemDBID(m); id > 0 {
			ids = append(ids, id)
		}
	}
	return ids
}
func (s *LibraryStore) readItemTextColumn(ctx context.Context, col string, ids []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	ph, args := inPlaceholdersArgs(ids)
	rows, err := s.db.Query(ctx, "SELECT id, COALESCE("+col+", '') FROM items WHERE id IN ("+ph+")", args...)
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Values {
		if id := rowInt(r, 0); len(r) >= 2 && id > 0 {
			out[id] = rowStr(r, 1)
		}
	}
	return out, nil
}
func (s *LibraryStore) SetAIConfigPath(path string) {
	if s != nil {
		s.aiConfigPath = trim(path)
		s.invalidateAISettingsCache()
	}
}
func (s *LibraryStore) SetAIClient(c ai.AIClient) {
	if s != nil {
		s.aiClient = c
	}
}
func (s *LibraryStore) aiClientOrDefault() ai.AIClient {
	if s != nil && s.aiClient != nil {
		return s.aiClient
	}
	return ai.OpenAICompatClient{}
}
func (s *LibraryStore) aiTitleConfigState() (cfg ai.AIConfig, pid string, err error) {
	defer catchErr(&err)
	cfg = ai.DefaultAIConfig()
	if s == nil || trim(s.aiConfigPath) == "" {
		return cfg, "", errAIConfigPathUnset
	}
	settings := must(s.loadAISettingsCached())
	cfg, err = settings.ResolveFeature(ai.AIFeatureTitleSummary)
	return cfg, trim(settings.Features[ai.AIFeatureTitleSummary].ProviderID), err
}
func (s *LibraryStore) AIConfig() ai.AIConfig {
	if cfg, _, err := s.aiTitleConfigState(); err == nil {
		return cfg
	}
	return ai.DefaultAIConfig()
}
func (s *LibraryStore) saveAIConfigFile(save func(string) error) error {
	if s == nil || trim(s.aiConfigPath) == "" {
		return errAIConfigPathUnset
	}
	err := withLock(&s.aiConfigMu, func() error { return save(trim(s.aiConfigPath)) })
	s.invalidateAISettingsCache()
	if err != nil {
		return err
	}
	s.invalidateAISummaryGeneration()
	if s.db != nil && !s.IsLibraryReadOnly && !s.IsLibraryDisconnected {
		return s.updateAIStatusRows(map[string]string{aiTitleStatusProcessing: aiTitleStatusPending})
	}
	return nil
}
func (s *LibraryStore) UpdateAIConfig(cfg ai.AIConfig) error {
	return s.saveAIConfigFile(func(p string) error { return ai.SaveAIConfig(p, cfg) })
}
func (s *LibraryStore) UpdateAISettings(settings ai.AISettings) error {
	return s.saveAIConfigFile(func(p string) error { return ai.SaveAISettings(p, settings) })
}
func (s *LibraryStore) TestAIConnection(ctx context.Context, cfg ai.AIConfig) (res string, err error) {
	defer catchErr(&err)
	norm := ai.NormalizeAIConfig(cfg)
	_ = must(ai.BuildChatCompletionsURL(norm.BaseURL))
	guard(norm.Model == "", "模型名称为空：请填写模型名，例如 qwen2.5:7b 或 gpt-4o-mini")
	return s.aiClientOrDefault().TestConnection(ctx, norm)
}
func (s *LibraryStore) TestAIProvider(ctx context.Context, p ai.AIProvider, modelName string) (string, error) {
	return s.TestAIConnection(ctx, ai.AIConfig{Enabled: true, BaseURL: p.BaseURL, Model: modelName, APIKey: p.APIKey, TimeoutSec: p.TimeoutSec})
}
func (s *LibraryStore) FetchAIModels(ctx context.Context, p ai.AIProvider) (models []string, err error) {
	defer catchErr(&err)
	_ = must(ai.BuildModelsURL(p.BaseURL))
	lister, ok := s.aiClientOrDefault().(ai.AIModelLister)
	guard(!ok, "当前 AI 客户端不支持拉取模型列表")
	models = must(lister.ListModels(ctx, ai.NormalizeAIConfig(ai.AIConfig{Enabled: true, BaseURL: p.BaseURL, APIKey: p.APIKey, TimeoutSec: p.TimeoutSec})))
	if trim(s.aiConfigPath) != "" && trim(p.ID) != "" {
		doLock(&s.aiConfigMu, func() {
			check(ai.UpdateProviderModelCache(s.aiConfigPath, p.ID, p.BaseURL, models, s.nowFn().Unix()))
			s.invalidateAISettingsCache()
		})
	}
	return models, nil
}
func (s *LibraryStore) AISummaryContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), time.Duration(ai.NormalizeAIConfig(s.AIConfig()).TimeoutSec)*time.Second)
}
func validateAIConfigForUse(cfg ai.AIConfig) (err error) {
	defer catchErr(&err)
	guard(!cfg.Enabled, "AI 标题摘要未开启：请在设置里打开开关")
	_ = must(ai.BuildChatCompletionsURL(cfg.BaseURL))
	guard(trim(cfg.Model) == "", "AI 模型名称为空：请填写模型名，例如 qwen2.5:7b 或 gpt-4o-mini")
	return nil
}
func (s *LibraryStore) tryClaimAISummaryGroup(group model.ItemGroup, cfg ai.AIConfig, providerID string, isManual bool) (job AISummaryJob, ok bool, err error) {
	defer catchErr(&err)
	lockedInMem := anyMemberTitleLocked(group)
	if strings.ToLower(groupAITitleStatus(group)) != aiTitleStatusPending || (!model.IsCollectionGroup(group) && !isManual) || (lockedInMem && !isManual) {
		return job, false, nil
	}
	ids, locked := groupMemberDBIDs(group), false
	var metas map[int64]map[string]any
	var raws map[int64]string
	if len(ids) > 0 {
		check(s.withDB(func(ctx context.Context) error { metas, raws, err = s.readAIGroupMetas(ctx, ids); return err }))
		if locked = anyMetaTitleLocked(metas, ids); locked {
			s.syncTitleLockedInMemory(group)
		}
	}
	if (locked || lockedInMem) && !isManual {
		return job, false, nil
	}
	job = buildAISummaryJob(group, cfg)
	job.ProviderID, job.Generation, job.SummaryOnly = providerID, s.aiSummaryGeneration(), locked || lockedInMem
	if len(ids) > 0 {
		ocrCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if ocrText, e := s.readAIRuleOCRText(ocrCtx, ids); e == nil && trim(ocrText) != "" {
			job.Input.OCRText = ocrText
		}
		cancel()
	}
	if len(ids) > 0 && metas != nil {
		check(s.writeAIGroupMetaWithRead(group, ids, metas, raws, aiTitleStatusProcessing, "", "", isManual))
	} else {
		check(s.writeAIGroupMetaForce(group, aiTitleStatusProcessing, "", "", isManual))
	}
	return job, true, nil
}
func (s *LibraryStore) NextAISummaryJob() (job AISummaryJob, ok bool, err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("领取 AI 标题摘要任务"))
	cfg, providerID, e := s.aiTitleConfigState()
	if errors.Is(e, errAIConfigPathUnset) {
		return job, false, nil
	}
	checkf(e, "读取 AI 配置失败（未发起任何网络请求）")
	if validateAIConfigForUse(cfg) != nil {
		return job, false, nil
	}
	var batch, manual map[string]bool
	doLock(&s.aiMu, func() {
		if s.aiProgress.Running && len(s.aiBatchKeys) > 0 {
			batch = maps.Clone(s.aiBatchKeys)
		}
		if len(s.aiManualKeys) > 0 {
			manual = maps.Clone(s.aiManualKeys)
		}
	})
	if len(batch) == 0 && len(manual) == 0 && s.aiEmptyScanValid && s.aiEmptyScanRev == s.searchRevision {
		return job, false, nil
	}
	groups := s.ReadGroupsView()
	if len(groups) == 0 {
		s.aiScanCursor, s.aiEmptyScanValid, s.aiEmptyScanRev = 0, true, s.searchRevision
		return job, false, nil
	}
	if len(batch) > 0 {
		idxs := make([]int, 0, len(batch))
		for k := range batch {
			if gi, found := s.groupIndexByKey[k]; found && gi >= 0 && gi < len(groups) {
				idxs = append(idxs, gi)
			}
		}
		sort.Ints(idxs)
		for _, gi := range idxs {
			if j, claimed, ce := s.tryClaimAISummaryGroup(groups[gi], cfg, providerID, manual[groups[gi].Key]); ce != nil || claimed {
				return j, claimed, ce
			}
		}
	}
	n, start := len(groups), pick(s.aiScanCursor >= 0 && s.aiScanCursor < len(groups), s.aiScanCursor, 0)
	for step := range n {
		if i := (start + step) % n; !batch[groups[i].Key] {
			if j, claimed, ce := s.tryClaimAISummaryGroup(groups[i], cfg, providerID, manual[groups[i].Key]); ce != nil || claimed {
				if claimed {
					s.aiScanCursor = (i + 1) % n
				}
				return j, claimed, ce
			}
		}
	}
	s.aiScanCursor = 0
	if len(batch) == 0 && len(manual) == 0 {
		s.aiEmptyScanValid, s.aiEmptyScanRev = true, s.searchRevision
	}
	return job, false, nil
}
func (s *LibraryStore) resolveProviderConfig(providerID, modelName string) (cfg ai.AIConfig, err error) {
	defer catchErr(&err)
	p, found := must(s.loadAISettingsCached()).ResolveProvider(providerID)
	guardf(!found, "绑定的模型提供方 %s 不存在，请重新保存配置", providerID)
	cfg = ai.AIConfig{Enabled: true, BaseURL: p.BaseURL, Model: modelName, APIKey: p.APIKey, TimeoutSec: p.TimeoutSec}
	if em, ok := p.FindEnabledModel(modelName); ok {
		cfg.ContextWindow, cfg.MaxOutputTokens, cfg.ReasoningEffort, cfg.Temperature = em.ContextWindow, em.MaxOutputTokens, em.ReasoningEffort, em.Temperature
	}
	return ai.NormalizeAIConfig(cfg), nil
}
func (s *LibraryStore) RunAISummaryJobFull(ctx context.Context, job AISummaryJob) (out ai.AISummaryOutput, err error) {
	defer catchErr(&err)
	cfg, _, e := s.aiTitleConfigState()
	checkf(e, "读取 AI 配置失败（未发起任何网络请求）")
	check(validateAIConfigForUse(cfg))
	if pid := trim(job.ProviderID); pid != "" {
		cfg = must(s.resolveProviderConfig(pid, job.Model))
		check(validateAIConfigForUse(cfg))
	}
	cfg.Model = firstNonEmpty(trim(job.Model), cfg.Model)
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(cfg.TimeoutSec)*time.Second)
		defer cancel()
	}
	client := s.aiClientOrDefault()
	if fc, ok := client.(ai.AITitleSummaryClient); ok {
		return fc.SummarizeTitleAndSummary(ctx, cfg, job.Input)
	}
	title, err := client.SummarizeTitle(ctx, cfg, job.Input)
	return ai.AISummaryOutput{Title: title}, err
}
func (s *LibraryStore) RunAISummaryJob(ctx context.Context, job AISummaryJob) (string, error) {
	out, err := s.RunAISummaryJobFull(ctx, job)
	return out.Title, err
}
func (s *LibraryStore) CompleteAISummary(job AISummaryJob, title string, runErr error) error {
	return s.CompleteAISummaryOutput(job, ai.AISummaryOutput{Title: title}, runErr)
}
func (s *LibraryStore) CompleteAISummaryOutput(job AISummaryJob, out ai.AISummaryOutput, runErr error) error {
	if job.Generation == 0 || job.Generation != s.aiSummaryGeneration() {
		return nil
	}
	abandon := func(reason string) error { s.resetAIProcessingInMemory(job, reason); return errors.New(reason) }
	if err := s.requireDBWritable("写入 AI 标题与概要结果"); err != nil {
		return abandon(err.Error())
	}
	if trim(job.ItemID) == "" {
		return abandon("AI 标题与概要结果缺少条目 id，无法回写")
	}
	doLock(&s.aiMu, func() { delete(s.aiManualKeys, job.GroupKey) })
	group, ok := s.GroupForItem(job.ItemID)
	if !ok {
		s.advanceAISummaryProgress(job.GroupKey, true, "")
		return nil
	}
	if !job.SummaryOnly && anyMemberTitleLocked(group) {
		if err := s.writeAIGroupMetaForce(group, "", "", "", false); err != nil {
			return abandon(fmt.Sprintf("AI 标题状态未写入：%v", err))
		}
		s.advanceAISummaryProgress(job.GroupKey, true, "")
		return nil
	}
	failGroup := func(msg string) error {
		if err := s.writeAIGroupMetaForce(group, aiTitleStatusFailed, "", msg, job.SummaryOnly); err != nil {
			return abandon(fmt.Sprintf("AI 标题失败状态未写入：%v", err))
		}
		s.advanceAISummaryProgress(job.GroupKey, false, msg)
		return nil
	}
	if runErr != nil {
		return failGroup(sanitizeAIErrorMessage(runErr, s.AIConfig().APIKey))
	}
	newTitle, newSummary := trim(out.Title), trim(out.Summary)
	if newTitle == "" && newSummary == "" {
		return failGroup("AI 返回了空内容，已保留原标题与概要")
	}
	if err := s.applyAIGroupTitleAndSummary(group, newTitle, newSummary, firstNonEmpty(trim(job.Model), s.AIConfig().Model), job.SummaryOnly); err != nil {
		if errors.Is(err, errAIGroupTitleLocked) {
			s.advanceAISummaryProgress(job.GroupKey, true, "")
			return nil
		}
		msg := sanitizeAIErrorMessage(err, s.AIConfig().APIKey)
		if s.writeAIGroupMetaForce(group, aiTitleStatusFailed, "", msg, job.SummaryOnly) != nil {
			return abandon(msg)
		}
		s.advanceAISummaryProgress(job.GroupKey, false, msg)
		return fmt.Errorf("AI 标题与概要写入失败（已标记失败，可重试）: %w", err)
	}
	s.advanceAISummaryProgress(job.GroupKey, true, "")
	return nil
}
func (s *LibraryStore) EnqueueGroupAISummary(itemID string, force bool) (err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("排队生成概要"))
	cfg, _, e := s.aiTitleConfigState()
	check(e)
	check(validateAIConfigForUse(cfg))
	group, ok := s.GroupForItem(trim(itemID))
	guard(!ok, "找不到要生成概要的条目")
	guard(!force && !model.IsCollectionGroup(group), "当前条目不属于收藏夹，无法自动排队")
	if trim(group.Key) != "" {
		doLock(&s.aiMu, func() { s.aiManualKeys = nonNilMap(s.aiManualKeys); s.aiManualKeys[group.Key] = true })
	}
	return s.writeAIGroupMetaForce(group, aiTitleStatusPending, "", "", true)
}
func (s *LibraryStore) resetAIProcessingInMemory(job AISummaryJob, reason string) {
	seen, idxs := make(map[string]bool, len(job.MemberIDs)+1), []int(nil)
	for _, id := range append([]string{job.ItemID}, job.MemberIDs...) {
		if t := trim(id); t != "" && !seen[t] {
			seen[t] = true
			if idx := s.findItemIndex(t); idx >= 0 && strings.EqualFold(trim(s.baseItems[idx].AITitleStatus), aiTitleStatusProcessing) {
				s.baseItems[idx].AITitleStatus, idxs = "", append(idxs, idx)
			}
		}
	}
	s.invalidateAIMetaInMemory(idxs, false)
	doLock(&s.aiMu, func() {
		s.aiProgress.Running = false
		s.aiProgress.LastError = firstNonEmpty(trim(reason), s.aiProgress.LastError)
	})
}
func (s *LibraryStore) EnqueueNewCollectionAISummary(itemIDs []string) {
	if s == nil || len(itemIDs) == 0 || s.db == nil || s.IsLibraryReadOnly || s.IsLibraryDisconnected {
		return
	}
	if cfg, _, err := s.aiTitleConfigState(); err != nil || validateAIConfigForUse(cfg) != nil {
		return
	}
	want := make(map[string]bool, len(itemIDs))
	for _, id := range itemIDs {
		if t := trim(id); t != "" {
			want[t] = true
		}
	}
	for _, group := range s.ReadGroupsView() {
		st := strings.ToLower(groupAITitleStatus(group))
		if !model.IsCollectionGroup(group) || anyMemberTitleLocked(group) || collectionGroupAISummary(group) != "" || st == aiTitleStatusReady || st == aiTitleStatusPending || st == aiTitleStatusProcessing || !slices.ContainsFunc(group.Members, func(m model.AssetItem) bool { return want[m.ID] }) {
			continue
		}
		if err := s.writeAIGroupMetaForce(group, aiTitleStatusPending, "", "", false); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("AI 标题摘要排队失败：%v", err))
		}
	}
}
func (s *LibraryStore) StartAISummaryBackfill() (prog AISummaryProgress, err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("补生成 AI 标题"))
	cfg, _, e := s.aiTitleConfigState()
	checkf(e, "读取 AI 配置失败（未发起任何网络请求）")
	check(validateAIConfigForUse(cfg))
	if cur := s.AISummaryProgress(); cur.Running {
		return cur, fmt.Errorf("AI 标题补生成已在进行中：已完成 %d / 总计 %d，可先点停止", cur.Done+cur.Failed, cur.Total)
	}
	batchKeys := make(map[string]bool)
	for _, g := range s.ReadGroupsView() {
		st := strings.ToLower(groupAITitleStatus(g))
		if !model.IsCollectionGroup(g) || anyMemberTitleLocked(g) || st == aiTitleStatusReady || collectionGroupAISummary(g) != "" {
			continue
		}
		batchKeys[g.Key] = true
		if st != aiTitleStatusPending && st != aiTitleStatusProcessing {
			check(s.writeAIGroupMetaForce(g, aiTitleStatusPending, "", "", false))
		}
	}
	doLock(&s.aiMu, func() {
		s.aiBatchKeys, s.aiProgress = batchKeys, AISummaryProgress{Running: len(batchKeys) > 0, Total: len(batchKeys)}
	})
	return s.AISummaryProgress(), nil
}
func (s *LibraryStore) StopAISummaryBackfill() {
	s.invalidateAISummaryGeneration()
	if s == nil || s.db == nil || s.IsLibraryReadOnly || s.IsLibraryDisconnected {
		return
	}
	if err := s.updateAIStatusRows(map[string]string{aiTitleStatusPending: "", aiTitleStatusProcessing: ""}); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("停止 AI 标题补生成时清理队列失败：%v", err))
	}
}
func (s *LibraryStore) AISummaryProgress() AISummaryProgress {
	if s == nil {
		return AISummaryProgress{}
	}
	return withLock(&s.aiMu, func() AISummaryProgress { return s.aiProgress })
}
func (s *LibraryStore) ResetInterruptedAISummary() (err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("重置 AI 标题摘要队列"))
	s.invalidateAISummaryGeneration()
	return s.updateAIStatusRows(map[string]string{aiTitleStatusProcessing: aiTitleStatusPending})
}
func (s *LibraryStore) aiSummaryGeneration() int64 {
	return withLock(&s.aiMu, func() int64 { return s.aiGeneration })
}
func (s *LibraryStore) invalidateAISummaryGeneration() {
	if s != nil {
		doLock(&s.aiMu, func() { s.aiGeneration++; s.aiBatchKeys, s.aiManualKeys, s.aiProgress.Running = nil, nil, false })
	}
}
func (s *LibraryStore) advanceAISummaryProgress(groupKey string, success bool, lastError string) {
	doLock(&s.aiMu, func() {
		if !s.aiProgress.Running || groupKey == "" || !s.aiBatchKeys[groupKey] {
			return
		}
		delete(s.aiBatchKeys, groupKey)
		if s.aiProgress.Done+s.aiProgress.Failed < s.aiProgress.Total {
			if success {
				s.aiProgress.Done++
			} else {
				s.aiProgress.Failed++
				s.aiProgress.LastError = firstNonEmpty(trim(lastError), s.aiProgress.LastError)
			}
		}
		if s.aiProgress.Done+s.aiProgress.Failed >= s.aiProgress.Total || len(s.aiBatchKeys) == 0 {
			s.aiProgress.Running, s.aiBatchKeys = false, nil
		}
	})
}
func sanitizeAIErrorMessage(err error, apiKey string) string {
	return model.TruncateRunes(strings.Join(strings.Fields(ai.RedactAPIKey(firstNonEmpty(trim(err.Error()), "AI 标题生成失败（原因不明）"), apiKey)), " "), 500)
}
func anyMemberTitleLocked(group model.ItemGroup) bool {
	return slices.ContainsFunc(group.Members, func(m model.AssetItem) bool { return m.TitleLocked })
}
func groupAITitleStatus(group model.ItemGroup) string {
	hasPending, hasFailed, allReady := false, false, len(group.Members) > 0
	for _, m := range group.Members {
		switch strings.ToLower(trim(m.AITitleStatus)) {
		case aiTitleStatusProcessing:
			return aiTitleStatusProcessing
		case aiTitleStatusPending:
			hasPending, allReady = true, false
		case aiTitleStatusFailed:
			hasFailed, allReady = true, false
		case aiTitleStatusReady:
		default:
			allReady = false
		}
	}
	return pick(hasPending, aiTitleStatusPending, pick(hasFailed, aiTitleStatusFailed, pick(allReady, aiTitleStatusReady, "")))
}
func buildAISummaryJob(group model.ItemGroup, cfg ai.AIConfig) AISummaryJob {
	post := model.ParseGroupPost(group)
	in := ai.AISummaryInput{Platform: model.PlatformForGroup(group), AuthorName: firstNonEmpty(post.AuthorName, trim(group.Cover.ExternalAuthorName)), AuthorHandle: firstNonEmpty(post.AuthorHandle, trim(group.Cover.ExternalAuthorHandle)), Text: post.Text, QuotedAuthor: post.QuotedAuthor, QuotedText: post.QuotedText, CurrentTitle: model.DisplayTitleForGroup(group), Tags: slices.Clone(group.Cover.Tags)}
	if trim(in.Text) == "" {
		in.Text = trim(group.Cover.ExternalPostText)
		if in.Text == "" && trim(post.QuotedText) == "" && trim(post.AltText) == "" {
			in.Text = trim(group.Cover.Note)
		}
	} else if note := model.ExtractGroupUserNote(group); note != "" {
		in.Note = note
	}
	memberIDs := make([]string, len(group.Members))
	for i, m := range group.Members {
		memberIDs[i] = m.ID
	}
	return AISummaryJob{GroupKey: group.Key, ItemID: group.Cover.ID, MemberIDs: memberIDs, Model: cfg.Model, Input: in}
}
func (s *LibraryStore) readAIGroupMetas(ctx context.Context, ids []int64) (metas map[int64]map[string]any, raws map[int64]string, err error) {
	defer catchErr(&err)
	raws = mustWrap(s.readItemTextColumn(ctx, "external_meta", ids))("读取条目的外部元信息失败")
	metas = make(map[int64]map[string]any, len(ids))
	for dbID, raw := range raws {
		meta, e := decodeExistingExternalMeta(raw)
		guardf(e != nil, "条目 %s 的 %w", dbItemID(dbID), e)
		metas[dbID] = meta
	}
	return metas, raws, nil
}
func anyMetaTitleLocked(metas map[int64]map[string]any, ids []int64) bool {
	return slices.ContainsFunc(ids, func(id int64) bool { l, _ := metas[id]["title_locked"].(bool); return l })
}
func (s *LibraryStore) syncTitleLockedInMemory(group model.ItemGroup) {
	idxs := make([]int, 0, len(group.Members))
	for _, m := range group.Members {
		if idx := s.findItemIndex(m.ID); idx >= 0 {
			s.baseItems[idx].TitleLocked, idxs = true, append(idxs, idx)
		}
	}
	s.invalidateAIMetaInMemory(idxs, false)
}
func aiMetaCASGuardStatement(id int64, expected string) sqlite.Statement {
	return stmt(`INSERT INTO meta(key, value) SELECT ?, NULL WHERE NOT EXISTS (SELECT 1 FROM items WHERE id = ? AND COALESCE(external_meta, '') = ?)`, aiMetaCASGuardKey, id, expected)
}
func appendMetaCAS(stmts []sqlite.Statement, guards map[int]int64, id int64, update sqlite.Statement, expected string) []sqlite.Statement {
	guards[len(stmts)] = id
	return append(stmts, aiMetaCASGuardStatement(id, expected), update)
}
func translateMetaCASError(err error, guards map[int]int64) (error, bool) {
	var se *sqlite.Error
	if err == nil || !errors.As(err, &se) {
		return err, false
	}
	_, rest, ok := strings.Cut(err.Error(), "statement ")
	if !ok {
		return err, false
	}
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if n, convErr := strconv.Atoi(rest[:end]); convErr == nil && end > 0 && guards[n-1] > 0 {
		return fmt.Errorf("条目 %s 的外部元信息在写入期间被并发修改，已中止本次写入（未做任何改动）", dbItemID(guards[n-1])), true
	}
	return err, false
}
func (s *LibraryStore) execMetaCASTx(ctx context.Context, opLabel string, stmts []sqlite.Statement, guards map[int]int64, rawCAS bool) error {
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		if casErr, ok := translateMetaCASError(err, guards); ok {
			return pick(rawCAS, casErr, fmt.Errorf("%s失败：%w", opLabel, casErr))
		}
		return fmt.Errorf("%s失败: %w", opLabel, err)
	}
	return nil
}
func (s *LibraryStore) writeAIGroupMetaForce(group model.ItemGroup, status, modelName, aiError string, allowWhenLocked bool) (err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("写入 AI 标题状态"))
	ids := groupMemberDBIDs(group)
	guardf(len(ids) == 0, "组卡 %s 缺少已落库成员，AI 标题状态未写入", group.Key)
	var metas map[int64]map[string]any
	var raws map[int64]string
	check(s.withDB(func(ctx context.Context) error { metas, raws, err = s.readAIGroupMetas(ctx, ids); return err }))
	return s.writeAIGroupMetaWithRead(group, ids, metas, raws, status, modelName, aiError, allowWhenLocked)
}
func (s *LibraryStore) writeAIGroupMetaWithRead(group model.ItemGroup, ids []int64, metas map[int64]map[string]any, raws map[int64]string, status, modelName, aiError string, allowWhenLocked bool) (err error) {
	defer catchErr(&err)
	effStatus, effModel, effErr := status, modelName, model.TruncateRunes(trim(aiError), 500)
	if anyMetaTitleLocked(metas, ids) {
		s.syncTitleLockedInMemory(group)
		if !allowWhenLocked {
			effStatus, effModel, effErr = "", "", ""
		}
	}
	stmts, guards := make([]sqlite.Statement, 0, len(ids)*2), make(map[int]int64, len(ids))
	for _, id := range ids {
		meta := nonNilMap(metas[id])
		setOrDel(meta, "ai_title_status", effStatus)
		setOrDel(meta, "ai_title_model", effModel)
		setOrDel(meta, "ai_title_error", effErr)
		encoded := mustWrap(model.EncodeExternalMeta(meta))("写入 AI 标题状态失败（条目 %d）", id)
		stmts = appendMetaCAS(stmts, guards, id, casMetaStatement(id, encoded, raws[id]), raws[id])
	}
	check(s.withDB(func(ctx context.Context) error {
		return s.execMetaCASTx(ctx, "写入 AI 标题状态", stmts, guards, false)
	}))
	idxs := make([]int, 0, len(ids))
	for _, id := range ids {
		if idx := s.findItemIndex(dbItemID(id)); idx >= 0 {
			s.baseItems[idx].AITitleStatus, s.baseItems[idx].AITitleModel, s.baseItems[idx].AITitleError, idxs = effStatus, effModel, effErr, append(idxs, idx)
		}
	}
	s.invalidateAIMetaInMemory(idxs, false)
	if effStatus == aiTitleStatusPending {
		s.aiScanCursor = 0
	}
	return nil
}
func (s *LibraryStore) applyAIGroupTitleAndSummary(group model.ItemGroup, title, summary, modelName string, summaryOnly bool) (err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("写入 AI 标题与概要"))
	type memberRow struct {
		item model.AssetItem
		id   int64
	}
	members, ids := make([]memberRow, 0, len(group.Members)), make([]int64, 0, len(group.Members))
	for _, m := range group.Members {
		if id := itemDBID(m); id > 0 {
			members, ids = append(members, memberRow{m, id}), append(ids, id)
		}
	}
	guardf(len(members) == 0, "组卡 %s 缺少已落库成员，AI 标题与概要未写入", group.Key)
	ctx, cancel := dbCtx()
	defer cancel()
	metas, raws, e := s.readAIGroupMetas(ctx, ids)
	check(e)
	dbLocked := anyMetaTitleLocked(metas, ids)
	if dbLocked && !summaryOnly {
		s.syncTitleLockedInMemory(group)
		return fmt.Errorf("组卡 %s：%w", group.Key, errAIGroupTitleLocked)
	}
	writeTitle, trimmedSummary, trimmedModel := !summaryOnly && !dbLocked && trim(title) != "", trim(summary), trim(modelName)
	bodies, nowMs := mustWrap(s.readItemTextColumn(ctx, "body", ids))("读取条目正文失败"), s.nowFn().UnixMilli()
	stmts, guards, memberIDs := make([]sqlite.Statement, 0, len(members)*4), make(map[int]int64, len(members)), make(map[string]bool, len(members))
	for _, m := range members {
		memberIDs[dbItemID(m.id)] = true
		meta := nonNilMap(metas[m.id])
		meta["ai_title_status"] = aiTitleStatusReady
		if trimmedModel != "" {
			meta["ai_title_model"] = trimmedModel
		}
		if trimmedSummary != "" {
			meta["ai_summary"] = trimmedSummary
		}
		delete(meta, "ai_title_error")
		encoded, updated := mustWrap(model.EncodeExternalMeta(meta))("写入 AI 标题与概要状态失败（条目 %d）", m.id), m.item
		updated.Title, updated.AISummary = pick(writeTitle, title, updated.Title), firstNonEmpty(trimmedSummary, updated.AISummary)
		upd := pick(writeTitle, stmt(`UPDATE items SET name = ?, external_meta = ?, updated_at = ? WHERE id = ? AND COALESCE(external_meta, '') = ?`, title, encoded, nowMs, m.id, raws[m.id]), stmt(`UPDATE items SET external_meta = ?, updated_at = ? WHERE id = ? AND COALESCE(external_meta, '') = ?`, encoded, nowMs, m.id, raws[m.id]))
		stmts = appendFTSReplace(appendMetaCAS(stmts, guards, m.id, upd, raws[m.id]), m.id, schema.BuildItemFTSBody(updated, bodies[m.id]))
	}
	check(s.execMetaCASTx(ctx, "写入 AI 标题与概要", stmts, guards, false))
	updatedAt, idxs := time.UnixMilli(nowMs), make([]int, 0, len(memberIDs))
	for itemID := range memberIDs {
		if idx := s.findItemIndex(itemID); idx >= 0 {
			b := &s.baseItems[idx]
			b.Title, b.AISummary, b.AITitleModel, b.UpdatedAt, b.AITitleStatus, b.AITitleError = pick(writeTitle, title, b.Title), firstNonEmpty(trimmedSummary, b.AISummary), firstNonEmpty(trimmedModel, b.AITitleModel), updatedAt, aiTitleStatusReady, ""
			idxs = append(idxs, idx)
		}
	}
	s.invalidateAIMetaInMemory(idxs, true)
	return nil
}
func (s *LibraryStore) updateAIStatusRows(updates map[string]string) (err error) {
	defer catchErr(&err)
	guard(s.db == nil, "数据库连接未建立，无法整理 AI 标题状态")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows := mustWrap(s.db.Query(ctx, `SELECT id, COALESCE(external_meta, '') FROM items WHERE deleted_at IS NULL AND IFNULL(external_meta, '') LIKE '%ai_title_status%'`))("读取 AI 标题摘要队列失败")
	var stmts []sqlite.Statement
	statusByID := make(map[string]string)
	for _, row := range rows.Values {
		dbID, meta := rowInt(row, 0), map[string]any{}
		if len(row) < 2 || dbID <= 0 || (trim(rowStr(row, 1)) != "" && json.Unmarshal([]byte(trim(rowStr(row, 1))), &meta) != nil) {
			continue
		}
		cur, _ := meta["ai_title_status"].(string)
		next, hit := updates[strings.ToLower(trim(cur))]
		if !hit {
			continue
		}
		setOrDel(meta, "ai_title_status", next)
		encoded := mustWrap(model.EncodeExternalMeta(meta))("整理 AI 标题状态失败（条目 %d）", dbID)
		stmts, statusByID[dbItemID(dbID)] = append(stmts, stmt(`UPDATE items SET external_meta = ? WHERE id = ?`, encoded, dbID)), next
	}
	if len(stmts) == 0 {
		return nil
	}
	_ = mustWrap(s.db.Transaction(ctx, stmts))("整理 AI 标题状态失败")
	for i := range s.baseItems {
		if st, ok := statusByID[s.baseItems[i].ID]; ok {
			s.baseItems[i].AITitleStatus = st
		}
	}
	s.invalidateSearchCache()
	return nil
}
func (s *LibraryStore) invalidateAISettingsCache() {
	if s != nil {
		doLock(&s.aiSettingsCacheMu, func() { s.aiSettingsCacheValid = false })
	}
}
func (s *LibraryStore) loadAISettingsCached() (ai.AISettings, error) {
	if s == nil || trim(s.aiConfigPath) == "" {
		return ai.DefaultAISettings(), errAIConfigPathUnset
	}
	path := trim(s.aiConfigPath)
	if st, err := os.Stat(path); err == nil {
		var val ai.AISettings
		var hit bool
		doLock(&s.aiSettingsCacheMu, func() {
			if s.aiSettingsCacheValid && s.aiSettingsCachePath == path && s.aiSettingsCacheMod.Equal(st.ModTime()) && s.aiSettingsCacheSize == st.Size() {
				val, hit = s.aiSettingsCacheVal, true
			}
		})
		if hit {
			return val, nil
		}
	}
	settings, err := ai.LoadAISettings(path)
	if err != nil {
		s.invalidateAISettingsCache()
		return ai.DefaultAISettings(), err
	}
	if st, err := os.Stat(path); err == nil {
		doLock(&s.aiSettingsCacheMu, func() {
			s.aiSettingsCachePath, s.aiSettingsCacheMod, s.aiSettingsCacheSize, s.aiSettingsCacheVal, s.aiSettingsCacheValid = path, st.ModTime(), st.Size(), settings, true
		})
	}
	return settings, nil
}
func (s *LibraryStore) AISettings() ai.AISettings {
	if s != nil && trim(s.aiConfigPath) != "" {
		if settings, err := s.loadAISettingsCached(); err == nil {
			return settings
		}
	}
	return ai.DefaultAISettings()
}
func (s *LibraryStore) AISettingsLoadError() error {
	if s == nil || trim(s.aiConfigPath) == "" {
		return nil
	}
	_, err := s.loadAISettingsCached()
	return err
}
func (s *LibraryStore) PrepareAIRuleTrial(in ai.AIRuleTrialInput) (job ai.AIRuleTrialJob, err error) {
	defer catchErr(&err)
	check(s.requireDBReadable("准备规则试跑"))
	ai.NormalizeAIRule(&in.Rule)
	check(ai.ValidateAIRule(in.Rule))
	group, ok := s.GroupForItem(trim(in.ItemID))
	guardf(!ok, "找不到条目 %s 所在的组卡，无法试跑", in.ItemID)
	if trim(s.aiConfigPath) == "" {
		return job, errAIConfigPathUnset
	}
	cfg, providerID, e := must(ai.LoadAISettings(s.aiConfigPath)).ResolveRuleConfig(in.Rule)
	check(e)
	_ = must(ai.BuildChatCompletionsURL(cfg.BaseURL))
	summary, ids := buildAISummaryJob(group, cfg), groupMemberDBIDs(group)
	guard(len(ids) == 0, "组卡缺少已落库成员，无法试跑")
	ctx, cancel := dbCtx()
	defer cancel()
	_, rawByID, e := s.readAIGroupMetas(ctx, ids)
	check(e)
	noteByID, ocrText := mustWrap(s.readItemTextColumn(ctx, "note", ids))("读取组卡备注快照失败"), must(s.readAIRuleOCRText(ctx, ids))
	raws, noteRaws := make([]string, len(summary.MemberIDs)), make([]string, len(summary.MemberIDs))
	for i, id := range summary.MemberIDs {
		dbID := parseDBID(id)
		raws[i], noteRaws[i] = rawByID[dbID], noteByID[dbID]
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
	for _, r := range rows.Values {
		if t := trim(rowStr(r, 0)); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}
func (s *LibraryStore) RunAIRuleTrial(ctx context.Context, job ai.AIRuleTrialJob) (res ai.AIRuleTrialResult, err error) {
	defer catchErr(&err)
	res = ai.AIRuleTrialResult{RuleID: job.Rule.ID, RuleName: job.Rule.Name, ItemID: job.ItemID, GroupKey: job.GroupKey, Model: job.Model, Target: job.Rule.Output.Target, Format: job.Rule.Output.Format, InScope: job.InScope, MemberIDs: slices.Clone(job.MemberIDs), MetaRaw: slices.Clone(job.MetaRaw), Generation: job.Generation, NoteRaw: job.NoteRaw, NoteRaws: slices.Clone(job.NoteRaws)}
	check(ai.ValidateAIRule(job.Rule))
	guard(trim(job.ProviderID) == "", "规则试跑缺少模型提供方")
	cfg := must(s.resolveProviderConfig(job.ProviderID, job.Model))
	_ = must(ai.BuildChatCompletionsURL(cfg.BaseURL))
	completer, ok := s.aiClientOrDefault().(ai.AIChatCompleter)
	guard(!ok, "当前 AI 客户端不支持规则试跑")
	in := job.Input
	in.OCRText = firstNonEmpty(trim(job.OCRText), in.OCRText)
	fmtHint := firstNonEmpty(map[string]string{ai.AIRuleOutputFormatBullets: "用简洁的要点列表输出", ai.AIRuleOutputFormatMarkdown: "用清晰的 Markdown 输出"}[job.Rule.Output.Format], "用纯文本段落输出")
	sysPrompt := fmt.Sprintf("你是资产库内容整理助手。请严格按以下要求处理用户收藏的内容：%s。输出样式：%s。总字数不超过 %d 字，直接输出正文，不要寒暄或解释。", trim(job.Rule.Prompt), fmtHint, job.Rule.Output.MaxChars)
	out := trim(must(completer.CompleteChat(ctx, cfg, sysPrompt, ai.BuildAISummaryUserPrompt(in, ai.PromptRuneBudget(cfg.ContextWindow)), max(256, min(job.Rule.Output.MaxChars*2, ai.AIModelDefaultMaxOutput)))))
	if runes := []rune(out); len(runes) > job.Rule.Output.MaxChars {
		out = string(runes[:job.Rule.Output.MaxChars])
	}
	guard(out == "", "AI 返回了空内容，未生成可写入的试跑结果")
	res.Output = out
	return res, nil
}
func (s *LibraryStore) ApplyAIRuleTrial(result ai.AIRuleTrialResult) (err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("写入规则试跑结果"))
	guard(result.Generation == 0 || result.Generation != s.aiSummaryGeneration(), "配置或资产库已变化，本次试跑结果已过期，请重新试跑")
	guard(trim(result.Output) == "" || trim(result.RuleID) == "", "试跑结果为空或缺少规则 ID，未写入")
	group, ok := s.GroupForItem(result.ItemID)
	guard(!ok || group.Key != result.GroupKey, "条目所在组卡已不存在或发生变化，请重新试跑")
	switch result.Target {
	case ai.AIRuleOutputTargetMeta:
		return s.applyAIRuleMeta(group, result)
	case ai.AIRuleOutputTargetNoteAppend:
		return s.applyAIRuleNote(group, result)
	default:
		return errors.New("产出位置不合法，规则试跑结果未写入")
	}
}
func groupMemberMap(group model.ItemGroup) map[string]model.AssetItem {
	m := make(map[string]model.AssetItem, len(group.Members))
	for _, it := range group.Members {
		m[it.ID] = it
	}
	return m
}
func (s *LibraryStore) applyAIRuleMeta(group model.ItemGroup, result ai.AIRuleTrialResult) (err error) {
	defer catchErr(&err)
	guard(len(result.MemberIDs) != len(result.MetaRaw) || len(result.MemberIDs) != len(group.Members), "试跑快照与当前组卡成员不一致，请重新试跑")
	memberByID, ids, expectedRaw := groupMemberMap(group), make([]int64, 0, len(group.Members)), make(map[int64]string, len(group.Members))
	for i, itemID := range result.MemberIDs {
		_, ok := memberByID[itemID]
		guard(!ok, "试跑快照与当前组卡成员不一致，请重新试跑")
		dbID := parseDBID(itemID)
		ids, expectedRaw[dbID] = append(ids, dbID), result.MetaRaw[i]
	}
	now := s.nowFn().Format(time.RFC3339)
	return s.mutateGroupAIMeta(ids, memberByID, "写入 AI 规则产出", func(id int64, raw string, meta map[string]any) (string, bool, error) {
		if raw != expectedRaw[id] {
			return "", false, fmt.Errorf("条目 %s 的外部元信息已变化，请重新试跑", dbItemID(id))
		}
		outputs, _ := meta["ai_outputs"].(map[string]any)
		outputs = nonNilMap(outputs)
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
func (s *LibraryStore) DeleteRuleOutputForGroup(itemID, ruleID string) (err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("删除规则产出"))
	ruleID = trim(ruleID)
	guard(ruleID == "", "缺少规则 ID")
	group, ok := s.GroupForItem(trim(itemID))
	guard(!ok, "条目不存在")
	ids := groupMemberDBIDs(group)
	if len(ids) == 0 {
		return nil
	}
	return s.mutateGroupAIMeta(ids, groupMemberMap(group), "删除规则产出", func(_ int64, _ string, meta map[string]any) (string, bool, error) {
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
func (s *LibraryStore) mutateGroupAIMeta(ids []int64, memberByID map[string]model.AssetItem, opLabel string, mutate func(int64, string, map[string]any) (string, bool, error)) (err error) {
	defer catchErr(&err)
	ctx, cancel := dbCtx()
	defer cancel()
	metas, raws, e := s.readAIGroupMetas(ctx, ids)
	check(e)
	bodies, _ := s.readItemTextColumn(ctx, "body", ids)
	stmts, guards, encodedByID := make([]sqlite.Statement, 0, len(ids)*4), make(map[int]int64, len(ids)), make(map[string]string, len(ids))
	for _, id := range ids {
		encoded, changed, e := mutate(id, raws[id], nonNilMap(metas[id]))
		check(e)
		if !changed {
			continue
		}
		key := dbItemID(id)
		encodedByID[key] = encoded
		updated := memberByID[key]
		model.AttachExternalMetaFacts(&updated, encoded)
		stmts = appendFTSReplace(appendMetaCAS(stmts, guards, id, casMetaStatement(id, encoded, raws[id]), raws[id]), id, schema.BuildItemFTSBody(updated, bodies[id]))
	}
	if len(stmts) == 0 {
		return nil
	}
	check(s.execMetaCASTx(ctx, opLabel, stmts, guards, true))
	for i := range s.baseItems {
		if enc, ok := encodedByID[s.baseItems[i].ID]; ok {
			model.AttachExternalMetaFacts(&s.baseItems[i], enc)
		}
	}
	s.invalidateSearchCache()
	return nil
}
func itemHasRecoverableXPostText(m model.AssetItem, rowNote, rowBody string) bool {
	if trim(m.ExternalPostText) != "" {
		return true
	}
	src := firstNonEmpty(trim(m.Note), trim(rowNote), trim(rowBody))
	if src == "" || strings.HasPrefix(src, "--- AI · ") {
		return false
	}
	m.Note = src
	txt := trim(model.ParseExternalPost(m).Text)
	return txt != "" && !strings.HasPrefix(txt, "--- AI · ")
}
func appendNoteCASUpdateStmts(stmts []sqlite.Statement, guardKey string, dbID int64, updated *model.AssetItem, newNote, encodedMeta string, metaChanged bool, rowNote, rowBody, rowMeta string, nowMs int64) []sqlite.Statement {
	ftsBody, isPlainNote := rowBody, updated.Kind == model.AssetKindNote && !model.IsXPostItem(*updated)
	if isPlainNote {
		updated.BodyRuneCount, updated.BodyBytes, ftsBody = utf8.RuneCountInString(newNote), len(newNote), newNote
	}
	stmts = append(stmts, stmt(`INSERT INTO meta(key, value) SELECT ?, NULL WHERE NOT EXISTS (SELECT 1 FROM items WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?)`, guardKey, dbID, rowNote, rowMeta))
	switch {
	case metaChanged:
		stmts = append(stmts, stmt(`UPDATE items SET note = ?, external_meta = ?, updated_at = ? WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?`, newNote, encodedMeta, nowMs, dbID, rowNote, rowMeta))
	case isPlainNote:
		stmts = append(stmts, stmt(`UPDATE items SET note = ?, body = ?, updated_at = ? WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?`, newNote, newNote, nowMs, dbID, rowNote, rowMeta))
	default:
		stmts = append(stmts, stmt(`UPDATE items SET note = ?, updated_at = ? WHERE id = ? AND COALESCE(note, '') = ? AND COALESCE(external_meta, '') = ?`, newNote, nowMs, dbID, rowNote, rowMeta))
	}
	return appendFTSReplace(stmts, dbID, schema.BuildItemFTSBody(*updated, ftsBody))
}
func (s *LibraryStore) applyAIRuleNote(group model.ItemGroup, result ai.AIRuleTrialResult) (err error) {
	defer catchErr(&err)
	guard(len(result.MemberIDs) != len(result.MetaRaw) || len(result.MemberIDs) != len(group.Members), "试跑快照与当前组卡成员不一致，请重新试跑")
	memberByID, ids, expectedNotes := groupMemberMap(group), make([]int64, 0, len(result.MemberIDs)), make([]string, len(result.MemberIDs))
	for i, itemID := range result.MemberIDs {
		_, ok := memberByID[itemID]
		guard(!ok, "试跑快照与当前组卡成员不一致，请重新试跑")
		ids, expectedNotes[i] = append(ids, parseDBID(itemID)), pick(i < len(result.NoteRaws), func() string {
			if i < len(result.NoteRaws) {
				return result.NoteRaws[i]
			}
			return ""
		}(), result.NoteRaw)
	}
	ctx, cancel := dbCtx()
	defer cancel()
	ph, args := inPlaceholdersArgs(ids)
	rows, e := s.db.Query(ctx, `SELECT id, COALESCE(note, ''), COALESCE(body, ''), COALESCE(external_meta, '') FROM items WHERE id IN (`+ph+`)`, args...)
	guard(e != nil || len(rows.Values) != len(ids), "读取组卡备注失败，规则试跑结果未写入")
	type dbNoteRow struct{ note, body, meta string }
	dbRows := make(map[int64]dbNoteRow, len(rows.Values))
	for _, r := range rows.Values {
		if id := rowInt(r, 0); len(r) >= 4 && id > 0 {
			dbRows[id] = dbNoteRow{rowStr(r, 1), rowStr(r, 2), rowStr(r, 3)}
		}
	}
	baseNote := strings.TrimRight(dbRows[itemDBID(group.Cover)].note, " \t\r\n")
	if model.IsXPostGroup(group) {
		guard(!slices.ContainsFunc(group.Members, func(m model.AssetItem) bool {
			r := dbRows[itemDBID(m)]
			return itemHasRecoverableXPostText(m, r.note, r.body)
		}), "该 X 帖子没有可保全的原帖正文，不支持「追加到备注」（避免误作原帖正文），请改用「写入条目元信息」")
		baseNote = trim(model.ExtractGroupUserNote(group))
	}
	newNote, legacyGroupPost, nowMs := appendAIActionNote(baseNote, "--- AI · "+trim(result.RuleName)+" ---\n"+trim(result.Output)), model.ParseGroupPost(group), s.nowFn().UnixMilli()
	stmts, updatedByID := make([]sqlite.Statement, 0, len(ids)*5), make(map[string]model.AssetItem, len(ids))
	for i, itemID := range result.MemberIDs {
		id := ids[i]
		row, exists := dbRows[id]
		guardf(!exists, "条目 %s 已不存在，规则试跑结果未写入", itemID)
		guard(row.note != expectedNotes[i], "备注在试跑期间已修改，请重新试跑后再写入")
		guardf(row.meta != result.MetaRaw[i], "条目 %s 的外部元信息已变化，请重新试跑", itemID)
		updated := memberByID[itemID]
		encodedMeta, metaChanged, e := preserveLegacyXPostMeta(&updated, row.note, row.body, row.meta, legacyGroupPost)
		check(e)
		updated.Note, updated.UpdatedAt = newNote, time.UnixMilli(nowMs)
		stmts = appendNoteCASUpdateStmts(append(stmts, aiMetaCASGuardStatement(id, row.meta)), "assetry-ai-note-cas-guard", id, &updated, newNote, encodedMeta, metaChanged, row.note, row.body, row.meta, nowMs)
		updatedByID[updated.ID] = updated
	}
	_ = mustWrap(s.db.Transaction(ctx, stmts))("备注已变化或数据库写入失败，规则试跑结果未写入")
	for i := range s.baseItems {
		if u, ok := updatedByID[s.baseItems[i].ID]; ok {
			b := &s.baseItems[i]
			b.Note, b.UpdatedAt, b.ExternalPostText, b.ExternalAuthorName, b.ExternalAuthorHandle, b.ExternalQuotedAuthor, b.ExternalQuotedText, b.ExternalQuotedURL, b.BodyRuneCount, b.BodyBytes = u.Note, u.UpdatedAt, u.ExternalPostText, u.ExternalAuthorName, u.ExternalAuthorHandle, u.ExternalQuotedAuthor, u.ExternalQuotedText, u.ExternalQuotedURL, u.BodyRuneCount, u.BodyBytes
		}
	}
	s.invalidateSearchCache()
	return nil
}
func preserveLegacyXPostMeta(updated *model.AssetItem, rowNote, rowBody, rowMeta string, legacyGroupPost model.ExternalPostContent) (enc string, changed bool, err error) {
	defer catchErr(&err)
	if !model.IsXPostItem(*updated) || trim(updated.ExternalPostText) != "" {
		return rowMeta, false, nil
	}
	src := firstNonEmpty(trim(updated.Note), trim(rowNote), trim(rowBody))
	if src == "" || strings.HasPrefix(src, "--- AI · ") {
		return rowMeta, false, nil
	}
	updated.Note = firstNonEmpty(trim(updated.Note), src)
	legacy := model.ParseExternalPost(*updated)
	if trim(legacy.Text) == "" {
		legacy = legacyGroupPost
	}
	if txt := trim(legacy.Text); txt == "" || strings.HasPrefix(txt, "--- AI · ") {
		return rowMeta, false, nil
	}
	updated.ExternalPostText, updated.ExternalAuthorName, updated.ExternalAuthorHandle, updated.ExternalQuotedAuthor, updated.ExternalQuotedText, updated.ExternalQuotedURL = legacy.Text, firstNonEmpty(updated.ExternalAuthorName, legacy.AuthorName), firstNonEmpty(updated.ExternalAuthorHandle, legacy.AuthorHandle), firstNonEmpty(updated.ExternalQuotedAuthor, legacy.QuotedAuthor), firstNonEmpty(updated.ExternalQuotedText, legacy.QuotedText), firstNonEmpty(updated.ExternalQuotedURL, legacy.QuotedURL)
	meta := mustWrap(decodeExistingExternalMeta(rowMeta))("条目 %s 的外部元信息损坏，规则试跑结果未写入", updated.ID)
	if !applyLegacyXPostToMeta(meta, *updated) {
		return rowMeta, false, nil
	}
	rawBytes := mustWrap(json.Marshal(meta))("序列化旧库 X 帖子保全元信息失败")
	guardf(len(rawBytes) > model.ExternalMetaMaxBytes, "%w：条目 %s", ai.ErrAIRuleOutputTooLarge, updated.ID)
	return string(rawBytes), true, nil
}
func (s *LibraryStore) RuleOutputForItem(itemID, ruleID string) (text, modelName string, ok bool) {
	if s == nil || s.db == nil || trim(itemID) == "" || trim(ruleID) == "" {
		return "", "", false
	}
	group, found := s.GroupForItem(itemID)
	if !found {
		return "", "", false
	}
	rows, err := s.dbQuery(`SELECT COALESCE(external_meta, '') FROM items WHERE id = ?`, itemDBID(group.Cover))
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
func (s *LibraryStore) resolveAIActionItem(itemID string) (model.AssetItem, error) {
	key := trim(itemID)
	if key == "" {
		return model.AssetItem{}, errors.New("缺少条目标识，无法执行 AI 动作")
	}
	if item, ok := s.ItemByID(key); ok {
		return item, nil
	}
	if item, ok := s.ItemByUID(key); ok {
		return item, nil
	}
	return model.AssetItem{}, fmt.Errorf("找不到条目: %s", itemID)
}
func (s *LibraryStore) PrepareAIActionInput(itemID, selection string) (out AIActionInput, err error) {
	defer catchErr(&err)
	guard(s == nil, "资产库尚未初始化，无法准备 AI 动作输入")
	item := must(s.resolveAIActionItem(itemID))
	out = AIActionInput{ItemID: item.ID, Title: item.Title, CurrentNote: item.Note}
	if sel := trim(selection); sel != "" {
		out.Text = sel
		return out, nil
	}
	members := []model.AssetItem{item}
	if g, ok := s.GroupForItem(item.ID); ok && len(g.Members) > 0 {
		members = g.Members
	}
	var bodies map[int64]string
	if s.db != nil {
		if dbIDs := groupMemberDBIDs(model.ItemGroup{Members: members}); len(dbIDs) > 0 {
			_ = s.withDB(func(ctx context.Context) error { bodies, _ = s.readItemTextColumn(ctx, "body", dbIDs); return nil })
		}
	}
	var blocks []string
	for _, m := range members {
		var parts []string
		add := func(p, v string) {
			if t := trim(v); t != "" {
				parts = append(parts, p+t)
			}
		}
		add("标题：", m.Title)
		add("正文：", m.ExternalPostText)
		if bodies != nil && trim(bodies[itemDBID(m)]) != trim(m.ExternalPostText) {
			add("文档正文：", bodies[itemDBID(m)])
		}
		add("图片文字：", m.OCR.ExtractedText())
		add("备注：", m.Note)
		if len(parts) > 0 {
			blocks = append(blocks, strings.Join(parts, "\n"))
		}
	}
	out.Text = strings.Join(blocks, "\n\n")
	return out, nil
}
func (s *LibraryStore) AIActionConfig(action string) (ai.AIConfig, error) {
	if s == nil {
		return ai.DefaultAIConfig(), errors.New("资产库尚未初始化，无法解析 AI 模型配置")
	}
	return s.AISettings().ResolveActionConfig(action)
}
func (s *LibraryStore) RunAIActionWithConfig(ctx context.Context, cfg ai.AIConfig, action, text, targetLang string) (ai.AIActionResult, error) {
	var c ai.AIChatCompleter = ai.OpenAICompatClient{}
	if s != nil {
		if cc, ok := s.aiClientOrDefault().(ai.AIChatCompleter); ok {
			c = cc
		}
	}
	return ai.RunAIAction(ctx, c, cfg, ai.AIActionRequest{Action: action, Input: text, TargetLang: targetLang})
}
func (s *LibraryStore) RunAIAction(ctx context.Context, action, text, targetLang string) (ai.AIActionResult, error) {
	cfg, err := s.AIActionConfig(action)
	if err != nil {
		return ai.AIActionResult{}, err
	}
	return s.RunAIActionWithConfig(ctx, cfg, action, text, targetLang)
}
func appendAIActionNote(existing, content string) string {
	return pick(trim(existing) == "", trim(content), strings.TrimRight(existing, " \t\r\n")+"\n\n"+trim(content))
}
func (s *LibraryStore) ApplyAIActionNote(itemID, content, expectedNote string) (err error) {
	defer catchErr(&err)
	guard(trim(content) == "", "AI 产出为空，未写入备注")
	check(s.requireDBWritable("将 AI 产出写入备注"))
	item := must(s.resolveAIActionItem(itemID))
	check(s.checkItemMetadataWritable(item))
	guardf(item.Note != expectedNote, "%w：条目当前备注已变更，请重新生成并预览后再确认追加", ErrAIActionNoteConflict)
	idx, dbID := s.findItemIndex(item.ID), itemDBID(item)
	guardf(idx < 0 || dbID <= 0, "条目 %s 不存在或未落库，AI 产出未写入备注", item.ID)
	rows := mustWrap(s.dbQuery(`SELECT COALESCE(note, ''), COALESCE(body, ''), COALESCE(external_meta, '') FROM items WHERE id = ? AND deleted_at IS NULL`, dbID))("读取条目当前备注失败")
	guardf(len(rows.Values) == 0 || len(rows.Values[0]) < 3, "条目 %s 已不存在，AI 产出未写入备注", item.ID)
	rowNote, rowBody, rowMeta := rowStr(rows.Values[0], 0), rowStr(rows.Values[0], 1), rowStr(rows.Values[0], 2)
	guardf(rowNote != expectedNote, "%w：条目当前备注已在数据库中变更，请重新生成并预览后再确认追加", ErrAIActionNoteConflict)
	candidate, baseNote, encodedMeta, metaChanged := cloneItem(s.baseItems[idx]), rowNote, rowMeta, false
	if model.IsXPostItem(candidate) {
		guard(!itemHasRecoverableXPostText(candidate, rowNote, rowBody), "该 X 帖子没有可保全的原帖正文，不支持「追加到备注」（避免误作原帖正文），请改用「另存为 Markdown」")
		var legacyGroupPost model.ExternalPostContent
		if g, ok := s.GroupForItem(candidate.ID); ok {
			legacyGroupPost = model.ParseGroupPost(g)
		}
		var e error
		encodedMeta, metaChanged, e = preserveLegacyXPostMeta(&candidate, rowNote, rowBody, rowMeta, legacyGroupPost)
		check(e)
		baseNote = trim(model.ExtractUserPostNote(candidate, model.ParseExternalPost(candidate)))
	}
	newNote, now := appendAIActionNote(baseNote, content), s.triageNow()
	candidate.Note, candidate.UpdatedAt = newNote, now
	if _, err := s.dbTx(appendNoteCASUpdateStmts(nil, "assetry-ai-action-note-cas-guard", dbID, &candidate, newNote, encodedMeta, metaChanged, rowNote, rowBody, rowMeta, now.UnixMilli())); err != nil {
		guardf(strings.Contains(err.Error(), "NOT NULL"), "%w：写入期间备注已变更，请重试", ErrAIActionNoteConflict)
		return fmt.Errorf("写入 AI 产出到备注失败: %w", err)
	}
	s.baseItems[idx] = candidate
	s.bumpItemRevision(candidate.ID)
	s.invalidateSearchCache()
	return nil
}
func (s *LibraryStore) SaveAIActionMarkdown(itemID, title, content, targetMountUID string) (created model.AssetItem, err error) {
	defer catchErr(&err)
	guard(trim(content) == "", "AI 产出为空，未另存 Markdown")
	source := must(s.resolveAIActionItem(itemID))
	created = must(s.CreateNoteFromSource(source.ID, trim(targetMountUID), firstNonEmpty(trim(title), firstNonEmpty(trim(source.Title), "未命名资料")+"（AI 派生）"), content))
	s.bumpItemRevision(created.ID)
	return created, nil
}
func casMetaStatement(id int64, encoded, rawMeta string) sqlite.Statement {
	return stmt(`UPDATE items SET external_meta = ? WHERE id = ? AND COALESCE(external_meta, '') = ?`, encoded, id, rawMeta)
}
func (s *LibraryStore) applyAIGroupTitle(group model.ItemGroup, title, modelName string) error {
	return s.applyAIGroupTitleAndSummary(group, title, "", modelName, false)
}
