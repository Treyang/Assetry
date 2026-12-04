package core

import (
	"assetry/internal/core/model"
	"strings"
	"testing"
)

func validTestRule() AIFeatureRule {
	return AIFeatureRule{ID: "r_test", Name: "测试规则", Kind: AIRuleKindCustom, Prompt: "提炼核心事实", Scope: AIRuleScope{Area: AIRuleAreaAll}, Output: AIRuleOutput{Target: AIRuleOutputTargetMeta, Format: AIRuleOutputFormatPlain, MaxChars: 600}}
}

func TestValidateAIRule(t *testing.T) {
	valid := validTestRule()
	if err := ValidateAIRule(valid); err != nil {
		t.Fatalf("合法规则应通过: %v", err)
	}
	cases := []struct {
		mutate func(*AIFeatureRule)
		text   string
	}{
		{func(r *AIFeatureRule) { r.Name = " " }, "名称"},
		{func(r *AIFeatureRule) { r.Kind = "title" }, "类型"},
		{func(r *AIFeatureRule) { r.Prompt = "" }, "提示词"},
		{func(r *AIFeatureRule) { r.Prompt = strings.Repeat("字", AIRulePromptMaxRunes+1) }, "4000"},
		{func(r *AIFeatureRule) { r.Scope.Area = "other" }, "分区"},
		{func(r *AIFeatureRule) { r.Output.Target = "title" }, "不能写标题"},
		{func(r *AIFeatureRule) { r.Output.Format = "html" }, "样式"},
		{func(r *AIFeatureRule) { r.Output.MaxChars = 79 }, "80"},
		{func(r *AIFeatureRule) { r.Output.MaxChars = 2001 }, "2000"},
	}
	for _, tc := range cases {
		rule := valid
		tc.mutate(&rule)
		if err := ValidateAIRule(rule); err == nil || !strings.Contains(err.Error(), tc.text) {
			t.Fatalf("应拒绝非法规则（%s）: %v", tc.text, err)
		}
	}
}

func TestMatchAIRuleScopes(t *testing.T) {
	collection := model.ItemGroup{Cover: model.AssetItem{ID: "1", Kind: model.AssetKindImage, SourceURL: "https://x.com/a/status/123456", Tags: []string{"AI"}}, Members: []model.AssetItem{{Kind: model.AssetKindImage, Tags: []string{"AI"}}, {Kind: model.AssetKindNote}}}
	collection.Key = "x:123456"
	material := model.ItemGroup{Key: "2", Cover: model.AssetItem{ID: "2", Kind: model.AssetKindPDF, Tags: []string{"论文"}}, Members: []model.AssetItem{{Kind: model.AssetKindPDF, Tags: []string{"论文"}}}}
	rule := validTestRule()
	rule.Scope.LibraryRoot = "/library"
	if !MatchAIRule(rule, collection, "/library") || MatchAIRule(rule, collection, "/other") || MatchAIRule(rule, collection, "") {
		t.Fatal("资产库根路径匹配不符")
	}
	rule.Scope.LibraryRoot = ""
	rule.Scope.Area = AIRuleAreaCollections
	rule.Scope.Platforms = []string{model.PlatformX}
	rule.Scope.Kinds = []string{string(model.AssetKindNote)}
	rule.Scope.Tags = []string{"ai"}
	if !MatchAIRule(rule, collection, "/library") || MatchAIRule(rule, material, "/library") {
		t.Fatal("收藏夹、平台、类型、标签组合匹配不符")
	}
	rule.Scope.Platforms = []string{model.PlatformYouTube}
	if MatchAIRule(rule, collection, "/library") {
		t.Fatal("平台不匹配时不应命中")
	}
	rule.Scope.Platforms = nil
	rule.Scope.Kinds = []string{string(model.AssetKindVideo)}
	if MatchAIRule(rule, collection, "/library") {
		t.Fatal("类型不匹配时不应命中")
	}
	rule.Scope.Area = AIRuleAreaMaterials
	rule.Scope.Kinds = nil
	rule.Scope.Tags = nil
	if !MatchAIRule(rule, material, "/library") || MatchAIRule(rule, collection, "/library") {
		t.Fatal("素材库分区匹配不符")
	}
}
