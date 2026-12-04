package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"assetry/internal/core/model"
	"github.com/egoist/mygo/plugins/sqlite"
)

// errAIConfigPathUnset 表示 UI 层还没注入 AI 配置文件路径：此时 AI 摘要一律视作未开启
// （绝不隐式读写真实用户配置目录，保证单测与异常环境下零副作用）。
var errAIConfigPathUnset = errors.New("尚未设置 AI 配置文件路径：请先在设置页保存 AI 标题摘要配置")

// errAIGroupTitleLocked 表示组卡在写库前一刻发现已被用户手工加锁：AI 标题必须中止，绝不覆盖。
var errAIGroupTitleLocked = errors.New("组卡标题已被用户手工加锁，AI 标题未写入")

// AI 标题摘要队列的状态值（写入已有 external_meta JSON 列，零表结构迁移）。
const (
	aiTitleStatusPending    = "pending"
	aiTitleStatusProcessing = "processing"
	aiTitleStatusReady      = "ready"
	aiTitleStatusFailed     = "failed"
)

// AISummaryProgress 是一次「为已有帖子补生成摘要」的实时进度，供设置页展示。
type AISummaryProgress struct {
	Running   bool
	Done      int
	Total     int
	Failed    int
	LastError string
}

// AISummaryInput 是一条收藏夹组卡的只读输入快照：只含展示所需事实，绝不含任何凭证。
type AISummaryInput struct {
	// Platform 是平台标识（见 PlatformX 等常量）；空串表示未知平台。
	Platform     string
	AuthorName   string
	AuthorHandle string
	// Text 是原帖正文（非 X 平台退回备注或结构化 text 字段）。
	Text string
	// QuotedAuthor / QuotedText 是被引用内容的作者与正文。
	QuotedAuthor string
	QuotedText   string
	// Note 是用户自己补写的备注（与正文区分开，供模型参考）。
	Note string
	// CurrentTitle 是当前展示标题（规则标题或用户手改标题），供模型参考。
	CurrentTitle string
	// OCRText 是组内图片经 Apple Vision 识别出的文字内容（012 补齐，防纯图帖信息缺失）。
	OCRText string
	Tags    []string
}

// AISummaryJob 是一次已领取的 AI 标题摘要任务；由 NextAISummaryJob 产出，
// 交给 worker 调 RunAISummaryJob，再把结果送回主线程交给 CompleteAISummary。
type AISummaryJob struct {
	// GroupKey 是组卡分组键（X 帖为 x:<tid>，普通条目为条目 ID）。
	GroupKey string
	// ItemID 是组卡封面成员 ID，回写时用它重新定位组卡。
	ItemID string
	// MemberIDs 是领取时刻的组内全部成员 ID 快照。
	MemberIDs []string
	// Model 是本次生成使用的模型名（成功后会写入 external_meta.ai_title_model）。
	Model string
	// ProviderID 是领取任务时绑定的提供方，防止运行期间切换配置后串用密钥。
	ProviderID string
	// Generation 是领取时的队列代号：配置变更、关闭、切库后旧结果一律作废。
	Generation int64
	// SummaryOnly 为 true 时仅更新 external_meta.ai_summary，绝不改写已锁定的 items.name 标题。
	SummaryOnly bool
	// Input 是拼 prompt 用的只读输入快照。
	Input AISummaryInput
}

// SetAIConfigPath 设置 AI 配置文件路径（生产启动由 UI 层注入 DefaultAIConfigPath 的结果）。
// 未设置或传空字符串时 AI 摘要视作未开启：队列零任务、零网络，也绝不隐式读写真实用户配置目录。
func (s *LibraryStore) SetAIConfigPath(path string) {
	if s == nil {
		return
	}
	s.aiConfigPath = strings.TrimSpace(path)
}

// SetAIClient 注入 AI 客户端（单测用替身）；nil 恢复默认的 OpenAI 兼容实现。
func (s *LibraryStore) SetAIClient(c AIClient) {
	if s == nil {
		return
	}
	s.aiClient = c
}

// aiClientOrDefault 返回当前生效的 AI 客户端（未注入时使用 OpenAI 兼容实现）。
func (s *LibraryStore) aiClientOrDefault() AIClient {
	if s != nil && s.aiClient != nil {
		return s.aiClient
	}
	return OpenAICompatClient{}
}

// aiConfigState 读取当前 AI 配置；未显式设置路径时返回 errAIConfigPathUnset（视为未开启）。
// 配置文件损坏时返回明确错误（绝不静默当成「未开启」），调用方据此给出白话提示。
func (s *LibraryStore) aiConfigState() (AIConfig, error) {
	path := ""
	if s != nil {
		path = strings.TrimSpace(s.aiConfigPath)
	}
	if path == "" {
		return DefaultAIConfig(), errAIConfigPathUnset
	}
	settings, err := LoadAISettings(path)
	if err != nil {
		return DefaultAIConfig(), err
	}
	return settings.ResolveFeature(AIFeatureTitleSummary)
}

// aiTitleConfigState 一次读取同时返回功能配置与提供方 ID，避免任务快照读到两份文件内容。
func (s *LibraryStore) aiTitleConfigState() (AIConfig, string, error) {
	path := ""
	if s != nil {
		path = strings.TrimSpace(s.aiConfigPath)
	}
	if path == "" {
		return DefaultAIConfig(), "", errAIConfigPathUnset
	}
	settings, err := LoadAISettings(path)
	if err != nil {
		return DefaultAIConfig(), "", err
	}
	cfg, err := settings.ResolveFeature(AIFeatureTitleSummary)
	return cfg, strings.TrimSpace(settings.Features[AIFeatureTitleSummary].ProviderID), err
}

// AIConfig 返回当前 AI 配置；配置不存在或读取失败时返回默认配置（关闭态）。
// 需要把「配置损坏」如实暴露给用户时请用 UpdateAIConfig / StartAISummaryBackfill 的错误返回。
func (s *LibraryStore) AIConfig() AIConfig {
	cfg, _, err := s.aiTitleConfigState()
	if err != nil {
		return DefaultAIConfig()
	}
	return cfg
}

// UpdateAIConfig 校验并原子保存 AI 配置，随后让在飞的旧任务作废（下次领取用新配置）。
func (s *LibraryStore) UpdateAIConfig(cfg AIConfig) error {
	path := ""
	if s != nil {
		path = strings.TrimSpace(s.aiConfigPath)
	}
	if path == "" {
		return errAIConfigPathUnset
	}
	s.aiConfigMu.Lock()
	err := SaveAIConfig(path, cfg)
	s.aiConfigMu.Unlock()
	if err != nil {
		return err
	}
	// 配置换了：在飞的旧代号结果一律作废，processing 收回收待领取
	s.invalidateAISummaryGeneration()
	if s.db != nil && !s.IsLibraryReadOnly && !s.IsLibraryDisconnected {
		if err := s.updateAIStatusRows(map[string]string{aiTitleStatusProcessing: aiTitleStatusPending}); err != nil {
			return err
		}
	}
	return nil
}

