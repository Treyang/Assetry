package core

import (
	"context"
	"errors"
	"strings"
	"time"
)

// UpdateInfo 描述发布源返回的新版本元数据。
// 后续接入真实发布源时的安全契约：
//   - DownloadURL 必须为 https 且复用与图片下载一致的 SSRF/代理/重定向守卫；
//   - 下载包落盘 ~/Library/Caches/assetry/updates/ 并强制校验 SHA256（不符即删）；
//   - Install 只交由系统打开安装包，绝不静默覆盖正在运行的 .app。
type UpdateInfo struct {
	Version     string    `json:"version"`
	Notes       string    `json:"notes"`
	DownloadURL string    `json:"download_url"`
	SHA256      string    `json:"sha256"`
	SizeBytes   int64     `json:"size_bytes"`
	PublishedAt time.Time `json:"published_at"`
}

// UpdatePhase 描述软件更新状态机的当前阶段，供账户卡右侧图标与设置页展示。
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

// ErrUpdateFeedNotConfigured 表示当前构建尚未接入真实的软件更新发布后端。
var ErrUpdateFeedNotConfigured = errors.New("软件更新服务尚未接入，当前版本无法在线检查更新")

// UpdateService 定义软件检查、拉取安装包与触发安装的统一接口契约。
type UpdateService interface {
	CurrentVersion() string
	Check(ctx context.Context) (UpdateInfo, bool, error)
	Download(ctx context.Context, info UpdateInfo, progress func(done, total int64)) (localPath string, err error)
	Install(localPath string) error
}

// UnconfiguredUpdateService 是本期未接入推送后端时的诚实占位实现：
// 所有在线动作均返回 ErrUpdateFeedNotConfigured，绝不伪装成「已是最新」或假下载进度。
type UnconfiguredUpdateService struct {
	Version string
}

// CurrentVersion 返回当前版本号（未显式指定时退回 AppVersion）。
func (u UnconfiguredUpdateService) CurrentVersion() string {
	if trimmed := strings.TrimSpace(u.Version); trimmed != "" {
		return trimmed
	}
	return AppVersion
}

// Check 如实返回「未接入更新服务」。
func (u UnconfiguredUpdateService) Check(_ context.Context) (UpdateInfo, bool, error) {
	return UpdateInfo{}, false, ErrUpdateFeedNotConfigured
}

// Download 如实返回「未接入更新服务」。
func (u UnconfiguredUpdateService) Download(_ context.Context, _ UpdateInfo, _ func(done, total int64)) (string, error) {
	return "", ErrUpdateFeedNotConfigured
}

// Install 如实返回「未接入更新服务」。
func (u UnconfiguredUpdateService) Install(_ string) error {
	return ErrUpdateFeedNotConfigured
}
