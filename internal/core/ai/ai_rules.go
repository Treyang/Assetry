package ai

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"assetry/internal/core/model"
)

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
