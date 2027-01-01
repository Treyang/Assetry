package core

import (
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type WorkExport struct {
	ID       string   `json:"id"`
	Library  string   `json:"library"`
	Revision int      `json:"revision"`
	Version  int      `json:"version"`
	Expected int      `json:"expected"`
	Files    []string `json:"files"`
	Marks    []int    `json:"marks"`
}
type WorkPackage struct {
	loc     libfs.LibraryLocation
	version model.AssetVersion
	title   string
	files   []WorkFile
	marks   []string
}

func (s *LibraryStore) PlanWorkExport(e WorkExport) (pkg WorkPackage, err error) {
	defer catchErr(&err)
	d := must(s.GetWorkDesk(WorkQuery{ID: e.ID}))
	guardf(d.Work.ID == "" || d.Library != e.Library || d.Work.Revision != e.Revision || e.Version < 0, "作品有变化，请重新选择")
	pkg.loc = d.loc
	pkg.title = d.Work.Title
	if d.Work.Main != "" {
		guardf(d.Latest == 0, "主成果不可用")
		pkg.version = must(s.ResolveAssetVersion(d.Work.Main, e.Version))
	}
	guardf(pkg.version.VersionNum != e.Expected || e.Version != 0 && e.Version != e.Expected, "起始版本有变化，请重新选择")
	for _, f := range d.Files {
		if slices.Contains(e.Files, f.UID) {
			guardf(f.Problem != "", "%s：%s", f.Name, f.Problem)
			pkg.files = append(pkg.files, f)
		}
	}
	guardf(len(pkg.files) != len(e.Files), "所选资料有变化")
	for _, i := range e.Marks {
		guardf(i < 0 || i >= len(d.Work.Marks), "判断记录不存在")
		m := d.Work.Marks[i]
		j := slices.IndexFunc(d.Files, func(f WorkFile) bool { return f.UID == m.UID })
		guardf(j < 0, "判断对应的稿件已移出")
		f := d.Files[j]
		label := f.Name
		if f.Hash != m.Hash {
			label += "（较早的稿件）"
		}
		if m.Point != nil {
			label += fmt.Sprintf(" · 左起 %.1f%%，顶部起 %.1f%%", m.Point.X*100, m.Point.Y*100)
		}
		pkg.marks = append(pkg.marks, label+"　"+m.Text)
	}
	guardf(pkg.version.VersionNum == 0 && len(pkg.files) == 0 && len(pkg.marks) == 0, "请先选择要带走的资料或判断")
	return pkg, nil
}

// 每次新建独占目录。任何一项校验失败都撤回这次输出，不替换旧文件。
func (p WorkPackage) Write(dir string) (result string, err error) {
	title := p.title
	if libfs.ValidateMountEntryName(title) != nil || len(title) > 150 {
		title = "作品"
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("请选择完整的导出目录")
	}
	root, e := os.MkdirTemp(dir, title+"-接续-")
	if e != nil {
		return "", e
	}
	defer func() {
		if err != nil {
			if cleanup := os.RemoveAll(root); cleanup != nil {
				err = errors.Join(err, cleanup)
			}
		}
	}()
	defer catchErr(&err)
	var md strings.Builder
	fmt.Fprintf(&md, "# %s\n\n", p.title)
	if v := p.version; v.VersionNum > 0 {
		name := fmt.Sprintf("起始稿-V%d%s", v.VersionNum, v.Ext)
		check(libfs.ValidateMountEntryName(name))
		data := mustWrap(libfs.ReadSnapshotBytes(p.loc, v.SnapshotSHA))(fmt.Sprintf("无法读取 V%d", v.VersionNum))
		check(os.WriteFile(filepath.Join(root, name), data, 0600))
		fmt.Fprintf(&md, "起始版本　%s\n\n", name)
	}
	if len(p.files) > 0 {
		md.WriteString("## 过程资料\n\n")
	}
	for i, f := range p.files {
		name := fmt.Sprintf("%02d-%s", i+1, f.Name)
		if f.rel == "" {
			name = fmt.Sprintf("%02d-正文.txt", i+1)
		}
		check(libfs.ValidateMountEntryName(name))
		out := must(os.OpenFile(filepath.Join(root, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600))
		hash, e := f.copyTo(out)
		checkf(errors.Join(e, out.Close()), "无法导出 %s", f.Name)
		guardf(hash != f.Hash, "%s 已变化，请核对后再导出", f.Name)
		fmt.Fprintf(&md, "- %s\n", name)
	}
	if len(p.marks) > 0 {
		md.WriteString("\n## 判断与问题\n\n")
	}
	for _, m := range p.marks {
		fmt.Fprintf(&md, "- %s\n", m)
	}
	check(os.WriteFile(filepath.Join(root, "接续说明.md"), []byte(md.String()), 0600))
	return root, nil
}
