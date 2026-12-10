package ai

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"assetry/internal/core/model"
)

// AIProviderPreset 是设置页一键预设的开箱模板（018 M4）：只给地址与说明，模型名仍由用户在探测后选择。
type AIProviderPreset struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	BaseURL        string `json:"base_url"`
	Description    string `json:"description"`
	RequiresAPIKey bool   `json:"requires_api_key"`
}

// AIProviderPresets 返回 3 套开箱预设：OpenAI 兼容自定义、Ollama、LM Studio。
// 本机预设地址均为环回 http（ValidateAIBaseURL 允许环回 http，公网仍强制 https）。
func AIProviderPresets() []AIProviderPreset {
	return []AIProviderPreset{
		{
			ID: "openai_compat", Name: "OpenAI 兼容（自定义）", Kind: AIProviderKindOpenAICompat,
			BaseURL:        "https://api.openai.com/v1",
			Description:    "填写任意 OpenAI 兼容接口地址（公网须为 https，本机环回可用 http），并填入 API Key",
			RequiresAPIKey: true,
		},
		{
			ID: "ollama", Name: "Ollama（本机）", Kind: AIProviderKindOpenAICompat,
			BaseURL:        "http://127.0.0.1:11434/v1",
			Description:    "本机 Ollama 服务，默认端口 11434，无需 API Key",
			RequiresAPIKey: false,
		},
		{
			ID: "lm_studio", Name: "LM Studio（本机）", Kind: AIProviderKindOpenAICompat,
			BaseURL:        "http://127.0.0.1:1234/v1",
			Description:    "本机 LM Studio 服务，默认端口 1234，无需 API Key",
			RequiresAPIKey: false,
		},
	}
}

// IsLoopbackBaseURL 判断接口地址是否为本机环回地址（localhost 或 127.0.0.0/8 或 ::1）。
func IsLoopbackBaseURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Hostname() == "" {
		if ip := parseHostIPLoose(raw); ip != "" {
			return isAILoopbackHost(ip)
		}
		return false
	}
	return isAILoopbackHost(parsed.Hostname())
}

func parseHostIPLoose(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "https://")
	if idx := strings.IndexAny(s, "/:?#"); idx >= 0 {
		s = s[:idx]
	}
	return s
}

