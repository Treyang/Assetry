package frontend

import (
	"io/fs"
	"strings"
	"testing"
)

func TestDistFSContainsBuiltIndex(t *testing.T) {
	sub, err := DistFS()
	if err != nil {
		t.Fatalf("DistFS() 返回错误: %v", err)
	}
	raw, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		t.Fatalf("读取内嵌 index.html 失败: %v", err)
	}
	if !strings.Contains(string(raw), `id="app"`) {
		t.Fatalf("内嵌 index.html 缺少挂载根节点 id=\"app\": %s", string(raw))
	}
}
