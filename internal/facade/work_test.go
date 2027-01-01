package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkDeskAcrossFiles(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.itemByRel(f.shelfUID, "cover.png")
	b := f.itemByRel(f.shelfUID, "note.md")
	if _, err := f.svc.CurateAsset(ctx, CurateAssetRequest{ItemID: a.ID}); err != nil {
		t.Fatal(err)
	}
	q := core.WorkQuery{ID: "new", IDs: []string{a.ID, b.ID}}
	change := func(action, uid string) core.WorkEdit {
		t.Helper()
		d, e := f.svc.GetWorkDesk(ctx, q)
		if e != nil {
			t.Fatal(e)
		}
		req := core.WorkEdit{WorkQuery: q, Revision: d.Work.Revision, Latest: d.Latest, Library: d.Library, Title: "图文草稿", Target: uid, Action: action}
		for _, file := range d.Files {
			req.Hashes = append(req.Hashes, file.Hash)
		}
		return req
	}
	edit := func(req core.WorkEdit) {
		t.Helper()
		id, err := f.svc.EditWork(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		q = core.WorkQuery{ID: id}
	}
	edit(change("save", a.UID))
	stale := change("adopt", a.UID)
	if _, err := f.svc.EditWork(ctx, stale); err == nil {
		t.Fatal("不得覆盖现有版本")
	}
	edit(change("bind", a.UID))
	req := change("mark", a.UID)
	req.Point = &core.WorkPoint{X: .4, Y: .6}
	edit(req)
	if _, err := f.svc.EditWork(ctx, req); err == nil {
		t.Fatal("过期写入应被拒绝")
	}
	req = change("mark", a.UID)
	req.Text = "改为对齐右侧"
	req.Replaces = 1
	edit(req)
	edit(change("revise", b.UID))
	d, err := f.svc.GetWorkDesk(ctx, q)
	if err != nil || len(d.Work.Marks) != 2 || d.Work.Marks[1].Replaces != 1 || d.Latest != 2 || d.Work.Sources[2] != b.UID {
		t.Fatal("判断更正或跨文件修订失败", d, err)
	}
	out := t.TempDir()
	f.svc.sys.PickDirectoryHandler = func(string) (string, error) { return out, nil }
	export := core.WorkExport{ID: q.ID, Library: d.Library, Revision: d.Work.Revision, Expected: 2, Files: []string{a.UID}, Marks: []int{0}}
	folder, err := f.svc.ExportWork(ctx, export)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(folder, "起始稿-V2.md"))
	if err != nil || string(data) != "# 笔记\n\n第一版正文" {
		t.Fatal(string(data), err)
	}
	export.Expected = 1
	if _, err = f.svc.ExportWork(ctx, export); err == nil {
		t.Fatal("展示版变化后应要求重新确认")
	}
	f.svc.sys.PickDirectoryHandler = func(string) (string, error) { return "", nil }
	if name, err := f.svc.ExportWork(ctx, export); err != nil || name != "" {
		t.Fatal("取消选择仍然导出")
	}
}

func TestWorkPinRequiresReadableSnapshot(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.itemByRel(f.shelfUID, "cover.png")
	v, err := f.svc.CurateAsset(ctx, CurateAssetRequest{ItemID: a.ID})
	if err != nil {
		t.Fatal(err)
	}
	file, ok := libfs.SnapshotFilePath(*f.store.CurrentLocation, v.SnapshotSHA)
	if !ok {
		t.Fatal("快照路径无效")
	}
	if err := os.Rename(file, file+".暂移"); err != nil {
		t.Fatal(err)
	}
	req := PinAssetVersionRequest{ItemID: a.ID, VersionNum: 1}
	if err := f.svc.SetAssetPinnedVersion(ctx, req); err == nil {
		t.Fatal("允许固定不可读的快照")
	}
	if vs, err := f.svc.GetAssetVersions(ctx, a.ID); err != nil || vs.PinnedVersion != 0 {
		t.Fatal("读取失败后展示设置改变", err)
	}
	if err := os.Rename(file+".暂移", file); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SetAssetPinnedVersion(ctx, req); err != nil {
		t.Fatal(err)
	}
}
