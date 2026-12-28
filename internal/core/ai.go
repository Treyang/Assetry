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
	"os"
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

func (s *LibraryStore) requireDBReadable(action string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("数据库连接未建立，无法%s", action)
	}
	if s.IsLibraryDisconnected {
		return fmt.Errorf("当前库路径已失联，无法%s", action)
	}
	return nil
}
func (s *LibraryStore) requireDBWritable(action string) error {
	if err := s.requireDBReadable(action); err != nil {
		return err
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前库处于只读保护模式，无法%s", action)
	}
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
	rows, err := s.db.Query(ctx, `SELECT id, COALESCE(`+col+`, '') FROM items WHERE id IN (`+ph+`)`, args...)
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
		s.aiConfigPath = strings.TrimSpace(path)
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
func (s *LibraryStore) aiTitleConfigState() (ai.AIConfig, string, error) {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return ai.DefaultAIConfig(), "", errAIConfigPathUnset
	}
	settings, err := s.loadAISettingsCached()
	if err != nil {
		return ai.DefaultAIConfig(), "", err
	}
	cfg, err := settings.ResolveFeature(ai.AIFeatureTitleSummary)
	return cfg, strings.TrimSpace(settings.Features[ai.AIFeatureTitleSummary].ProviderID), err
}
func (s *LibraryStore) AIConfig() ai.AIConfig {
	if cfg, _, err := s.aiTitleConfigState(); err == nil {
		return cfg
	}
	return ai.DefaultAIConfig()
}
func (s *LibraryStore) saveAIConfigFile(save func(string) error) error {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return errAIConfigPathUnset
	}
	s.aiConfigMu.Lock()
	err := save(strings.TrimSpace(s.aiConfigPath))
	s.aiConfigMu.Unlock()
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
func (s *LibraryStore) TestAIConnection(ctx context.Context, cfg ai.AIConfig) (string, error) {
	norm := ai.NormalizeAIConfig(cfg)
	if _, err := ai.BuildChatCompletionsURL(norm.BaseURL); err != nil {
		return "", err
	}
	if norm.Model == "" {
		return "", fmt.Errorf("模型名称为空：请填写模型名，例如 qwen2.5:7b 或 gpt-4o-mini")
	}
	return s.aiClientOrDefault().TestConnection(ctx, norm)
}
func (s *LibraryStore) TestAIProvider(ctx context.Context, p ai.AIProvider, modelName string) (string, error) {
	return s.TestAIConnection(ctx, ai.AIConfig{Enabled: true, BaseURL: p.BaseURL, Model: modelName, APIKey: p.APIKey, TimeoutSec: p.TimeoutSec})
}
func (s *LibraryStore) FetchAIModels(ctx context.Context, p ai.AIProvider) ([]string, error) {
	if _, err := ai.BuildModelsURL(p.BaseURL); err != nil {
		return nil, err
	}
	lister, ok := s.aiClientOrDefault().(ai.AIModelLister)
	if !ok {
		return nil, fmt.Errorf("当前 AI 客户端不支持拉取模型列表")
	}
	models, err := lister.ListModels(ctx, ai.NormalizeAIConfig(ai.AIConfig{Enabled: true, BaseURL: p.BaseURL, APIKey: p.APIKey, TimeoutSec: p.TimeoutSec}))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(s.aiConfigPath) != "" && strings.TrimSpace(p.ID) != "" {
		s.aiConfigMu.Lock()
		defer s.aiConfigMu.Unlock()
		if err := ai.UpdateProviderModelCache(s.aiConfigPath, p.ID, p.BaseURL, models, s.nowFn().Unix()); err != nil {
			return nil, err
		}
		s.invalidateAISettingsCache()
	}
	return models, nil
}
func (s *LibraryStore) AISummaryContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), time.Duration(ai.NormalizeAIConfig(s.AIConfig()).TimeoutSec)*time.Second)
}
func validateAIConfigForUse(cfg ai.AIConfig) error {
	if !cfg.Enabled {
		return fmt.Errorf("AI 标题摘要未开启：请在设置里打开开关")
	}
	if _, err := ai.BuildChatCompletionsURL(cfg.BaseURL); err != nil {
		return err
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return fmt.Errorf("AI 模型名称为空：请填写模型名，例如 qwen2.5:7b 或 gpt-4o-mini")
	}
	return nil
}
func (s *LibraryStore) tryClaimAISummaryGroup(group model.ItemGroup, cfg ai.AIConfig, providerID string, isManual bool) (AISummaryJob, bool, error) {
	lockedInMem := anyMemberTitleLocked(group)
	if strings.ToLower(groupAITitleStatus(group)) != aiTitleStatusPending || (!model.IsCollectionGroup(group) && !isManual) || (lockedInMem && !isManual) {
		return AISummaryJob{}, false, nil
	}
	ids := groupMemberDBIDs(group)
	var metas map[int64]map[string]any
	var raws map[int64]string
	locked := false
	if len(ids) > 0 {
		if err := s.withDB(func(ctx context.Context) error {
			var err error
			metas, raws, err = s.readAIGroupMetas(ctx, ids)
			return err
		}); err != nil {
			return AISummaryJob{}, false, err
		}
		if locked = anyMetaTitleLocked(metas, ids); locked {
			s.syncTitleLockedInMemory(group)
		}
	}
	if (locked || lockedInMem) && !isManual {
		return AISummaryJob{}, false, nil
	}
	job := buildAISummaryJob(group, cfg)
	job.ProviderID, job.Generation, job.SummaryOnly = providerID, s.aiSummaryGeneration(), locked || lockedInMem
	if len(ids) > 0 {
		ocrCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if ocrText, err := s.readAIRuleOCRText(ocrCtx, ids); err == nil && strings.TrimSpace(ocrText) != "" {
			job.Input.OCRText = ocrText
		}
		cancel()
	}
	var err error
	if len(ids) > 0 && metas != nil {
		err = s.writeAIGroupMetaWithRead(group, ids, metas, raws, aiTitleStatusProcessing, "", "", isManual)
	} else {
		err = s.writeAIGroupMetaForce(group, aiTitleStatusProcessing, "", "", isManual)
	}
	if err != nil {
		return AISummaryJob{}, false, err
	}
	return job, true, nil
}
func (s *LibraryStore) NextAISummaryJob() (AISummaryJob, bool, error) {
	if err := s.requireDBWritable("领取 AI 标题摘要任务"); err != nil {
		return AISummaryJob{}, false, err
	}
	cfg, providerID, err := s.aiTitleConfigState()
	if err != nil {
		if errors.Is(err, errAIConfigPathUnset) {
			return AISummaryJob{}, false, nil
		}
		return AISummaryJob{}, false, fmt.Errorf("读取 AI 配置失败（未发起任何网络请求）: %w", err)
	}
	if validateAIConfigForUse(cfg) != nil {
		return AISummaryJob{}, false, nil
	}
	var batch, manual map[string]bool
	s.aiMu.Lock()
	if s.aiProgress.Running && len(s.aiBatchKeys) > 0 {
		batch = make(map[string]bool, len(s.aiBatchKeys))
		for k, v := range s.aiBatchKeys {
			batch[k] = v
		}
	}
	if len(s.aiManualKeys) > 0 {
		manual = make(map[string]bool, len(s.aiManualKeys))
		for k, v := range s.aiManualKeys {
			manual[k] = v
		}
	}
	s.aiMu.Unlock()
	if len(batch) == 0 && len(manual) == 0 && s.aiEmptyScanValid && s.aiEmptyScanRev == s.searchRevision {
		return AISummaryJob{}, false, nil
	}
	groups := s.ReadGroupsView()
	if len(groups) == 0 {
		s.aiScanCursor, s.aiEmptyScanValid, s.aiEmptyScanRev = 0, true, s.searchRevision
		return AISummaryJob{}, false, nil
	}
	if len(batch) > 0 {
		idxs := make([]int, 0, len(batch))
		for k := range batch {
			if gi, ok := s.groupIndexByKey[k]; ok && gi >= 0 && gi < len(groups) {
				idxs = append(idxs, gi)
			}
		}
		sort.Ints(idxs)
		for _, gi := range idxs {
			if job, ok, err := s.tryClaimAISummaryGroup(groups[gi], cfg, providerID, manual[groups[gi].Key]); err != nil || ok {
				return job, ok, err
			}
		}
	}
	n, start := len(groups), s.aiScanCursor
	if start < 0 || start >= n {
		start = 0
	}
	for step := 0; step < n; step++ {
		i := (start + step) % n
		g := groups[i]
		if len(batch) > 0 && batch[g.Key] {
			continue
		}
		if job, ok, err := s.tryClaimAISummaryGroup(g, cfg, providerID, manual[g.Key]); err != nil {
			return AISummaryJob{}, false, err
		} else if ok {
			s.aiScanCursor = (i + 1) % n
			return job, true, nil
		}
	}
	s.aiScanCursor = 0
	if len(batch) == 0 && len(manual) == 0 {
		s.aiEmptyScanValid, s.aiEmptyScanRev = true, s.searchRevision
	}
	return AISummaryJob{}, false, nil
}
func (s *LibraryStore) resolveProviderConfig(providerID, modelName string) (ai.AIConfig, error) {
	settings, err := s.loadAISettingsCached()
	if err != nil {
		return ai.AIConfig{}, err
	}
	p, found := settings.ResolveProvider(providerID)
	if !found {
		return ai.AIConfig{}, fmt.Errorf("绑定的模型提供方 %s 不存在，请重新保存配置", providerID)
	}
	cfg := ai.AIConfig{Enabled: true, BaseURL: p.BaseURL, Model: modelName, APIKey: p.APIKey, TimeoutSec: p.TimeoutSec}
	if em, ok := p.FindEnabledModel(modelName); ok {
		cfg.ContextWindow, cfg.MaxOutputTokens, cfg.ReasoningEffort, cfg.Temperature = em.ContextWindow, em.MaxOutputTokens, em.ReasoningEffort, em.Temperature
	}
	return ai.NormalizeAIConfig(cfg), nil
}
func (s *LibraryStore) RunAISummaryJobFull(ctx context.Context, job AISummaryJob) (ai.AISummaryOutput, error) {
	cfg, _, err := s.aiTitleConfigState()
	if err != nil {
		return ai.AISummaryOutput{}, fmt.Errorf("读取 AI 配置失败（未发起任何网络请求）: %w", err)
	}
	if pid := strings.TrimSpace(job.ProviderID); pid != "" {
		if err := validateAIConfigForUse(cfg); err != nil {
			return ai.AISummaryOutput{}, err
		}
		if cfg, err = s.resolveProviderConfig(pid, job.Model); err != nil {
			return ai.AISummaryOutput{}, err
		}
	}
	if err := validateAIConfigForUse(cfg); err != nil {
		return ai.AISummaryOutput{}, err
	}
	if m := strings.TrimSpace(job.Model); m != "" {
		cfg.Model = m
	}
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
	abandon := func(reason string) error {
		s.resetAIProcessingInMemory(job, reason)
		return errors.New(reason)
	}
	if err := s.requireDBWritable("写入 AI 标题与概要结果"); err != nil {
		return abandon(err.Error())
	}
	if strings.TrimSpace(job.ItemID) == "" {
		return abandon("AI 标题与概要结果缺少条目 id，无法回写")
	}
	s.aiMu.Lock()
	delete(s.aiManualKeys, job.GroupKey)
	s.aiMu.Unlock()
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
	newTitle, newSummary := strings.TrimSpace(out.Title), strings.TrimSpace(out.Summary)
	if newTitle == "" && newSummary == "" {
		return failGroup("AI 返回了空内容，已保留原标题与概要")
	}
	if err := s.applyAIGroupTitleAndSummary(group, newTitle, newSummary, firstNonEmpty(strings.TrimSpace(job.Model), s.AIConfig().Model), job.SummaryOnly); err != nil {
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
func (s *LibraryStore) EnqueueGroupAISummary(itemID string, force bool) error {
	if err := s.requireDBWritable("排队生成概要"); err != nil {
		return err
	}
	if cfg, _, err := s.aiTitleConfigState(); err != nil {
		return err
	} else if err := validateAIConfigForUse(cfg); err != nil {
		return err
	}
	group, ok := s.GroupForItem(strings.TrimSpace(itemID))
	if !ok {
		return fmt.Errorf("找不到要生成概要的条目")
	}
	if !force && !model.IsCollectionGroup(group) {
		return fmt.Errorf("当前条目不属于收藏夹，无法自动排队")
	}
	if strings.TrimSpace(group.Key) != "" {
		s.aiMu.Lock()
		if s.aiManualKeys == nil {
			s.aiManualKeys = make(map[string]bool)
		}
		s.aiManualKeys[group.Key] = true
		s.aiMu.Unlock()
	}
	return s.writeAIGroupMetaForce(group, aiTitleStatusPending, "", "", true)
}
func (s *LibraryStore) resetAIProcessingInMemory(job AISummaryJob, reason string) {
	seen, idxs := make(map[string]bool, len(job.MemberIDs)+1), []int(nil)
	for _, id := range append([]string{job.ItemID}, job.MemberIDs...) {
		if t := strings.TrimSpace(id); t != "" && !seen[t] {
			seen[t] = true
			if idx := s.findItemIndex(t); idx >= 0 && strings.EqualFold(strings.TrimSpace(s.baseItems[idx].AITitleStatus), aiTitleStatusProcessing) {
				s.baseItems[idx].AITitleStatus = ""
				idxs = append(idxs, idx)
			}
		}
	}
	s.invalidateAIMetaInMemory(idxs, false)
	s.aiMu.Lock()
	s.aiProgress.Running = false
	if t := strings.TrimSpace(reason); t != "" {
		s.aiProgress.LastError = t
	}
	s.aiMu.Unlock()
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
		if t := strings.TrimSpace(id); t != "" {
			want[t] = true
		}
	}
	for _, group := range s.ReadGroupsView() {
		if !model.IsCollectionGroup(group) || anyMemberTitleLocked(group) || collectionGroupAISummary(group) != "" {
			continue
		}
		hit := false
		for _, m := range group.Members {
			if want[m.ID] {
				hit = true
				break
			}
		}
		if st := strings.ToLower(groupAITitleStatus(group)); !hit || st == aiTitleStatusReady || st == aiTitleStatusPending || st == aiTitleStatusProcessing {
			continue
		}
		if err := s.writeAIGroupMetaForce(group, aiTitleStatusPending, "", "", false); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("AI 标题摘要排队失败：%v", err))
		}
	}
}
func (s *LibraryStore) StartAISummaryBackfill() (AISummaryProgress, error) {
	if err := s.requireDBWritable("补生成 AI 标题"); err != nil {
		return AISummaryProgress{}, err
	}
	if cfg, _, err := s.aiTitleConfigState(); err != nil {
		return AISummaryProgress{}, fmt.Errorf("读取 AI 配置失败（未发起任何网络请求）: %w", err)
	} else if err := validateAIConfigForUse(cfg); err != nil {
		return AISummaryProgress{}, err
	}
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
			if err := s.writeAIGroupMetaForce(g, aiTitleStatusPending, "", "", false); err != nil {
				return AISummaryProgress{}, err
			}
		}
	}
	s.aiMu.Lock()
	s.aiBatchKeys, s.aiProgress = batchKeys, AISummaryProgress{Running: len(batchKeys) > 0, Total: len(batchKeys)}
	s.aiMu.Unlock()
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
	s.aiMu.Lock()
	defer s.aiMu.Unlock()
	return s.aiProgress
}
func (s *LibraryStore) ResetInterruptedAISummary() error {
	if err := s.requireDBWritable("重置 AI 标题摘要队列"); err != nil {
		return err
	}
	s.invalidateAISummaryGeneration()
	return s.updateAIStatusRows(map[string]string{aiTitleStatusProcessing: aiTitleStatusPending})
}
func (s *LibraryStore) aiSummaryGeneration() int64 {
	s.aiMu.Lock()
	defer s.aiMu.Unlock()
	return s.aiGeneration
}
func (s *LibraryStore) invalidateAISummaryGeneration() {
	if s == nil {
		return
	}
	s.aiMu.Lock()
	s.aiGeneration++
	s.aiBatchKeys, s.aiManualKeys, s.aiProgress.Running = nil, nil, false
	s.aiMu.Unlock()
}
func (s *LibraryStore) advanceAISummaryProgress(groupKey string, success bool, lastError string) {
	s.aiMu.Lock()
	defer s.aiMu.Unlock()
	if !s.aiProgress.Running || groupKey == "" || !s.aiBatchKeys[groupKey] {
		return
	}
	delete(s.aiBatchKeys, groupKey)
	if s.aiProgress.Done+s.aiProgress.Failed < s.aiProgress.Total {
		if success {
			s.aiProgress.Done++
		} else {
			s.aiProgress.Failed++
			if t := strings.TrimSpace(lastError); t != "" {
				s.aiProgress.LastError = t
			}
		}
	}
	if s.aiProgress.Done+s.aiProgress.Failed >= s.aiProgress.Total || len(s.aiBatchKeys) == 0 {
		s.aiProgress.Running, s.aiBatchKeys = false, nil
	}
}
func sanitizeAIErrorMessage(err error, apiKey string) string {
	return model.TruncateRunes(strings.Join(strings.Fields(ai.RedactAPIKey(firstNonEmpty(strings.TrimSpace(err.Error()), "AI 标题生成失败（原因不明）"), apiKey)), " "), 500)
}
func anyMemberTitleLocked(group model.ItemGroup) bool {
	for _, m := range group.Members {
		if m.TitleLocked {
			return true
		}
	}
	return false
}
func groupAITitleStatus(group model.ItemGroup) string {
	hasPending, hasFailed, allReady := false, false, len(group.Members) > 0
	for _, m := range group.Members {
		switch strings.ToLower(strings.TrimSpace(m.AITitleStatus)) {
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
	switch {
	case hasPending:
		return aiTitleStatusPending
	case hasFailed:
		return aiTitleStatusFailed
	case allReady:
		return aiTitleStatusReady
	default:
		return ""
	}
}
func buildAISummaryJob(group model.ItemGroup, cfg ai.AIConfig) AISummaryJob {
	post := model.ParseGroupPost(group)
	in := ai.AISummaryInput{Platform: model.PlatformForGroup(group), AuthorName: firstNonEmpty(post.AuthorName, strings.TrimSpace(group.Cover.ExternalAuthorName)), AuthorHandle: firstNonEmpty(post.AuthorHandle, strings.TrimSpace(group.Cover.ExternalAuthorHandle)), Text: post.Text, QuotedAuthor: post.QuotedAuthor, QuotedText: post.QuotedText, CurrentTitle: model.DisplayTitleForGroup(group), Tags: append([]string(nil), group.Cover.Tags...)}
	if strings.TrimSpace(in.Text) == "" {
		in.Text = strings.TrimSpace(group.Cover.ExternalPostText)
		if in.Text == "" && strings.TrimSpace(post.QuotedText) == "" && strings.TrimSpace(post.AltText) == "" {
			in.Text = strings.TrimSpace(group.Cover.Note)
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
func (s *LibraryStore) readAIGroupMetas(ctx context.Context, ids []int64) (map[int64]map[string]any, map[int64]string, error) {
	raws, err := s.readItemTextColumn(ctx, "external_meta", ids)
	if err != nil {
		return nil, nil, fmt.Errorf("读取条目的外部元信息失败: %w", err)
	}
	metas := make(map[int64]map[string]any, len(ids))
	for dbID, raw := range raws {
		meta, err := decodeExistingExternalMeta(raw)
		if err != nil {
			return nil, nil, fmt.Errorf("条目 %s 的 %w", dbItemID(dbID), err)
		}
		metas[dbID] = meta
	}
	return metas, raws, nil
}
func anyMetaTitleLocked(metas map[int64]map[string]any, ids []int64) bool {
	for _, id := range ids {
		if locked, _ := metas[id]["title_locked"].(bool); locked {
			return true
		}
	}
	return false
}
func (s *LibraryStore) syncTitleLockedInMemory(group model.ItemGroup) {
	idxs := make([]int, 0, len(group.Members))
	for _, m := range group.Members {
		if idx := s.findItemIndex(m.ID); idx >= 0 {
			s.baseItems[idx].TitleLocked = true
			idxs = append(idxs, idx)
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
	msg := err.Error()
	pos := strings.Index(msg, "statement ")
	if pos < 0 {
		return err, false
	}
	rest, end := msg[pos+len("statement "):], 0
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
			if rawCAS {
				return casErr
			}
			return fmt.Errorf("%s失败：%w", opLabel, casErr)
		}
		return fmt.Errorf("%s失败: %w", opLabel, err)
	}
	return nil
}
func (s *LibraryStore) writeAIGroupMetaForce(group model.ItemGroup, status, modelName, aiError string, allowWhenLocked bool) error {
	if err := s.requireDBWritable("写入 AI 标题状态"); err != nil {
		return err
	}
	ids := groupMemberDBIDs(group)
	if len(ids) == 0 {
		return fmt.Errorf("组卡 %s 缺少已落库成员，AI 标题状态未写入", group.Key)
	}
	var metas map[int64]map[string]any
	var raws map[int64]string
	if err := s.withDB(func(ctx context.Context) error {
		var err error
		metas, raws, err = s.readAIGroupMetas(ctx, ids)
		return err
	}); err != nil {
		return err
	}
	return s.writeAIGroupMetaWithRead(group, ids, metas, raws, status, modelName, aiError, allowWhenLocked)
}
func (s *LibraryStore) writeAIGroupMetaWithRead(group model.ItemGroup, ids []int64, metas map[int64]map[string]any, raws map[int64]string, status, modelName, aiError string, allowWhenLocked bool) error {
	effStatus, effModel, effErr := status, modelName, model.TruncateRunes(strings.TrimSpace(aiError), 500)
	if anyMetaTitleLocked(metas, ids) {
		s.syncTitleLockedInMemory(group)
		if !allowWhenLocked {
			effStatus, effModel, effErr = "", "", ""
		}
	}
	stmts, guards := make([]sqlite.Statement, 0, len(ids)*2), make(map[int]int64, len(ids))
	for _, id := range ids {
		meta := metas[id]
		if meta == nil {
			meta = map[string]any{}
		}
		for k, v := range map[string]string{"ai_title_status": effStatus, "ai_title_model": effModel, "ai_title_error": effErr} {
			if v == "" {
				delete(meta, k)
			} else {
				meta[k] = v
			}
		}
		encoded, err := model.EncodeExternalMeta(meta)
		if err != nil {
			return fmt.Errorf("写入 AI 标题状态失败（条目 %d）: %w", id, err)
		}
		stmts = appendMetaCAS(stmts, guards, id, stmt(`UPDATE items SET external_meta = ? WHERE id = ? AND COALESCE(external_meta, '') = ?`, encoded, id, raws[id]), raws[id])
	}
	if err := s.withDB(func(ctx context.Context) error {
		return s.execMetaCASTx(ctx, "写入 AI 标题状态", stmts, guards, false)
	}); err != nil {
		return err
	}
	idxs := make([]int, 0, len(ids))
	for _, id := range ids {
		if idx := s.findItemIndex(dbItemID(id)); idx >= 0 {
			s.baseItems[idx].AITitleStatus, s.baseItems[idx].AITitleModel, s.baseItems[idx].AITitleError = effStatus, effModel, effErr
			idxs = append(idxs, idx)
		}
	}
	s.invalidateAIMetaInMemory(idxs, false)
	if effStatus == aiTitleStatusPending {
		s.aiScanCursor = 0
	}
	return nil
}
func (s *LibraryStore) applyAIGroupTitleAndSummary(group model.ItemGroup, title, summary, modelName string, summaryOnly bool) error {
	if err := s.requireDBWritable("写入 AI 标题与概要"); err != nil {
		return err
	}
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
	if len(members) == 0 {
		return fmt.Errorf("组卡 %s 缺少已落库成员，AI 标题与概要未写入", group.Key)
	}
	ctx, cancel := dbCtx()
	defer cancel()
	metas, raws, err := s.readAIGroupMetas(ctx, ids)
	if err != nil {
		return err
	}
	dbLocked := anyMetaTitleLocked(metas, ids)
	if dbLocked && !summaryOnly {
		s.syncTitleLockedInMemory(group)
		return fmt.Errorf("组卡 %s：%w", group.Key, errAIGroupTitleLocked)
	}
	writeTitle, trimmedSummary, trimmedModel := !summaryOnly && !dbLocked && strings.TrimSpace(title) != "", strings.TrimSpace(summary), strings.TrimSpace(modelName)
	bodies, err := s.readItemTextColumn(ctx, "body", ids)
	if err != nil {
		return fmt.Errorf("读取条目正文失败: %w", err)
	}
	nowMs := s.nowFn().UnixMilli()
	stmts, guards, memberIDs := make([]sqlite.Statement, 0, len(members)*4), make(map[int]int64, len(members)), make(map[string]bool, len(members))
	for _, m := range members {
		memberIDs[dbItemID(m.id)] = true
		meta := metas[m.id]
		if meta == nil {
			meta = map[string]any{}
		}
		meta["ai_title_status"] = aiTitleStatusReady
		if trimmedModel != "" {
			meta["ai_title_model"] = trimmedModel
		}
		if trimmedSummary != "" {
			meta["ai_summary"] = trimmedSummary
		}
		delete(meta, "ai_title_error")
		encoded, err := model.EncodeExternalMeta(meta)
		if err != nil {
			return fmt.Errorf("写入 AI 标题与概要状态失败（条目 %d）: %w", m.id, err)
		}
		updated := m.item
		if writeTitle {
			updated.Title = title
		}
		if trimmedSummary != "" {
			updated.AISummary = trimmedSummary
		}
		upd := stmt(`UPDATE items SET external_meta = ?, updated_at = ? WHERE id = ? AND COALESCE(external_meta, '') = ?`, encoded, nowMs, m.id, raws[m.id])
		if writeTitle {
			upd = stmt(`UPDATE items SET name = ?, external_meta = ?, updated_at = ? WHERE id = ? AND COALESCE(external_meta, '') = ?`, title, encoded, nowMs, m.id, raws[m.id])
		}
		stmts = appendFTSReplace(appendMetaCAS(stmts, guards, m.id, upd, raws[m.id]), m.id, schema.BuildItemFTSBody(updated, bodies[m.id]))
	}
	if err := s.execMetaCASTx(ctx, "写入 AI 标题与概要", stmts, guards, false); err != nil {
		return err
	}
	updatedAt, idxs := time.UnixMilli(nowMs), make([]int, 0, len(memberIDs))
	for itemID := range memberIDs {
		idx := s.findItemIndex(itemID)
		if idx < 0 {
			continue
		}
		if writeTitle {
			s.baseItems[idx].Title = title
		}
		if trimmedSummary != "" {
			s.baseItems[idx].AISummary = trimmedSummary
		}
		if trimmedModel != "" {
			s.baseItems[idx].AITitleModel = trimmedModel
		}
		s.baseItems[idx].UpdatedAt, s.baseItems[idx].AITitleStatus, s.baseItems[idx].AITitleError = updatedAt, aiTitleStatusReady, ""
		idxs = append(idxs, idx)
	}
	s.invalidateAIMetaInMemory(idxs, true)
	return nil
}
func (s *LibraryStore) updateAIStatusRows(updates map[string]string) error {
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，无法整理 AI 标题状态")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT id, COALESCE(external_meta, '') FROM items WHERE deleted_at IS NULL AND IFNULL(external_meta, '') LIKE '%ai_title_status%'`)
	if err != nil {
		return fmt.Errorf("读取 AI 标题摘要队列失败: %w", err)
	}
	var stmts []sqlite.Statement
	statusByID := make(map[string]string)
	for _, row := range rows.Values {
		dbID := rowInt(row, 0)
		if len(row) < 2 || dbID <= 0 {
			continue
		}
		meta := map[string]any{}
		if t := strings.TrimSpace(rowStr(row, 1)); t != "" && json.Unmarshal([]byte(t), &meta) != nil {
			continue
		}
		cur, _ := meta["ai_title_status"].(string)
		next, hit := updates[strings.ToLower(strings.TrimSpace(cur))]
		if !hit {
			continue
		}
		if next == "" {
			delete(meta, "ai_title_status")
		} else {
			meta["ai_title_status"] = next
		}
		encoded, err := model.EncodeExternalMeta(meta)
		if err != nil {
			return fmt.Errorf("整理 AI 标题状态失败（条目 %d）: %w", dbID, err)
		}
		stmts, statusByID[dbItemID(dbID)] = append(stmts, stmt(`UPDATE items SET external_meta = ? WHERE id = ?`, encoded, dbID)), next
	}
	if len(stmts) == 0 {
		return nil
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("整理 AI 标题状态失败: %w", err)
	}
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
		s.aiSettingsCacheMu.Lock()
		s.aiSettingsCacheValid = false
		s.aiSettingsCacheMu.Unlock()
	}
}
func (s *LibraryStore) loadAISettingsCached() (ai.AISettings, error) {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return ai.DefaultAISettings(), errAIConfigPathUnset
	}
	path := strings.TrimSpace(s.aiConfigPath)
	if st, err := os.Stat(path); err == nil {
		s.aiSettingsCacheMu.Lock()
		if s.aiSettingsCacheValid && s.aiSettingsCachePath == path && s.aiSettingsCacheMod.Equal(st.ModTime()) && s.aiSettingsCacheSize == st.Size() {
			val := s.aiSettingsCacheVal
			s.aiSettingsCacheMu.Unlock()
			return val, nil
		}
		s.aiSettingsCacheMu.Unlock()
	}
	settings, err := ai.LoadAISettings(path)
	if err != nil {
		s.invalidateAISettingsCache()
		return ai.DefaultAISettings(), err
	}
	if st, err := os.Stat(path); err == nil {
		s.aiSettingsCacheMu.Lock()
		s.aiSettingsCachePath, s.aiSettingsCacheMod, s.aiSettingsCacheSize, s.aiSettingsCacheVal, s.aiSettingsCacheValid = path, st.ModTime(), st.Size(), settings, true
		s.aiSettingsCacheMu.Unlock()
	}
	return settings, nil
}
func (s *LibraryStore) AISettings() ai.AISettings {
	if s != nil && strings.TrimSpace(s.aiConfigPath) != "" {
		if settings, err := s.loadAISettingsCached(); err == nil {
			return settings
		}
	}
	return ai.DefaultAISettings()
}
func (s *LibraryStore) AISettingsLoadError() error {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return nil
	}
	_, err := s.loadAISettingsCached()
	return err
}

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
	ocrText, err := s.readAIRuleOCRText(ctx, ids)
	if err != nil {
		return ai.AIRuleTrialJob{}, err
	}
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
		if t := strings.TrimSpace(rowStr(r, 0)); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}
func (s *LibraryStore) RunAIRuleTrial(ctx context.Context, job ai.AIRuleTrialJob) (ai.AIRuleTrialResult, error) {
	res := ai.AIRuleTrialResult{RuleID: job.Rule.ID, RuleName: job.Rule.Name, ItemID: job.ItemID, GroupKey: job.GroupKey, Model: job.Model, Target: job.Rule.Output.Target, Format: job.Rule.Output.Format, InScope: job.InScope, MemberIDs: append([]string(nil), job.MemberIDs...), MetaRaw: append([]string(nil), job.MetaRaw...), Generation: job.Generation, NoteRaw: job.NoteRaw, NoteRaws: append([]string(nil), job.NoteRaws...)}
	if err := ai.ValidateAIRule(job.Rule); err != nil {
		return res, err
	}
	if strings.TrimSpace(job.ProviderID) == "" {
		return res, fmt.Errorf("规则试跑缺少模型提供方")
	}
	cfg, err := s.resolveProviderConfig(job.ProviderID, job.Model)
	if err != nil {
		return res, err
	}
	completer, ok := s.aiClientOrDefault().(ai.AIChatCompleter)
	if !ok {
		return res, fmt.Errorf("当前 AI 客户端不支持规则试跑，请使用支持通用对话的客户端")
	}
	fmtHint := firstNonEmpty(map[string]string{ai.AIRuleOutputFormatBullets: "请用要点列表输出，每行一个要点。", ai.AIRuleOutputFormatMarkdown: "请使用简洁 Markdown 输出。"}[job.Rule.Output.Format], "请使用纯文本输出，不要添加 Markdown 标记。")
	in := job.Input
	if strings.TrimSpace(job.OCRText) != "" {
		in.OCRText = job.OCRText
	}
	out, err := completer.CompleteChat(ctx, cfg, fmt.Sprintf("%s\n\n%s\n输出最多 %d 个字符，不要输出规则之外的解释。", job.Rule.Prompt, fmtHint, job.Rule.Output.MaxChars), ai.BuildAISummaryUserPrompt(in, ai.PromptRuneBudget(cfg.ContextWindow)), job.Rule.Output.MaxChars*2)
	if err != nil {
		return res, err
	}
	out = strings.TrimSpace(out)
	if runes := []rune(out); len(runes) > job.Rule.Output.MaxChars {
		out = string(runes[:job.Rule.Output.MaxChars])
	}
	if out == "" {
		return res, fmt.Errorf("AI 返回了空内容，未生成可写入的试跑结果")
	}
	res.Output = out
	return res, nil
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
func (s *LibraryStore) mutateGroupAIMeta(ids []int64, memberByID map[string]model.AssetItem, opLabel string, mutate func(int64, string, map[string]any) (string, bool, error)) error {
	ctx, cancel := dbCtx()
	defer cancel()
	metas, raws, err := s.readAIGroupMetas(ctx, ids)
	if err != nil {
		return err
	}
	bodies, _ := s.readItemTextColumn(ctx, "body", ids)
	stmts, guards, encodedByID := make([]sqlite.Statement, 0, len(ids)*4), make(map[int]int64, len(ids)), make(map[string]string, len(ids))
	for _, id := range ids {
		meta := metas[id]
		if meta == nil {
			meta = map[string]any{}
		}
		encoded, changed, err := mutate(id, raws[id], meta)
		if err != nil || !changed {
			if err != nil {
				return err
			}
			continue
		}
		key := dbItemID(id)
		encodedByID[key] = encoded
		updated := memberByID[key]
		model.AttachExternalMetaFacts(&updated, encoded)
		stmts = appendFTSReplace(appendMetaCAS(stmts, guards, id, stmt(`UPDATE items SET external_meta = ? WHERE id = ? AND COALESCE(external_meta, '') = ?`, encoded, id, raws[id]), raws[id]), id, schema.BuildItemFTSBody(updated, bodies[id]))
	}
	if len(stmts) == 0 {
		return nil
	}
	if err := s.execMetaCASTx(ctx, opLabel, stmts, guards, true); err != nil {
		return err
	}
	for i := range s.baseItems {
		if enc, ok := encodedByID[s.baseItems[i].ID]; ok {
			model.AttachExternalMetaFacts(&s.baseItems[i], enc)
		}
	}
	s.invalidateSearchCache()
	return nil
}
func itemHasRecoverableXPostText(m model.AssetItem, rowNote, rowBody string) bool {
	if strings.TrimSpace(m.ExternalPostText) != "" {
		return true
	}
	src := firstNonEmpty(strings.TrimSpace(m.Note), strings.TrimSpace(rowNote), strings.TrimSpace(rowBody))
	if src == "" || strings.HasPrefix(src, "--- AI · ") {
		return false
	}
	m.Note = src
	txt := strings.TrimSpace(model.ParseExternalPost(m).Text)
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
func (s *LibraryStore) applyAIRuleNote(group model.ItemGroup, result ai.AIRuleTrialResult) error {
	if len(result.MemberIDs) != len(result.MetaRaw) || len(result.MemberIDs) != len(group.Members) {
		return fmt.Errorf("试跑快照与当前组卡成员不一致，请重新试跑")
	}
	memberByID, ids, expectedNotes := groupMemberMap(group), make([]int64, 0, len(result.MemberIDs)), make([]string, len(result.MemberIDs))
	for i, itemID := range result.MemberIDs {
		if _, ok := memberByID[itemID]; !ok {
			return fmt.Errorf("试跑快照与当前组卡成员不一致，请重新试跑")
		}
		ids, expectedNotes[i] = append(ids, parseDBID(itemID)), result.NoteRaw
		if i < len(result.NoteRaws) {
			expectedNotes[i] = result.NoteRaws[i]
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
	for _, r := range rows.Values {
		if id := rowInt(r, 0); len(r) >= 4 && id > 0 {
			dbRows[id] = dbNoteRow{rowStr(r, 1), rowStr(r, 2), rowStr(r, 3)}
		}
	}
	baseNote := strings.TrimRight(dbRows[itemDBID(group.Cover)].note, " \t\r\n")
	if model.IsXPostGroup(group) {
		ok := false
		for _, m := range group.Members {
			if r := dbRows[itemDBID(m)]; itemHasRecoverableXPostText(m, r.note, r.body) {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("该 X 帖子没有可保全的原帖正文，不支持「追加到备注」（避免误作原帖正文），请改用「写入条目元信息」")
		}
		baseNote = strings.TrimSpace(model.ExtractGroupUserNote(group))
	}
	newNote := appendAIActionNote(baseNote, "--- AI · "+strings.TrimSpace(result.RuleName)+" ---\n"+strings.TrimSpace(result.Output))
	legacyGroupPost, nowMs := model.ParseGroupPost(group), s.nowFn().UnixMilli()
	stmts, updatedByID := make([]sqlite.Statement, 0, len(ids)*5), make(map[string]model.AssetItem, len(ids))
	for i, itemID := range result.MemberIDs {
		id := ids[i]
		row, exists := dbRows[id]
		switch {
		case !exists:
			return fmt.Errorf("条目 %s 已不存在，规则试跑结果未写入", itemID)
		case row.note != expectedNotes[i]:
			return fmt.Errorf("备注在试跑期间已修改，请重新试跑后再写入")
		case row.meta != result.MetaRaw[i]:
			return fmt.Errorf("条目 %s 的外部元信息已变化，请重新试跑", itemID)
		}
		updated := memberByID[itemID]
		encodedMeta, metaChanged, err := preserveLegacyXPostMeta(&updated, row.note, row.body, row.meta, legacyGroupPost)
		if err != nil {
			return err
		}
		updated.Note, updated.UpdatedAt = newNote, time.UnixMilli(nowMs)
		stmts = appendNoteCASUpdateStmts(append(stmts, aiMetaCASGuardStatement(id, row.meta)), "assetry-ai-note-cas-guard", id, &updated, newNote, encodedMeta, metaChanged, row.note, row.body, row.meta, nowMs)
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
	src := firstNonEmpty(strings.TrimSpace(updated.Note), strings.TrimSpace(rowNote), strings.TrimSpace(rowBody))
	if src == "" || strings.HasPrefix(src, "--- AI · ") {
		return rowMeta, false, nil
	}
	if strings.TrimSpace(updated.Note) == "" {
		updated.Note = src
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
	if !applyLegacyXPostToMeta(meta, *updated) {
		return rowMeta, false, nil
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
	if g, ok := s.GroupForItem(item.ID); ok && len(g.Members) > 0 {
		members = g.Members
	}
	var bodies map[int64]string
	if s.db != nil {
		dbIDs := make([]int64, 0, len(members))
		for _, m := range members {
			if id := itemDBID(m); id > 0 {
				dbIDs = append(dbIDs, id)
			}
		}
		if len(dbIDs) > 0 {
			_ = s.withDB(func(ctx context.Context) error {
				if loaded, err := s.readItemTextColumn(ctx, "body", dbIDs); err == nil {
					bodies = loaded
				}
				return nil
			})
		}
	}
	var blocks []string
	for _, m := range members {
		var parts []string
		add := func(p, v string) {
			if t := strings.TrimSpace(v); t != "" {
				parts = append(parts, p+t)
			}
		}
		add("标题：", m.Title)
		add("正文：", m.ExternalPostText)
		if bodies != nil {
			if b := bodies[itemDBID(m)]; strings.TrimSpace(b) != strings.TrimSpace(m.ExternalPostText) {
				add("文档正文：", b)
			}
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
		return ai.DefaultAIConfig(), fmt.Errorf("资产库尚未初始化，无法解析 AI 模型配置")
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
	rows, err := s.dbQuery(`SELECT COALESCE(note, ''), COALESCE(body, ''), COALESCE(external_meta, '') FROM items WHERE id = ? AND deleted_at IS NULL`, dbID)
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
		if g, ok := s.GroupForItem(candidate.ID); ok {
			legacyGroupPost = model.ParseGroupPost(g)
		}
		if encodedMeta, metaChanged, err = preserveLegacyXPostMeta(&candidate, rowNote, rowBody, rowMeta, legacyGroupPost); err != nil {
			return err
		}
		baseNote = strings.TrimSpace(model.ExtractUserPostNote(candidate, model.ParseExternalPost(candidate)))
	}
	newNote, now := appendAIActionNote(baseNote, content), s.triageNow()
	candidate.Note, candidate.UpdatedAt = newNote, now
	if _, err := s.dbTx(appendNoteCASUpdateStmts(nil, "assetry-ai-action-note-cas-guard", dbID, &candidate, newNote, encodedMeta, metaChanged, rowNote, rowBody, rowMeta, now.UnixMilli())); err != nil {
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
	created, err := s.CreateNoteFromSource(source.ID, strings.TrimSpace(targetMountUID), firstNonEmpty(strings.TrimSpace(title), firstNonEmpty(strings.TrimSpace(source.Title), "未命名资料")+"（AI 派生）"), content)
	if err != nil {
		return model.AssetItem{}, err
	}
	s.bumpItemRevision(created.ID)
	return created, nil
}

func casMetaStatement(id int64, encoded, rawMeta string) sqlite.Statement {
	return stmt(`UPDATE items SET external_meta = ? WHERE id = ? AND COALESCE(external_meta, '') = ?`, encoded, id, rawMeta)
}
func (s *LibraryStore) applyAIGroupTitle(group model.ItemGroup, title, modelName string) error {
	return s.applyAIGroupTitleAndSummary(group, title, "", modelName, false)
}
