package core

import (
	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sqlite"
)

const workPrefix = "work_v1:"

type WorkPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}
type WorkMark struct {
	UID      string     `json:"uid"`
	Hash     string     `json:"hash"`
	Text     string     `json:"text"`
	Point    *WorkPoint `json:"point,omitempty"`
	At       int64      `json:"at"`
	Replaces int        `json:"replaces,omitempty"`
}
type WorkRef struct {
	UID     string `json:"uid"`
	Name    string `json:"name"`
	Hash    string `json:"hash"`
	Related bool   `json:"related"`
}
type Work struct {
	ID       string         `json:"id"`
	Title    string         `json:"title"`
	Revision int            `json:"revision"`
	Main     string         `json:"main"`
	Refs     []WorkRef      `json:"refs"`
	Marks    []WorkMark     `json:"marks"`
	Sources  map[int]string `json:"sources"`
}
type WorkChoice struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Matches bool   `json:"matches"`
}
type WorkFile struct {
	WorkRef
	Kind            model.AssetKind `json:"kind"`
	ReadOnly        bool            `json:"readOnly"`
	Changed         bool            `json:"changed"`
	Problem         string          `json:"problem"`
	Pending         bool            `json:"pending"`
	root, rel, body string
}
type WorkDesk struct {
	Work    Work         `json:"work"`
	Library string       `json:"library"`
	Choices []WorkChoice `json:"choices"`
	Files   []WorkFile   `json:"files"`
	Pinned  int          `json:"pinned"`
	Latest  int          `json:"latest"`
	Active  bool         `json:"active"`
	loc     libfs.LibraryLocation
}
type WorkQuery struct {
	ID  string   `json:"id"`
	IDs []string `json:"ids"`
}
type WorkEdit struct {
	WorkQuery
	Library  string     `json:"library"`
	Revision int        `json:"revision"`
	Latest   int        `json:"latest"`
	Title    string     `json:"title"`
	Action   string     `json:"action"`
	Target   string     `json:"target"`
	Branch   string     `json:"branch"`
	Hashes   []string   `json:"hashes"`
	Text     string     `json:"text"`
	Point    *WorkPoint `json:"point,omitempty"`
	Replaces int        `json:"replaces,omitempty"`
}

func (s *LibraryStore) workFile(ref WorkRef) WorkFile {
	f := WorkFile{WorkRef: ref}
	item, ok := s.ItemByUID(ref.UID)
	if !ok || s.IsScreenshotItem(item) || s.IsCollectionBoundItem(item) {
		f.Problem = "资料已移除或不在主库"
		return f
	}
	f.ReadOnly = s.checkItemMetadataWritable(item) != nil
	f.Name = item.Title
	f.Kind = item.Kind
	f.rel = item.RelativePath
	if f.rel == "" {
		f.body = firstNonEmpty(trim(item.Note), trim(item.SourceURL), trim(item.Title))
		if f.body == "" {
			f.Problem = "没有可读取的正文"
		}
		return f
	}
	f.Name = filepath.Base(f.rel)
	f.root, ok = s.MountRootForItem(item)
	if !ok || item.FileHealth.Missing || s.isItemMountOffline(item) {
		f.Problem = "原件缺失或挂载离线"
	}
	return f
}