// TestAIConnection 用当前注入的客户端发一次最小请求，验证地址、模型与密钥是否可用。
// 「测试连接」允许在开关未开时先测：只校验地址与模型，不要求 Enabled。
func (s *LibraryStore) TestAIConnection(ctx context.Context, cfg AIConfig) (string, error) {
	normalized := normalizeAIConfig(cfg)
	if _, err := BuildChatCompletionsURL(normalized.BaseURL); err != nil {
		return "", err
	}
	if normalized.Model == "" {
		return "", fmt.Errorf("模型名称为空：请填写模型名，例如 qwen2.5:7b 或 gpt-4o-mini")
	}
	return s.aiClientOrDefault().TestConnection(ctx, normalized)
}

// AISummaryContext 返回带单条超时的 context，供 worker 在派发 AI 请求前调用。
func (s *LibraryStore) AISummaryContext() (context.Context, context.CancelFunc) {
	timeout := time.Duration(normalizeAIConfig(s.AIConfig()).TimeoutSec) * time.Second
	return context.WithTimeout(context.Background(), timeout)
}

// validateAIConfigForUse 判断配置是否「够用」：未开启、地址非法或模型为空时一律视为不可用，
// 队列据此保持零任务、零网络请求。
func validateAIConfigForUse(cfg AIConfig) error {
	if !cfg.Enabled {
		return fmt.Errorf("AI 标题摘要未开启：请在设置里打开开关")
	}
	if _, err := BuildChatCompletionsURL(cfg.BaseURL); err != nil {
		return err
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return fmt.Errorf("AI 模型名称为空：请填写模型名，例如 qwen2.5:7b 或 gpt-4o-mini")
	}
	return nil
}

// NextAISummaryJob 领取一条待生成的收藏夹组卡：把组内全部成员标记为 processing 并返回任务快照。
// 未开启 AI、配置不完整、库只读/离线或没有 pending 组卡时返回 ok=false（绝不发起任何网络请求）。
// 只在主线程调用；并发上限由调用方按 OCR 队列同款的「固定 2 个 worker」控制。
func (s *LibraryStore) NextAISummaryJob() (AISummaryJob, bool, error) {
	if s.IsLibraryDisconnected {
		return AISummaryJob{}, false, fmt.Errorf("库路径已失联，AI 标题摘要队列暂停")
	}
	if s.db == nil {
		return AISummaryJob{}, false, fmt.Errorf("数据库连接未建立，无法领取 AI 标题摘要任务")
	}
	if s.IsLibraryReadOnly {
		return AISummaryJob{}, false, fmt.Errorf("当前库处于只读保护模式，AI 标题摘要任务领取已被拦截")
	}
	cfg, providerID, err := s.aiTitleConfigState()
	if err != nil {
		if errors.Is(err, errAIConfigPathUnset) {
			// 还没配置 AI：队列为空，不报错也不发请求
			return AISummaryJob{}, false, nil
		}
		return AISummaryJob{}, false, fmt.Errorf("读取 AI 配置失败（未发起任何网络请求）: %w", err)
	}
	if err := validateAIConfigForUse(cfg); err != nil {
		// 未开启或没配好：队列为空，不报错也不发请求
		return AISummaryJob{}, false, nil
	}
	groups := model.GroupItems(s.Items())
	var batchSnapshot map[string]bool
	s.aiMu.Lock()
	if s.aiProgress.Running && len(s.aiBatchKeys) > 0 {
		batchSnapshot = make(map[string]bool, len(s.aiBatchKeys))
		for k, v := range s.aiBatchKeys {
			batchSnapshot[k] = v
		}
	}
	s.aiMu.Unlock()

	// 补生成进行中时优先领取本批次内的 pending 组卡，避免期间新收藏的帖子长期插队导致批次进度停滞；
	// 若当前批次剩余任务都在 processing，则允许第二个并发槽位继续处理批次外的新入库帖子。
	passes := []func(string) bool{func(string) bool { return true }}
	if len(batchSnapshot) > 0 {
		passes = []func(string) bool{
			func(key string) bool { return batchSnapshot[key] },
			func(key string) bool { return !batchSnapshot[key] },
		}
	}
	for _, allowKey := range passes {
		for _, group := range groups {
			if !allowKey(group.Key) {
				continue
			}
			if strings.ToLower(groupAITitleStatus(group)) != aiTitleStatusPending {
				continue
			}
			// 内存可能落后于库：以数据库最新 title_locked 为准；
			// 若组卡属于正常自动队列且已加锁则跳过；若由用户显式发起单条「重新生成概要」（标记在 aiManualSummaryKeys），
			// 则允许以 SummaryOnly=true 仅更新 ai_summary 而绝不覆盖手改标题。
			isManualForce := s.isManualAISummaryKey(group.Key)
			if !model.IsCollectionGroup(group) && !isManualForce {
				continue
			}
			lockedInMem := anyMemberTitleLocked(group)
			locked, lockErr := s.aiGroupLockedInDB(group)
			if lockErr != nil {
				return AISummaryJob{}, false, lockErr
			}
			if locked {
				s.syncTitleLockedInMemory(group)
			}
			if (locked || lockedInMem) && !isManualForce {
				continue
			}
			job := buildAISummaryJob(group, cfg)
			job.ProviderID = providerID
			job.Generation = s.aiSummaryGeneration()
			job.SummaryOnly = locked || lockedInMem
			// 同步读取组内图片 OCR 正文喂给模型，避免截图/纯图帖缺少核心上下文
			if ocrCtx, ocrCancel := context.WithTimeout(context.Background(), 5*time.Second); true {
				memberDBIDs := make([]int64, 0, len(group.Members))
				for _, m := range group.Members {
					if id := itemDBID(m); id > 0 {
						memberDBIDs = append(memberDBIDs, id)
					}
				}
				if len(memberDBIDs) > 0 {
					if ocrText, ocrErr := s.readAIRuleOCRText(ocrCtx, memberDBIDs); ocrErr == nil && strings.TrimSpace(ocrText) != "" {
						job.Input.OCRText = ocrText
					}
				}
				ocrCancel()
			}
			if err := s.writeAIGroupMetaForce(group, aiTitleStatusProcessing, "", "", isManualForce); err != nil {
				return AISummaryJob{}, false, err
			}
			return job, true, nil
		}
	}
	return AISummaryJob{}, false, nil
}

