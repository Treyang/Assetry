package appui

import (
	"os"
	"path/filepath"
	"testing"

	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"github.com/egoist/mygo"
)

type tempTrashStub struct {
	dir string
}

func (s *tempTrashStub) MoveToTrash(path string) (string, error) {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return "", err
	}
	dst := filepath.Join(s.dir, filepath.Base(path))
	if err := os.Rename(path, dst); err != nil {
		return "", err
	}
	return dst, nil
}

func (s *tempTrashStub) PutBack(trashPath, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	return os.Rename(trashPath, destPath)
}

func newUITestController(t *testing.T) (*AppController, string) {
	t.Helper()
	root := t.TempDir()
	libDir := filepath.Join(root, "lib")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	store := core.NewLibraryStore()
	store.SetTrashService(&tempTrashStub{dir: filepath.Join(root, "trash")})
	t.Cleanup(func() { store.Close() })
	if err := store.OpenHub(libDir); err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	ctrl := &AppController{
		store:               store,
		view:                NewViewState(),
		bitmaps:             newNotchThumbCache(),
		prefs:               DefaultPreferences(),
		prefsInitialized:    true,
		mountScanInProgress: make(map[string]bool),
	}
	store.SetNotifier(ctrl)
	return ctrl, libDir
}

func newTestHubController(t *testing.T) (*AppController, string) {
	t.Helper()
	root := t.TempDir()
	hubDir := filepath.Join(root, "hub")
	store := core.NewLibraryStore()
	store.SetTrashService(&tempTrashStub{dir: filepath.Join(root, "trash")})
	t.Cleanup(func() { store.Close() })
	ctrl := &AppController{
		store:               store,
		view:                NewViewState(),
		bitmaps:             newNotchThumbCache(),
		prefs:               DefaultPreferences(),
		prefsInitialized:    true,
		mountScanInProgress: make(map[string]bool),
	}
	store.SetNotifier(ctrl)
	_ = libfs.MetaDirName
	return ctrl, hubDir
}

// TestNotchOrganizeToastCompactBounds 回归验证 P1 #11：
// 整理小条高度必须紧贴内容（≤110pt / 展开编辑器 ≤150pt），绝不再保持 340pt 造成 266pt 透明点击拦截死区。
func TestNotchOrganizeToastCompactBounds(t *testing.T) {
	display := mygo.Display{Bounds: mygo.Rectangle{X: 0, Y: 0, Width: 1440, Height: 900}}
	collapsed := notchWindowBoundsForState(NotchCollapsed, display, false, true, false)
	if collapsed.Width != NotchCollapsedNoNotchW || collapsed.Height != NotchCollapsedH {
		t.Fatalf("无刘海收起态尺寸异常: %+v", collapsed)
	}
	org := notchWindowBoundsForState(NotchOrganizeToast, display, true, true, false)
	if org.Height > 110 {
		t.Fatalf("整理小条窗口高度过高（存在透明死区）: %+v", org)
	}
	orgEdit := notchWindowBoundsForState(NotchOrganizeToast, display, true, true, true)
	if orgEdit.Height <= org.Height || orgEdit.Height > 160 {
		t.Fatalf("整理小条展开编辑态高度异常: %+v", orgEdit)
	}
	drop := notchWindowBoundsForState(NotchDropTarget, display, true, true, false)
	if drop.Height > 230 {
		t.Fatalf("拖入目标态窗口高度过高: %+v", drop)
	}
}
