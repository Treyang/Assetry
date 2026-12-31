// 以真实挂载和桌面门面记录取用结果。只在独立样本目录创建文件。
package assetjourney

import (
	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/facade"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func sample(t *testing.T, name string, n int) []byte {
	if strings.HasSuffix(name, ".txt") {
		return []byte(fmt.Sprintf("版次 %d · 第五份是工作原件", n))
	}
	im := image.NewRGBA(image.Rect(0, 0, 400, 240))
	for y := 0; y < 240; y++ {
		for x := 0; x < 400; x++ {
			c := color.RGBA{uint8(n * 48), 80, 160, 255}
			if x/50 < n && x%50 < 22 && y > 50 && y < 190 {
				c = color.RGBA{255, 255, 255, 255}
			}
			im.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	check(t, png.Encode(&b, im))
	return b.Bytes()
}
func TestSnapshotJourney(t *testing.T) {
	base := t.TempDir()
	if os.Getenv("ASSETRY_KEEP_JOURNEY") == "1" {
		var e error
		base, e = os.MkdirTemp("", "assetry-029-")
		check(t, e)
		t.Log("桌面样本", base)
	}
	hub := filepath.Join(base, "assetry")
	mount := filepath.Join(base, "样本")
	check(t, os.Mkdir(mount, 0700))
	open := func() *core.LibraryStore { s := core.NewLibraryStore(); check(t, s.OpenHub(hub)); return s }
	s := open()
	defer func() { s.Close() }()
	names := []string{"字标.png", "说明.txt"}
	path := func(name string) string { return filepath.Join(mount, name) }
	for _, name := range names {
		check(t, os.WriteFile(path(name), sample(t, name, 1), 0600))
	}
	m, e := s.AddMount(mount, core.AddMountOptions{DisplayName: "样本", Capability: model.MountCapabilityReadWrite})
	check(t, e)
	_, e = s.ReconcileMount(m.UID)
	check(t, e)
	branch, e := s.CreateTreeBranch("", "字标设计")
	check(t, e)
	items := s.FilterItems(model.ItemQuery{})
	if len(items) != 2 {
		t.Fatal(len(items))
	}
	for _, i := range items {
		p := s.ItemAbsPath(i)
		_, e = s.CurateAsset(i.UID, branch.ID, "核查取用", "V1")
		check(t, e)
		for n := 2; n <= 4; n++ {
			check(t, os.WriteFile(p, sample(t, p, n), 0600))
			v, e := s.CommitAssetVersion(i.UID, "", fmt.Sprintf("V%d", n))
			check(t, e)
			if v.VersionNum != n {
				t.Fatal(v)
			}
			if n == 2 {
				check(t, s.SetAssetPinnedVersion(i.UID, 2))
			}
		}
		check(t, os.WriteFile(p, sample(t, p, 5), 0600))
	}
	for _, stage := range []string{"固定", "重开", "跟随"} {
		if stage == "重开" {
			s.Close()
			s = open()
		}
		for _, i := range items {
			p := s.ItemAbsPath(i)
			want := 2
			if stage == "跟随" {
				check(t, s.SetAssetPinnedVersion(i.UID, 0))
				want = 4
			}
			for _, n := range []int{3, 0} {
				v, _, e := s.ReadAssetVersionText(i.UID, n)
				check(t, e)
				b, e := libfs.ReadSnapshotBytes(*s.CurrentLocation, v.SnapshotSHA)
				check(t, e)
				if n == 0 {
					n = want
				}
				if v.VersionNum != n || !bytes.Equal(b, sample(t, p, n)) {
					t.Fatal("展示或预览快照错误")
				}
			}
			if strings.HasSuffix(p, ".txt") {
				edit, err := s.ReadEditableTextItem(i.ID)
				check(t, err)
				if edit.Content != string(sample(t, p, 5)) {
					t.Fatal("编辑没有回到工作原件")
				}
			}
			var got []string
			copies := map[string]bool{}
			original := false
			observe := func(action, target string) error {
				b, e := os.ReadFile(target)
				check(t, e)
				if original {
					if target != p || !bytes.Equal(b, sample(t, p, 5)) {
						t.Fatal("原件操作取错文件", target)
					}
					got = append(got, action)
					return nil
				}
				if action != "路径" {
					if copies[target] {
						t.Fatal("复用了可能被修改的临时副本")
					}
					copies[target] = true
					// 模拟外部应用改写刚打开的副本。
					if action == "default" {
						check(t, os.WriteFile(target, []byte("外部编辑"), 0600))
					}
				}
				if action != "路径" && !bytes.Equal(b, sample(t, p, want)) {
					return fmt.Errorf("收到非展示版内容 %s", target)
				}
				if action != "路径" && (target == p || filepath.Ext(target) != filepath.Ext(p) || strings.HasPrefix(target, base+"/")) {
					t.Fatal("取用必须使用独立副本", target)
				}
				for n := 1; n <= 5; n++ {
					if bytes.Equal(b, sample(t, p, n)) {
						got = append(got, fmt.Sprintf("%s=%d", action, n))
						return nil
					}
				}
				return fmt.Errorf("未知内容 %s", target)
			}
			svc := facade.NewService(facade.Options{Store: s, RunOnMain: func(fn func()) { fn() }, System: facade.SystemHooks{StartSnapshotDrag: func(paths []string, _, _ float32) (bool, error) { return true, observe("拖出", paths[0]) }, OpenHandler: observe, ClipboardFileWriter: func(p string, _ model.AssetKind) error { return observe("复制", p) }, ClipboardWriter: func(p string) error {
				if p != s.ItemAbsPath(i) {
					return fmt.Errorf("原件路径异常")
				}
				return observe("路径", p)
			}}})
			t.Cleanup(func() { check(t, svc.CleanupDisplayFiles()) })
			ctx := context.Background()
			_, e = svc.StartItemDrag(ctx, facade.StartItemDragRequest{Displayed: true, ItemIDs: []string{i.ID}})
			check(t, e)
			for _, a := range []string{"default", "quicklook"} {
				check(t, svc.OpenItem(ctx, facade.OpenItemRequest{Displayed: true, ItemID: i.ID, Action: a}))
			}
			for _, k := range []string{"asset", "path"} {
				_, e = svc.CopyRef(ctx, facade.CopyRefRequest{Displayed: true, ItemID: i.ID, Kind: k})
				check(t, e)
			}
			if len(got) != 5 {
				t.Fatal(got)
			}
			t.Log(stage, filepath.Base(p), "预览=3 展示=", want, got)
			original = true
			check(t, svc.OpenItem(ctx, facade.OpenItemRequest{ItemID: i.ID, Action: "default"}))
			check(t, svc.OpenItem(ctx, facade.OpenItemRequest{ItemID: i.ID, Action: "reveal", Displayed: true}))
			_, e = svc.CopyRef(ctx, facade.CopyRefRequest{ItemID: i.ID, Kind: "asset"})
			check(t, e)
			if strings.Join(got[5:], ",") != "default,reveal,复制" {
				t.Fatal(got)
			}
			for name := range copies {
				if !svc.IsDisplayCopy(name) || svc.IsDisplayCopy(p) {
					t.Fatal("未识别当前会话的副本", name)
				}
			}
			check(t, svc.CleanupDisplayFiles())
			for name := range copies {
				if svc.IsDisplayCopy(name) {
					t.Fatal("清理后仍保留副本标记")
				}
				if _, e := os.Stat(name); !os.IsNotExist(e) {
					t.Fatal("副本未回收", name)
				}
			}
		}
	}
	for _, i := range items {
		check(t, s.SetAssetPinnedVersion(i.UID, 2))
	}
}
func TestSnapshotExceptions(t *testing.T) {
	for _, mode := range []string{"离线", "缺失", "损坏", "超限", "首次失败"} {
		t.Run(mode, func(t *testing.T) {
			base := t.TempDir()
			s := core.NewLibraryStore()
			check(t, s.OpenHub(filepath.Join(base, "hub")))
			defer s.Close()
			dir := filepath.Join(base, "稿件")
			check(t, os.Mkdir(dir, 0700))
			p := filepath.Join(dir, "测试.txt")
			check(t, os.WriteFile(p, []byte("原始"), 0600))
			m, e := s.AddMount(dir, core.AddMountOptions{DisplayName: "验证", Capability: model.MountCapabilityReadWrite})
			check(t, e)
			_, e = s.ReconcileMount(m.UID)
			check(t, e)
			i := s.FilterItems(model.ItemQuery{})[0]
			if mode == "首次失败" {
				check(t, os.Truncate(p, libfs.MaxAssetSnapshotBytes+1))
			}
			v, e := s.CurateAsset(i.UID, "", "", "")
			if mode == "首次失败" {
				if e == nil {
					t.Fatal("应拒绝")
				}
				tree, err := s.GetAssetTree()
				check(t, err)
				vs, _, err := s.GetAssetVersions(i.UID)
				check(t, err)
				t.Log(e, len(tree.Nodes), len(vs))
				if len(tree.Nodes)+len(vs) != 0 {
					t.Fatal("残留")
				}
				return
			}
			check(t, e)
			snap, _ := libfs.SnapshotFilePath(*s.CurrentLocation, v.SnapshotSHA)
			switch mode {
			case "离线":
				check(t, os.Rename(dir, dir+"离线"))
			case "缺失":
				check(t, os.Rename(snap, snap+".bak"))
			case "损坏":
				check(t, os.WriteFile(snap, []byte("损坏"), 0600))
			case "超限":
				_, e = s.CommitAssetVersion(i.UID, strings.Repeat("x", libfs.MaxAssetTextSnapshotBytes+1), "")
				if e == nil {
					t.Fatal("应拒绝")
				}
				t.Log(e)
			}
			vs, _, e := s.GetAssetVersions(i.UID)
			check(t, e)
			if len(vs) != 1 {
				t.Fatal(len(vs))
			}
			_, b, e := s.ReadAssetVersionText(i.UID, 0)
			t.Log("读取", b, e)
			called := 0
			svc := facade.NewService(facade.Options{Store: s, RunOnMain: func(f func()) { f() }, System: facade.SystemHooks{
				OpenHandler: func(_, target string) error {
					called++
					data, err := os.ReadFile(target)
					check(t, err)
					if string(data) != "原始" {
						t.Fatal("取用内容错误")
					}
					return nil
				},
				ClipboardFileWriter: func(string, model.AssetKind) error { called++; return nil },
				StartSnapshotDrag:   func([]string, float32, float32) (bool, error) { called++; return true, nil },
			}})
			t.Cleanup(func() { check(t, svc.CleanupDisplayFiles()) })
			ctx := context.Background()
			_, previewErr := svc.ReadAssetVersionContent(ctx, facade.ReadAssetVersionRequest{ItemID: i.ID})
			openErr := svc.OpenItem(ctx, facade.OpenItemRequest{ItemID: i.ID, Displayed: true})
			_, copyErr := svc.CopyRef(ctx, facade.CopyRefRequest{ItemID: i.ID, Displayed: true, Kind: "asset"})
			_, dragErr := svc.StartItemDrag(ctx, facade.StartItemDragRequest{ItemIDs: []string{i.ID}, Displayed: true})
			if mode == "缺失" || mode == "损坏" {
				if called != 0 || previewErr == nil || openErr == nil || copyErr == nil || dragErr == nil {
					t.Fatal("异常快照应阻止所有交接并报告错误", called, previewErr, openErr, copyErr, dragErr)
				}
			} else if called != 3 || previewErr != nil || openErr != nil || copyErr != nil || dragErr != nil {
				t.Fatal("已保存的快照应可独立取用", called, previewErr, openErr, copyErr, dragErr)
			}
			if mode == "损坏" && e == nil {
				t.Fatal("损坏未报告")
			}
			if mode == "缺失" && e == nil {
				t.Fatal("缺失未报告")
			}
			if mode == "离线" || mode == "超限" {
				check(t, e)
				if b != "原始" {
					t.Fatal(b)
				}
			}
		})
	}
}
