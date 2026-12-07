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