// RunAISummaryJobFull 在 worker goroutine 中执行一次「AI 标题 + 完整概要」生成，不接触主线程状态。
// 注入客户端实现 AITitleSummaryClient 时同时产出精炼标题与完整概要；旧替身自动回落到 SummarizeTitle。
func (s *LibraryStore) RunAISummaryJobFull(ctx context.Context, job AISummaryJob) (AISummaryOutput, error) {
	cfg, err := s.aiConfigState()
	if err != nil {
		return AISummaryOutput{}, fmt.Errorf("读取 AI 配置失败（未发起任何网络请求）: %w", err)
	}
	if err := validateAIConfigForUse(cfg); err != nil {
		return AISummaryOutput{}, err
	}
	if providerID := strings.TrimSpace(job.ProviderID); providerID != "" {
		settings, settingsErr := LoadAISettings(s.aiConfigPath)
		if settingsErr != nil {
			return AISummaryOutput{}, settingsErr
		}
		provider, found := settings.ResolveProvider(providerID)
		if !found {
			return AISummaryOutput{}, fmt.Errorf("标题总结任务绑定的模型提供方 %s 已不存在，请重新保存配置", providerID)
		}
		nextCfg := AIConfig{Enabled: true, BaseURL: provider.BaseURL, Model: job.Model, APIKey: provider.APIKey, TimeoutSec: provider.TimeoutSec}
		if em, ok := provider.FindEnabledModel(job.Model); ok {
			nextCfg.ContextWindow = em.ContextWindow
			nextCfg.MaxOutputTokens = em.MaxOutputTokens
			nextCfg.ReasoningEffort = em.ReasoningEffort
			nextCfg.Temperature = em.Temperature
		}
		cfg = normalizeAIConfig(nextCfg)
		if err := validateAIConfigForUse(cfg); err != nil {
			return AISummaryOutput{}, err
		}
	}
	if model := strings.TrimSpace(job.Model); model != "" {
		cfg.Model = model
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(cfg.TimeoutSec)*time.Second)
		defer cancel()
	}
	client := s.aiClientOrDefault()
	if fullClient, ok := client.(AITitleSummaryClient); ok {
		return fullClient.SummarizeTitleAndSummary(ctx, cfg, job.Input)
	}
	title, err := client.SummarizeTitle(ctx, cfg, job.Input)
	if err != nil {
		return AISummaryOutput{}, err
	}
	return AISummaryOutput{Title: title}, nil
}

// RunAISummaryJob 兼容既有单标题调用入口（底层复用 RunAISummaryJobFull）。
func (s *LibraryStore) RunAISummaryJob(ctx context.Context, job AISummaryJob) (string, error) {
	out, err := s.RunAISummaryJobFull(ctx, job)
	if err != nil {
		return "", err
	}
	return out.Title, nil
}

// CompleteAISummary 兼容旧回写入口（只带标题时委托 CompleteAISummaryOutput）。
func (s *LibraryStore) CompleteAISummary(job AISummaryJob, title string, runErr error) error {
	return s.CompleteAISummaryOutput(job, AISummaryOutput{Title: title}, runErr)
}

// CompleteAISummaryOutput 把 worker 回传的「标题 + 完整概要」（或失败原因）写回组卡：
//   - 结果代号过期（配置变更/关闭/切库）、组卡已删除：直接丢弃，绝不覆盖；
//   - 非 SummaryOnly 且用户期间手改加锁：丢弃结果，状态回到未排队；
//   - SummaryOnly（用户显式重生成概要且标题已锁）：只写 external_meta.ai_summary，绝不改写 items.name；
//   - 成功：同组全部成员写入标题（未锁时）与 ai_summary、重建 FTS 行；
//   - 失败：只记 failed + 中文原因（不含明文 key），原内容原样保留。
func (s *LibraryStore) CompleteAISummaryOutput(job AISummaryJob, out AISummaryOutput, runErr error) error {
	if job.Generation == 0 || job.Generation != s.aiSummaryGeneration() {
		// 过期或缺失代号：配置已变更、补生成已停止、库已关闭或已切库，本次结果一律作废
		return nil
	}
	if s.IsLibraryDisconnected {
		return s.abandonAIInFlight(job, "库路径已失联，AI 标题与概要结果未写入")
	}
	if s.db == nil {
		return s.abandonAIInFlight(job, "数据库连接未建立，AI 标题与概要结果未写入")
	}
	if s.IsLibraryReadOnly {
		return s.abandonAIInFlight(job, "当前库处于只读保护模式，无法写入 AI 标题与概要结果")
	}
	if strings.TrimSpace(job.ItemID) == "" {
		return s.abandonAIInFlight(job, "AI 标题与概要结果缺少条目 id，无法回写")
	}
	s.clearManualAISummaryKey(job.GroupKey)

	group, ok := s.GroupForItem(job.ItemID)
	if !ok {
		s.advanceAISummaryProgress(job.GroupKey, true, "")
		return nil
	}
	if !job.SummaryOnly && anyMemberTitleLocked(group) {
		if err := s.writeAIGroupMeta(group, "", "", ""); err != nil {
			return s.abandonAIInFlight(job, fmt.Sprintf("AI 标题状态未写入：%v", err))
		}
		s.advanceAISummaryProgress(job.GroupKey, true, "")
		return nil
	}

	if runErr != nil {
		message := sanitizeAIErrorMessage(runErr, s.AIConfig().APIKey)
		if err := s.writeAIGroupMetaForce(group, aiTitleStatusFailed, "", message, job.SummaryOnly); err != nil {
			return s.abandonAIInFlight(job, fmt.Sprintf("AI 标题失败状态未写入：%v", err))
		}
		s.advanceAISummaryProgress(job.GroupKey, false, message)
		return nil
	}

	newTitle := strings.TrimSpace(out.Title)
	newSummary := strings.TrimSpace(out.Summary)
	if newTitle == "" && newSummary == "" {
		message := "AI 返回了空内容，已保留原标题与概要"
		if err := s.writeAIGroupMetaForce(group, aiTitleStatusFailed, "", message, job.SummaryOnly); err != nil {
			return s.abandonAIInFlight(job, fmt.Sprintf("AI 标题失败状态未写入：%v", err))
		}
		s.advanceAISummaryProgress(job.GroupKey, false, message)
		return nil
	}

	model := strings.TrimSpace(job.Model)
	if model == "" {
		model = s.AIConfig().Model
	}
	if err := s.applyAIGroupTitleAndSummary(group, newTitle, newSummary, model, job.SummaryOnly); err != nil {
		if errors.Is(err, errAIGroupTitleLocked) {
			s.advanceAISummaryProgress(job.GroupKey, true, "")
			return nil
		}
		message := sanitizeAIErrorMessage(err, s.AIConfig().APIKey)
		if writeErr := s.writeAIGroupMetaForce(group, aiTitleStatusFailed, "", message, job.SummaryOnly); writeErr != nil {
			return s.abandonAIInFlight(job, message)
		}
		s.advanceAISummaryProgress(job.GroupKey, false, message)
		return fmt.Errorf("AI 标题与概要写入失败（已标记失败，可重试）: %w", err)
	}
	s.advanceAISummaryProgress(job.GroupKey, true, "")
	return nil
}

