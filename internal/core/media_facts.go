package core

import (
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"
)

type mediaFacts struct {
	Width, Height   int
	Seconds         float64
	Labels, Warning string
	Mtime, Size     int64
}

func (f mediaFacts) apply(it *model.AssetItem) {
	if f.Width > 0 && f.Height > 0 {
		it.PixelWidth, it.PixelHeight = f.Width, f.Height
		it.AspectRatio = max(0.52, min(2.2, float64(f.Width)/float64(f.Height)))
	}
	it.ImageLabels, it.DurationSeconds, it.FactsReady = f.Labels, f.Seconds, true
}

const factPrefix = "media_facts_v1:"

func (d *dbStore) attachMediaFacts(ctx context.Context, items []model.AssetItem, scope []int64) error {
	if len(items) == 0 {
		return nil
	}
	cols, err := d.itemsTableColumns(ctx)
	if err != nil || !cols["uid"] {
		return err
	}
	query, args := `SELECT i.uid,i.mtime,i.size,m.value FROM meta m JOIN items i ON i.uid=substr(m.key,16) WHERE m.key>=? AND m.key<?`, []any{factPrefix, "media_facts_v1;"}
	if len(scope) > 0 {
		ph, sargs := inPlaceholdersArgs(scope)
		query += " AND i.id IN (" + ph + ")"
		args = append(args, sargs...)
	}
	rows, err := d.db.Query(ctx, query, args...)
	if err != nil || len(rows.Values) == 0 {
		return err
	}
	byUID := make(map[string]*model.AssetItem, len(items))
	for i := range items {
		byUID[items[i].UID] = &items[i]
	}
	for _, row := range rows.Values {
		it := byUID[rowStr(row, 0)]
		if it == nil {
			continue
		}
		var f mediaFacts
		if err := json.Unmarshal([]byte(rowStr(row, 3)), &f); err != nil {
			log.Printf("assetry/visual: 媒体索引损坏，将重新提取（%s）: %v", it.ID, err)
			continue
		}
		if f.Mtime == rowInt(row, 1) && f.Size == rowInt(row, 2) {
			f.apply(it)
			it.FactsReady = f.Warning == ""
		}
	}
	return nil
}
func (s *LibraryStore) NextVisualIndexJob() (VisualJob, bool, error) {
	if s.mediaFactsCursor >= len(s.baseItems) {
		s.mediaFactsCursor = 0
	}
	if s.mediaFactsCursor%32 == 0 {
		job, ok, err := s.NextVisualBackfillJob()
		if err != nil || ok {
			return job, ok, err
		}
	}
	if s.db == nil || s.IsLibraryReadOnly || s.IsLibraryDisconnected {
		return VisualJob{}, false, nil
	}
	start := s.mediaFactsCursor
	for offset := 0; offset < len(s.baseItems); offset++ {
		i := (start + offset) % len(s.baseItems)
		it := &s.baseItems[i]
		if it.FactsReady || it.UID == "" || it.FileHealth.Missing || it.RelativePath == "" || s.isItemMountOffline(*it) || s.visualInflight[it.ID] {
			continue
		}
		switch it.Kind {
		case model.AssetKindImage, model.AssetKindVideo, model.AssetKindAudio:
		default:
			continue
		}
		path := s.ItemAbsPath(*it)
		if path == "" {
			continue
		}
		rows, err := s.dbQuery("SELECT mtime,size FROM items WHERE uid=? AND deleted_at IS NULL", it.UID)
		if err != nil {
			return VisualJob{}, false, err
		}
		if len(rows.Values) == 0 {
			continue
		}
		s.mediaFactsCursor = i + 1
		s.visualInflight = nonNilMap(s.visualInflight)
		s.visualInflight[it.ID] = true
		return VisualJob{ItemID: it.ID, UID: it.UID, Path: path, Mode: string(it.Kind), Mtime: rowInt(rows.Values[0], 0), Size: rowInt(rows.Values[0], 1), Client: s.ocrClient}, true, nil
	}
	s.mediaFactsCursor = 0
	if start%32 != 0 {
		return s.NextVisualBackfillJob()
	}
	return VisualJob{}, false, nil
}
func (s *LibraryStore) runMediaFacts(ctx context.Context, job VisualJob) (_ VisualInfo, err error) {
	defer catchErr(&err)
	res, err := s.runHelper(ctx, job.Client, 15*time.Second, ocrhelper.OCRRequest{Op: "media_facts", Mode: job.Mode, Path: job.Path})
	check(err)
	if res.Status != "ready" || strings.TrimSpace(res.Text) == "" {
		return VisualInfo{}, fmt.Errorf("媒体属性不可用: %s", res.Error)
	}
	var f mediaFacts
	check(json.Unmarshal([]byte(res.Text), &f))
	f.Mtime, f.Size = job.Mtime, job.Size
	return VisualInfo{Facts: f}, nil
}
func (s *LibraryStore) completeMediaFacts(job VisualJob, f mediaFacts, runErr error) (err error) {
	defer catchErr(&err)
	idx := s.findItemIndex(job.ItemID)
	if idx < 0 || s.baseItems[idx].UID != job.UID || s.ItemAbsPath(s.baseItems[idx]) != job.Path {
		return nil
	}
	if runErr != nil {
		s.baseItems[idx].FactsReady = true
		return runErr
	}
	check(s.checkThumbQueueWritable("保存媒体属性"))
	data, err := json.Marshal(f)
	check(err)
	result := must(s.dbExec(`INSERT OR REPLACE INTO meta(key,value) SELECT ?,? FROM items WHERE uid=? AND COALESCE(mtime,0)=? AND size=? AND deleted_at IS NULL`, factPrefix+job.UID, string(data), job.UID, job.Mtime, job.Size))
	if result.Changes == 0 {
		return nil
	}
	f.apply(&s.baseItems[idx])
	s.bumpItemRevision(job.ItemID)
	s.invalidateAIMetaInMemory([]int{idx}, true)
	if f.Warning != "" {
		log.Printf("assetry/visual: 仅保留可用属性（%s），下次开库重试: %s", job.ItemID, f.Warning)
	}
	return nil
}