// 仅在调用线程读取受限根目录下的普通文件，核验与交付共用同一次读取。
func (f WorkFile) copyTo(out io.Writer) (string, error) {
	if f.Problem != "" {
		return "", fmt.Errorf("%s", f.Problem)
	}
	h := sha256.New()
	dst := io.MultiWriter(out, h)
	if f.rel == "" {
		if _, err := io.WriteString(dst, f.body); err != nil {
			return "", err
		}
	} else {
		root, err := os.OpenRoot(f.root)
		if err != nil {
			return "", err
		}
		defer root.Close()
		info, err := root.Lstat(f.rel)
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("只能读取普通文件")
		}
		file, err := root.Open(f.rel)
		if err != nil {
			return "", err
		}
		defer file.Close()
		before, err := file.Stat()
		if err != nil || !os.SameFile(info, before) {
			return "", fmt.Errorf("文件已替换，请重新读取")
		}
		if _, err = io.Copy(dst, file); err != nil {
			return "", err
		}
		after, err := file.Stat()
		if err != nil || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
			return "", fmt.Errorf("读取期间文件有变化，请重试")
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
func (d *WorkDesk) Inspect() {
	for i := range d.Files {
		f := &d.Files[i]
		hash, err := f.copyTo(io.Discard)
		if err != nil {
			f.Problem = err.Error()
			continue
		}
		f.Changed = f.Hash != "" && f.Hash != hash
		f.Hash = hash
	}
}
func (s *LibraryStore) works() []Work {
	rows := must(s.dbQuery("SELECT key,value FROM meta WHERE key GLOB ? ORDER BY key DESC", workPrefix+"*"))
	var works []Work
	for _, r := range rows.Values {
		var w Work
		checkf(json.Unmarshal([]byte(rowStr(r, 1)), &w), "作品记录损坏")
		guardf(w.ID == "" || workPrefix+w.ID != rowStr(r, 0), "作品标识不匹配")
		works = append(works, w)
	}
	return works
}
func (s *LibraryStore) GetWorkDesk(q WorkQuery) (d WorkDesk, err error) {
	defer catchErr(&err)
	guardf(s == nil || s.db == nil || s.CurrentLocation == nil, "主库未就绪")
	d = WorkDesk{Library: s.LibraryUID(), loc: *s.CurrentLocation, Files: []WorkFile{}, Choices: []WorkChoice{}}
	var ids []string
	for _, id := range q.IDs {
		it, ok := s.resolveTreeItem(id)
		guardf(!ok || s.IsScreenshotItem(it) || s.IsCollectionBoundItem(it), "只可选用主库中的资料")
		ids = append(ids, it.UID)
	}
	for _, w := range s.works() {
		matches := slices.ContainsFunc(w.Refs, func(r WorkRef) bool { return slices.Contains(ids, r.UID) })
		d.Choices = append(d.Choices, WorkChoice{w.ID, w.Title, matches})
		if w.ID == q.ID || q.ID == "" && matches && (d.Work.ID == "" || len(ids) == 1 && w.Main == ids[0]) {
			d.Work = w
		}
	}
	guardf(q.ID != "" && q.ID != "new" && d.Work.ID == "", "作品已不存在，请重新选择")
	seen := map[string]bool{}
	for _, ref := range d.Work.Refs {
		seen[ref.UID] = true
		d.Files = append(d.Files, s.workFile(ref))
	}
	for _, uid := range ids {
		if !seen[uid] {
			f := s.workFile(WorkRef{UID: uid})
			f.Pending = true
			d.Files = append(d.Files, f)
			seen[uid] = true
		}
	}
	if d.Work.Main != "" {
		if it, ok := s.ItemByUID(d.Work.Main); ok && !s.IsScreenshotItem(it) && !s.IsCollectionBoundItem(it) {
			vs, pin, e := s.GetAssetVersions(it.UID)
			check(e)
			if len(vs) > 0 {
				d.Latest = vs[len(vs)-1].VersionNum
			}
			d.Pinned = pin
			d.Active = it.AssetTier == model.AssetTierAsset
		}
	}
	return d, nil
}

type WorkPlan struct {
	edit     WorkEdit
	desk     WorkDesk
	target   int
	version  model.AssetVersion
	prepared bool
}

func (s *LibraryStore) PlanWork(e WorkEdit) (p WorkPlan, err error) {
	defer catchErr(&err)
	must(s.ensureTreeWritable())
	d := must(s.GetWorkDesk(e.WorkQuery))
	guardf(d.Library != e.Library || d.Work.Revision != e.Revision || d.Latest != e.Latest, "作品已更新，请重新读取")
	guardf(len(d.Files) == 0 || len(e.Hashes) != len(d.Files), "请重新选择资料")
	i := slices.IndexFunc(d.Files, func(f WorkFile) bool { return f.UID == e.Target })
	guardf(e.Action != "save" && i < 0, "请指定作品中的资料")
	guardf(e.Action != "save" && (d.Work.ID == "" || len(d.Work.Refs) != len(d.Files)), "请先保存过程资料")
	for _, f := range d.Files {
		if f.Pending || f.UID == e.Target && e.Action != "save" && e.Action != "remove" || f.UID == d.Work.Main && e.Action == "revise" {
			guardf(f.ReadOnly, "「%s」所在文件夹只读或离线", f.Name)
		}
	}
	switch e.Action {
	case "save":
		guardf(len([]rune(e.Title)) > 160, "作品名称过长")
	case "adopt", "bind", "restore":
		if e.Action == "adopt" || e.Action == "bind" {
			guardf(d.Work.Main != "" || d.Files[i].Related, "已有主成果或所选稿件为关联作品")
			for _, w := range s.works() {
				guardf(w.Main == e.Target, "此稿已是另一件作品的主成果")
			}
			vs, _, er := s.GetAssetVersions(e.Target)
			check(er)
			guardf(e.Action == "adopt" && len(vs) > 0, "已有版本历史，请沿用现有版本")
			guardf(e.Action == "bind" && len(vs) == 0, "没有可沿用的版本")
		} else {
			guardf(d.Work.Main != e.Target || d.Active || d.Latest == 0, "无法恢复精选")
		}
		if e.Branch != "" {
			guardf(len(must(s.dbQuery("SELECT 1 FROM tree_branches WHERE id=?", e.Branch)).Values) == 0, "目标分支不存在")
		}
	case "revise":
		guardf(!d.Active || d.Latest == 0 || d.Files[i].Related, "请先恢复精选或解除关联")
		latest := must(s.ResolveAssetVersion(d.Work.Main, d.Latest))
		guardf(e.Hashes[i] == latest.SnapshotSHA, "与最新版本内容相同")
	case "relate", "unlink", "remove":
		guardf(e.Target == d.Work.Main, "不能移除或关联主成果")
	case "accept":
	case "mark":
		guardf(trim(e.Text) == "" && e.Point == nil || len([]rune(e.Text)) > 4000, "请圈选位置或填写不超过 4000 字的判断")
		if pt := e.Point; pt != nil {
			guardf(pt.X < 0 || pt.X > 1 || pt.Y < 0 || pt.Y > 1, "标记超出画面")
		}
		guardf(e.Replaces < 0 || e.Replaces > len(d.Work.Marks) || e.Replaces > 0 && d.Work.Marks[e.Replaces-1].UID != e.Target, "原判断不匹配")
	default:
		fail("未知作品操作")
	}
	return WorkPlan{edit: e, desk: d, target: i}, nil
}

// 文件读取和快照准备在主线程外完成，数据库只接收已核验的结果。
func (p *WorkPlan) Prepare() (err error) {
	defer catchErr(&err)
	e := p.edit
	for i, f := range p.desk.Files {
		snapshot := e.Action == "adopt" || e.Action == "revise"
		if !f.Pending && !(i == p.target && (snapshot || e.Action == "mark" || e.Action == "accept")) {
			continue
		}
		guardf(f.Problem != "", "%s：%s", f.Name, f.Problem)
		if snapshot {
			var v model.AssetVersion
			v.Ext = strings.ToLower(filepath.Ext(f.rel))
			v.ContentKind = "file"
			if f.rel == "" {
				v.Ext = ".txt"
				guardf(len(f.body) > libfs.MaxAssetTextSnapshotBytes, "文本超过切片上限")
			}
			if f.Kind == model.AssetKindImage {
				v.ContentKind = "image"
			} else if f.rel == "" || f.Kind == model.AssetKindText || f.Kind == model.AssetKindCode || f.Kind == model.AssetKindNote {
				v.ContentKind = "text"
			}
			v.MimeType = mime.TypeByExtension(v.Ext)
			data := new(workBuffer)
			hash := must(f.copyTo(data))
			guardf(hash != e.Hashes[i] || hash != f.Hash, "%s 已变化，请重新核对", f.Name)
			v.SnapshotSHA, v.ByteSize, err = libfs.WriteSnapshotBytes(p.desk.loc, data.Bytes())
			check(err)
			p.version = v
		} else {
			hash := must(f.copyTo(io.Discard))
			guardf(hash != e.Hashes[i] || !f.Pending && e.Action != "accept" && hash != f.Hash, "%s 已变化，请重新核对", f.Name)
			p.desk.Files[i].Hash = hash
		}
	}
	p.prepared = true
	return nil
}

type workBuffer struct{ bytes.Buffer }

func (b *workBuffer) Write(data []byte) (int, error) {
	if b.Len()+len(data) > libfs.MaxAssetSnapshotBytes {
		return 0, fmt.Errorf("单份快照不能超过 64 MiB")
	}
	return b.Buffer.Write(data)
}
func (s *LibraryStore) ApplyWork(p WorkPlan) (id string, err error) {
	defer catchErr(&err)
	guardf(!p.prepared, "作品尚未核验")
	e := p.edit
	next := must(s.PlanWork(e))
	d := next.desk
	guardf(d.loc.RootPath != p.desk.loc.RootPath || d.Active != p.desk.Active, "资料库或精选状态已改变")
	for i, f := range d.Files {
		old := p.desk.Files[i]
		old.Hash = f.Hash
		guardf(old != f, "资料有变化，请重新读取")
	}
	w := d.Work
	now := s.nowFn()
	if w.ID == "" {
		w.ID = identity.NewULID(now)
	}
	w.Revision++
	if w.Sources == nil {
		w.Sources = map[int]string{}
	}
	var stmts []sqlite.Statement
	switch e.Action {
	case "save":
		w.Title = firstNonEmpty(trim(e.Title), w.Title, d.Files[0].Name, "未命名作品")
		for _, f := range p.desk.Files {
			if f.Pending {
				w.Refs = append(w.Refs, f.WorkRef)
			}
		}
	case "mark":
		w.Marks = append(w.Marks, WorkMark{e.Target, d.Files[p.target].Hash, trim(e.Text), e.Point, now.UnixMilli(), e.Replaces})
	case "accept":
		w.Refs[p.target].Hash = p.desk.Files[p.target].Hash
	case "relate", "unlink":
		w.Refs[p.target].Related = e.Action == "relate"
	case "remove":
		guardf(len(w.Refs) == 1, "作品至少需要一份资料")
		w.Refs = slices.Delete(w.Refs, p.target, p.target+1)
	case "adopt", "bind", "restore", "revise":
		if e.Action == "adopt" || e.Action == "bind" {
			w.Main = e.Target
		}
		item, ok := s.ItemByUID(w.Main)
		guardf(!ok, "主成果不存在")
		if e.Action == "bind" {
			break
		}
		if e.Action != "restore" {
			v := p.version
			v.ItemUID = w.Main
			v.CreatedAt = now
			v.VersionNum = d.Latest + 1
			w.Sources[v.VersionNum] = e.Target
			stmts = append(stmts, insertAssetVersion(v))
		}
		if e.Action != "revise" {
			stmts = append(stmts, stmt(`INSERT INTO tree_placements(item_uid,branch_id,sort_order,usage_hint,pinned_version,retired,updated_at)
 SELECT ?,?,COALESCE(MAX(sort_order),-1)+1,'',NULL,0,? FROM tree_placements WHERE branch_id=? AND retired=0
 ON CONFLICT(item_uid) DO UPDATE SET branch_id=excluded.branch_id,retired=0,updated_at=excluded.updated_at`, w.Main, e.Branch, now.UnixMilli(), e.Branch),
				stmt("UPDATE items SET asset_tier='asset',tier_locked=1,updated_at=? WHERE id=?", now.UnixMilli(), itemDBID(item)))
		}
	}
	data := must(json.Marshal(w))
	stmts = append(stmts, stmt("INSERT OR REPLACE INTO meta(key,value) VALUES (?,?)", workPrefix+w.ID, string(data)))
	must(s.dbTx(stmts))
	if e.Action == "adopt" || e.Action == "restore" {
		checkf(s.reloadItemsFromDB(), "已保存，刷新失败，请重新打开资料库")
	}
	if w.Main != "" {
		if item, ok := s.ItemByUID(w.Main); ok {
			s.touchTree(item.ID)
		}
	}
	return w.ID, nil
}