// EnqueueGroupAISummary 把单条组卡显式加入 AI 标题与概要队列（供右侧检查器「生成 / 重新生成」按钮调用）。
// 当标题已被用户手改锁定时，仅更新 ai_summary 概要，绝不覆盖手改标题。
func (s *LibraryStore) EnqueueGroupAISummary(itemID string, force bool) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("数据库连接未建立，无法排队生成概要")
	}
	if s.IsLibraryDisconnected {
		return fmt.Errorf("当前库路径已失联，无法排队生成概要")
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前库处于只读保护模式，无法生成概要")
	}
	cfg, err := s.aiConfigState()
	if err != nil {
		return err
	}
	if err := validateAIConfigForUse(cfg); err != nil {
		return err
	}
	group, ok := s.GroupForItem(strings.TrimSpace(itemID))
	if !ok {
		return fmt.Errorf("找不到要生成概要的条目")
	}
	if !force && !model.IsCollectionGroup(group) {
		return fmt.Errorf("当前条目不属于收藏夹，无法自动排队")
	}
	s.markManualAISummaryKey(group.Key)
	return s.writeAIGroupMetaForce(group, aiTitleStatusPending, "", "", true)
}

func (s *LibraryStore) markManualAISummaryKey(key string) {
	if s == nil || strings.TrimSpace(key) == "" {
		return
	}
	s.aiMu.Lock()
	defer s.aiMu.Unlock()
	if s.aiManualKeys == nil {
		s.aiManualKeys = make(map[string]bool)
	}
	s.aiManualKeys[key] = true
}

func (s *LibraryStore) isManualAISummaryKey(key string) bool {
	if s == nil || strings.TrimSpace(key) == "" {
		return false
	}
	s.aiMu.Lock()
	defer s.aiMu.Unlock()
	return s.aiManualKeys[key]
}

func (s *LibraryStore) clearManualAISummaryKey(key string) {
	if s == nil || strings.TrimSpace(key) == "" {
		return
	}
	s.aiMu.Lock()
	defer s.aiMu.Unlock()
	delete(s.aiManualKeys, key)
}

// abandonAIInFlight 处理「结果无法写库」的兜底（库失联 / 只读 / 无连接 / 写库失败）：
// 把内存里仍卡在 processing 的成员复位为未排队、结束进度并记 LastError，避免永久卡死；
// 同时如实返回错误，绝不静默吞错。
func (s *LibraryStore) abandonAIInFlight(job AISummaryJob, reason string) error {
	s.resetAIProcessingInMemory(job, reason)
	return errors.New(reason)
}

// resetAIProcessingInMemory 把本次任务涉及的成员从内存的 processing 复位为「未排队」，
// 并把补生成进度收尾（Running=false + LastError）。数据库不可写时这是唯一能让界面不停在「生成中」的路径。
func (s *LibraryStore) resetAIProcessingInMemory(job AISummaryJob, reason string) {
	ids := make(map[string]bool, len(job.MemberIDs)+1)
	if strings.TrimSpace(job.ItemID) != "" {
		ids[job.ItemID] = true
	}
	for _, id := range job.MemberIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			ids[trimmed] = true
		}
	}
	for i := range s.baseItems {
		if !ids[s.baseItems[i].ID] {
			continue
		}
		if strings.ToLower(strings.TrimSpace(s.baseItems[i].AITitleStatus)) != aiTitleStatusProcessing {
			continue
		}
		s.baseItems[i].AITitleStatus = ""
	}
	s.aiMu.Lock()
	defer s.aiMu.Unlock()
	s.aiProgress.Running = false
	if trimmed := strings.TrimSpace(reason); trimmed != "" {
		s.aiProgress.LastError = trimmed
	}
}

// EnqueueNewCollectionAISummary 把新入库的收藏夹组卡标记为待生成（AI 未开启或配置不合法时是纯空操作）。
// 只写 external_meta 的排队状态，不发起任何网络请求，热路径零延迟。
func (s *LibraryStore) EnqueueNewCollectionAISummary(itemIDs []string) {
	if s == nil || len(itemIDs) == 0 {
		return
	}
	if s.db == nil || s.IsLibraryReadOnly || s.IsLibraryDisconnected {
		return
	}
	cfg, err := s.aiConfigState()
	if err != nil || validateAIConfigForUse(cfg) != nil {
		return
	}
	interested := make(map[string]bool, len(itemIDs))
	for _, id := range itemIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			interested[trimmed] = true
		}
	}
	if len(interested) == 0 {
		return
	}
	for _, group := range model.GroupItems(s.Items()) {
		if !model.IsCollectionGroup(group) {
			continue
		}
		hit := false
		for _, member := range group.Members {
			if interested[member.ID] {
				hit = true
				break
			}
		}
		if !hit || anyMemberTitleLocked(group) {
			continue
		}
		status := strings.ToLower(groupAITitleStatus(group))
		if status == aiTitleStatusReady || status == aiTitleStatusPending || status == aiTitleStatusProcessing || anyMemberHasAISummary(group) {
			continue
		}
		if err := s.writeAIGroupMeta(group, aiTitleStatusPending, "", ""); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("AI 标题摘要排队失败：%v", err))
		}
	}
}

