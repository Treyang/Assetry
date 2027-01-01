package core

import (
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func workFixture(t *testing.T) (*LibraryStore, string, []string) {
	t.Helper()
	root := t.TempDir()
	s := NewLibraryStore()
	if err := s.OpenHub(filepath.Join(root, "hub")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	dir := filepath.Join(root, "稿件")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.md", "b.md", "c.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("手稿"+name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m, err := s.AddMount(dir, AddMountOptions{DisplayName: "稿件", Capability: model.MountCapabilityReadWrite})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ReconcileMount(m.UID); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, it := range s.FilterItems(model.ItemQuery{}) {
		if it.MountUID == m.UID {
			ids = append(ids, it.UID)
		}
	}
	if len(ids) != 3 {
		t.Fatalf("资料数 %d", len(ids))
	}
	return s, dir, ids
}
func TestWorkJourney(t *testing.T) {
	s, dir, ids := workFixture(t)
	req := WorkQuery{IDs: ids}
	read := func() WorkDesk {
		t.Helper()
		d, err := s.GetWorkDesk(req)
		if err != nil {
			t.Fatal(err)
		}
		d.Inspect()
		return d
	}
	d := read()
	edit := func(action string, i int) {
		t.Helper()
		change := WorkEdit{WorkQuery: req, Library: d.Library, Revision: d.Work.Revision, Title: "字标", Action: action, Target: ids[i], Text: "保留收笔", Point: &WorkPoint{X: .2, Y: .5}, Latest: d.Latest}
		for _, f := range d.Files {
			change.Hashes = append(change.Hashes, f.Hash)
		}
		plan, err := s.PlanWork(change)
		if err != nil {
			t.Fatal(err)
		}
		if err = plan.Prepare(); err != nil {
			t.Fatal(err)
		}
		id, err := s.ApplyWork(plan)
		if err != nil {
			t.Fatal(err)
		}
		req = WorkQuery{ID: id}
		d = read()
	}
	edit("save", 0)
	edit("mark", 2)
	edit("relate", 1)
	if !d.Files[1].Related {
		t.Fatal("关联未保留")
	}
	edit("unlink", 1)
	if d.Files[1].Related {
		t.Fatal("撤销失败")
	}
	if tree, err := s.GetAssetTree(); err != nil || len(tree.Nodes) > 0 {
		t.Fatal("保存过程误上树", err)
	}
	edit("adopt", 0)
	edit("revise", 1)
	if err := s.SetAssetPinnedVersion(ids[0], 2); err != nil {
		t.Fatal(err)
	}
	edit("revise", 2)
	edit("revise", 0)
	if err := s.RetireTreeAsset(ids[0]); err != nil {
		t.Fatal(err)
	}
	edit("mark", 1)
	if d.Active {
		t.Fatal("补判断误上树")
	}
	edit("restore", 0)
	loc := *s.CurrentLocation
	home := loc.RootPath
	s.Close()
	now := time.Now().AddDate(0, 0, 1)
	created, _, err := libfs.BackupDatabaseFileOnOpen(loc, loc.HubDatabasePath(), now)
	if err != nil || !created {
		t.Fatal("作品备份失败", err)
	}
	if err = s.OpenHub(home); err != nil {
		t.Fatal(err)
	}
	if err = s.SetAssetPinnedVersion(ids[0], 4); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if err = libfs.RestoreDatabaseFileFromBackup(loc, loc.HubDatabasePath(), now, schema.VerifyAndCheckpointStagedDB); err != nil {
		t.Fatal(err)
	}
	if err := s.OpenHub(home); err != nil {
		t.Fatal(err)
	}
	req = WorkQuery{IDs: []string{ids[2]}}
	d = read()
	if d.Work.Title != "字标" || d.Latest != 4 || d.Pinned != 2 || len(d.Work.Marks) != 2 || !d.Active {
		t.Fatalf("重启后丢失作品 %#v", d)
	}
	tree, err := s.GetAssetTree()
	if err != nil || len(tree.Nodes) != 1 {
		t.Fatal("作品数异常", err)
	}
	if _, v, err := s.ReadAssetVersionText(ids[0], 0); err != nil || v != "手稿"+d.Files[1].Name {
		t.Fatalf("跨文件固定版 %q %v", v, err)
	}
	dest := t.TempDir()
	export := WorkExport{ID: d.Work.ID, Library: d.Library, Revision: d.Work.Revision, Expected: 2, Files: []string{ids[2]}, Marks: []int{0}}
	pkg, err := s.PlanWorkExport(export)
	if err != nil {
		t.Fatal(err)
	}
	folder, err := pkg.Write(dest)
	if err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(filepath.Join(folder, "起始稿-V2.md"))
	if err != nil || string(contents) != "手稿"+d.Files[1].Name {
		t.Fatal("默认版本导出错误", err)
	}
	md, err := os.ReadFile(filepath.Join(folder, "接续说明.md"))
	if err != nil || !strings.Contains(string(md), "20.0%") || strings.Contains(string(md), d.Files[1].Name) {
		t.Fatal("判断或未选内容错误", string(md), err)
	}
	export.Expected = 3
	export.Version = 3
	other, err := s.PlanWorkExport(export)
	if err != nil {
		t.Fatal(err)
	}
	second, err := other.Write(dest)
	if err != nil || second == folder {
		t.Fatal("另选历史版失败", err)
	}
	contents, err = os.ReadFile(filepath.Join(second, "起始稿-V3.md"))
	if err != nil || string(contents) != "手稿"+d.Files[2].Name {
		t.Fatal("另选版本内容错误", err)
	}
	for _, f := range d.Files {
		if data, err := os.ReadFile(filepath.Join(dir, f.Name)); err != nil || string(data) != "手稿"+f.Name {
			t.Fatal("修订或导出改动了原件", f.Name, err)
		}
	}
	source := filepath.Join(dir, d.Files[2].Name)
	if err := os.Rename(source, source+".暂移"); err != nil {
		t.Fatal(err)
	}
	if read().Files[2].Problem == "" {
		t.Fatal("手稿缺失未提示")
	}
	if _, err = pkg.Write(dest); err == nil || !strings.Contains(err.Error(), d.Files[2].Name) {
		t.Fatal("导出缺件应指出文件名", err)
	}
	if err := os.Rename(source+".暂移", source); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("改过"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = pkg.Write(dest); err == nil {
		t.Fatal("未拦截变化的手稿")
	}
	if list, e := os.ReadDir(dest); e != nil || len(list) != 2 {
		t.Fatal("导出失败有残留", e)
	}
	d = read()
	if !d.Files[2].Changed {
		t.Fatal("未发现原件变化")
	}
	edit("accept", 2)
	if d.Files[2].Changed || d.Latest != 4 {
		t.Fatal("接受手稿变化不应提交版本")
	}
	export.Revision = d.Work.Revision
	export.Expected, export.Version = 2, 0
	retry, err := s.PlanWorkExport(export)
	if err != nil {
		t.Fatal(err)
	}
	out, err := retry.Write(dest)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(out, "01-"+d.Files[2].Name)); err != nil || string(data) != "改过" {
		t.Fatal("接受后重试未导出已核对的手稿", err)
	}
	if data, err := os.ReadFile(filepath.Join(out, "起始稿-V2.md")); err != nil || string(data) != "手稿"+d.Files[1].Name {
		t.Fatal("另选版本或接受手稿变化改动了固定版", err)
	}
}

func TestWorkRejectStaleFileAndReadOnly(t *testing.T) {
	s, dir, ids := workFixture(t)
	q := WorkQuery{ID: "new", IDs: ids}
	d, err := s.GetWorkDesk(q)
	if err != nil {
		t.Fatal(err)
	}
	d.Inspect()
	e := WorkEdit{WorkQuery: q, Library: d.Library, Action: "save"}
	for _, f := range d.Files {
		e.Hashes = append(e.Hashes, f.Hash)
	}
	s.IsLibraryReadOnly = true
	if _, err = s.PlanWork(e); err == nil {
		t.Fatal("只读误写")
	}
	s.IsLibraryReadOnly = false
	plan, err := s.PlanWork(e)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, d.Files[0].Name), []byte("后来修改"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = plan.Prepare(); err == nil {
		t.Fatal("手稿已经改写")
	}
	if _, err = s.ApplyWork(plan); err == nil || len(s.works()) != 0 {
		t.Fatal("核验失败仍建立作品")
	}
	d.Inspect()
	e.Hashes[0] = d.Files[0].Hash
	plan, err = s.PlanWork(e)
	if err != nil {
		t.Fatal(err)
	}
	if err = plan.Prepare(); err != nil {
		t.Fatal(err)
	}
	id, err := s.ApplyWork(plan)
	if err != nil {
		t.Fatal(err)
	}
	e.WorkQuery = WorkQuery{ID: id}
	e.Revision = 1
	e.Action = "adopt"
	e.Target = ids[0]
	plan, err = s.PlanWork(e)
	if err != nil {
		t.Fatal(err)
	}
	if err = plan.Prepare(); err != nil {
		t.Fatal(err)
	}
	if _, err = s.dbExec("CREATE TRIGGER stop_work BEFORE INSERT ON meta WHEN new.key GLOB 'work_v1:*' BEGIN SELECT RAISE(ABORT,'拒绝写入'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ApplyWork(plan); err == nil {
		t.Fatal("应返回写入失败")
	}
	tree, err := s.GetAssetTree()
	if err != nil || len(tree.Nodes) != 0 {
		t.Fatal("事务失败产生树节点", err)
	}
	vs, _, err := s.GetAssetVersions(ids[0])
	if err != nil || len(vs) != 0 || s.works()[0].Main != "" {
		t.Fatal("事务失败产生版本或主成果", err)
	}
}

func TestWorkProtectionAfterRetirement(t *testing.T) {
	f := newDedupFixture(t)
	s := f.store
	a := f.ingest("甲.md", "相同内容")
	b := f.ingest("乙.md", "相同内容")
	draft := f.ingest("草稿.md", "相同内容")
	q := WorkQuery{ID: "new", IDs: []string{b.UID, draft.UID}}
	for _, action := range []string{"save", "adopt", "restore"} {
		d, err := s.GetWorkDesk(q)
		if err != nil {
			t.Fatal(err)
		}
		d.Inspect()
		plan, err := s.PlanWork(WorkEdit{WorkQuery: q, Library: d.Library, Revision: d.Work.Revision, Latest: d.Latest, Target: b.UID, Action: action, Hashes: []string{d.Files[0].Hash, d.Files[1].Hash}})
		if err != nil {
			t.Fatal(err)
		}
		if err = plan.Prepare(); err != nil {
			t.Fatal(err)
		}
		id, err := s.ApplyWork(plan)
		if err != nil {
			t.Fatal(err)
		}
		q = WorkQuery{ID: id}
		if action != "adopt" {
			continue
		}
		if err := s.RetireTreeAsset(b.UID); err != nil {
			t.Fatal(err)
		}
		for _, uid := range []string{b.UID, draft.UID} {
			for _, preview := range []func(string, []string) (DuplicateMergePlan, error){s.PreviewDuplicateMerge, s.PreviewVisualDuplicateMerge} {
				p, err := preview(a.UID, []string{uid})
				if err != nil || p.CanMerge || !strings.Contains(p.Problem, "作品") || p.Remove[0].TreePinned {
					t.Fatalf("作品引用未独立保护 %s %v", p.Problem, err)
				}
			}
		}
		if result, err := s.MergeSafeDuplicates(); err != nil || result.Removed != 0 {
			t.Fatalf("误清理作品引用 %+v %v", result, err)
		}
	}
	d, err := s.GetWorkDesk(q)
	if err != nil || d.Latest != 1 || !d.Active {
		t.Fatal("去重后无法恢复原版本", err)
	}
}

func TestWorkMountPermissions(t *testing.T) {
	s, _, ids := workFixture(t)
	item, _ := s.ItemByUID(ids[0])
	q := WorkQuery{ID: "new", IDs: ids[:1]}
	d, err := s.GetWorkDesk(q)
	if err != nil {
		t.Fatal(err)
	}
	d.Inspect()
	e := WorkEdit{WorkQuery: q, Library: d.Library, Action: "save", Target: item.UID, Hashes: []string{d.Files[0].Hash}}
	p, err := s.PlanWork(e)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.Prepare(); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateMountCapability(item.MountUID, model.MountCapabilityReadOnly); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ApplyWork(p); err == nil || len(s.works()) != 0 {
		t.Fatal("准备期间改为只读仍写入作品")
	}
	if _, err = s.PlanWork(e); err == nil {
		t.Fatal("只读挂载允许保存")
	}
	if err := s.UpdateMountCapability(item.MountUID, model.MountCapabilityReadWrite); err != nil {
		t.Fatal(err)
	}
	id, err := s.ApplyWork(p)
	if err != nil {
		t.Fatal(err)
	}
	e.WorkQuery, e.Revision, e.Action = WorkQuery{ID: id}, 1, "adopt"
	if err := s.UpdateMountCapability(item.MountUID, model.MountCapabilityReadOnly); err != nil {
		t.Fatal(err)
	}
	if _, err = s.PlanWork(e); err == nil {
		t.Fatal("只读挂载允许精选")
	}
}
