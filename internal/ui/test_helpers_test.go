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

// TestNotchOrganizeToastCompactBounds 回归验证 024 Tendedero 面板几何：
// 面板横跨整屏宽、紧贴菜单栏下沿（WorkArea.Y），整理浮条在挂线下方紧致扩展，展开编辑器后高度精确递增。
func TestNotchOrganizeToastCompactBounds(t *testing.T) {
	display := mygo.Display{
		Bounds:   mygo.Rectangle{X: 0, Y: 0, Width: 1440, Height: 900},
		WorkArea: mygo.Rectangle{X: 0, Y: 37, Width: 1440, Height: 800},
	}
	expanded := notchWindowBoundsForState(NotchExpanded, display, true, true, false)
	if expanded.Width != 1440 || expanded.Y != 37 || expanded.Height != int(TileSizeM.PanelHeight()) {
		t.Fatalf("展开态面板应全屏宽并贴齐菜单栏下沿: %+v", expanded)
	}
	org := notchWindowBoundsForState(NotchOrganizeToast, display, true, true, false)
	if org.Height <= expanded.Height || org.Height > expanded.Height+120 {
		t.Fatalf("整理浮条扩展高度异常: expanded=%d org=%d", expanded.Height, org.Height)
	}
	orgEdit := notchWindowBoundsForState(NotchOrganizeToast, display, true, true, true)
	if orgEdit.Height <= org.Height || orgEdit.Height > org.Height+60 {
		t.Fatalf("整理浮条展开编辑态高度异常: org=%d edit=%d", org.Height, orgEdit.Height)
	}
}
