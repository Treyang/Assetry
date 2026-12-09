package facade

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// 新建工作区/挂载后 GetBootstrap 必须即时返回新挂载（缓存按读修订失效，不得等重启）。
func TestBootstrapReflectsNewMountImmediately(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	first, err := f.svc.GetBootstrap(ctx)
	if err != nil {
		t.Fatalf("首次 GetBootstrap 失败: %v", err)
	}
	baseline := len(first.Mounts)

	dir := filepath.Join(t.TempDir(), "即时-shelf")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mounted, err := f.svc.AddMount(ctx, AddMountRequest{Path: dir, DisplayName: "即时书架", Capability: "read_write"})
	if err != nil {
		t.Fatalf("AddMount 失败: %v", err)
	}
	second, err := f.svc.GetBootstrap(ctx)
	if err != nil {
		t.Fatalf("AddMount 后 GetBootstrap 失败: %v", err)
	}
	if len(second.Mounts) != baseline+1 {
		t.Fatalf("bootstrap 应即时多出新挂载: before=%d after=%d", baseline, len(second.Mounts))
	}
	found := false
	for _, m := range second.Mounts {
		if m.UID == mounted.UID && m.Name == "即时书架" {
			found = true
		}
	}
	if !found {
		t.Fatalf("新挂载应即时出现在侧栏数据中: %+v", second.Mounts)
	}
}
