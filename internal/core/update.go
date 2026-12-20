package core

import (
	"context"
	"errors"
	"strings"
	"time"
)

type (
	UpdateInfo struct {
		Version     string    `json:"version"`
		Notes       string    `json:"notes"`
		DownloadURL string    `json:"download_url"`
		SHA256      string    `json:"sha256"`
		SizeBytes   int64     `json:"size_bytes"`
		PublishedAt time.Time `json:"published_at"`
	}
	UpdatePhase   string
	UpdateService interface {
		CurrentVersion() string
		Check(ctx context.Context) (UpdateInfo, bool, error)
		Download(ctx context.Context, info UpdateInfo, progress func(done, total int64)) (string, error)
		Install(localPath string) error
	}
	UnconfiguredUpdateService struct{ Version string }
)

const (
	UpdatePhaseIdle, UpdatePhaseChecking, UpdatePhaseUpToDate, UpdatePhaseAvailable      UpdatePhase = "idle", "checking", "up_to_date", "available"
	UpdatePhaseDownloading, UpdatePhaseReady, UpdatePhaseFailed, UpdatePhaseUnconfigured UpdatePhase = "downloading", "ready", "failed", "unconfigured"
)

var ErrUpdateFeedNotConfigured = errors.New("软件更新服务尚未接入，当前版本无法在线检查更新")

func (u UnconfiguredUpdateService) CurrentVersion() string {
	return firstNonEmpty(strings.TrimSpace(u.Version), AppVersion)
}
func (u UnconfiguredUpdateService) Check(context.Context) (UpdateInfo, bool, error) {
	return UpdateInfo{}, false, ErrUpdateFeedNotConfigured
}
func (u UnconfiguredUpdateService) Download(context.Context, UpdateInfo, func(int64, int64)) (string, error) {
	return "", ErrUpdateFeedNotConfigured
}
func (u UnconfiguredUpdateService) Install(string) error { return ErrUpdateFeedNotConfigured }