// StartAISummaryBackfill 为当前库里「归属收藏夹、未加 title_locked、且 ai_title_status != ready」的组卡排队，
// 返回总计与实时进度。只写 external_meta 排队状态，不联网。
func (s *LibraryStore) StartAISummaryBackfill() (AISummaryProgress, error) {
	if s.IsLibraryDisconnected {
		return AISummaryProgress{}, fmt.Errorf("当前库路径已失联，无法补生成 AI 标题")
	}
	if s.db == nil {
		return AISummaryProgress{}, fmt.Errorf("数据库连接未建立，无法补生成 AI 标题")
	}
	if s.IsLibraryReadOnly {
		return AISummaryProgress{}, fmt.Errorf("当前库处于只读保护模式，无法补生成 AI 标题")
	}
	cfg, err := s.aiConfigState()
	if err != nil {
		return AISummaryProgress{}, fmt.Errorf("读取 AI 配置失败（未发起任何网络请求）: %w", err)
	}
	if err := validateAIConfigForUse(cfg); err != nil {
		return AISummaryProgress{}, err
	}
	if current := s.AISummaryProgress(); current.Running {
		return current, fmt.Errorf("AI 标题补生成已在进行中：已完成 %d / 总计 %d，可先点停止", current.Done+current.Failed, current.Total)
	}

	batchKeys := make(map[string]bool)
	for _, group := range model.GroupItems(s.Items()) {
		if !model.IsCollectionGroup(group) || anyMemberTitleLocked(group) {
			continue
		}
		status := strings.ToLower(groupAITitleStatus(group))
		if status == aiTitleStatusReady || anyMemberHasAISummary(group) {
			continue
		}
		batchKeys[group.Key] = true
		if status == aiTitleStatusPending || status == aiTitleStatusProcessing {
			// 已在队列里的组卡只需纳入本批次统计，避免重复写库，也不作废在途领取
			continue
		}
		if err := s.writeAIGroupMeta(group, aiTitleStatusPending, "", ""); err != nil {
			return AISummaryProgress{}, err
		}
	}

	total := len(batchKeys)
	// 不递增 aiGeneration：同一可用配置与同一库下，已领取的自动队列任务应照常完成回写，
	// 绝不能因点了一次补生成而被当成过期结果丢弃并永久留在 processing。
	s.aiMu.Lock()
	s.aiBatchKeys = batchKeys
	s.aiProgress = AISummaryProgress{Running: total > 0, Total: total}
	s.aiMu.Unlock()
	return s.AISummaryProgress(), nil
}

// StopAISummaryBackfill 停止补生成：作废在飞结果，并把排队中的状态清空，队列立即停摆。
func (s *LibraryStore) StopAISummaryBackfill() {
	s.invalidateAISummaryGeneration()
	if s == nil || s.db == nil || s.IsLibraryReadOnly || s.IsLibraryDisconnected {
		return
	}
	if err := s.updateAIStatusRows(map[string]string{
		aiTitleStatusPending:    "",
		aiTitleStatusProcessing: "",
	}); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("停止 AI 标题补生成时清理队列失败：%v", err))
	}
}

// AISummaryProgress 返回当前补生成进度快照。
func (s *LibraryStore) AISummaryProgress() AISummaryProgress {
	if s == nil {
		return AISummaryProgress{}
	}
	s.aiMu.Lock()
	defer s.aiMu.Unlock()
	return s.aiProgress
}

// ResetInterruptedAISummary 在可写打开库时把上次进程遗留的 processing 收回收待领取；
// 队列以 external_meta 为准，进程被杀时只有库里的在飞标记需要复位。
func (s *LibraryStore) ResetInterruptedAISummary() error {
	if s == nil || s.db == nil {
		return fmt.Errorf("数据库连接未建立，无法重置 AI 标题摘要队列")
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前库处于只读保护模式，无法重置 AI 标题摘要队列")
	}
	s.invalidateAISummaryGeneration()
	return s.updateAIStatusRows(map[string]string{aiTitleStatusProcessing: aiTitleStatusPending})
}

// MARK: - 内部实现

// aiSummaryGeneration 返回当前队列代号（配置变更、停止、切库都会推进）。
func (s *LibraryStore) aiSummaryGeneration() int64 {
	s.aiMu.Lock()
	defer s.aiMu.Unlock()
	return s.aiGeneration
}

// invalidateAISummaryGeneration 推进代号并结束进度：此后所有在飞结果一律作废。
func (s *LibraryStore) invalidateAISummaryGeneration() {
	if s == nil {
		return
	}
	s.aiMu.Lock()
	defer s.aiMu.Unlock()
	s.aiGeneration++
	s.aiBatchKeys = nil
	s.aiManualKeys = nil
	s.aiProgress.Running = false
}

// advanceAISummaryProgress 推进一次补生成进度；只统计当前批次登记过的组卡，
// 既不会重复计数，也不会被批次期间新入库（或早于批次完成）的自动任务虚增进度。
func (s *LibraryStore) advanceAISummaryProgress(groupKey string, success bool, lastError string) {
	s.aiMu.Lock()
	defer s.aiMu.Unlock()
	if !s.aiProgress.Running || groupKey == "" || !s.aiBatchKeys[groupKey] {
		return
	}
	delete(s.aiBatchKeys, groupKey)
	finished := s.aiProgress.Done + s.aiProgress.Failed
	if finished < s.aiProgress.Total {
		if success {
			s.aiProgress.Done++
		} else {
			s.aiProgress.Failed++
			if trimmed := strings.TrimSpace(lastError); trimmed != "" {
				s.aiProgress.LastError = trimmed
			}
		}
	}
	if s.aiProgress.Done+s.aiProgress.Failed >= s.aiProgress.Total || len(s.aiBatchKeys) == 0 {
		s.aiProgress.Running = false
		s.aiBatchKeys = nil
	}
}

// sanitizeAIErrorMessage 把失败原因压成可直接展示的中文单行文本，并确保明文密钥被替换成掩码。
func sanitizeAIErrorMessage(err error, apiKey string) string {
	message := strings.TrimSpace(err.Error())
	if message == "" {
		message = "AI 标题生成失败（原因不明）"
	}
	message = redactAPIKey(message, apiKey)
	message = strings.Join(strings.Fields(message), " ")
	return truncateRunes(message, 500)
}

// anyMemberTitleLocked 判断组内是否有成员被用户手改过标题：只要有一个，整组都不允许 AI 覆盖。
func anyMemberTitleLocked(group model.ItemGroup) bool {
	for _, member := range group.Members {
		if member.TitleLocked {
			return true
		}
	}
	return false
}

// anyMemberHasAISummary 判断组内是否已有持久化 AI 概要，供批量总结跳过已总结条目。
func anyMemberHasAISummary(group model.ItemGroup) bool {
	if strings.TrimSpace(group.Cover.AISummary) != "" {
		return true
	}
	for _, member := range group.Members {
		if strings.TrimSpace(member.AISummary) != "" {
			return true
		}
	}
	return false
}

// groupAITitleStatus 严格按全组成员聚合组卡的 AI 标题状态（不能以首个非空值代表全组）：
//
//  1. 任一成员 processing → processing
//  2. 否则任一成员 pending → pending
//  3. 否则任一成员 failed → failed
//  4. 否则全部成员 ready → ready
//  5. 其余（如老成员 ready + 新并入成员 ""）→ ""（未全组就绪，允许入队补全）
func groupAITitleStatus(group model.ItemGroup) string {
	hasPending := false
	hasFailed := false
	allReady := true
	for _, member := range group.Members {
		status := strings.ToLower(strings.TrimSpace(member.AITitleStatus))
		switch status {
		case aiTitleStatusProcessing:
			return aiTitleStatusProcessing
		case aiTitleStatusPending:
			hasPending = true
		case aiTitleStatusFailed:
			hasFailed = true
		}
		if status != aiTitleStatusReady {
			allReady = false
		}
	}
	switch {
	case hasPending:
		return aiTitleStatusPending
	case hasFailed:
		return aiTitleStatusFailed
	case allReady && len(group.Members) > 0:
		return aiTitleStatusReady
	default:
		return ""
	}
}

