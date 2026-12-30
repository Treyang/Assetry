package plugin

import (
	"strings"
	"testing"
)

func TestParseManifestValid(t *testing.T) {
	m, err := ParseManifest(marshalManifest(t, baseManifestMap("dev.test.hello")))
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "dev.test.hello" || m.ManifestVersion != 1 {
		t.Fatalf("解析结果异常: %+v", m)
	}
	if !m.HasPermission(PermKVOwn) {
		t.Fatal("应含 kv:own")
	}
	// 未知字段仅告警不拒绝。
	withUnknown := baseManifestMap("dev.test.hello")
	withUnknown["bogusField"] = 123
	withUnknown["contributes"] = map[string]any{"unknownThing": []any{}}
	m2, err := ParseManifest(marshalManifest(t, withUnknown))
	if err != nil {
		t.Fatalf("未知字段不应拒绝加载: %v", err)
	}
	if len(m2.Warnings) < 2 {
		t.Fatalf("应有未知字段告警，得到 %v", m2.Warnings)
	}
}

func TestParseManifestInvalidBranches(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(m map[string]any)
		want   string // 错误信息须含的字段路径片段
	}{
		{"版本不支持", func(m map[string]any) { m["manifestVersion"] = 2 }, "manifestVersion"},
		{"ID 无点", func(m map[string]any) { m["id"] = "nodots" }, "manifest.id"},
		{"ID 大写", func(m map[string]any) { m["id"] = "Dev.Test.Hello" }, "manifest.id"},
		{"ID 过长", func(m map[string]any) { m["id"] = strings.Repeat("a", 62) + ".bcd" }, "manifest.id"},
		{"ID 为空", func(m map[string]any) { m["id"] = "" }, "manifest.id"},
		{"名称过长", func(m map[string]any) { m["name"] = strings.Repeat("名", 25) }, "manifest.name"},
		{"版本非 SemVer", func(m map[string]any) { m["version"] = "v1" }, "manifest.version"},
		{"minHost 缺失", func(m map[string]any) { delete(m, "minHostVersion") }, "manifest.minHostVersion"},
		{"描述过长", func(m map[string]any) { m["description"] = strings.Repeat("描", 121) }, "manifest.description"},
		{"图标 gif", func(m map[string]any) { m["icon"] = "icon.gif" }, "manifest.icon"},
		{"图标越界", func(m map[string]any) { m["icon"] = "../icon.svg" }, "manifest.icon"},
		{"未开放权限", func(m map[string]any) { m["permissions"] = []string{"net:http"} }, "manifest.permissions"},
		{"重复权限", func(m map[string]any) { m["permissions"] = []string{"kv:own", "kv:own"} }, "manifest.permissions"},
		{"write 无 spec", func(m map[string]any) { m["permissions"] = []string{"assets:write"} }, "manifest.assetsWrite"},
		{"write targets 空", func(m map[string]any) {
			m["permissions"] = []string{"assets:write"}
			m["assetsWrite"] = map[string]any{"targets": []string{}, "kinds": []string{"text"}}
		}, "manifest.assetsWrite.targets"},
		{"write kinds 非法", func(m map[string]any) {
			m["permissions"] = []string{"assets:write"}
			m["assetsWrite"] = map[string]any{"targets": []string{"inbox"}, "kinds": []string{"image"}}
		}, "manifest.assetsWrite.kinds"},
		{"write target 非法", func(m map[string]any) {
			m["permissions"] = []string{"assets:write"}
			m["assetsWrite"] = map[string]any{"targets": []string{"../etc"}, "kinds": []string{"text"}}
		}, "manifest.assetsWrite.targets"},
		{"page 越界", func(m map[string]any) {
			c := m["contributes"].(map[string]any)
			c["sidebarPages"] = []any{map[string]any{"id": "x", "title": "X", "icon": "icon.svg", "page": "../evil.html"}}
		}, "page"},
		{"page 绝对路径", func(m map[string]any) {
			c := m["contributes"].(map[string]any)
			c["sidebarPages"] = []any{map[string]any{"id": "x", "title": "X", "icon": "icon.svg", "page": "/abs.html"}}
		}, "page"},
		{"page 非 html", func(m map[string]any) {
			c := m["contributes"].(map[string]any)
			c["sidebarPages"] = []any{map[string]any{"id": "x", "title": "X", "icon": "icon.svg", "page": "board.txt"}}
		}, "page"},
		{"扩展点超 4", func(m map[string]any) {
			c := m["contributes"].(map[string]any)
			var pages []any
			for i := 0; i < 5; i++ {
				pages = append(pages, map[string]any{"id": "p" + string(rune('a'+i)), "title": "P", "icon": "icon.svg", "page": "board.html"})
			}
			c["sidebarPages"] = pages
		}, "sidebarPages"},
		{"动作类型非法", func(m map[string]any) {
			c := m["contributes"].(map[string]any)
			c["notchEntries"] = []any{map[string]any{
				"id": "open", "title": "打开", "icon": "icon.svg",
				"action": map[string]any{"type": "popup", "page": "mini.html"},
			}}
		}, "action.type"},
		{"mini 缺 page", func(m map[string]any) {
			c := m["contributes"].(map[string]any)
			c["notchEntries"] = []any{map[string]any{
				"id": "open", "title": "打开", "icon": "icon.svg",
				"action": map[string]any{"type": "mini"},
			}}
		}, "action.page"},
		{"强调色非法", func(m map[string]any) {
			c := m["contributes"].(map[string]any)
			c["notchEntries"] = []any{map[string]any{
				"id": "open", "title": "打开", "icon": "icon.svg",
				"action":       map[string]any{"type": "mini", "page": "mini.html"},
				"defaultStyle": map[string]any{"size": "M", "skin": "minimal", "accent": "amber"},
			}}
		}, "accent"},
		{"尺寸非法", func(m map[string]any) {
			c := m["contributes"].(map[string]any)
			c["notchEntries"] = []any{map[string]any{
				"id": "open", "title": "打开", "icon": "icon.svg",
				"action":       map[string]any{"type": "mini", "page": "mini.html"},
				"defaultStyle": map[string]any{"size": "XL", "skin": "minimal"},
			}}
		}, "defaultStyle.size"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := baseManifestMap("dev.test.hello")
			tc.mutate(m)
			_, err := ParseManifest(marshalManifest(t, m))
			if err == nil {
				t.Fatalf("期望校验失败（含 %q），实际通过", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("错误 %q 未含期望片段 %q", err.Error(), tc.want)
			}
		})
	}
}

