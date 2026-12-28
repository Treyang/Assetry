package ai

import (
	"assetry/internal/core/model"
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

type AIProviderPreset struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	BaseURL        string `json:"base_url"`
	Description    string `json:"description"`
	RequiresAPIKey bool   `json:"requires_api_key"`
}

func AIProviderPresets() []AIProviderPreset {
	return []AIProviderPreset{{ID: "openai_compat", Name: "OpenAI 兼容（自定义）", Kind: AIProviderKindOpenAICompat, BaseURL: "https://api.openai.com/v1", Description: "填写任意 OpenAI 兼容接口地址（公网须为 https，本机环回可用 http），并填入 API Key", RequiresAPIKey: true}, {ID: "ollama", Name: "Ollama（本机）", Kind: AIProviderKindOpenAICompat, BaseURL: "http://127.0.0.1:11434/v1", Description: "本机 Ollama 服务，默认端口 11434，无需 API Key"}, {ID: "lm_studio", Name: "LM Studio（本机）", Kind: AIProviderKindOpenAICompat, BaseURL: "http://127.0.0.1:1234/v1", Description: "本机 LM Studio 服务，默认端口 1234，无需 API Key"}}
}
func IsLoopbackBaseURL(raw string) bool {
	if p, err := url.Parse(strings.TrimSpace(raw)); err == nil && p.Hostname() != "" {
		return isAILoopbackHost(p.Hostname())
	}
	s := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(raw), "http://"), "https://")
	if idx := strings.IndexAny(s, "/:?#"); idx >= 0 {
		s = s[:idx]
	}
	return s != "" && isAILoopbackHost(s)
}
func StripThinkTags(text string) string {
	if text == "" {
		return ""
	}
	lower, i := strings.ToLower(text), 0
	var b strings.Builder
	for i < len(text) {
		oi, ci := strings.Index(lower[i:], "<think"), strings.Index(lower[i:], "</think")
		if oi < 0 && ci < 0 {
			b.WriteString(text[i:])
			break
		}
		if ci >= 0 && (oi < 0 || ci < oi) {
			b.WriteString(text[i : i+ci])
			if gt := strings.IndexByte(lower[i+ci:], '>'); gt < 0 {
				break
			} else {
				i += ci + gt + 1
			}
			continue
		}
		b.WriteString(text[i : i+oi])
		gt := strings.IndexByte(lower[i+oi:], '>')
		if gt < 0 {
			break
		}
		bodyStart := i + oi + gt + 1
		endIdx := strings.Index(lower[bodyStart:], "</think")
		if endIdx < 0 {
			break
		}
		if gt2 := strings.IndexByte(lower[bodyStart+endIdx:], '>'); gt2 < 0 {
			break
		} else {
			i = bodyStart + endIdx + gt2 + 1
		}
	}
	out := strings.TrimSpace(b.String())
	for strings.Contains(out, "\n\n\n") {
		out = strings.ReplaceAll(out, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(out)
}

type AIActionRequest struct {
	Action     string `json:"action"`
	Input      string `json:"input"`
	TargetLang string `json:"target_lang,omitempty"`
}
type AIActionResult struct {
	Action string `json:"action"`
	Output string `json:"output"`
	Model  string `json:"model"`
}

const (
	maxAIActionChunks       = 16
	aiActionSummarizeSystem = "你是资深编辑。请只输出总结正文，不要寒暄、不要复述原文。用简洁中文写清主题、核心观点与关键事实，保留重要数字与结论。"
	aiActionSummarizeReduce = "你是资深编辑。下面是同一篇长文的分段摘要，请合并为一篇连贯的完整总结，去掉重复信息，只输出最终总结正文。"
	aiActionKeyPointsSystem = "你是资深编辑。请只输出结构化要点：每条一行，以「- 」开头，写清关键事实、数字与可执行启发，不要写成段落总结，不要寒暄。"
	aiActionKeyPointsReduce = "你是资深编辑。下面是同一篇长文的分段要点，请合并、去重并整理成最终的结构化要点列表，只输出最终要点。"
)

var aiActionTargetLangs = map[string]string{"zh": "简体中文", "zh-cn": "简体中文", "zh_hans": "简体中文", "chinese": "简体中文", "中文": "简体中文", "en": "英文", "english": "英文", "ja": "日文", "japanese": "日文", "ko": "韩文", "korean": "韩文", "fr": "法语", "french": "法语", "de": "德语", "german": "德语", "es": "西班牙语", "spanish": "西班牙语", "ru": "俄语", "russian": "俄语", "ar": "阿拉伯语", "arabic": "阿拉伯语"}

func AIActionTargetLangName(targetLang, input string) (string, error) {
	if code := strings.ToLower(strings.TrimSpace(targetLang)); code != "" {
		if name, ok := aiActionTargetLangs[code]; ok {
			return name, nil
		}
		return "", fmt.Errorf("不支持的目标语种：%s（可填 zh、en、ja、ko、fr、de、es 等）", targetLang)
	}
	if model.ContainsCJK(input) {
		return "英文", nil
	}
	return "简体中文", nil
}
func aiActionSystemPrompt(action, targetLang, input string, reduce bool) (string, error) {
	switch action {
	case AIFeatureSummarize:
		if reduce {
			return aiActionSummarizeReduce, nil
		}
		return aiActionSummarizeSystem, nil
	case AIFeatureKeyPoints:
		if reduce {
			return aiActionKeyPointsReduce, nil
		}
		return aiActionKeyPointsSystem, nil
	case AIFeatureTranslate:
		name, err := AIActionTargetLangName(targetLang, input)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("你是专业翻译。把下面的文本翻译成%s。只输出译文，不要解释、不要加引号、不要保留原文。", name), nil
	default:
		return "", fmt.Errorf("未知的基础 AI 动作：%s（只支持 summarize、translate、key_points）", action)
	}
}
func SplitAIActionChunks(text string, budget int) []string {
	if budget <= 0 {
		budget = PromptRuneBudget(AIModelDefaultContext)
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	if len([]rune(trimmed)) <= budget {
		return []string{trimmed}
	}
	var chunks []string
	var cur strings.Builder
	curRunes := 0
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			chunks = append(chunks, s)
		}
		cur.Reset()
		curRunes = 0
	}
	add := func(piece string) {
		pr := len([]rune(piece))
		if curRunes > 0 && curRunes+2+pr > budget {
			flush()
		}
		if curRunes > 0 {
			cur.WriteString("\n\n")
			curRunes += 2
		}
		cur.WriteString(piece)
		curRunes += pr
	}
	for _, p := range strings.Split(trimmed, "\n\n") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if len([]rune(p)) <= budget {
			add(p)
			continue
		}
		flush()
		for runes := []rune(p); len(runes) > 0; {
			if len(runes) <= budget {
				add(string(runes))
				break
			}
			cut := budget
			for i := budget - 1; i >= budget*3/4; i-- {
				if strings.ContainsRune("。！？；.!?; \n", runes[i]) && runes[i] != ' ' {
					cut = i + 1
					break
				}
			}
			add(string(runes[:cut]))
			runes = runes[cut:]
		}
	}
	flush()
	return chunks
}
func RunAIAction(ctx context.Context, client AIChatCompleter, cfg AIConfig, req AIActionRequest) (AIActionResult, error) {
	cfg, action := NormalizeAIConfig(cfg), strings.TrimSpace(req.Action)
	if !IsAIActionFeature(action) {
		return AIActionResult{}, fmt.Errorf("未知的基础 AI 动作：%s（只支持 summarize、translate、key_points）", action)
	}
	if client == nil {
		return AIActionResult{}, fmt.Errorf("AI 客户端不可用，无法执行%s", action)
	}
	if cfg.Model == "" {
		return AIActionResult{}, fmt.Errorf("模型名称为空：请先在设置里选择或填写模型名")
	}
	input := strings.TrimSpace(req.Input)
	if input == "" {
		return AIActionResult{}, fmt.Errorf("没有可处理的文本：请先选择条目正文或划选一段文字再试")
	}
	if strings.EqualFold(strings.TrimSpace(cfg.ReasoningEffort), AIReasoningOff) {
		cfg.ReasoningEffort = ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return AIActionResult{}, err
	}
	mapSystem, err := aiActionSystemPrompt(action, req.TargetLang, input, false)
	if err != nil {
		return AIActionResult{}, err
	}
	budget := PromptRuneBudget(cfg.ContextWindow)
	chunks := SplitAIActionChunks(input, budget)
	if len(chunks) > maxAIActionChunks {
		wider := max(budget+1, (len([]rune(input))+maxAIActionChunks-1)/maxAIActionChunks)
		chunks = SplitAIActionChunks(strings.Join(chunks, "\n\n"), wider)
		if len(chunks) > maxAIActionChunks {
			chunks = append(chunks[:maxAIActionChunks-1], strings.Join(chunks[maxAIActionChunks-1:], "\n\n"))
		}
	}
	if len(chunks) == 0 {
		return AIActionResult{}, fmt.Errorf("没有可处理的文本：请先选择条目正文或划选一段文字再试")
	}
	call := func(sys, user string) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		raw, err := client.CompleteChat(ctx, cfg, sys, user, AIModelDefaultMaxOutput)
		if err != nil {
			return "", err
		}
		if out := StripThinkTags(raw); out != "" {
			return out, nil
		}
		return "", fmt.Errorf("模型未返回有效内容（可能只返回了思考段），请换个模型或稍后重试")
	}
	parts := make([]string, 0, len(chunks))
	for _, c := range chunks {
		out, err := call(mapSystem, c)
		if err != nil {
			return AIActionResult{}, err
		}
		parts = append(parts, out)
	}
	if len(parts) == 1 || action == AIFeatureTranslate {
		return AIActionResult{Action: action, Output: strings.Join(parts, "\n\n"), Model: cfg.Model}, nil
	}
	joined := strings.Join(parts, "\n\n")
	if len([]rune(joined)) > budget {
		return AIActionResult{Action: action, Output: joined, Model: cfg.Model}, nil
	}
	reduceSystem, err := aiActionSystemPrompt(action, req.TargetLang, input, true)
	if err != nil {
		return AIActionResult{}, err
	}
	out, err := call(reduceSystem, joined)
	if err != nil {
		return AIActionResult{}, err
	}
	return AIActionResult{Action: action, Output: out, Model: cfg.Model}, nil
}
func ValidateAIRule(rule AIFeatureRule) error {
	prompt := strings.TrimSpace(rule.Prompt)
	switch {
	case strings.TrimSpace(rule.Name) == "":
		return fmt.Errorf("规则名称不能为空")
	case rule.Kind != AIRuleKindDistill && rule.Kind != AIRuleKindCustom:
		return fmt.Errorf("规则类型必须是 distill 或 custom")
	case prompt == "":
		return fmt.Errorf("作用规则提示词不能为空")
	case utf8.RuneCountInString(prompt) > AIRulePromptMaxRunes:
		return fmt.Errorf("作用规则提示词不能超过 %d 字", AIRulePromptMaxRunes)
	case rule.Scope.Area != "" && rule.Scope.Area != AIRuleAreaAll && rule.Scope.Area != AIRuleAreaMaterials && rule.Scope.Area != AIRuleAreaCollections:
		return fmt.Errorf("规则作用分区不合法：%s", rule.Scope.Area)
	case rule.Output.Target != AIRuleOutputTargetMeta && rule.Output.Target != AIRuleOutputTargetNoteAppend:
		return fmt.Errorf("产出位置只支持附加元信息或追加备注，不能写标题")
	case rule.Output.Format != AIRuleOutputFormatPlain && rule.Output.Format != AIRuleOutputFormatBullets && rule.Output.Format != AIRuleOutputFormatMarkdown:
		return fmt.Errorf("产出样式必须是 plain、bullets 或 markdown")
	case rule.Output.MaxChars < AIRuleOutputMinChars || rule.Output.MaxChars > AIRuleOutputMaxChars:
		return fmt.Errorf("产出字数上限必须在 %d 到 %d 之间", AIRuleOutputMinChars, AIRuleOutputMaxChars)
	}
	return ValidateDeterministicFields(append(append(append([]string{}, rule.Scope.Kinds...), rule.Scope.Tags...), rule.Scope.Platforms...))
}
func NormalizeAIRule(rule *AIFeatureRule) {
	rule.Name, rule.ProviderID, rule.Model = strings.TrimSpace(rule.Name), strings.TrimSpace(rule.ProviderID), strings.TrimSpace(rule.Model)
	if rule.Scope.Area == "" {
		rule.Scope.Area = AIRuleAreaAll
	}
	if rule.Output.MaxChars == 0 {
		rule.Output.MaxChars = AIRuleOutputDefaultMax
	}
}
func MatchAIRule(rule AIFeatureRule, group model.ItemGroup, libraryRoot string) bool {
	if root := strings.TrimSpace(rule.Scope.LibraryRoot); root != "" && (strings.TrimSpace(libraryRoot) == "" || filepath.Clean(root) != filepath.Clean(strings.TrimSpace(libraryRoot))) {
		return false
	}
	isCol := model.IsCollectionGroup(group)
	if (rule.Scope.Area == AIRuleAreaMaterials && isCol) || (rule.Scope.Area == AIRuleAreaCollections && !isCol) {
		return false
	}
	if isCol && !matchAnyString(rule.Scope.Platforms, []string{model.PlatformForGroup(group)}, true) {
		return false
	}
	var kinds, tags []string
	for _, m := range group.Members {
		kinds, tags = append(kinds, string(m.Kind)), append(tags, m.Tags...)
	}
	return matchAnyString(rule.Scope.Kinds, kinds, false) && matchAnyString(rule.Scope.Tags, tags, true)
}
func matchAnyString(filters, values []string, foldCase bool) bool {
	if len(filters) == 0 {
		return true
	}
	for _, f := range filters {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		for _, v := range values {
			if v = strings.TrimSpace(v); v == f || (foldCase && strings.EqualFold(v, f)) {
				return true
			}
		}
	}
	return false
}

