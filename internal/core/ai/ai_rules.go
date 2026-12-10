package ai

import (
	"assetry/internal/core/model"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"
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
	// 018 M3 确定性规则铁律：规则过滤条件不得引用任何异步衍生字段。
	if err := ValidateDeterministicFields(append(append(append([]string{}, rule.Scope.Kinds...), rule.Scope.Tags...), rule.Scope.Platforms...)); err != nil {
		return err
	}
	return nil
}

func NormalizeAIRule(rule *AIFeatureRule) {
	rule.Name = strings.TrimSpace(rule.Name)
	rule.ProviderID = strings.TrimSpace(rule.ProviderID)
	rule.Model = strings.TrimSpace(rule.Model)
	if rule.Scope.Area == "" {
		rule.Scope.Area = AIRuleAreaAll
	}
	if rule.Output.MaxChars == 0 {
		rule.Output.MaxChars = AIRuleOutputDefaultMax
	}
}

func MatchAIRule(rule AIFeatureRule, group model.ItemGroup, libraryRoot string) bool {
	if root := strings.TrimSpace(rule.Scope.LibraryRoot); root != "" {
		if strings.TrimSpace(libraryRoot) == "" || filepath.Clean(root) != filepath.Clean(strings.TrimSpace(libraryRoot)) {
			return false
		}
	}
	isCollection := model.IsCollectionGroup(group)
	if (rule.Scope.Area == AIRuleAreaMaterials && isCollection) || (rule.Scope.Area == AIRuleAreaCollections && !isCollection) {
		return false
	}
	if isCollection && !matchAnyString(rule.Scope.Platforms, []string{model.PlatformForGroup(group)}, true) {
		return false
	}
	kinds := make([]string, 0, len(group.Members))
	var tags []string
	for _, member := range group.Members {
		kinds = append(kinds, string(member.Kind))
		tags = append(tags, member.Tags...)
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
			v = strings.TrimSpace(v)
			if v == f || (foldCase && strings.EqualFold(v, f)) {
				return true
			}
		}
	}
	return false
}

// ---- 018 M3 确定性规则铁律：智能视图与规则过滤条件禁用异步衍生字段 ----

// deterministicForbiddenFields 是全部禁止被确定性过滤条件引用的异步衍生字段（规范名）。
// 这些字段由后台异步生成（AI 摘要、OCR、视觉派生、向量），生成时机与结果都不确定，
// 任何规则/智能视图若引用它们会得到随时间漂移的筛选结果，故在保存时硬性拒绝。
var deterministicForbiddenFields = []string{
	"ai_summary", "ai_summary_status", "ai_title_status", "ai_title", "ai_status",
	"ai_output", "ai_outputs",
	"ocr_status", "ocr_text",
	"blurhash", "dominant_colors", "dominant_color", "color_buckets",
	"embedding", "embeddings", "embedding_status",
	"caption", "transcript",
	"thumb_status", "summary_status",
}

// deterministicForbiddenAliases 是禁止字段的中文别名（出现在过滤表达式里同样拒绝）。
var deterministicForbiddenAliases = []string{
	"AI摘要状态", "AI摘要", "AI标题状态", "OCR状态", "主色板", "主色", "向量嵌入",
	"文本转写", "字幕转写", "模糊哈希",
}

// DeterministicForbiddenFields 返回禁止的异步衍生字段清单（副本）。
func DeterministicForbiddenFields() []string {
	return append([]string(nil), deterministicForbiddenFields...)
}

func compactDeterministicField(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var deterministicForbiddenCompact = func() map[string]bool {
	m := make(map[string]bool, len(deterministicForbiddenFields))
	for _, f := range deterministicForbiddenFields {
		m[compactDeterministicField(f)] = true
	}
	return m
}()

// IsDeterministicFieldForbidden 判断单个字段名是否属于禁止的异步衍生字段。
func IsDeterministicFieldForbidden(field string) bool {
	trimmed := strings.TrimSpace(field)
	if trimmed == "" {
		return false
	}
	// 去掉可能的表前缀（items.ai_summary）。
	if idx := strings.LastIndex(trimmed, "."); idx >= 0 {
		trimmed = trimmed[idx+1:]
	}
	if deterministicForbiddenCompact[compactDeterministicField(trimmed)] {
		return true
	}
	for _, alias := range deterministicForbiddenAliases {
		if trimmed == alias {
			return true
		}
	}
	return false
}

// ValidateDeterministicFields 校验一组结构化过滤字段值：任一精确命中禁止字段即拒绝。
func ValidateDeterministicFields(fields []string) error {
	for _, f := range fields {
		if IsDeterministicFieldForbidden(f) {
			return fmt.Errorf("过滤条件不能引用异步衍生字段「%s」：AI 摘要、OCR 状态、主色、向量等字段由后台异步生成，确定性规则与智能视图禁止依赖它们，请改用标题、标签、类型、平台或创建时间等确定性字段", strings.TrimSpace(f))
		}
	}
	return nil
}

// ValidateDeterministicFilter 校验自由文本过滤表达式（如智能视图的查询串）：
// 出现禁止字段名（以非字母数字下划线为界）或中文别名即拒绝。
func ValidateDeterministicFilter(expr string) error {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil
	}
	lower := strings.ToLower(trimmed)
	for _, field := range deterministicForbiddenFields {
		idx := 0
		for {
			pos := strings.Index(lower[idx:], field)
			if pos < 0 {
				break
			}
			pos += idx
			beforeOK := pos == 0 || !isDeterministicWordRune(rune(lower[pos-1]))
			end := pos + len(field)
			afterOK := end >= len(lower) || !isDeterministicWordRune(rune(lower[end]))
			if beforeOK && afterOK {
				return fmt.Errorf("过滤条件不能引用异步衍生字段「%s」：AI 摘要、OCR 状态、主色、向量等字段由后台异步生成，确定性规则与智能视图禁止依赖它们，请改用标题、标签、类型、平台或创建时间等确定性字段", field)
			}
			idx = pos + len(field)
		}
	}
	for _, alias := range deterministicForbiddenAliases {
		if strings.Contains(trimmed, alias) {
			return fmt.Errorf("过滤条件不能引用异步衍生字段「%s」：AI 摘要、OCR 状态、主色、向量等字段由后台异步生成，确定性规则与智能视图禁止依赖它们，请改用标题、标签、类型、平台或创建时间等确定性字段", alias)
		}
	}
	return nil
}

func isDeterministicWordRune(r rune) bool {
	return r == '_' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
}
