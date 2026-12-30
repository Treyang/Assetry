package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"assetry/internal/core/model"
)

func TestLegacyBackupScanAndExistingIndex(t *testing.T) {
	s := m5OpenHubStore(t)
	m := m5AddWritableMount(t, s, "旧库")
	const folder = "backup/2026-12-30T12-44-59-363Z/"
	ignored := []string{folder + "settings.json", folder + "metadata.json", folder + "目录/metadata.json", folder + "rules.json", folder + "organization.json"}
	keep := []string{"项目/settings.json", "backup/素材/metadata.json", folder + "作品.json", "metadata.json"}
	files := append(ignored, keep...)
	for _, f := range files {
		name := filepath.Join(m.RootPath, f)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if r, err := s.ReconcileMount(m.UID); err != nil || len(s.Items()) != len(files) {
		t.Fatalf("普通文件夹应全部保留 %v %v", r, err)
	}
	ctx := context.Background()
	if _, err := s.db.Execute(ctx, "UPDATE mounts SET kind = 'legacy_library' WHERE id = ?", m.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.reloadMountsFromDB(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.reloadItemsFromDB(); err != nil {
		t.Fatal(err)
	}
	m.Kind = model.MountKindLegacyLibrary
	snap, err := ScanMountFilesAsync(ctx, m, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Files) != len(keep) || len(s.Items()) != len(keep) {
		t.Fatalf("备份配置仍可见，扫描 %d，历史条目 %d", len(snap.Files), len(s.Items()))
	}
	for _, k := range keep {
		if _, ok := snap.Files[k]; !ok {
			t.Fatal(k)
		}
	}
	if _, err = s.ApplyMountScanSnapshot(snap); err != nil {
		t.Fatal(err)
	}
	rows, err := s.db.Query(ctx, "SELECT id FROM items WHERE mount_id=? AND missing=0 AND deleted_at IS NULL", m.ID)
	if err != nil || len(rows.Values) != len(files) {
		t.Fatalf("不得删除或标记缺失 %v", err)
	}
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(m.RootPath, f)); err != nil {
			t.Fatal(err)
		}
	}
}