func TestManifestWriteAllowlist(t *testing.T) {
	m := baseManifestMap("dev.test.hello")
	m["permissions"] = []string{"assets:write"}
	m["assetsWrite"] = map[string]any{"targets": []string{"inbox"}, "kinds": []string{"text", "markdown"}}
	manifest, err := ParseManifest(marshalManifest(t, m))
	if err != nil {
		t.Fatal(err)
	}
	if !manifest.AllowsWriteTarget("inbox") || manifest.AllowsWriteTarget("other-mount") {
		t.Fatal("target 白名单判断错误")
	}
	if !manifest.AllowsWriteKind("markdown") || manifest.AllowsWriteKind("image") {
		t.Fatal("kind 白名单判断错误")
	}
}

func TestSanitizeSVG(t *testing.T) {
	bad := []string{
		`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><a href="javascript:alert(1)"><rect width="1" height="1"/></a></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><foreignObject width="1" height="1"><div xmlns="http://www.w3.org/1999/xhtml">x</div></foreignObject></svg>`,
		`not an svg at all`,
	}
	for i, s := range bad {
		if _, err := SanitizeSVG([]byte(s)); err == nil {
			t.Errorf("用例 %d 应拒绝，实际通过", i)
		}
	}
	if _, err := SanitizeSVG([]byte(testIconSVG)); err != nil {
		t.Fatalf("合法 SVG 应通过: %v", err)
	}
	// 普通属性含 on 前缀的合法词不应误杀（如 stroke-linejoin 不是事件属性）。
	ok := `<svg xmlns="http://www.w3.org/2000/svg"><path stroke-linejoin="round" d="M0 0h1"/></svg>`
	if _, err := SanitizeSVG([]byte(ok)); err != nil {
		t.Fatalf("合法 SVG（含 linejoin）应通过: %v", err)
	}
}

func TestCompareSemVer(t *testing.T) {
	if CompareSemVer("0.2.0", "0.1.0") <= 0 {
		t.Fatal("0.2.0 应大于 0.1.0")
	}
	if CompareSemVer("1.0.0", "1.0.0") != 0 {
		t.Fatal("相等应为 0")
	}
	if CompareSemVer("1.0.0-alpha", "1.0.0") >= 0 {
		t.Fatal("预发布应小于正式版")
	}
}

func TestSidebarIconConfinedToPlugin(t *testing.T) {
	for _, icon := range []string{"../other.svg", "/external.svg", "icons/../../outside.svg"} {
		candidate := baseManifestMap("dev.test.hello")
		candidate["contributes"] = map[string]any{"sidebarPages": []any{map[string]any{"id": "board", "title": "面板", "page": "board.html", "icon": icon}}}
		if _, err := ParseManifest(marshalManifest(t, candidate)); err == nil || !strings.Contains(err.Error(), ".icon") {
			t.Fatalf("应拒绝越界图标 %s: %v", icon, err)
		}
	}
}