var (
	deterministicForbiddenFields  = []string{"ai_summary", "ai_summary_status", "ai_title_status", "ai_title", "ai_status", "ai_output", "ai_outputs", "ocr_status", "ocr_text", "blurhash", "dominant_colors", "dominant_color", "color_buckets", "embedding", "embeddings", "embedding_status", "caption", "transcript", "thumb_status", "summary_status"}
	deterministicForbiddenAliases = []string{"AI摘要状态", "AI摘要", "AI标题状态", "OCR状态", "主色板", "主色", "向量嵌入", "文本转写", "字幕转写", "模糊哈希"}
	deterministicForbiddenCompact = func() map[string]bool {
		m := make(map[string]bool, len(deterministicForbiddenFields))
		for _, f := range deterministicForbiddenFields {
			m[compactDeterministicField(f)] = true
		}
		return m
	}()
)

func DeterministicForbiddenFields() []string { return slices.Clone(deterministicForbiddenFields) }
func compactDeterministicField(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}
func IsDeterministicFieldForbidden(field string) bool {
	t := strings.TrimSpace(field)
	if t == "" {
		return false
	}
	if idx := strings.LastIndex(t, "."); idx >= 0 {
		t = t[idx+1:]
	}
	return deterministicForbiddenCompact[compactDeterministicField(t)] || slices.Contains(deterministicForbiddenAliases, t)
}
func deterministicErr(name string) error {
	return fmt.Errorf("过滤条件不能引用异步衍生字段「%s」：AI 摘要、OCR 状态、主色、向量等字段由后台异步生成，确定性规则与智能视图禁止依赖它们，请改用标题、标签、类型、平台或创建时间等确定性字段", name)
}
func ValidateDeterministicFields(fields []string) error {
	for _, f := range fields {
		if IsDeterministicFieldForbidden(f) {
			return deterministicErr(strings.TrimSpace(f))
		}
	}
	return nil
}
func ValidateDeterministicFilter(expr string) error {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil
	}
	lower := strings.ToLower(trimmed)
	isWord := func(b byte) bool { return b == '_' || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') }
	for _, f := range deterministicForbiddenFields {
		for idx := 0; ; {
			pos := strings.Index(lower[idx:], f)
			if pos < 0 {
				break
			}
			pos += idx
			end := pos + len(f)
			if (pos == 0 || !isWord(lower[pos-1])) && (end >= len(lower) || !isWord(lower[end])) {
				return deterministicErr(f)
			}
			idx = end
		}
	}
	for _, alias := range deterministicForbiddenAliases {
		if strings.Contains(trimmed, alias) {
			return deterministicErr(alias)
		}
	}
	return nil
}
