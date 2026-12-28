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
)

var (
	errAIConfigPathUnset  = errors.New("尚未设置 AI 配置文件路径：请先在设置页保存 AI 标题摘要配置")
	errAIGroupTitleLocked = errors.New("组卡标题已被用户手工加锁，AI 标题未写入")
)

const (
	aiTitleStatusPending    = "pending"
	aiTitleStatusProcessing = "processing"
	aiTitleStatusReady      = "ready"
	aiTitleStatusFailed     = "failed"
	aiMetaCASGuardKey       = "assetry-ai-meta-cas-guard"
)

type AISummaryProgress struct {
	Running             bool
	Done, Total, Failed int
	LastError           string
}
type AISummaryJob struct {
	GroupKey, ItemID, Model, ProviderID string
	MemberIDs                           []string
	Generation                          int64
	SummaryOnly                         bool
	Input                               ai.AISummaryInput
}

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
func (s *LibraryStore) readItemTextColumn(ctx context.Context, column string, ids []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	ph, args := inPlaceholdersArgs(ids)
	rows, err := s.db.Query(ctx, `SELECT id, COALESCE(`+column+`, '') FROM items WHERE id IN (`+ph+`)`, args...)
	if err != nil {
		return nil, err
	}
	for _, row := range rows.Values {
		if len(row) >= 2 {
			if dbID, ok := row[0].(int64); ok && dbID > 0 {
				out[dbID] = rowStr(row, 1)
			}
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
func (s *LibraryStore) afterSaveAIConfig() error {
	s.invalidateAISummaryGeneration()
	if s.db != nil && !s.IsLibraryReadOnly && !s.IsLibraryDisconnected {
		return s.updateAIStatusRows(map[string]string{aiTitleStatusProcessing: aiTitleStatusPending})
	}
	return nil
}
func (s *LibraryStore) UpdateAIConfig(cfg ai.AIConfig) error {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return errAIConfigPathUnset
	}
	s.aiConfigMu.Lock()
	err := ai.SaveAIConfig(strings.TrimSpace(s.aiConfigPath), cfg)
	s.aiConfigMu.Unlock()
	s.invalidateAISettingsCache()
	if err != nil {
		return err
	}
	return s.afterSaveAIConfig()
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
	if strings.ToLower(groupAITitleStatus(group)) != aiTitleStatusPending {
		return AISummaryJob{}, false, nil
	}
	if !model.IsCollectionGroup(group) && !isManual {
		return AISummaryJob{}, false, nil
	}
	lockedInMem := anyMemberTitleLocked(group)
	if lockedInMem && !isManual {
		return AISummaryJob{}, false, nil
	}
	ids := groupMemberDBIDs(group)
	var metas map[int64]map[string]any
	var raws map[int64]string
	locked := false
	if len(ids) > 0 {
		ctx, cancel := dbCtx()
		var readErr error
		metas, raws, readErr = s.readAIGroupMetas(ctx, ids)
		cancel()
		if readErr != nil {
			return AISummaryJob{}, false, readErr
		}
		locked = anyMetaTitleLocked(metas, ids)
	}
	if locked {
		s.syncTitleLockedInMemory(group)
	}
	if (locked || lockedInMem) && !isManual {
		return AISummaryJob{}, false, nil
	}
	job := buildAISummaryJob(group, cfg)
	job.ProviderID, job.Generation, job.SummaryOnly = providerID, s.aiSummaryGeneration(), locked || lockedInMem
	if len(ids) > 0 {
		ocrCtx, ocrCancel := context.WithTimeout(context.Background(), 5*time.Second)
		if ocrText, ocrErr := s.readAIRuleOCRText(ocrCtx, ids); ocrErr == nil && strings.TrimSpace(ocrText) != "" {
			job.Input.OCRText = ocrText
		}
		ocrCancel()
	}
	if len(ids) > 0 && metas != nil {
		if err := s.writeAIGroupMetaWithRead(group, ids, metas, raws, aiTitleStatusProcessing, "", "", isManual); err != nil {
			return AISummaryJob{}, false, err
		}
	} else if err := s.writeAIGroupMetaForce(group, aiTitleStatusProcessing, "", "", isManual); err != nil {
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
	var batch map[string]bool
	var manual map[string]bool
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
	// 优先消费批量补生成队列：直接通过 groupIndexByKey O(1) 定位候选组卡，避免每轮全扫 10k 组。
	if len(batch) > 0 {
		batchIdxs := make([]int, 0, len(batch))
		for k := range batch {
			if gi, ok := s.groupIndexByKey[k]; ok && gi >= 0 && gi < len(groups) {
				batchIdxs = append(batchIdxs, gi)
			}
		}
		sort.Ints(batchIdxs)
		for _, gi := range batchIdxs {
			g := groups[gi]
			job, ok, claimErr := s.tryClaimAISummaryGroup(g, cfg, providerID, manual[g.Key])
			if claimErr != nil {
				return AISummaryJob{}, false, claimErr
			}
			if ok {
				return job, true, nil
			}
		}
	}
	// 常规队列：游标化环形扫描（均摊 O(1)），避免每次从下标 0 重复扫过已就绪组卡。
	n := len(groups)
	start := s.aiScanCursor
	if start < 0 || start >= n {
		start = 0
	}
	for step := 0; step < n; step++ {
		i := start + step
		if i >= n {
			i -= n
		}
		g := groups[i]
		if len(batch) > 0 && batch[g.Key] {
			continue
		}
		job, ok, claimErr := s.tryClaimAISummaryGroup(g, cfg, providerID, manual[g.Key])
		if claimErr != nil {
			return AISummaryJob{}, false, claimErr
		}
		if ok {
			s.aiScanCursor = i + 1
			if s.aiScanCursor >= n {
				s.aiScanCursor = 0
			}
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
	provider, found := settings.ResolveProvider(providerID)
	if !found {
		return ai.AIConfig{}, fmt.Errorf("绑定的模型提供方 %s 不存在，请重新保存配置", providerID)
	}
	cfg := ai.AIConfig{Enabled: true, BaseURL: provider.BaseURL, Model: modelName, APIKey: provider.APIKey, TimeoutSec: provider.TimeoutSec}
	if em, ok := provider.FindEnabledModel(modelName); ok {
		cfg.ContextWindow, cfg.MaxOutputTokens, cfg.ReasoningEffort, cfg.Temperature = em.ContextWindow, em.MaxOutputTokens, em.ReasoningEffort, em.Temperature
	}
	return ai.NormalizeAIConfig(cfg), nil
}
func (s *LibraryStore) RunAISummaryJobFull(ctx context.Context, job AISummaryJob) (ai.AISummaryOutput, error) {
	cfg, _, err := s.aiTitleConfigState()
	if err != nil {
		return ai.AISummaryOutput{}, fmt.Errorf("读取 AI 配置失败（未发起任何网络请求）: %w", err)
	}
	if err := validateAIConfigForUse(cfg); err != nil {
		return ai.AISummaryOutput{}, err
	}
	if pid := strings.TrimSpace(job.ProviderID); pid != "" {
		if cfg, err = s.resolveProviderConfig(pid, job.Model); err != nil {
			return ai.AISummaryOutput{}, err
		}
		if err := validateAIConfigForUse(cfg); err != nil {
			return ai.AISummaryOutput{}, err
		}
	}
	if m := strings.TrimSpace(job.Model); m != "" {
		cfg.Model = m
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(cfg.TimeoutSec)*time.Second)
		defer cancel()
	}
	client := s.aiClientOrDefault()
	if fullClient, ok := client.(ai.AITitleSummaryClient); ok {
		return fullClient.SummarizeTitleAndSummary(ctx, cfg, job.Input)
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
	if err := s.requireDBWritable("写入 AI 标题与概要结果"); err != nil {
		return s.abandonAIInFlight(job, err.Error())
	}
	if strings.TrimSpace(job.ItemID) == "" {
		return s.abandonAIInFlight(job, "AI 标题与概要结果缺少条目 id，无法回写")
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
			return s.abandonAIInFlight(job, fmt.Sprintf("AI 标题状态未写入：%v", err))
		}
		s.advanceAISummaryProgress(job.GroupKey, true, "")
		return nil
	}
	failGroup := func(msg string) error {
		if err := s.writeAIGroupMetaForce(group, aiTitleStatusFailed, "", msg, job.SummaryOnly); err != nil {
			return s.abandonAIInFlight(job, fmt.Sprintf("AI 标题失败状态未写入：%v", err))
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
		if writeErr := s.writeAIGroupMetaForce(group, aiTitleStatusFailed, "", msg, job.SummaryOnly); writeErr != nil {
			return s.abandonAIInFlight(job, msg)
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
func (s *LibraryStore) abandonAIInFlight(job AISummaryJob, reason string) error {
	s.resetAIProcessingInMemory(job, reason)
	return errors.New(reason)
}
func (s *LibraryStore) resetAIProcessingInMemory(job AISummaryJob, reason string) {
	seen := make(map[string]bool, len(job.MemberIDs)+1)
	var idxs []int
	for _, id := range append([]string{job.ItemID}, job.MemberIDs...) {
		t := strings.TrimSpace(id)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		if idx := s.findItemIndex(t); idx >= 0 && strings.EqualFold(strings.TrimSpace(s.baseItems[idx].AITitleStatus), aiTitleStatusProcessing) {
			s.baseItems[idx].AITitleStatus = ""
			idxs = append(idxs, idx)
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
	interested := make(map[string]bool, len(itemIDs))
	for _, id := range itemIDs {
		if t := strings.TrimSpace(id); t != "" {
			interested[t] = true
		}
	}
	for _, group := range s.ReadGroupsView() {
		if !model.IsCollectionGroup(group) || anyMemberTitleLocked(group) || collectionGroupAISummary(group) != "" {
			continue
		}
		hit := false
		for _, m := range group.Members {
			if interested[m.ID] {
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
	for _, group := range s.ReadGroupsView() {
		st := strings.ToLower(groupAITitleStatus(group))
		if !model.IsCollectionGroup(group) || anyMemberTitleLocked(group) || st == aiTitleStatusReady || collectionGroupAISummary(group) != "" {
			continue
		}
		batchKeys[group.Key] = true
		if st != aiTitleStatusPending && st != aiTitleStatusProcessing {
			if err := s.writeAIGroupMetaForce(group, aiTitleStatusPending, "", "", false); err != nil {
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
		switch st := strings.ToLower(strings.TrimSpace(m.AITitleStatus)); st {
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
	if hasPending {
		return aiTitleStatusPending
	}
	if hasFailed {
		return aiTitleStatusFailed
	}
	if allReady {
		return aiTitleStatusReady
	}
	return ""
}
func buildAISummaryJob(group model.ItemGroup, cfg ai.AIConfig) AISummaryJob {
	post := model.ParseGroupPost(group)
	input := ai.AISummaryInput{Platform: model.PlatformForGroup(group), AuthorName: firstNonEmpty(post.AuthorName, strings.TrimSpace(group.Cover.ExternalAuthorName)), AuthorHandle: firstNonEmpty(post.AuthorHandle, strings.TrimSpace(group.Cover.ExternalAuthorHandle)), Text: post.Text, QuotedAuthor: post.QuotedAuthor, QuotedText: post.QuotedText, CurrentTitle: model.DisplayTitleForGroup(group), Tags: append([]string(nil), group.Cover.Tags...)}
	if strings.TrimSpace(input.Text) == "" {
		input.Text = strings.TrimSpace(group.Cover.ExternalPostText)
		if input.Text == "" && strings.TrimSpace(post.QuotedText) == "" && strings.TrimSpace(post.AltText) == "" {
			input.Text = strings.TrimSpace(group.Cover.Note)
		}
	} else if note := model.ExtractGroupUserNote(group); note != "" {
		input.Note = note
	}
	memberIDs := make([]string, len(group.Members))
	for i, m := range group.Members {
		memberIDs[i] = m.ID
	}
	return AISummaryJob{GroupKey: group.Key, ItemID: group.Cover.ID, MemberIDs: memberIDs, Model: cfg.Model, Input: input}
}
func (s *LibraryStore) readAIGroupMetas(ctx context.Context, ids []int64) (map[int64]map[string]any, map[int64]string, error) {
	metas := make(map[int64]map[string]any, len(ids))
	raws, err := s.readItemTextColumn(ctx, "external_meta", ids)
	if err != nil {
		return nil, nil, fmt.Errorf("读取条目的外部元信息失败: %w", err)
	}
	for dbID, rawMeta := range raws {
		meta, err := decodeExistingExternalMeta(rawMeta)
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
func (s *LibraryStore) aiGroupLockedInDB(group model.ItemGroup) (bool, error) {
	ids := groupMemberDBIDs(group)
	if len(ids) == 0 {
		return false, nil
	}
	ctx, cancel := dbCtx()
	defer cancel()
	metas, _, err := s.readAIGroupMetas(ctx, ids)
	return err == nil && anyMetaTitleLocked(metas, ids), err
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
func casMetaStatement(id int64, encoded, rawMeta string) sqlite.Statement {
	return sqlite.Statement{SQL: `UPDATE items SET external_meta = ? WHERE id = ? AND COALESCE(external_meta, '') = ?`, Args: []any{encoded, id, rawMeta}}
}
func aiMetaCASGuardStatement(id int64, expected string) sqlite.Statement {
	return sqlite.Statement{SQL: `INSERT INTO meta(key, value) SELECT ?, NULL WHERE NOT EXISTS (SELECT 1 FROM items WHERE id = ? AND COALESCE(external_meta, '') = ?)`, Args: []any{aiMetaCASGuardKey, id, expected}}
}
func appendMetaCAS(stmts []sqlite.Statement, guardIndexes map[int]int64, id int64, update sqlite.Statement, expected string) []sqlite.Statement {
	guardIndexes[len(stmts)] = id
	return append(stmts, aiMetaCASGuardStatement(id, expected), update)
}
func translateMetaCASError(err error, guardIndexes map[int]int64) (error, bool) {
	var sqliteErr *sqlite.Error
	if err == nil || !errors.As(err, &sqliteErr) {
		return err, false
	}
	const marker = "statement "
	msg := err.Error()
	pos := strings.Index(msg, marker)
	if pos < 0 {
		return err, false
	}
	rest, end := msg[pos+len(marker):], 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if n, convErr := strconv.Atoi(rest[:end]); convErr == nil && end > 0 && guardIndexes[n-1] > 0 {
		return fmt.Errorf("条目 %s 的外部元信息在写入期间被并发修改，已中止本次写入（未做任何改动）", dbItemID(guardIndexes[n-1])), true
	}
	return err, false
}
func (s *LibraryStore) writeAIGroupMetaForce(group model.ItemGroup, status, modelName, aiError string, allowWhenLocked bool) error {
	if err := s.requireDBWritable("写入 AI 标题状态"); err != nil {
		return err
	}
	ids := groupMemberDBIDs(group)
	if len(ids) == 0 {
		return fmt.Errorf("组卡 %s 缺少已落库成员，AI 标题状态未写入", group.Key)
	}
	ctx, cancel := dbCtx()
	defer cancel()
	metas, raws, err := s.readAIGroupMetas(ctx, ids)
	if err != nil {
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
	stmts, guardIndexes := make([]sqlite.Statement, 0, len(ids)*2), make(map[int]int64, len(ids))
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
		stmts = appendMetaCAS(stmts, guardIndexes, id, casMetaStatement(id, encoded, raws[id]), raws[id])
	}
	ctx, cancel := dbCtx()
	defer cancel()
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		if casErr, ok := translateMetaCASError(err, guardIndexes); ok {
			return fmt.Errorf("写入 AI 标题状态失败：%w", casErr)
		}
		return fmt.Errorf("写入 AI 标题状态失败: %w", err)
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
func (s *LibraryStore) applyAIGroupTitle(group model.ItemGroup, title, modelName string) error {
	return s.applyAIGroupTitleAndSummary(group, title, "", modelName, false)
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
	writeTitle := !summaryOnly && !dbLocked && strings.TrimSpace(title) != ""
	trimmedSummary, trimmedModel := strings.TrimSpace(summary), strings.TrimSpace(modelName)
	bodies, err := s.readItemTextColumn(ctx, "body", ids)
	if err != nil {
		return fmt.Errorf("读取条目正文失败: %w", err)
	}
	nowMs := s.nowFn().UnixMilli()
	stmts, guardIndexes, memberIDSet := make([]sqlite.Statement, 0, len(members)*5), make(map[int]int64, len(members)), make(map[string]bool, len(members))
	for _, m := range members {
		memberIDSet[dbItemID(m.id)] = true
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
		upd := sqlite.Statement{SQL: `UPDATE items SET external_meta = ?, updated_at = ? WHERE id = ? AND COALESCE(external_meta, '') = ?`, Args: []any{encoded, nowMs, m.id, raws[m.id]}}
		if writeTitle {
			upd = sqlite.Statement{SQL: `UPDATE items SET name = ?, external_meta = ?, updated_at = ? WHERE id = ? AND COALESCE(external_meta, '') = ?`, Args: []any{title, encoded, nowMs, m.id, raws[m.id]}}
		}
		stmts = append(appendMetaCAS(stmts, guardIndexes, m.id, upd, raws[m.id]), sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{m.id}}, sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{m.id, schema.BuildItemFTSBody(updated, bodies[m.id])}})
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		if casErr, ok := translateMetaCASError(err, guardIndexes); ok {
			return fmt.Errorf("写入 AI 标题与概要失败：%w", casErr)
		}
		return fmt.Errorf("写入 AI 标题与概要失败: %w", err)
	}
	updatedAt := time.UnixMilli(nowMs)
	idxs := make([]int, 0, len(memberIDSet))
	for itemID := range memberIDSet {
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
	type change struct {
		id               int64
		metaJSON, status string
	}
	var changes []change
	for _, row := range rows.Values {
		if len(row) < 2 {
			continue
		}
		dbID := rowInt(row, 0)
		if dbID <= 0 {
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
		changes = append(changes, change{dbID, encoded, next})
	}
	if len(changes) == 0 {
		return nil
	}
	stmts, statusByID := make([]sqlite.Statement, len(changes)), make(map[string]string, len(changes))
	for i, ch := range changes {
		stmts[i] = sqlite.Statement{SQL: `UPDATE items SET external_meta = ? WHERE id = ?`, Args: []any{ch.metaJSON, ch.id}}
		statusByID[dbItemID(ch.id)] = ch.status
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
	if s == nil {
		return
	}
	s.aiSettingsCacheMu.Lock()
	s.aiSettingsCacheValid = false
	s.aiSettingsCacheMu.Unlock()
}

// loadAISettingsCached 按路径 + 文件 ModTime + Size 缓存 ai-config.json，避免后台队列每次领取任务重复读盘与反序列化。
func (s *LibraryStore) loadAISettingsCached() (ai.AISettings, error) {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return ai.DefaultAISettings(), errAIConfigPathUnset
	}
	path := strings.TrimSpace(s.aiConfigPath)
	if st, statErr := os.Stat(path); statErr == nil {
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
	if st, statErr := os.Stat(path); statErr == nil {
		s.aiSettingsCacheMu.Lock()
		s.aiSettingsCachePath = path
		s.aiSettingsCacheMod = st.ModTime()
		s.aiSettingsCacheSize = st.Size()
		s.aiSettingsCacheVal = settings
		s.aiSettingsCacheValid = true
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
func (s *LibraryStore) TestAIProvider(ctx context.Context, provider ai.AIProvider, modelName string) (string, error) {
	return s.TestAIConnection(ctx, ai.AIConfig{Enabled: true, BaseURL: provider.BaseURL, Model: modelName, APIKey: provider.APIKey, TimeoutSec: provider.TimeoutSec})
}
func (s *LibraryStore) FetchAIModels(ctx context.Context, provider ai.AIProvider) ([]string, error) {
	if _, err := ai.BuildModelsURL(provider.BaseURL); err != nil {
		return nil, err
	}
	lister, ok := s.aiClientOrDefault().(ai.AIModelLister)
	if !ok {
		return nil, fmt.Errorf("当前 AI 客户端不支持拉取模型列表")
	}
	models, err := lister.ListModels(ctx, ai.NormalizeAIConfig(ai.AIConfig{Enabled: true, BaseURL: provider.BaseURL, APIKey: provider.APIKey, TimeoutSec: provider.TimeoutSec}))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(s.aiConfigPath) != "" && strings.TrimSpace(provider.ID) != "" {
		s.aiConfigMu.Lock()
		defer s.aiConfigMu.Unlock()
		if err := ai.UpdateProviderModelCache(s.aiConfigPath, provider.ID, provider.BaseURL, models, s.nowFn().Unix()); err != nil {
			return nil, err
		}
		s.invalidateAISettingsCache()
	}
	return models, nil
}
func (s *LibraryStore) UpdateAISettings(settings ai.AISettings) error {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return errAIConfigPathUnset
	}
	s.aiConfigMu.Lock()
	err := ai.SaveAISettings(s.aiConfigPath, settings)
	s.aiConfigMu.Unlock()
	s.invalidateAISettingsCache()
	if err != nil {
		return err
	}
	return s.afterSaveAIConfig()
}
