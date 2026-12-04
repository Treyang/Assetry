package core

import (
	"assetry/internal/core/model"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// ValidateAIRule 校验规则可持久化、可试跑的完整边界。
func ValidateAIRule(rule AIFeatureRule) error {
	if strings.TrimSpace(rule.Name) == "" {
		return fmt.Errorf("规则名称不能为空")
	}
	if rule.Kind != AIRuleKindDistill && rule.Kind != AIRuleKindCustom {
		return fmt.Errorf("规则类型必须是 distill 或 custom")
	}
	prompt := strings.TrimSpace(rule.Prompt)
	if prompt == "" {
		return fmt.Errorf("作用规则提示词不能为空")
	}
	if utf8.RuneCountInString(prompt) > AIRulePromptMaxRunes {
		return fmt.Errorf("作用规则提示词不能超过 %d 字", AIRulePromptMaxRunes)
	}
	if rule.Scope.Area != "" && rule.Scope.Area != AIRuleAreaAll && rule.Scope.Area != AIRuleAreaMaterials && rule.Scope.Area != AIRuleAreaCollections {
		return fmt.Errorf("规则作用分区不合法：%s", rule.Scope.Area)
	}
	if rule.Output.Target != AIRuleOutputTargetMeta && rule.Output.Target != AIRuleOutputTargetNoteAppend {
		return fmt.Errorf("产出位置只支持附加元信息或追加备注，不能写标题")
	}
	if rule.Output.Format != AIRuleOutputFormatPlain && rule.Output.Format != AIRuleOutputFormatBullets && rule.Output.Format != AIRuleOutputFormatMarkdown {
		return fmt.Errorf("产出样式必须是 plain、bullets 或 markdown")
	}
	if rule.Output.MaxChars < AIRuleOutputMinChars || rule.Output.MaxChars > AIRuleOutputMaxChars {
		return fmt.Errorf("产出字数上限必须在 %d 到 %d 之间", AIRuleOutputMinChars, AIRuleOutputMaxChars)
	}
	return nil
}

func normalizeAIRule(rule *AIFeatureRule) {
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

// MatchAIRule 是纯函数：所有筛选条件之间取且，同一条件内取或。
func MatchAIRule(rule AIFeatureRule, group model.ItemGroup, libraryRoot string) bool {
	if root := strings.TrimSpace(rule.Scope.LibraryRoot); root != "" {
		if strings.TrimSpace(libraryRoot) == "" || filepath.Clean(root) != filepath.Clean(strings.TrimSpace(libraryRoot)) {
			return false
		}
	}
	isCollection := model.IsCollectionGroup(group)
	switch rule.Scope.Area {
	case AIRuleAreaMaterials:
		if isCollection {
			return false
		}
	case AIRuleAreaCollections:
		if !isCollection {
			return false
		}
	}
	if isCollection && !matchAnyString(rule.Scope.Platforms, []string{model.PlatformForGroup(group)}, true) {
		return false
	}
	kinds := make([]string, 0, len(group.Members))
	tags := []string{}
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
	for _, filter := range filters {
		filter = strings.TrimSpace(filter)
		if filter == "" {
			continue
		}
		for _, value := range values {
			value = strings.TrimSpace(value)
			if value == filter || foldCase && strings.EqualFold(value, filter) {
				return true
			}
		}
	}
	return false
}