// StripThinkTags 稳健剥离推理模型输出里的 <think>...</think> 思维链段：
// 支持多段、未闭合（丢弃其后全部内容）、大小写不敏感、只有闭合标签的截断输出。
func StripThinkTags(text string) string {
	if text == "" {
		return ""
	}
	lower := strings.ToLower(text)
	var b strings.Builder
	i := 0
	for i < len(text) {
		openIdx := strings.Index(lower[i:], "<think")
		closeIdx := strings.Index(lower[i:], "</think")
		// 先处理戳到更前面的标签。
		nextOpen, nextClose := -1, -1
		if openIdx >= 0 {
			nextOpen = i + openIdx
		}
		if closeIdx >= 0 {
			nextClose = i + closeIdx
		}
		switch {
		case nextOpen < 0 && nextClose < 0:
			b.WriteString(text[i:])
			i = len(text)
		case nextClose >= 0 && (nextOpen < 0 || nextClose < nextOpen):
			// 孤儿闭合标签（开头被截断的思维链）：标签本身丢弃，标签后正文保留。
			b.WriteString(text[i:nextClose])
			gt := strings.IndexByte(lower[nextClose:], '>')
			if gt < 0 {
				i = len(text)
			} else {
				i = nextClose + gt + 1
			}
		default:
			// 正常开标签：正文保留到标签前，思维链整段跳过。
			b.WriteString(text[i:nextOpen])
			gt := strings.IndexByte(lower[nextOpen:], '>')
			if gt < 0 {
				i = len(text)
				break
			}
			bodyStart := nextOpen + gt + 1
			endIdx := strings.Index(lower[bodyStart:], "</think")
			if endIdx < 0 {
				// 未闭合：其后全部视为思维链丢弃。
				i = len(text)
				break
			}
			closeStart := bodyStart + endIdx
			gt2 := strings.IndexByte(lower[closeStart:], '>')
			if gt2 < 0 {
				i = len(text)
			} else {
				i = closeStart + gt2 + 1
			}
		}
	}
	out := strings.TrimSpace(b.String())
	for strings.Contains(out, "\n\n\n") {
		out = strings.ReplaceAll(out, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(out)
}

// AIActionRequest 是一次基础 AI 动作的输入（018 M4）。
type AIActionRequest struct {
	Action     string `json:"action"`
	Input      string `json:"input"`
	TargetLang string `json:"target_lang,omitempty"`
}

// AIActionResult 是一次基础 AI 动作的产出。
type AIActionResult struct {
	Action string `json:"action"`
	Output string `json:"output"`
	Model  string `json:"model"`
}

const (
	// maxAIActionChunks 是长文分块的上限：超过时自动放宽单块预算重新分块，防死循环与请求爆炸。
	maxAIActionChunks = 16

	aiActionSummarizeSystem = "你是资深编辑。请只输出总结正文，不要寒暄、不要复述原文。用简洁中文写清主题、核心观点与关键事实，保留重要数字与结论。"
	aiActionSummarizeReduce = "你是资深编辑。下面是同一篇长文的分段摘要，请合并为一篇连贯的完整总结，去掉重复信息，只输出最终总结正文。"
	aiActionKeyPointsSystem = "你是资深编辑。请只输出结构化要点：每条一行，以「- 」开头，写清关键事实、数字与可执行启发，不要写成段落总结，不要寒暄。"
	aiActionKeyPointsReduce = "你是资深编辑。下面是同一篇长文的分段要点，请合并、去重并整理成最终的结构化要点列表，只输出最终要点。"
)

var aiActionTargetLangs = map[string]string{
	"zh": "简体中文", "zh-cn": "简体中文", "zh_hans": "简体中文", "chinese": "简体中文", "中文": "简体中文",
	"en": "英文", "english": "英文",
	"ja": "日文", "japanese": "日文",
	"ko": "韩文", "korean": "韩文",
	"fr": "法语", "french": "法语",
	"de": "德语", "german": "德语",
	"es": "西班牙语", "spanish": "西班牙语",
	"ru": "俄语", "russian": "俄语",
	"ar": "阿拉伯语", "arabic": "阿拉伯语",
}

// AIActionTargetLangName 解析目标语种：显式指定走映射表，未指定按原文语种自动在中/英间互译。
func AIActionTargetLangName(targetLang, input string) (string, error) {
	code := strings.ToLower(strings.TrimSpace(targetLang))
	if code != "" {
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

// SplitAIActionChunks 按段落与 rune 边界把长文切成不超过 budget 码点的块（供长文 map-reduce）。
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
	paragraphs := strings.Split(trimmed, "\n\n")
	var chunks []string
	var cur strings.Builder
	curRunes := 0
	flush := func() {
		if strings.TrimSpace(cur.String()) != "" {
			chunks = append(chunks, strings.TrimSpace(cur.String()))
		}
		cur.Reset()
		curRunes = 0
	}
	appendPiece := func(piece string) {
		pieceRunes := len([]rune(piece))
		if curRunes > 0 && curRunes+2+pieceRunes > budget {
			flush()
		}
		if curRunes > 0 {
			cur.WriteString("\n\n")
			curRunes += 2
		}
		cur.WriteString(piece)
		curRunes += pieceRunes
	}
	for _, p := range paragraphs {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if len([]rune(p)) <= budget {
			appendPiece(p)
			continue
		}
		// 超长单段：flush 后按句界/rune 安全硬切。
		flush()
		for _, piece := range hardSplitRunes(p, budget) {
			appendPiece(piece)
		}
	}
	flush()
	return chunks
}

func hardSplitRunes(p string, budget int) []string {
	runes := []rune(p)
	var out []string
	for len(runes) > 0 {
		if len(runes) <= budget {
			out = append(out, string(runes))
			break
		}
		cut := budget
		// 在后四分之一窗口内优先句界（句号/换行等），避免把一句话切成两半。
		searchFrom := budget * 3 / 4
		best := -1
		for i := budget - 1; i >= searchFrom; i-- {
			switch runes[i] {
			case '。', '！', '？', '；', '.', '!', '?', ';', '\n':
				best = i + 1
			}
			if best > 0 {
				break
			}
		}
		if best > 0 {
			cut = best
		}
		if cut <= 0 {
			cut = budget
		}
		out = append(out, string(runes[:cut]))
		runes = runes[cut:]
	}
	return out
}

func capAIActionChunks(chunks []string, totalRunes, budget int) []string {
	if len(chunks) <= maxAIActionChunks {
		return chunks
	}
	wider := (totalRunes + maxAIActionChunks - 1) / maxAIActionChunks
	if wider <= budget {
		wider = budget + 1
	}
	joined := strings.Join(chunks, "\n\n")
	out := SplitAIActionChunks(joined, wider)
	if len(out) > maxAIActionChunks {
		merged := append([]string(nil), out[:maxAIActionChunks-1]...)
		merged = append(merged, strings.Join(out[maxAIActionChunks-1:], "\n\n"))
		return merged
	}
	return out
}

// RunAIAction 执行一次基础 AI 动作（总结 / 翻译 / 提炼要点）。
// 全部网络调用经 client.CompleteChat（生产实现为 OpenAICompatClient，SSRF 守卫、1MB 上限、密钥脱敏均在其内）。
// 长文超过上下文预算时自动分块 map-reduce（翻译逐块翻译后按序拼接，不再汇总改写）。
func RunAIAction(ctx context.Context, client AIChatCompleter, cfg AIConfig, req AIActionRequest) (AIActionResult, error) {
	cfg = NormalizeAIConfig(cfg)
	action := strings.TrimSpace(req.Action)
	if !IsAIActionFeature(action) {
		return AIActionResult{}, fmt.Errorf("未知的基础 AI 动作：%s（只支持 summarize、translate、key_points）", action)
	}
	if client == nil {
		return AIActionResult{}, fmt.Errorf("AI 客户端不可用，无法执行%s", action)
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return AIActionResult{}, fmt.Errorf("模型名称为空：请先在设置里选择或填写模型名")
	}
	input := strings.TrimSpace(req.Input)
	if input == "" {
		return AIActionResult{}, fmt.Errorf("没有可处理的文本：请先选择条目正文或划选一段文字再试")
	}
	// 本地/推理模型兼容：推理强度为 off 时不发送任何推理参数，避免 Ollama 等服务端拒绝未知字段。
	if strings.EqualFold(strings.TrimSpace(cfg.ReasoningEffort), AIReasoningOff) {
		cfg.ReasoningEffort = ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return AIActionResult{}, err
	}
	// 翻译目标语种提前校验（显式非法语种在发任何请求前就报错）。
	if action == AIFeatureTranslate {
		if _, err := AIActionTargetLangName(req.TargetLang, input); err != nil {
			return AIActionResult{}, err
		}
	}
	budget := PromptRuneBudget(cfg.ContextWindow)
	chunks := SplitAIActionChunks(input, budget)
	chunks = capAIActionChunks(chunks, len([]rune(input)), budget)
	if len(chunks) == 0 {
		return AIActionResult{}, fmt.Errorf("没有可处理的文本：请先选择条目正文或划选一段文字再试")
	}

	call := func(systemPrompt, userPrompt string) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		raw, err := client.CompleteChat(ctx, cfg, systemPrompt, userPrompt, AIModelDefaultMaxOutput)
		if err != nil {
			return "", err
		}
		out := StripThinkTags(raw)
		if out == "" {
			return "", fmt.Errorf("模型未返回有效内容（可能只返回了思考段），请换个模型或稍后重试")
		}
		return out, nil
	}

	// 单块短文：直通一次调用。
	if len(chunks) == 1 {
		system, err := aiActionSystemPrompt(action, req.TargetLang, input, false)
		if err != nil {
			return AIActionResult{}, err
		}
		// 翻译逐字直通：原文即 user 输入；总结/要点同样把正文放 user。
		out, err := call(system, chunks[0])
		if err != nil {
			return AIActionResult{}, err
		}
		return AIActionResult{Action: action, Output: out, Model: cfg.Model}, nil
	}

	// 长文 map：逐块（本地模型单卡串行）执行同一动作。
	mapSystem, err := aiActionSystemPrompt(action, req.TargetLang, input, false)
	if err != nil {
		return AIActionResult{}, err
	}
	parts := make([]string, 0, len(chunks))
	for _, chunk := range chunks {
		out, err := call(mapSystem, chunk)
		if err != nil {
			return AIActionResult{}, err
		}
		parts = append(parts, out)
	}
	// 翻译的 reduce 就是按序拼接，直通汇总会改写译文。
	if action == AIFeatureTranslate {
		return AIActionResult{Action: action, Output: strings.Join(parts, "\n\n"), Model: cfg.Model}, nil
	}
	joined := strings.Join(parts, "\n\n")
	reduceSystem, err := aiActionSystemPrompt(action, req.TargetLang, input, true)
	if err != nil {
		return AIActionResult{}, err
	}
	if len([]rune(joined)) <= budget {
		out, err := call(reduceSystem, joined)
		if err != nil {
			return AIActionResult{}, err
		}
		return AIActionResult{Action: action, Output: out, Model: cfg.Model}, nil
	}
	// 分段产出本身已足够精简且超预算时，直接拼接交付，不再为凑一次调用截断丢信息。
	return AIActionResult{Action: action, Output: joined, Model: cfg.Model}, nil
}
