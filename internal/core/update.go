package core

import (
	"context"
	"errors"
	"strings"
	"time"
)

type UpdateInfo struct {
	Version     string    `json:"version"`
	Notes       string    `json:"notes"`
	DownloadURL string    `json:"download_url"`
	SHA256      string    `json:"sha256"`
	SizeBytes   int64     `json:"size_bytes"`
	PublishedAt time.Time `json:"published_at"`
}

type UpdatePhase string

const (
	UpdatePhaseIdle         UpdatePhase = "idle"
	UpdatePhaseChecking     UpdatePhase = "checking"
	UpdatePhaseUpToDate     UpdatePhase = "up_to_date"
	UpdatePhaseAvailable    UpdatePhase = "available"
	UpdatePhaseDownloading  UpdatePhase = "downloading"
	UpdatePhaseReady        UpdatePhase = "ready"
	UpdatePhaseFailed       UpdatePhase = "failed"
	UpdatePhaseUnconfigured UpdatePhase = "unconfigured"
)

var ErrUpdateFeedNotConfigured = errors.New("软件更新服务尚未接入，当前版本无法在线检查更新")

type UpdateService interface {
	CurrentVersion() string
	Check(ctx context.Context) (UpdateInfo, bool, error)
	Download(ctx context.Context, info UpdateInfo, progress func(done, total int64)) (localPath string, err error)
	Install(localPath string) error
}

type UnconfiguredUpdateService struct{ Version string }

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