// buildAISummaryJob 把组卡事实装成任务：X 帖子复用结构化正文解析，其他平台退回备注 / text 字段。
func buildAISummaryJob(group model.ItemGroup, cfg AIConfig) AISummaryJob {
	post := model.ParseGroupPost(group)
	input := AISummaryInput{
		Platform:     model.PlatformForGroup(group),
		AuthorName:   post.AuthorName,
		AuthorHandle: post.AuthorHandle,
		Text:         post.Text,
		QuotedAuthor: post.QuotedAuthor,
		QuotedText:   post.QuotedText,
		CurrentTitle: model.DisplayTitleForGroup(group),
		Tags:         append([]string(nil), group.Cover.Tags...),
	}
	if input.AuthorName == "" {
		input.AuthorName = strings.TrimSpace(group.Cover.ExternalAuthorName)
	}
	if input.AuthorHandle == "" {
		input.AuthorHandle = strings.TrimSpace(group.Cover.ExternalAuthorHandle)
	}
	if strings.TrimSpace(input.Text) == "" {
		// 非 X 平台的剪藏没有结构化正文：退回 external_meta.text / 备注作为可概括内容。
		// 旧库 X 帖若本身无正文但引用或 alt 文本仍在，则不拿旧版 note 脚手架充当正文。
		input.Text = strings.TrimSpace(group.Cover.ExternalPostText)
		legacyPostHasContent := strings.TrimSpace(post.QuotedText) != "" || strings.TrimSpace(post.AltText) != ""
		if input.Text == "" && !legacyPostHasContent {
			input.Text = strings.TrimSpace(group.Cover.Note)
		}
	} else if note := model.ExtractGroupUserNote(group); note != "" {
		input.Note = note
	}

	memberIDs := make([]string, 0, len(group.Members))
	for _, member := range group.Members {
		memberIDs = append(memberIDs, member.ID)
	}
	return AISummaryJob{
		GroupKey:  group.Key,
		ItemID:    group.Cover.ID,
		MemberIDs: memberIDs,
		Model:     cfg.Model,
		Input:     input,
	}
}

