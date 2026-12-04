package appconfig

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigFileAtomicAndBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "config.json")
	if err := WriteConfigFileAtomic(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("配置权限不符: %04o", info.Mode().Perm())
	}
	if info, _ := os.Stat(filepath.Dir(path)); info.Mode().Perm() != 0o700 {
		t.Fatalf("目录权限不符: %04o", info.Mode().Perm())
	}
	backup := filepath.Join(filepath.Dir(path), "backup.json")
	if err := BackupConfigFile(path, backup, false); err != nil {
		t.Fatal(err)
	}
	if err := WriteConfigFileAtomic(path, []byte("second")); err != nil {
		t.Fatal(err)
	}
	if err := BackupConfigFile(path, backup, false); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(backup); string(raw) != "first" {
		t.Fatalf("非覆盖备份被改写: %q", raw)
	}
	if err := BackupConfigFile(path, backup, true); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(backup); string(raw) != "second" {
		t.Fatalf("覆盖备份未更新: %q", raw)
	}
}
