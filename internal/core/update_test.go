package core

import (
	"context"
	"errors"
	"testing"
)

func TestUnconfiguredUpdateService(t *testing.T) {
	service := UnconfiguredUpdateService{}
	if got := service.CurrentVersion(); got != AppVersion {
		t.Fatalf("默认版本应回退到 AppVersion: %q", got)
	}
	service.Version = " 1.2.3 "
	if got := service.CurrentVersion(); got != "1.2.3" {
		t.Fatalf("显式版本应去空白: %q", got)
	}
	info, available, err := service.Check(context.Background())
	if !errors.Is(err, ErrUpdateFeedNotConfigured) || available || info != (UpdateInfo{}) {
		t.Fatalf("Check 契约不符: %+v %v %v", info, available, err)
	}
	called := false
	path, err := service.Download(context.Background(), UpdateInfo{}, func(int64, int64) { called = true })
	if !errors.Is(err, ErrUpdateFeedNotConfigured) || path != "" || called {
		t.Fatalf("Download 不得伪造进度: path=%q called=%v err=%v", path, called, err)
	}
	if err := service.Install("/tmp/update.pkg"); !errors.Is(err, ErrUpdateFeedNotConfigured) {
		t.Fatalf("Install 契约不符: %v", err)
	}
}