// readAIGroupMetas 读取组内成员的 external_meta（解析成 map）并返回每行的原串（CAS 校验用）。
// 非空却不是合法 JSON 对象时明确报错：绝不静默当成空对象，否则会把已有的 title_locked 抹掉。
func (s *LibraryStore) readAIGroupMetas(ctx context.Context, ids []int64) (map[int64]map[string]any, map[int64]string, error) {
	metas := make(map[int64]map[string]any, len(ids))
	raws := make(map[int64]string, len(ids))
	if len(ids) == 0 {
		return metas, raws, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.Query(ctx, `SELECT id, COALESCE(external_meta, '') FROM items WHERE id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("读取条目的外部元信息失败: %w", err)
	}
	for _, row := range rows.Values {
		if len(row) < 2 {
			continue
		}
		dbID, ok := row[0].(int64)
		if !ok || dbID <= 0 {
			continue
		}
		rawMeta, _ := row[1].(string)
		meta, decodeErr := decodeExistingExternalMeta(rawMeta)
		if decodeErr != nil {
			return nil, nil, fmt.Errorf("条目 %s 的 %w", dbItemID(dbID), decodeErr)
		}
		metas[dbID] = meta
		raws[dbID] = rawMeta
	}
	return metas, raws, nil
}

// aiMetaTitleLocked 判断一条已解析的 external_meta 是否带「手改标题锁」。
func aiMetaTitleLocked(meta map[string]any) bool {
	if meta == nil {
		return false
	}
	locked, _ := meta["title_locked"].(bool)
	return locked
}

// aiGroupLockedInDB 从数据库最新事实判断组内是否已有成员被手工加锁（内存可能落后于库）。
// 读库失败时如实返回错误，绝不静默当成未加锁。
func (s *LibraryStore) aiGroupLockedInDB(group model.ItemGroup) (bool, error) {
	ids := make([]int64, 0, len(group.Members))
	for _, member := range group.Members {
		if id := itemDBID(member); id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	metas, _, err := s.readAIGroupMetas(ctx, ids)
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		if aiMetaTitleLocked(metas[id]) {
			return true, nil
		}
	}
	return false, nil
}

// syncTitleLockedInMemory 把组内成员的内存 TitleLocked 同步为 true（库里已经加锁的事实必须反映到界面）。
func (s *LibraryStore) syncTitleLockedInMemory(group model.ItemGroup) {
	ids := make(map[string]bool, len(group.Members))
	for _, member := range group.Members {
		ids[member.ID] = true
	}
	for i := range s.baseItems {
		if ids[s.baseItems[i].ID] {
			s.baseItems[i].TitleLocked = true
		}
	}
}

// aiMetaCASGuardKey 是 CAS 守卫专用的 meta 键：仅在事务内临时出现，用来把「CAS 未命中」变成事务失败。
const aiMetaCASGuardKey = "assetry-ai-meta-cas-guard"

// casMetaStatement 生成「原值 CAS 校验」的 external_meta 更新语句：
// WHERE 带上读到的原串，并发刚改过这一列时不会命中（见 aiMetaCASGuardStatement）。
func casMetaStatement(id int64, encoded, rawMeta string) sqlite.Statement {
	return sqlite.Statement{
		SQL:  `UPDATE items SET external_meta = ? WHERE id = ? AND COALESCE(external_meta, '') = ?`,
		Args: []any{encoded, id, rawMeta},
	}
}

// aiMetaCASGuardStatement 生成事务内的 CAS 守卫语句：
// 若该行 external_meta 已不是期望值（CAS 没命中），这里插入一行违反 NOT NULL 约束的记录，
// 让整个事务在 SQLite 内部回滚——彻底封死「检查—写入」窗口，绝不留下半截写入。
func aiMetaCASGuardStatement(id int64, expected string) sqlite.Statement {
	return sqlite.Statement{
		SQL: `INSERT INTO meta(key, value)
SELECT ?, NULL
WHERE NOT EXISTS (SELECT 1 FROM items WHERE id = ? AND COALESCE(external_meta, '') = ?)`,
		Args: []any{aiMetaCASGuardKey, id, expected},
	}
}

// appendMetaCAS 把「CAS 守卫 + CAS 更新」成对追加进事务语句。
// 守卫必须排在更新之前：它校验的是「更新前 external_meta 仍等于读到的原串」，
// 一旦不一致就插入违规行让整个事务在 SQLite 内部回滚（守卫下标用于翻译错误信息）。
func appendMetaCAS(stmts []sqlite.Statement, guardIndexes map[int]int64, id int64, update sqlite.Statement, expected string) []sqlite.Statement {
	guardIndexes[len(stmts)] = id
	stmts = append(stmts, aiMetaCASGuardStatement(id, expected))
	return append(stmts, update)
}

// translateMetaCASError 把 CAS 守卫触发的事务失败翻译成直白中文错误；
// 第二个返回值表示「确实是 CAS 守卫失败」，其它错误由调用方原样包裹。
func translateMetaCASError(err error, guardIndexes map[int]int64) (error, bool) {
	if err == nil {
		return nil, false
	}
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) {
		return err, false
	}
	// 错误文本形如「sqlite: statement N: ...」：按语句序号找到是哪一条守卫触发的
	id := metaCASGuardIndex(err.Error(), guardIndexes)
	if id <= 0 {
		return err, false
	}
	return fmt.Errorf("条目 %s 的外部元信息在写入期间被并发修改，已中止本次写入（未做任何改动）", dbItemID(id)), true
}

// metaCASGuardIndex 从 SQLite 错误文本里解析失败的语句序号，命中守卫时返回对应条目主键。
func metaCASGuardIndex(message string, guardIndexes map[int]int64) int64 {
	const marker = "statement "
	pos := strings.Index(message, marker)
	if pos < 0 {
		return 0
	}
	rest := message[pos+len(marker):]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0
	}
	n, convErr := strconv.Atoi(rest[:end])
	if convErr != nil {
		return 0
	}
	// SQLite 语句序号从 1 开始，而 guardIndexes 记录的是 0 基下标
	return guardIndexes[n-1]
}

// writeAIGroupMeta 把 AI 标题状态写进组内全部成员的 external_meta（同一个事务、严守 16KB 上限），
// 并同步内存条目。status 为空串表示清掉排队状态；model / aiErr 为空串时清掉对应字段。
func (s *LibraryStore) writeAIGroupMeta(group model.ItemGroup, status, model, aiError string) error {
	return s.writeAIGroupMetaForce(group, status, model, aiError, false)
}

// writeAIGroupMetaForce 同 writeAIGroupMeta；当 allowWhenLocked 为 true（显式单条重生成概要）时，
// 保留既有 title_locked 锁不变，仅允许更新排队/处理/失败状态以完成仅概要刷新。
func (s *LibraryStore) writeAIGroupMetaForce(group model.ItemGroup, status, model, aiError string, allowWhenLocked bool) error {
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，AI 标题状态未写入")
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前库处于只读保护模式，无法写入 AI 标题状态")
	}
	ids := make([]int64, 0, len(group.Members))
	for _, member := range group.Members {
		if id := itemDBID(member); id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return fmt.Errorf("组卡 %s 缺少已落库成员，AI 标题状态未写入", group.Key)
	}
	idSet := make(map[string]bool, len(ids))
	for _, id := range ids {
		idSet[dbItemID(id)] = true
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	metas, raws, err := s.readAIGroupMetas(ctx, ids)
	if err != nil {
		return err
	}
	trimmedError := truncateRunes(strings.TrimSpace(aiError), 500)
	effectiveStatus, effectiveModel, effectiveError := status, model, trimmedError
	// 写库前以数据库最新事实为准：任一成员已手工加锁时保留 title_locked，
	// 自动队列直接清掉排队态；仅显式单条刷新概要（allowWhenLocked）允许推进状态。
	locked := false
	for _, id := range ids {
		if aiMetaTitleLocked(metas[id]) {
			locked = true
			break
		}
	}
	if locked {
		s.syncTitleLockedInMemory(group)
		if !allowWhenLocked {
			effectiveStatus, effectiveModel, effectiveError = "", "", ""
		}
	}
	stmts := make([]sqlite.Statement, 0, len(ids)*2)
	guardIndexes := make(map[int]int64, len(ids))
	for _, id := range ids {
		meta := metas[id]
		if meta == nil {
			meta = map[string]any{}
		}
		if effectiveStatus == "" {
			delete(meta, "ai_title_status")
		} else {
			meta["ai_title_status"] = effectiveStatus
		}
		if effectiveModel == "" {
			delete(meta, "ai_title_model")
		} else {
			meta["ai_title_model"] = effectiveModel
		}
		if effectiveError == "" {
			delete(meta, "ai_title_error")
		} else {
			meta["ai_title_error"] = effectiveError
		}
		encoded, err := encodeExternalMeta(meta)
		if err != nil {
			return fmt.Errorf("写入 AI 标题状态失败（条目 %d）: %w", id, err)
		}
		stmts = appendMetaCAS(stmts, guardIndexes, id, casMetaStatement(id, encoded, raws[id]), raws[id])
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		if casErr, ok := translateMetaCASError(err, guardIndexes); ok {
			return fmt.Errorf("写入 AI 标题状态失败：%w", casErr)
		}
		return fmt.Errorf("写入 AI 标题状态失败: %w", err)
	}

	for i := range s.baseItems {
		if !idSet[s.baseItems[i].ID] {
			continue
		}
		s.baseItems[i].AITitleStatus = effectiveStatus
		s.baseItems[i].AITitleModel = effectiveModel
		s.baseItems[i].AITitleError = effectiveError
	}
	return nil
}

// applyAIGroupTitle 把 AI 标题同步写到组内全部成员（委托给 applyAIGroupTitleAndSummary）。
func (s *LibraryStore) applyAIGroupTitle(group model.ItemGroup, title, model string) error {
	return s.applyAIGroupTitleAndSummary(group, title, "", model, false)
}

// applyAIGroupTitleAndSummary 原子更新同组全部成员的标题（未锁且非 SummaryOnly 时）、ai_summary 概要正文、状态与 FTS5。
func (s *LibraryStore) applyAIGroupTitleAndSummary(group model.ItemGroup, title, summary, modelName string, summaryOnly bool) error {
	if s.IsLibraryDisconnected {
		return fmt.Errorf("库路径已失联，无法写入 AI 标题与概要")
	}
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，无法写入 AI 标题与概要")
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前库处于只读保护模式，无法写入 AI 标题与概要")
	}
	type memberRow struct {
		item model.AssetItem
		id   int64
	}
	members := make([]memberRow, 0, len(group.Members))
	ids := make([]int64, 0, len(group.Members))
	for _, member := range group.Members {
		id := itemDBID(member)
		if id <= 0 {
			continue
		}
		members = append(members, memberRow{item: member, id: id})
		ids = append(ids, id)
	}
	if len(members) == 0 {
		return fmt.Errorf("组卡 %s 缺少已落库成员，AI 标题与概要未写入", group.Key)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	metas, raws, err := s.readAIGroupMetas(ctx, ids)
	if err != nil {
		return err
	}
	// 真正写库前再看一眼数据库最新事实：任一成员刚被手工加锁且非 SummaryOnly 就立即中止，绝不写 items.name。
	dbLocked := false
	for _, id := range ids {
		if aiMetaTitleLocked(metas[id]) {
			dbLocked = true
			break
		}
	}
	if dbLocked && !summaryOnly {
		s.syncTitleLockedInMemory(group)
		return fmt.Errorf("组卡 %s：%w", group.Key, errAIGroupTitleLocked)
	}
	writeTitle := !summaryOnly && !dbLocked && strings.TrimSpace(title) != ""
	// 正文列单独读取：X 纯文字帖的正文只存在 items.body，内存 Note 为空
	bodies := make(map[int64]string, len(ids))
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.Query(ctx, `SELECT id, COALESCE(body, '') FROM items WHERE id IN (`+placeholders+`)`, args...)
	if err != nil {
		return fmt.Errorf("读取条目正文失败: %w", err)
	}
	for _, row := range rows.Values {
		if len(row) < 2 {
			continue
		}
		dbID, ok := row[0].(int64)
		if !ok {
			continue
		}
		body, _ := row[1].(string)
		bodies[dbID] = body
	}

	nowMs := s.nowFn().UnixMilli()
	stmts := make([]sqlite.Statement, 0, len(members)*5)
	guardIndexes := make(map[int]int64, len(members))
	for _, member := range members {
		meta := metas[member.id]
		if meta == nil {
			meta = map[string]any{}
		}
		meta["ai_title_status"] = aiTitleStatusReady
		if strings.TrimSpace(modelName) != "" {
			meta["ai_title_model"] = modelName
		}
		if strings.TrimSpace(summary) != "" {
			meta["ai_summary"] = strings.TrimSpace(summary)
		}
		delete(meta, "ai_title_error")
		encoded, err := encodeExternalMeta(meta)
		if err != nil {
			return fmt.Errorf("写入 AI 标题与概要状态失败（条目 %d）: %w", member.id, err)
		}
		updated := member.item
		if writeTitle {
			updated.Title = title
		}
		if strings.TrimSpace(summary) != "" {
			updated.AISummary = strings.TrimSpace(summary)
		}
		var updateStmt sqlite.Statement
		if writeTitle {
			updateStmt = sqlite.Statement{
				SQL:  `UPDATE items SET name = ?, external_meta = ?, updated_at = ? WHERE id = ? AND COALESCE(external_meta, '') = ?`,
				Args: []any{title, encoded, nowMs, member.id, raws[member.id]},
			}
		} else {
			updateStmt = sqlite.Statement{
				SQL:  `UPDATE items SET external_meta = ?, updated_at = ? WHERE id = ? AND COALESCE(external_meta, '') = ?`,
				Args: []any{encoded, nowMs, member.id, raws[member.id]},
			}
		}
		stmts = appendMetaCAS(stmts, guardIndexes, member.id, updateStmt, raws[member.id])
		stmts = append(stmts,
			sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{member.id}},
			sqlite.Statement{
				SQL:  `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`,
				Args: []any{member.id, buildItemFTSBody(updated, bodies[member.id])},
			},
		)
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		if casErr, ok := translateMetaCASError(err, guardIndexes); ok {
			return fmt.Errorf("写入 AI 标题与概要失败：%w", casErr)
		}
		return fmt.Errorf("写入 AI 标题与概要失败: %w", err)
	}

	updatedAt := time.UnixMilli(nowMs)
	for i := range s.baseItems {
		for _, member := range members {
			if s.baseItems[i].ID != dbItemID(member.id) {
				continue
			}
			if writeTitle {
				s.baseItems[i].Title = title
			}
			if strings.TrimSpace(summary) != "" {
				s.baseItems[i].AISummary = strings.TrimSpace(summary)
			}
			s.baseItems[i].UpdatedAt = updatedAt
			s.baseItems[i].AITitleStatus = aiTitleStatusReady
			if strings.TrimSpace(modelName) != "" {
				s.baseItems[i].AITitleModel = modelName
			}
			s.baseItems[i].AITitleError = ""
			break
		}
	}
	s.invalidateSearchCache()
	return nil
}

// updateAIStatusRows 扫描带 ai_title_status 的 external_meta，按 updates（旧值→新值，空串表示删除字段）改写，
// 并同步内存条目。逐行独立 UPDATE、同一个事务提交，零表结构变更。
func (s *LibraryStore) updateAIStatusRows(updates map[string]string) error {
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，无法整理 AI 标题状态")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT id, COALESCE(external_meta, '') FROM items
WHERE deleted_at IS NULL AND IFNULL(external_meta, '') LIKE '%ai_title_status%'`)
	if err != nil {
		return fmt.Errorf("读取 AI 标题摘要队列失败: %w", err)
	}

	type aiStatusChange struct {
		id       int64
		metaJSON string
		status   string
	}
	changes := make([]aiStatusChange, 0, len(rows.Values))
	for _, row := range rows.Values {
		if len(row) < 2 {
			continue
		}
		dbID, ok := row[0].(int64)
		if !ok || dbID <= 0 {
			continue
		}
		rawMeta, _ := row[1].(string)
		meta := map[string]any{}
		if trimmed := strings.TrimSpace(rawMeta); trimmed != "" {
			if err := json.Unmarshal([]byte(trimmed), &meta); err != nil {
				continue
			}
		}
		current, _ := meta["ai_title_status"].(string)
		next, hit := updates[strings.ToLower(strings.TrimSpace(current))]
		if !hit {
			continue
		}
		if next == "" {
			delete(meta, "ai_title_status")
		} else {
			meta["ai_title_status"] = next
		}
		encoded, err := encodeExternalMeta(meta)
		if err != nil {
			return fmt.Errorf("整理 AI 标题状态失败（条目 %d）: %w", dbID, err)
		}
		changes = append(changes, aiStatusChange{id: dbID, metaJSON: encoded, status: next})
	}
	if len(changes) == 0 {
		return nil
	}

	stmts := make([]sqlite.Statement, 0, len(changes))
	for _, change := range changes {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `UPDATE items SET external_meta = ? WHERE id = ?`,
			Args: []any{change.metaJSON, change.id},
		})
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("整理 AI 标题状态失败: %w", err)
	}

	for _, change := range changes {
		id := dbItemID(change.id)
		for i := range s.baseItems {
			if s.baseItems[i].ID == id {
				s.baseItems[i].AITitleStatus = change.status
				break
			}
		}
	}
	return nil
}
